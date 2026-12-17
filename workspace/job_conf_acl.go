// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"fmt"
	"strings"

	"kive/bucket"
	"kive/conf"
)

func parseMetricsACLBlock(path string, b *conf.Block) (*MetricsACL, error) {
	if b.ID != "" {
		return nil, conf.Err(path, b.NamePos.Line, b.NamePos.Column,
			"metrics_acl block must not have an identifier")
	}
	acl := &MetricsACL{}
	known := []string{"setting", "port", "extra"}
	for _, stmt := range b.Body {
		switch s := stmt.(type) {
		case *conf.Call:
			switch s.Name {
			case "setting":
				if acl.Require != nil {
					return nil, conf.Err(path, s.NamePos.Line, s.NamePos.Column, "metrics_acl allows one setting(...)")
				}
				args, err := conf.AsStrings(s, path)
				if err != nil {
					return nil, err
				}
				if len(args) < 2 || strings.TrimSpace(args[0]) == "" {
					return nil, conf.Err(path, s.NamePos.Line, s.NamePos.Column,
						"setting expects a key and at least one value")
				}
				acl.Require = &HealthCheckWhen{Setting: strings.TrimSpace(args[0]), Values: args[1:]}
			case "port":
				name, err := conf.SingleStringArg(s, path)
				if err != nil {
					return nil, err
				}
				if strings.TrimSpace(name) == "" {
					return nil, conf.Err(path, s.NamePos.Line, s.NamePos.Column, "port name is empty")
				}
				acl.Ports = append(acl.Ports, MetricsACLPort{Name: name})
			case "extra":
				key, err := conf.SingleStringArg(s, path)
				if err != nil {
					return nil, err
				}
				key = strings.TrimSpace(key)
				if key == "" || strings.Contains(key, ",") {
					return nil, conf.Err(path, s.NamePos.Line, s.NamePos.Column,
						"extra expects a job setting name")
				}
				acl.Extra = append(acl.Extra, key)
			default:
				return nil, conf.UnknownSetting(path, s.NamePos, s.Name, known)
			}
		case *conf.Block:
			if s.Name != "port" || s.ID != "" {
				return nil, conf.UnknownSetting(path, s.NamePos, s.Name, known)
			}
			var (
				name string
				when *HealthCheckWhen
			)
			for _, inner := range s.Body {
				switch n := inner.(type) {
				case *conf.Call:
					if n.Name != "name" {
						return nil, conf.Err(path, n.NamePos.Line, n.NamePos.Column,
							"port block only allows name(...) and when { ... }")
					}
					if name != "" {
						return nil, conf.Err(path, n.NamePos.Line, n.NamePos.Column, "port allows one name(...)")
					}
					got, err := conf.SingleStringArg(n, path)
					if err != nil {
						return nil, err
					}
					name = strings.TrimSpace(got)
				case *conf.Block:
					if n.Name != "when" {
						return nil, conf.Err(path, n.NamePos.Line, n.NamePos.Column,
							"port block only allows name(...) and when { ... }")
					}
					if when != nil {
						return nil, conf.Err(path, n.NamePos.Line, n.NamePos.Column, "port allows one when")
					}
					parsed, err := parseHealthCheckWhenBlock(path, n)
					if err != nil {
						return nil, err
					}
					when = parsed
				default:
					return nil, conf.Err(path, inner.Pos().Line, inner.Pos().Column,
						"port block only allows name(...) and when { ... }")
				}
			}
			if name == "" {
				return nil, conf.Err(path, s.NamePos.Line, s.NamePos.Column, "port block requires name(...)")
			}
			acl.Ports = append(acl.Ports, MetricsACLPort{Name: name, When: when})
		default:
			return nil, conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
				"metrics_acl body only allows setting, port, and extra")
		}
	}
	if len(acl.Ports) == 0 {
		return nil, conf.Err(path, b.NamePos.Line, b.NamePos.Column, "metrics_acl requires at least one port")
	}
	seen := map[string]struct{}{}
	for _, port := range acl.Ports {
		if _, ok := seen[port.Name]; ok {
			return nil, conf.Err(path, b.NamePos.Line, b.NamePos.Column,
				fmt.Sprintf("duplicate metrics_acl port %q", port.Name))
		}
		seen[port.Name] = struct{}{}
	}
	return acl, nil
}

