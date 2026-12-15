// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"fmt"
	"regexp"
	"strings"

	"kive/conf"
)

func applyManifestHealthCheckBlock(m *Manifest, path string, b *conf.Block) error {
	if b.ID != "" {
		return conf.Err(path, b.NamePos.Line, b.NamePos.Column,
			"health_check block must not have an identifier")
	}
	hc := &ManifestHealthCheck{}
	known := []string{"timeout_seconds", "wait", "liveness", "readiness"}
	for _, stmt := range b.Body {
		switch s := stmt.(type) {
		case *conf.Call:
			if s.Name != "timeout_seconds" {
				return conf.UnknownSetting(path, s.NamePos, s.Name, known)
			}
			n, err := conf.SingleIntArg(s, path)
			if err != nil {
				return err
			}
			hc.TimeoutSeconds = n
		case *conf.Block:
			if s.ID != "" {
				return conf.Err(path, s.NamePos.Line, s.NamePos.Column,
					fmt.Sprintf("unexpected identifier %q in health_check block", s.ID))
			}
			switch s.Name {
			case "wait":
				w, err := parseHealthCheckWaitBlock(s, path)
				if err != nil {
					return err
				}
				hc.Wait = w
			case "liveness", "readiness":
				kind, err := parseHealthCheckKindBlock(s, path)
				if err != nil {
					return err
				}
				if s.Name == "liveness" {
					if hc.Liveness != nil {
						return conf.Err(path, s.NamePos.Line, s.NamePos.Column,
							"health_check.liveness specified more than once")
					}
					hc.Liveness = kind
				} else {
					if hc.Readiness != nil {
						return conf.Err(path, s.NamePos.Line, s.NamePos.Column,
							"health_check.readiness specified more than once")
					}
					hc.Readiness = kind
				}
			case "tcp", "http", "ssh", "unit":
				return conf.Err(path, s.NamePos.Line, s.NamePos.Column,
					"health_check requires probes under liveness { ... } or readiness { ... }").
					WithHint("wrap tcp/http/ssh/unit in readiness { ... } or liveness { ... }")
			default:
				return conf.UnknownSetting(path, s.NamePos, s.Name, known)
			}
		default:
			return conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
				"health_check body only allows calls and blocks")
		}
	}
	m.HealthCheck = hc
	return nil
}

func parseHealthCheckWaitBlock(b *conf.Block, path string) (*HealthCheckWait, error) {
	if b.ID != "" {
		return nil, conf.Err(path, b.NamePos.Line, b.NamePos.Column,
			"wait block must not have an identifier")
	}
	w := &HealthCheckWait{}
	known := []string{"attempts", "interval_seconds"}
	for _, stmt := range b.Body {
		c, ok := stmt.(*conf.Call)
		if !ok {
			return nil, conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
				"wait body only allows attempts(...) and interval_seconds(...)")
		}
		switch c.Name {
		case "attempts":
			n, err := conf.SingleIntArg(c, path)
			if err != nil {
				return nil, err
			}
			w.Attempts = n
		case "interval_seconds":
			n, err := conf.SingleIntArg(c, path)
			if err != nil {
				return nil, err
			}
			w.IntervalSeconds = n
		default:
			return nil, conf.UnknownSetting(path, c.NamePos, c.Name, known)
		}
	}
	return w, nil
}

func parseHealthCheckKindBlock(b *conf.Block, path string) (*HealthCheckKind, error) {
	if b.ID != "" {
		return nil, conf.Err(path, b.NamePos.Line, b.NamePos.Column,
			fmt.Sprintf("%s block must not have an identifier", b.Name))
	}
	kind := &HealthCheckKind{}
	known := []string{"wait", "tcp", "http", "ssh", "unit"}
	for _, stmt := range b.Body {
		switch s := stmt.(type) {
		case *conf.Call:
			if s.Name != "unit" || len(s.Args) != 0 {
				return nil, conf.Err(path, s.NamePos.Line, s.NamePos.Column,
					"unit probe is unit() with no arguments")
			}
			kind.Checks = append(kind.Checks, HealthCheckProbe{Type: "unit"})
		case *conf.Block:
			if s.ID != "" {
				return nil, conf.Err(path, s.NamePos.Line, s.NamePos.Column,
					fmt.Sprintf("unexpected identifier %q in %s block", s.ID, b.Name))
			}
			switch s.Name {
			case "wait":
				w, err := parseHealthCheckWaitBlock(s, path)
				if err != nil {
					return nil, err
				}
				kind.Wait = w
			case "tcp", "http", "ssh", "unit":
				probe, err := parseHealthCheckProbeBlock(s, path)
				if err != nil {
					return nil, err
				}
				kind.Checks = append(kind.Checks, probe)
			default:
				return nil, conf.UnknownSetting(path, s.NamePos, s.Name, known)
			}
		default:
			return nil, conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
				fmt.Sprintf("%s body only allows wait { ... } and probe blocks", b.Name))
		}
	}
	return kind, nil
}

