// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"strings"

	"kive/conf"
)

func parseBackupBlock(filePath string, b *conf.Block) (*Backup, error) {
	if b.ID != "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "backup block must not have an identifier")
	}
	backup := &Backup{}
	known := []string{"description", "delay", "timeout", "on_failure", "enabled_setting", "setting"}
	var sawDescription, sawDelay bool
	for _, stmt := range b.Body {
		if block, ok := stmt.(*conf.Block); ok {
			if block.Name != "status_when" {
				return nil, conf.Err(filePath, block.NamePos.Line, block.NamePos.Column, "backup body only allows calls and status_when")
			}
			if backup.StatusWhen != nil {
				return nil, conf.Err(filePath, block.NamePos.Line, block.NamePos.Column, "backup allows one status_when")
			}
			whens, err := parseStatusWhenBlock(filePath, block)
			if err != nil {
				return nil, err
			}
			backup.StatusWhen = whens
			continue
		}
		c, ok := stmt.(*conf.Call)
		if !ok {
			return nil, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column, "backup body only allows calls and status_when")
		}
		switch c.Name {
		case "description":
			s, err := conf.SingleStringArg(c, filePath)
			if err != nil {
				return nil, err
			}
			if !validBackupDescription(s) {
				return nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "description must be a short label").
					WithHint(`description("Postgres pgBackRest backup")`)
			}
			backup.Description = s
			sawDescription = true
		case "delay", "timeout":
			s, err := conf.SingleStringArg(c, filePath)
			if err != nil {
				return nil, err
			}
			if !validSystemdDuration(s) {
				return nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, c.Name+" must be a systemd duration such as 15m").
					WithHint(`delay("15m")`)
			}
			if c.Name == "delay" {
				backup.Delay = s
				sawDelay = true
			} else {
				backup.Timeout = s
			}
		case "on_failure":
			v, err := conf.SingleBoolArg(c, filePath)
			if err != nil {
				return nil, err
			}
			backup.OnFailure = v
		case "enabled_setting":
			s, err := conf.SingleStringArg(c, filePath)
			if err != nil {
				return nil, err
			}
			if !manifestToken(s) {
				return nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "enabled_setting must name a job setting")
			}
			backup.EnabledSetting = s
		case "setting":
			if backup.Require != nil {
				return nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "backup allows one setting(...)")
			}
			args, err := conf.AsStrings(c, filePath)
			if err != nil {
				return nil, err
			}
			if len(args) < 2 || strings.TrimSpace(args[0]) == "" {
				return nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "setting expects a key and at least one value")
			}
			backup.Require = &HealthCheckWhen{Setting: strings.TrimSpace(args[0]), Values: args[1:]}
		default:
			return nil, conf.UnknownSetting(filePath, c.NamePos, c.Name, known)
		}
	}
	if !sawDescription || !sawDelay {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "backup requires description(...) and delay(...)")
	}
	return backup, nil
}

func parseStatusWhenBlock(filePath string, b *conf.Block) ([]HealthCheckWhen, error) {
	if b.ID != "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "status_when block must not have an identifier")
	}
	var whens []HealthCheckWhen
	for _, stmt := range b.Body {
		c, ok := stmt.(*conf.Call)
		if !ok || c.Name != "setting" {
			return nil, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column, "status_when body only allows setting(...)")
		}
		args, err := conf.AsStrings(c, filePath)
		if err != nil {
			return nil, err
		}
		if len(args) < 2 || strings.TrimSpace(args[0]) == "" {
			return nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "setting expects a key and at least one value")
		}
		whens = append(whens, HealthCheckWhen{Setting: strings.TrimSpace(args[0]), Values: args[1:]})
	}
	if len(whens) == 0 {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "status_when requires setting(...)")
	}
	return whens, nil
}

func validBackupDescription(s string) bool {
	if s == "" || len(s) > 80 {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == '"' {
			return false
		}
	}
	return true
}

func validSystemdDuration(s string) bool {
	if len(s) < 2 || len(s) > 8 {
		return false
	}
	unit := s[len(s)-1]
	if unit != 's' && unit != 'm' && unit != 'h' {
		return false
	}
	for _, r := range s[:len(s)-1] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s[0] != '0'
}

func emitBackupBlock(backup *Backup) *conf.Block {
	b := &conf.Block{Name: "backup"}
	b.Body = append(b.Body, conf.CallStmt("description", backup.Description))
	b.Body = append(b.Body, conf.CallStmt("delay", backup.Delay))
	if backup.Timeout != "" {
		b.Body = append(b.Body, conf.CallStmt("timeout", backup.Timeout))
	}
	if backup.OnFailure {
		b.Body = append(b.Body, conf.CallStmtBool("on_failure", true))
	}
	if backup.EnabledSetting != "" {
		b.Body = append(b.Body, conf.CallStmt("enabled_setting", backup.EnabledSetting))
	}
	if backup.Require != nil {
		args := append([]string{backup.Require.Setting}, backup.Require.Values...)
		b.Body = append(b.Body, conf.CallStmt("setting", args...))
	}
	if len(backup.StatusWhen) > 0 {
		when := &conf.Block{Name: "status_when"}
		for _, item := range backup.StatusWhen {
			args := append([]string{item.Setting}, item.Values...)
			when.Body = append(when.Body, conf.CallStmt("setting", args...))
		}
		b.Body = append(b.Body, when)
	}
	return b
}