func validateMetricsACLPorts(m *Manifest) error {
	if m.MetricsACL == nil {
		return nil
	}
	for _, port := range m.MetricsACL.Ports {
		if _, ok := m.Resources.Ports[port.Name]; !ok {
			return fmt.Errorf("%w: metrics_acl port %q is not in resources.ports", bucket.ErrInvalidManifest, port.Name)
		}
	}
	return nil
}

func emitMetricsACLBlock(acl *MetricsACL) *conf.Block {
	b := &conf.Block{Name: "metrics_acl"}
	if acl.Require != nil {
		args := append([]string{acl.Require.Setting}, acl.Require.Values...)
		b.Body = append(b.Body, conf.CallStmt("setting", args...))
	}
	for _, port := range acl.Ports {
		if port.When == nil {
			b.Body = append(b.Body, conf.CallStmt("port", port.Name))
			continue
		}
		pb := &conf.Block{Name: "port"}
		pb.Body = append(pb.Body, conf.CallStmt("name", port.Name))
		when := &conf.Block{Name: "when"}
		args := append([]string{port.When.Setting}, port.When.Values...)
		when.Body = append(when.Body, conf.CallStmt("setting", args...))
		pb.Body = append(pb.Body, when)
		b.Body = append(b.Body, pb)
	}
	for _, key := range acl.Extra {
		b.Body = append(b.Body, conf.CallStmt("extra", key))
	}
	return b
}

func parseHostACLBlock(path string, b *conf.Block) (*HostACL, error) {
	if !manifestToken(b.ID) {
		return nil, conf.Err(path, b.NamePos.Line, b.NamePos.Column,
			"host_acl requires a name").
			WithHint("host_acl http { table(\"kive_http\"); port(\"app_port_http\"); allow(\"loopback\", \"self\"); }")
	}
	acl := &HostACL{Name: b.ID}
	known := []string{"table", "setting", "port", "allow", "omit_unless"}
	for _, stmt := range b.Body {
		switch s := stmt.(type) {
		case *conf.Call:
			switch s.Name {
			case "table":
				got, err := conf.SingleStringArg(s, path)
				if err != nil {
					return nil, err
				}
				if !manifestToken(got) {
					return nil, conf.Err(path, s.NamePos.Line, s.NamePos.Column, "table must be a name prefix")
				}
				acl.Table = got
			case "setting":
				if acl.Require != nil {
					return nil, conf.Err(path, s.NamePos.Line, s.NamePos.Column, "host_acl allows one setting(...)")
				}
				args, err := conf.AsStrings(s, path)
				if err != nil {
					return nil, err
				}
				if len(args) < 2 || strings.TrimSpace(args[0]) == "" {
					return nil, conf.Err(path, s.NamePos.Line, s.NamePos.Column,
						"setting expects a key and at least one value")
				}
				acl.Require = &HealthCheckWhen{Setting: strings.TrimSpace(args[0]), Values: args[1:]}
			case "port":
				name, err := conf.SingleStringArg(s, path)
				if err != nil {
					return nil, err
				}
				if strings.TrimSpace(name) == "" {
					return nil, conf.Err(path, s.NamePos.Line, s.NamePos.Column, "port name is empty")
				}
				acl.Ports = append(acl.Ports, MetricsACLPort{Name: name})
			case "allow":
				args, err := conf.AsStrings(s, path)
				if err != nil {
					return nil, err
				}
				if len(args) == 0 {
					return nil, conf.Err(path, s.NamePos.Line, s.NamePos.Column, "allow requires at least one source")
				}
				for _, arg := range args {
					if err := validAllowToken(arg); err != nil {
						return nil, conf.Err(path, s.NamePos.Line, s.NamePos.Column, err.Error())
					}
				}
				acl.Allow = append(acl.Allow, args...)
			case "omit_unless":
				key, err := conf.SingleStringArg(s, path)
				if err != nil {
					return nil, err
				}
				if !manifestToken(key) {
					return nil, conf.Err(path, s.NamePos.Line, s.NamePos.Column, "omit_unless expects a job setting name")
				}
				acl.OmitUnless = key
			default:
				return nil, conf.UnknownSetting(path, s.NamePos, s.Name, known)
			}
		case *conf.Block:
			if s.Name != "port" || s.ID != "" {
				return nil, conf.UnknownSetting(path, s.NamePos, s.Name, known)
			}
			port, err := parseACLPortBlock(path, s)
			if err != nil {
				return nil, err
			}
			acl.Ports = append(acl.Ports, port)
		default:
			return nil, conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
				"host_acl body only allows table, setting, port, allow, and omit_unless")
		}
	}
	if acl.Table == "" {
		return nil, conf.Err(path, b.NamePos.Line, b.NamePos.Column, "host_acl requires table(...)")
	}
	if len(acl.Ports) == 0 {
		return nil, conf.Err(path, b.NamePos.Line, b.NamePos.Column, "host_acl requires at least one port")
	}
	if len(acl.Allow) == 0 {
		return nil, conf.Err(path, b.NamePos.Line, b.NamePos.Column, "host_acl requires allow(...)")
	}
	return acl, nil
}