func parseHealthCheckProbeBlock(b *conf.Block, path string) (HealthCheckProbe, error) {
	if b.ID != "" {
		return HealthCheckProbe{}, conf.Err(path, b.NamePos.Line, b.NamePos.Column,
			"probe blocks must not have an identifier")
	}
	probe := HealthCheckProbe{Type: b.Name}
	known := []string{"port", "path", "command", "expect_status", "scheme", "send", "expect", "expect_re", "client_cert", "basic_auth", "when"}
	if b.Name == "unit" {
		known = []string{"when"}
	}
	for _, stmt := range b.Body {
		switch s := stmt.(type) {
		case *conf.Block:
			switch s.Name {
			case "basic_auth":
				if err := parseBasicAuthBlock(path, s, &probe); err != nil {
					return HealthCheckProbe{}, err
				}
			case "when":
				when, err := parseHealthCheckWhenBlock(path, s)
				if err != nil {
					return HealthCheckProbe{}, err
				}
				probe.When = when
			default:
				return HealthCheckProbe{}, conf.UnknownSetting(path, s.NamePos, s.Name, known)
			}
			continue
		}
		c, ok := stmt.(*conf.Call)
		if !ok {
			return HealthCheckProbe{}, conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
				fmt.Sprintf("%s probe body only allows calls and basic_auth { ... }", b.Name))
		}
		switch c.Name {
		case "port":
			s, err := conf.SingleStringArg(c, path)
			if err != nil {
				return HealthCheckProbe{}, err
			}
			probe.Port = s
		case "path":
			s, err := conf.SingleStringArg(c, path)
			if err != nil {
				return HealthCheckProbe{}, err
			}
			probe.Path = s
		case "command":
			s, err := conf.SingleStringArg(c, path)
			if err != nil {
				return HealthCheckProbe{}, err
			}
			probe.Command = s
		case "expect_status":
			n, err := conf.SingleIntArg(c, path)
			if err != nil {
				return HealthCheckProbe{}, err
			}
			probe.ExpectStatus = n
		case "scheme":
			s, err := conf.SingleStringArg(c, path)
			if err != nil {
				return HealthCheckProbe{}, err
			}
			probe.Scheme = s
		case "send":
			s, err := conf.SingleStringArg(c, path)
			if err != nil {
				return HealthCheckProbe{}, err
			}
			probe.Send = s
		case "expect":
			s, err := conf.SingleStringArg(c, path)
			if err != nil {
				return HealthCheckProbe{}, err
			}
			probe.Expect = s
		case "expect_re":
			s, err := conf.SingleStringArg(c, path)
			if err != nil {
				return HealthCheckProbe{}, err
			}
			if _, err := regexp.Compile(s); err != nil {
				return HealthCheckProbe{}, conf.Err(path, c.NamePos.Line, c.NamePos.Column,
					fmt.Sprintf("expect_re: %v", err))
			}
			probe.ExpectRe = s
		case "client_cert":
			s, err := conf.SingleStringArg(c, path)
			if err != nil {
				return HealthCheckProbe{}, err
			}
			if !manifestToken(s) {
				return HealthCheckProbe{}, conf.Err(path, c.NamePos.Line, c.NamePos.Column, "client_cert must name a job cert")
			}
			probe.ClientCert = s
		default:
			return HealthCheckProbe{}, conf.UnknownSetting(path, c.NamePos, c.Name, known)
		}
	}
	if b.Name == "unit" && (probe.Port != "" || probe.Path != "" || probe.Command != "" || probe.ExpectStatus != 0 || probe.Scheme != "" || probe.Send != "" || probe.Expect != "" || probe.ExpectRe != "" || probe.ClientCert != "" || probe.BasicSecret != "" || probe.BasicUser != "" || probe.BasicUserSecret != "") {
		return HealthCheckProbe{}, conf.Err(path, b.NamePos.Line, b.NamePos.Column,
			"unit probe checks the Quadlet unit and takes no settings").
			WithHint("liveness { unit(); }")
	}
	if probe.Send != "" {
		if b.Name != "tcp" {
			return HealthCheckProbe{}, conf.Err(path, b.NamePos.Line, b.NamePos.Column,
				"send is only valid on a tcp probe")
		}
	}
	if probe.Expect != "" || probe.ExpectRe != "" {
		if b.Name != "tcp" && b.Name != "http" {
			return HealthCheckProbe{}, conf.Err(path, b.NamePos.Line, b.NamePos.Column,
				"expect and expect_re are only valid on a tcp or http probe")
		}
	}
	if probe.ClientCert != "" {
		if b.Name != "tcp" && b.Name != "http" {
			return HealthCheckProbe{}, conf.Err(path, b.NamePos.Line, b.NamePos.Column,
				"client_cert is only valid on a tcp or http probe")
		}
		scheme := strings.ToLower(strings.TrimSpace(probe.Scheme))
		switch b.Name {
		case "tcp":
			if scheme != "tls" && scheme != "https" {
				return HealthCheckProbe{}, conf.Err(path, b.NamePos.Line, b.NamePos.Column,
					`client_cert requires scheme("tls")`).
					WithHint(`tcp { port("…"); scheme("tls"); client_cert("quorum"); send("srvr"); expect_re("Mode: (leader|follower)"); }`)
			}
		case "http":
			if scheme != "https" {
				return HealthCheckProbe{}, conf.Err(path, b.NamePos.Line, b.NamePos.Column,
					`http client_cert requires scheme("https")`).
					WithHint(`http { port("…"); scheme("https"); client_cert("admin"); path("/"); }`)
			}
		}
	}
	if b.Name == "tcp" && (probe.Expect != "" || probe.ExpectRe != "") && probe.Send == "" {
		return HealthCheckProbe{}, conf.Err(path, b.NamePos.Line, b.NamePos.Column,
			"tcp expect and expect_re require send(...)")
	}
	if probe.BasicSecret != "" || probe.BasicUser != "" || probe.BasicUserSecret != "" {
		if b.Name != "http" {
			return HealthCheckProbe{}, conf.Err(path, b.NamePos.Line, b.NamePos.Column,
				"basic_auth is only valid on an http probe")
		}
		if probe.BasicSecret == "" {
			return HealthCheckProbe{}, conf.Err(path, b.NamePos.Line, b.NamePos.Column,
				"basic_auth requires secret(...)").
				WithHint(`basic_auth { user("prometheus"); secret("admin_password"); }`)
		}
		if probe.BasicUser == "" && probe.BasicUserSecret == "" {
			return HealthCheckProbe{}, conf.Err(path, b.NamePos.Line, b.NamePos.Column,
				"basic_auth requires user(...) or user_secret(...)")
		}
	}
	return probe, nil
}

