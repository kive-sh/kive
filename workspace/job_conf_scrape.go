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

func parseScrapeBlock(filePath string, b *conf.Block) (*Scrape, error) {
	if b.ID != "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "scrape block must not have an identifier")
	}
	scrape := &Scrape{}
	known := []string{"setting"}
	seen := map[string]struct{}{}
	for _, stmt := range b.Body {
		switch s := stmt.(type) {
		case *conf.Call:
			if s.Name != "setting" {
				return nil, conf.UnknownSetting(filePath, s.NamePos, s.Name, known)
			}
			if scrape.Require != nil {
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "scrape allows one setting(...)")
			}
			args, err := conf.AsStrings(s, filePath)
			if err != nil {
				return nil, err
			}
			if len(args) < 2 || strings.TrimSpace(args[0]) == "" {
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "setting expects a key and at least one value")
			}
			scrape.Require = &HealthCheckWhen{Setting: strings.TrimSpace(args[0]), Values: args[1:]}
		case *conf.Block:
			target, err := parseScrapeTargetBlock(filePath, s)
			if err != nil {
				return nil, err
			}
			if _, ok := seen[target.Name]; ok {
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "duplicate scrape target "+target.Name)
			}
			seen[target.Name] = struct{}{}
			scrape.Targets = append(scrape.Targets, *target)
		default:
			return nil, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column, "scrape body only allows setting(...) and target blocks")
		}
	}
	if len(scrape.Targets) == 0 {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "scrape requires a target")
	}
	return scrape, nil
}

func parseScrapeTargetBlock(filePath string, b *conf.Block) (*ScrapeTarget, error) {
	if b.ID != "" || !manifestToken(b.Name) {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "scrape target needs a name")
	}
	target := &ScrapeTarget{Name: b.Name, Scheme: "http", Path: "/metrics"}
	known := []string{"port", "scheme", "path", "timeout", "sample_limit", "body_size_limit", "job", "job_suffix", "prefix", "keep", "rename", "label", "ca_file"}
	var sawPort bool
	for _, stmt := range b.Body {
		switch s := stmt.(type) {
		case *conf.Block:
			if s.Name != "when" {
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "scrape target only allows calls and when")
			}
			if target.When != nil {
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "scrape target allows one when")
			}
			when, err := parseHealthCheckWhenBlock(filePath, s)
			if err != nil {
				return nil, err
			}
			target.When = when
		case *conf.Call:
			switch s.Name {
			case "port":
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if strings.TrimSpace(text) == "" {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "port name is empty")
				}
				target.Port = text
				sawPort = true
			case "scheme":
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if text != "http" && text != "https" {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "scheme must be http or https")
				}
				target.Scheme = text
			case "path":
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if text == "" || !strings.HasPrefix(text, "/") {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "path must start with /")
				}
				target.Path = text
			case "timeout":
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if !validScrapeTimeout(text) {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "timeout must be a duration such as 10s")
				}
				target.Timeout = text
			case "sample_limit":
				n, err := conf.SingleIntArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if n <= 0 {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "sample_limit must be >= 1")
				}
				target.SampleLimit = n
			case "body_size_limit":
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if !validBodySize(text) {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "body_size_limit must be a size such as 20MB")
				}
				target.BodySizeLimit = text
			case "job":
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if text != "kive:job" {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "job must be kive:job").
						WithHint(`job("kive:job")`)
				}
				target.Job = text
			case "job_suffix":
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if !manifestToken(text) {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "job_suffix must be a name")
				}
				target.JobSuffix = text
			case "prefix", "keep":
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if !validMetricPrefix(text) {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, s.Name+" must be a metric prefix")
				}
				if s.Name == "prefix" {
					target.Prefix = text
				} else {
					target.Keep = append(target.Keep, text)
				}
			case "rename":
				args, err := conf.AsStrings(s, filePath)
				if err != nil {
					return nil, err
				}
				if len(args) != 2 || !validMetricPrefix(args[0]) || !validMetricPrefix(args[1]) {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "rename expects two metric prefixes").
						WithHint(`rename("pg_", "postgres_")`)
				}
				target.RenameFrom, target.RenameTo = args[0], args[1]
			case "label":
				args, err := conf.AsStrings(s, filePath)
				if err != nil {
					return nil, err
				}
				if len(args) != 2 || !manifestToken(args[0]) || args[1] == "" || len(args[1]) > 64 {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "label expects a name and a value")
				}
				target.Labels = append(target.Labels, ScrapeLabel{Key: args[0], Value: args[1]})
			case "ca_file":
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if !strings.HasPrefix(text, "/") || strings.Contains(text, "..") {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "ca_file must be an absolute path")
				}
				target.CAFile = text
			default:
				return nil, conf.UnknownSetting(filePath, s.NamePos, s.Name, known)
			}
		default:
			return nil, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column, "scrape target only allows calls and when")
		}
	}
	if !sawPort {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "scrape target requires port(...)")
	}
	if target.Job != "" && target.JobSuffix != "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "scrape target cannot set both job and job_suffix")
	}
	if target.Prefix != "" && target.RenameFrom != "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "scrape target cannot set both prefix and rename")
	}
	if target.CAFile != "" && target.Scheme != "https" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "ca_file requires scheme(\"https\")")
	}
	return target, nil
}