func parseACLPortBlock(path string, b *conf.Block) (MetricsACLPort, error) {
	var port MetricsACLPort
	for _, inner := range b.Body {
		switch n := inner.(type) {
		case *conf.Call:
			if n.Name != "name" {
				return MetricsACLPort{}, conf.Err(path, n.NamePos.Line, n.NamePos.Column,
					"port block only allows name(...) and when { ... }")
			}
			if port.Name != "" {
				return MetricsACLPort{}, conf.Err(path, n.NamePos.Line, n.NamePos.Column, "port allows one name(...)")
			}
			got, err := conf.SingleStringArg(n, path)
			if err != nil {
				return MetricsACLPort{}, err
			}
			port.Name = strings.TrimSpace(got)
		case *conf.Block:
			if n.Name != "when" {
				return MetricsACLPort{}, conf.Err(path, n.NamePos.Line, n.NamePos.Column,
					"port block only allows name(...) and when { ... }")
			}
			if port.When != nil {
				return MetricsACLPort{}, conf.Err(path, n.NamePos.Line, n.NamePos.Column, "port allows one when")
			}
			parsed, err := parseHealthCheckWhenBlock(path, n)
			if err != nil {
				return MetricsACLPort{}, err
			}
			port.When = parsed
		default:
			return MetricsACLPort{}, conf.Err(path, inner.Pos().Line, inner.Pos().Column,
				"port block only allows name(...) and when { ... }")
		}
	}
	if port.Name == "" {
		return MetricsACLPort{}, conf.Err(path, b.NamePos.Line, b.NamePos.Column, "port block requires name(...)")
	}
	return port, nil
}

func validAllowToken(token string) error {
	switch token {
	case "loopback", "self", "bucket", "job", "metrics_extra":
		return nil
	}
	parts := strings.Split(token, ":")
	switch parts[0] {
	case "setting":
		if len(parts) == 2 && manifestToken(parts[1]) {
			return nil
		}
	case "cluster":
		if len(parts) == 2 && manifestToken(parts[1]) {
			return nil
		}
	case "label", "catalog":
		if len(parts) == 3 && manifestToken(parts[1]) && manifestToken(parts[2]) {
			return nil
		}
	}
	return fmt.Errorf("unknown allow source %q", token)
}

func manifestToken(value string) bool {
	if value == "" || len(value) > 64 {
		return false
	}
	for _, r := range value {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}

func validateHostACLPorts(m *Manifest) error {
	for _, acl := range m.HostACLs {
		for _, port := range acl.Ports {
			if _, ok := m.Resources.Ports[port.Name]; !ok {
				return fmt.Errorf("%w: host_acl %s port %q is not in resources.ports", bucket.ErrInvalidManifest, acl.Name, port.Name)
			}
		}
	}
	return nil
}

func emitHostACLBlock(acl *HostACL) *conf.Block {
	b := &conf.Block{Name: "host_acl", ID: acl.Name}
	b.Body = append(b.Body, conf.CallStmt("table", acl.Table))
	if acl.Require != nil {
		args := append([]string{acl.Require.Setting}, acl.Require.Values...)
		b.Body = append(b.Body, conf.CallStmt("setting", args...))
	}
	for _, port := range acl.Ports {
		if port.When == nil {
			b.Body = append(b.Body, conf.CallStmt("port", port.Name))
			continue
		}
		pb := &conf.Block{Name: "port"}
		pb.Body = append(pb.Body, conf.CallStmt("name", port.Name))
		when := &conf.Block{Name: "when"}
		args := append([]string{port.When.Setting}, port.When.Values...)
		when.Body = append(when.Body, conf.CallStmt("setting", args...))
		pb.Body = append(pb.Body, when)
		b.Body = append(b.Body, pb)
	}
	if len(acl.Allow) > 0 {
		b.Body = append(b.Body, conf.CallStmt("allow", acl.Allow...))
	}
	if acl.OmitUnless != "" {
		b.Body = append(b.Body, conf.CallStmt("omit_unless", acl.OmitUnless))
	}
	return b
}