func parseBasicAuthBlock(path string, b *conf.Block, probe *HealthCheckProbe) error {
	if b.ID != "" {
		return conf.Err(path, b.NamePos.Line, b.NamePos.Column, "basic_auth block must not have an identifier")
	}
	known := []string{"user", "user_secret", "secret"}
	for _, stmt := range b.Body {
		c, ok := stmt.(*conf.Call)
		if !ok {
			return conf.Err(path, stmt.Pos().Line, stmt.Pos().Column, "basic_auth body only allows calls")
		}
		value, err := conf.SingleStringArg(c, path)
		if err != nil {
			return err
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return conf.Err(path, c.NamePos.Line, c.NamePos.Column, fmt.Sprintf("basic_auth.%s must not be empty", c.Name))
		}
		switch c.Name {
		case "user":
			probe.BasicUser = value
		case "user_secret":
			probe.BasicUserSecret = value
		case "secret":
			probe.BasicSecret = value
		default:
			return conf.UnknownSetting(path, c.NamePos, c.Name, known)
		}
	}
	return nil
}

func parseHealthCheckWhenBlock(path string, b *conf.Block) (*HealthCheckWhen, error) {
	if b.ID != "" {
		return nil, conf.Err(path, b.NamePos.Line, b.NamePos.Column, "when block must not have an identifier")
	}
	var when *HealthCheckWhen
	for _, stmt := range b.Body {
		c, ok := stmt.(*conf.Call)
		if !ok || c.Name != "setting" {
			return nil, conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
				"when body only allows setting(key, value...)")
		}
		if when != nil {
			return nil, conf.Err(path, c.NamePos.Line, c.NamePos.Column, "when allows one setting(...)")
		}
		args, err := conf.AsStrings(c, path)
		if err != nil {
			return nil, err
		}
		if len(args) < 2 || strings.TrimSpace(args[0]) == "" {
			return nil, conf.Err(path, c.NamePos.Line, c.NamePos.Column,
				"setting expects a key and at least one value").
				WithHint(`setting("role", "", "both", "fe")`)
		}
		when = &HealthCheckWhen{Setting: strings.TrimSpace(args[0]), Values: args[1:]}
	}
	if when == nil {
		return nil, conf.Err(path, b.NamePos.Line, b.NamePos.Column, "when requires setting(...)")
	}
	return when, nil
}