func validMetricPrefix(s string) bool {
	if s == "" || len(s) > 64 || !strings.HasSuffix(s, "_") {
		return false
	}
	for _, r := range s[:len(s)-1] {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}

func validScrapeTimeout(s string) bool {
	for _, unit := range []string{"ms", "s", "m", "h"} {
		if strings.HasSuffix(s, unit) && len(s) > len(unit) {
			num := s[:len(s)-len(unit)]
			if num[0] == '0' {
				return false
			}
			for _, r := range num {
				if r < '0' || r > '9' {
					return false
				}
			}
			return true
		}
	}
	return false
}

func validBodySize(s string) bool {
	for _, unit := range []string{"KB", "MB", "GB", "TB", "B"} {
		if strings.HasSuffix(s, unit) && len(s) > len(unit) {
			num := s[:len(s)-len(unit)]
			if num[0] == '0' {
				return false
			}
			for _, r := range num {
				if r < '0' || r > '9' {
					return false
				}
			}
			return true
		}
	}
	return false
}

func validateScrapePorts(m *Manifest) error {
	if m.Scrape == nil {
		return nil
	}
	for _, target := range m.Scrape.Targets {
		if _, ok := m.Resources.Ports[target.Port]; !ok {
			return fmt.Errorf("%w: scrape %s port %q is not in resources.ports", bucket.ErrInvalidManifest, target.Name, target.Port)
		}
	}
	return nil
}

func emitScrapeBlock(scrape *Scrape) *conf.Block {
	b := &conf.Block{Name: "scrape"}
	if scrape.Require != nil {
		args := append([]string{scrape.Require.Setting}, scrape.Require.Values...)
		b.Body = append(b.Body, conf.CallStmt("setting", args...))
	}
	for _, target := range scrape.Targets {
		tb := &conf.Block{Name: target.Name}
		tb.Body = append(tb.Body, conf.CallStmt("port", target.Port))
		if target.Scheme != "" && target.Scheme != "http" {
			tb.Body = append(tb.Body, conf.CallStmt("scheme", target.Scheme))
		}
		if target.Path != "" && target.Path != "/metrics" {
			tb.Body = append(tb.Body, conf.CallStmt("path", target.Path))
		}
		if target.Timeout != "" {
			tb.Body = append(tb.Body, conf.CallStmt("timeout", target.Timeout))
		}
		if target.SampleLimit != 0 {
			tb.Body = append(tb.Body, conf.CallStmtInt("sample_limit", target.SampleLimit))
		}
		if target.BodySizeLimit != "" {
			tb.Body = append(tb.Body, conf.CallStmt("body_size_limit", target.BodySizeLimit))
		}
		if target.Job != "" {
			tb.Body = append(tb.Body, conf.CallStmt("job", target.Job))
		}
		if target.JobSuffix != "" {
			tb.Body = append(tb.Body, conf.CallStmt("job_suffix", target.JobSuffix))
		}
		if target.Prefix != "" {
			tb.Body = append(tb.Body, conf.CallStmt("prefix", target.Prefix))
		}
		for _, keep := range target.Keep {
			tb.Body = append(tb.Body, conf.CallStmt("keep", keep))
		}
		if target.RenameFrom != "" {
			tb.Body = append(tb.Body, conf.CallStmt("rename", target.RenameFrom, target.RenameTo))
		}
		for _, label := range target.Labels {
			tb.Body = append(tb.Body, conf.CallStmt("label", label.Key, label.Value))
		}
		if target.CAFile != "" {
			tb.Body = append(tb.Body, conf.CallStmt("ca_file", target.CAFile))
		}
		if target.When != nil {
			when := &conf.Block{Name: "when"}
			args := append([]string{target.When.Setting}, target.When.Values...)
			when.Body = append(when.Body, conf.CallStmt("setting", args...))
			tb.Body = append(tb.Body, when)
		}
		b.Body = append(b.Body, tb)
	}
	return b
}
