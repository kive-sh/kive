// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"fmt"

	"kive/conf"
)

func applyManifestResourcesBlock(m *Manifest, path string, b *conf.Block) error {
	if b.ID != "" {
		return conf.Err(path, b.NamePos.Line, b.NamePos.Column,
			"resources block must not have an identifier")
	}
	known := []string{"memory", "cpu", "ports"}
	for _, stmt := range b.Body {
		switch s := stmt.(type) {
		case *conf.Call:
			return conf.UnknownSetting(path, s.NamePos, s.Name, known)
		case *conf.Block:
			if s.ID != "" {
				return conf.Err(path, s.NamePos.Line, s.NamePos.Column,
					fmt.Sprintf("unexpected identifier %q in resources block", s.ID))
			}
			switch s.Name {
			case "memory":
				min, max, err := minMaxFromBlock(s, path)
				if err != nil {
					return err
				}
				m.Resources.Memory.Min = min
				m.Resources.Memory.Max = max
			case "cpu":
				min, max, err := minMaxFromBlock(s, path)
				if err != nil {
					return err
				}
				m.Resources.CPU.Min = min
				m.Resources.CPU.Max = max
			case "ports":
				if err := applyManifestPortsBlock(m, path, s); err != nil {
					return err
				}
			default:
				return conf.UnknownSetting(path, s.NamePos, s.Name, known)
			}
		default:
			return conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
				"resources body only allows calls and blocks")
		}
	}
	return nil
}

func minMaxFromBlock(b *conf.Block, path string) (min, max string, err error) {
	known := []string{"min", "max"}
	for _, stmt := range b.Body {
		c, ok := stmt.(*conf.Call)
		if !ok {
			return "", "", conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
				fmt.Sprintf("%s body only allows min(...) and max(...)", b.Name))
		}
		s, e := conf.SingleStringArg(c, path)
		if e != nil {
			return "", "", e
		}
		switch c.Name {
		case "min":
			min = s
		case "max":
			max = s
		default:
			return "", "", conf.UnknownSetting(path, c.NamePos, c.Name, known)
		}
	}
	return min, max, nil
}

func applyManifestPortsBlock(m *Manifest, path string, b *conf.Block) error {
	if b.ID != "" {
		return conf.Err(path, b.NamePos.Line, b.NamePos.Column,
			"ports block must not have an identifier")
	}
	if m.Resources.Ports == nil {
		m.Resources.Ports = ManifestPorts{}
	}
	for _, stmt := range b.Body {
		pb, ok := stmt.(*conf.Block)
		if !ok {
			return conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
				"ports body only allows port blocks").
				WithHint(`e.g. api_http_port { protocol("http"); };`)
		}
		if pb.ID != "" {
			return conf.Err(path, pb.NamePos.Line, pb.NamePos.Column,
				"port entries must not have an identifier")
		}
		if err := applyManifestPortBlock(m, path, pb); err != nil {
			return err
		}
	}
	return nil
}

func applyManifestPortBlock(m *Manifest, path string, b *conf.Block) error {
	name := b.Name
	if err := ValidatePortKey(name); err != nil {
		return conf.Err(path, b.NamePos.Line, b.NamePos.Column, err.Error()).WithCause(err)
	}
	binding := ManifestPortBinding{
		Protocol: DefaultPortProtocol,
		Exposure: DefaultPortExposure,
	}
	for _, stmt := range b.Body {
		c, ok := stmt.(*conf.Call)
		if !ok {
			return conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
				fmt.Sprintf("port %q body only allows protocol(...), exposure(...), and port(...)", name))
		}
		switch c.Name {
		case "protocol":
			s, err := conf.SingleStringArg(c, path)
			if err != nil {
				return err
			}
			proto, err := NormalizePortProtocol(s)
			if err != nil {
				return conf.Err(path, c.NamePos.Line, c.NamePos.Column, err.Error())
			}
			binding.Protocol = proto
		case "exposure":
			s, err := conf.SingleStringArg(c, path)
			if err != nil {
				return err
			}
			exp, err := NormalizePortExposure(s)
			if err != nil {
				return conf.Err(path, c.NamePos.Line, c.NamePos.Column, err.Error())
			}
			binding.Exposure = exp
		case "port":
			n, err := conf.SingleIntArg(c, path)
			if err != nil {
				return err
			}
			binding.Fixed = &n
		default:
			return conf.UnknownSetting(path, c.NamePos, c.Name, []string{"protocol", "exposure", "port"})
		}
	}
	m.Resources.Ports[name] = binding
	return nil
}

func emitMinMaxBlock(name, min, max string) *conf.Block {
	b := &conf.Block{Name: name}
	if min != "" {
		b.Body = append(b.Body, conf.CallStmt("min", min))
	}
	if max != "" {
		b.Body = append(b.Body, conf.CallStmt("max", max))
	}
	return b
}

func emitResourcesBlock(m Manifest) *conf.Block {
	rb := &conf.Block{Name: "resources"}
	if m.Resources.Memory.Min != "" || m.Resources.Memory.Max != "" {
		rb.Body = append(rb.Body, emitMinMaxBlock("memory", m.Resources.Memory.Min, m.Resources.Memory.Max))
	}
	if m.Resources.CPU.Min != "" || m.Resources.CPU.Max != "" {
		rb.Body = append(rb.Body, emitMinMaxBlock("cpu", m.Resources.CPU.Min, m.Resources.CPU.Max))
	}
	if len(m.Resources.Ports) > 0 {
		pb := &conf.Block{Name: "ports"}
		for _, name := range m.Resources.Ports.Names() {
			pb.Body = append(pb.Body, emitPortBlock(name, m.Resources.Ports[name]))
		}
		rb.Body = append(rb.Body, pb)
	}
	if len(rb.Body) == 0 {
		return nil
	}
	return rb
}

func emitPortBlock(name string, binding ManifestPortBinding) *conf.Block {
	pb := &conf.Block{Name: name}
	if binding.Fixed != nil && binding.Protocol == DefaultPortProtocol && binding.Exposure == DefaultPortExposure {
		pb.Body = append(pb.Body, conf.CallStmtInt("port", *binding.Fixed))
	} else {
		if binding.Protocol != "" && binding.Protocol != DefaultPortProtocol {
			pb.Body = append(pb.Body, conf.CallStmt("protocol", binding.Protocol))
		}
		if binding.Exposure != "" && binding.Exposure != DefaultPortExposure {
			pb.Body = append(pb.Body, conf.CallStmt("exposure", binding.Exposure))
		}
		if binding.Fixed != nil {
			pb.Body = append(pb.Body, conf.CallStmtInt("port", *binding.Fixed))
		}
	}
	return pb
}