func emitHealthCheckBlock(hc *ManifestHealthCheck) *conf.Block {
	b := &conf.Block{Name: "health_check"}
	if hc.TimeoutSeconds != 0 {
		b.Body = append(b.Body, conf.CallStmtInt("timeout_seconds", hc.TimeoutSeconds))
	}
	if hc.Wait != nil {
		b.Body = append(b.Body, emitHealthCheckWaitBlock(hc.Wait))
	}
	if hc.Liveness != nil {
		b.Body = append(b.Body, emitHealthCheckKindBlock("liveness", hc.Liveness))
	}
	if hc.Readiness != nil {
		b.Body = append(b.Body, emitHealthCheckKindBlock("readiness", hc.Readiness))
	}
	return b
}

func emitHealthCheckWaitBlock(w *HealthCheckWait) *conf.Block {
	out := &conf.Block{Name: "wait"}
	if w.Attempts != 0 {
		out.Body = append(out.Body, conf.CallStmtInt("attempts", w.Attempts))
	}
	if w.IntervalSeconds != 0 {
		out.Body = append(out.Body, conf.CallStmtInt("interval_seconds", w.IntervalSeconds))
	}
	return out
}

func emitHealthCheckKindBlock(name string, kind *HealthCheckKind) *conf.Block {
	out := &conf.Block{Name: name}
	if kind.Wait != nil {
		out.Body = append(out.Body, emitHealthCheckWaitBlock(kind.Wait))
	}
	for _, probe := range kind.Checks {
		if probe.Type == "unit" && probe.When == nil {
			out.Body = append(out.Body, conf.CallStmt("unit"))
			continue
		}
		out.Body = append(out.Body, emitHealthCheckProbeBlock(probe))
	}
	return out
}

func emitHealthCheckProbeBlock(probe HealthCheckProbe) *conf.Block {
	pb := &conf.Block{Name: probe.Type}
	if probe.Port != "" {
		pb.Body = append(pb.Body, conf.CallStmt("port", probe.Port))
	}
	if probe.Path != "" {
		pb.Body = append(pb.Body, conf.CallStmt("path", probe.Path))
	}
	if probe.Command != "" {
		pb.Body = append(pb.Body, conf.CallStmt("command", probe.Command))
	}
	if probe.ExpectStatus != 0 {
		pb.Body = append(pb.Body, conf.CallStmtInt("expect_status", probe.ExpectStatus))
	}
	if probe.Scheme != "" {
		pb.Body = append(pb.Body, conf.CallStmt("scheme", probe.Scheme))
	}
	if probe.Send != "" {
		pb.Body = append(pb.Body, conf.CallStmt("send", probe.Send))
	}
	if probe.Expect != "" {
		pb.Body = append(pb.Body, conf.CallStmt("expect", probe.Expect))
	}
	if probe.ExpectRe != "" {
		pb.Body = append(pb.Body, conf.CallStmt("expect_re", probe.ExpectRe))
	}
	if probe.ClientCert != "" {
		pb.Body = append(pb.Body, conf.CallStmt("client_cert", probe.ClientCert))
	}
	if probe.When != nil {
		when := &conf.Block{Name: "when"}
		args := append([]string{probe.When.Setting}, probe.When.Values...)
		when.Body = append(when.Body, conf.CallStmt("setting", args...))
		pb.Body = append(pb.Body, when)
	}
	if probe.BasicSecret != "" || probe.BasicUser != "" || probe.BasicUserSecret != "" {
		auth := &conf.Block{Name: "basic_auth"}
		if probe.BasicUser != "" {
			auth.Body = append(auth.Body, conf.CallStmt("user", probe.BasicUser))
		}
		if probe.BasicUserSecret != "" {
			auth.Body = append(auth.Body, conf.CallStmt("user_secret", probe.BasicUserSecret))
		}
		if probe.BasicSecret != "" {
			auth.Body = append(auth.Body, conf.CallStmt("secret", probe.BasicSecret))
		}
		pb.Body = append(pb.Body, auth)
	}
	return pb
}
