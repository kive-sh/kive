// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"regexp"
	"strconv"
	"strings"

	"kive/conf"
)

func parseConstraintsBlock(filePath string, b *conf.Block) (*Constraints, error) {
	if b.ID != "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "constraints block must not have an identifier")
	}
	out := &Constraints{}
	known := []string{"setting", "workers", "required", "forbid", "integer", "match", "pattern"}
	for _, stmt := range b.Body {
		switch s := stmt.(type) {
		case *conf.Call:
			if s.Name != "setting" {
				return nil, conf.UnknownSetting(filePath, s.NamePos, s.Name, known)
			}
			when, err := parseSettingCall(filePath, s)
			if err != nil {
				return nil, err
			}
			out.Settings = append(out.Settings, *when)
		case *conf.Block:
			switch s.Name {
			case "workers":
				item, err := parseWorkerConstraintBlock(filePath, s)
				if err != nil {
					return nil, err
				}
				out.Workers = append(out.Workers, *item)
			case "required":
				item, err := parseRequiredSettingBlock(filePath, s)
				if err != nil {
					return nil, err
				}
				out.Required = append(out.Required, *item)
			case "forbid":
				item, err := parseForbidBlock(filePath, s)
				if err != nil {
					return nil, err
				}
				out.Forbid = append(out.Forbid, *item)
			case "integer":
				item, err := parseIntegerSettingBlock(filePath, s)
				if err != nil {
					return nil, err
				}
				out.Integers = append(out.Integers, *item)
			case "match":
				item, err := parseMatchSettingBlock(filePath, s)
				if err != nil {
					return nil, err
				}
				out.Matches = append(out.Matches, *item)
			case "pattern":
				item, err := parsePatternSettingBlock(filePath, s)
				if err != nil {
					return nil, err
				}
				out.Patterns = append(out.Patterns, *item)
			default:
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "constraints body only allows setting, workers, required, forbid, integer, match, and pattern")
			}
		default:
			return nil, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column, "constraints body only allows setting, workers, required, forbid, integer, match, and pattern")
		}
	}
	if len(out.Settings) == 0 && len(out.Workers) == 0 && len(out.Required) == 0 && len(out.Forbid) == 0 && len(out.Integers) == 0 && len(out.Matches) == 0 && len(out.Patterns) == 0 {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "constraints requires a rule")
	}
	return out, nil
}

func parseIntegerSettingBlock(filePath string, b *conf.Block) (*IntegerSetting, error) {
	if b.ID != "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "integer block must not have an identifier")
	}
	item := &IntegerSetting{Min: 1}
	for _, stmt := range b.Body {
		switch s := stmt.(type) {
		case *conf.Call:
			switch s.Name {
			case "setting":
				if item.Setting != "" {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "integer allows one setting(...)")
				}
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if !manifestToken(text) {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "setting must name a job setting")
				}
				item.Setting = text
			case "min":
				n, err := conf.SingleIntArg(s, filePath)
				if err != nil {
					return nil, err
				}
				item.Min = n
			case "default":
				n, err := conf.SingleIntArg(s, filePath)
				if err != nil {
					return nil, err
				}
				item.Default = n
				item.HasDef = true
			default:
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "integer allows setting, min, default, and when")
			}
		case *conf.Block:
			if s.Name != "when" || item.When != nil {
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "integer allows one when")
			}
			when, err := parseHealthCheckWhenBlock(filePath, s)
			if err != nil {
				return nil, err
			}
			item.When = when
		default:
			return nil, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column, "integer allows setting, min, default, and when")
		}
	}
	if item.Setting == "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "integer requires setting(...)")
	}
	return item, nil
}

func parsePatternSettingBlock(filePath string, b *conf.Block) (*PatternSetting, error) {
	if b.ID != "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "pattern block must not have an identifier")
	}
	item := &PatternSetting{}
	for _, stmt := range b.Body {
		switch s := stmt.(type) {
		case *conf.Call:
			switch s.Name {
			case "setting":
				if item.Setting != "" {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "pattern allows one setting(...)")
				}
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if !manifestToken(text) {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "setting must name a job setting")
				}
				item.Setting = text
			case "re":
				if item.RE != "" {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "pattern allows one re(...)")
				}
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if strings.TrimSpace(text) == "" {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "re must not be empty")
				}
				if _, err := regexp.Compile(text); err != nil {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "re is not a valid RE2 pattern").WithHint(err.Error())
				}
				item.RE = text
			case "default":
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				item.Default = text
				item.HasDef = true
			default:
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "pattern allows setting, re, default, and when")
			}
		case *conf.Block:
			if s.Name != "when" || item.When != nil {
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "pattern allows one when")
			}
			when, err := parseHealthCheckWhenBlock(filePath, s)
			if err != nil {
				return nil, err
			}
			item.When = when
		default:
			return nil, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column, "pattern allows setting, re, default, and when")
		}
	}
	if item.Setting == "" || item.RE == "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "pattern requires setting(...) and re(...)")
	}
	if item.HasDef && item.Default != "" {
		matched, err := matchPattern(item.RE, item.Default)
		if err != nil {
			return nil, err
		}
		if !matched {
			return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "pattern default must match re(...)")
		}
	}
	return item, nil
}

func parseForbidBlock(filePath string, b *conf.Block) (*HealthCheckWhen, error) {
	if b.ID != "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "forbid block must not have an identifier")
	}
	var when *HealthCheckWhen
	for _, stmt := range b.Body {
		c, ok := stmt.(*conf.Call)
		if !ok || c.Name != "setting" || when != nil {
			return nil, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column, "forbid allows one setting(...)")
		}
		parsed, err := parseSettingCall(filePath, c)
		if err != nil {
			return nil, err
		}
		when = parsed
	}
	if when == nil {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "forbid requires setting(...)")
	}
	return when, nil
}

func parseSettingCall(filePath string, c *conf.Call) (*HealthCheckWhen, error) {
	args, err := conf.AsStrings(c, filePath)
	if err != nil {
		return nil, err
	}
	if len(args) < 2 || strings.TrimSpace(args[0]) == "" {
		return nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "setting expects a key and at least one value")
	}
	return &HealthCheckWhen{Setting: strings.TrimSpace(args[0]), Values: args[1:]}, nil
}

func parseWorkerConstraintBlock(filePath string, b *conf.Block) (*WorkerConstraint, error) {
	if b.ID != "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "workers block must not have an identifier")
	}
	item := &WorkerConstraint{}
	for _, stmt := range b.Body {
		switch s := stmt.(type) {
		case *conf.Call:
			if s.Name != "count" {
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "workers allows count(...) and when")
			}
			if item.Counts != nil {
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "workers allows one count(...)")
			}
			args := make([]int, 0, len(s.Args))
			for _, arg := range s.Args {
				n, err := conf.AsInt(arg.Value, filePath)
				if err != nil {
					return nil, err
				}
				args = append(args, n)
			}
			if len(args) == 0 {
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "count expects 1, 3, 5 or another list")
			}
			seen := map[int]struct{}{}
			for _, n := range args {
				if n <= 0 || n > 99 {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "count values must be from 1 to 99")
				}
				if _, ok := seen[n]; ok {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "count values must be unique")
				}
				seen[n] = struct{}{}
			}
			item.Counts = args
		case *conf.Block:
			if s.Name != "when" || item.When != nil || item.Contains != "" {
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "workers allows one when")
			}
			when, contains, values, err := parseWorkerWhenBlock(filePath, s)
			if err != nil {
				return nil, err
			}
			item.When = when
			item.Contains = contains
			item.Values = values
		default:
			return nil, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column, "workers allows count(...) and when")
		}
	}
	if len(item.Counts) == 0 {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "workers requires count(...)")
	}
	return item, nil
}

func parseWorkerWhenBlock(filePath string, b *conf.Block) (*HealthCheckWhen, string, []string, error) {
	if b.ID != "" {
		return nil, "", nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "when block must not have an identifier")
	}
	var when *HealthCheckWhen
	var contains string
	var values []string
	for _, stmt := range b.Body {
		c, ok := stmt.(*conf.Call)
		if !ok {
			return nil, "", nil, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column, "when allows setting(...) or contains(...)")
		}
		switch c.Name {
		case "setting":
			if when != nil || contains != "" {
				return nil, "", nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "when allows one condition")
			}
			parsed, err := parseSettingCall(filePath, c)
			if err != nil {
				return nil, "", nil, err
			}
			when = parsed
		case "contains":
			if when != nil || contains != "" {
				return nil, "", nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "when allows one condition")
			}
			args, err := conf.AsStrings(c, filePath)
			if err != nil {
				return nil, "", nil, err
			}
			if len(args) < 2 || !manifestToken(args[0]) {
				return nil, "", nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "contains expects a setting and at least one value")
			}
			contains = args[0]
			values = args[1:]
		default:
			return nil, "", nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "when allows setting(...) or contains(...)")
		}
	}
	if when == nil && contains == "" {
		return nil, "", nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "when requires setting(...) or contains(...)")
	}
	return when, contains, values, nil
}

func parseMatchSettingBlock(filePath string, b *conf.Block) (*MatchSetting, error) {
	if b.ID != "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "match block must not have an identifier")
	}
	item := &MatchSetting{}
	for _, stmt := range b.Body {
		c, ok := stmt.(*conf.Call)
		if !ok {
			return nil, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column, "match allows setting(...), from_job_setting(...), and default_job_name(...)")
		}
		switch c.Name {
		case "setting":
			if item.Setting != "" {
				return nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "match allows one setting(...)")
			}
			text, err := conf.SingleStringArg(c, filePath)
			if err != nil {
				return nil, err
			}
			if !manifestToken(text) {
				return nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "setting must name a job setting")
			}
			item.Setting = text
		case "from_job_setting":
			if item.FromJobSetting != "" {
				return nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "match allows one from_job_setting(...)")
			}
			text, err := conf.SingleStringArg(c, filePath)
			if err != nil {
				return nil, err
			}
			if !manifestToken(text) {
				return nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "from_job_setting must name a job setting")
			}
			item.FromJobSetting = text
		case "default_job_name":
			flag, err := conf.SingleBoolArg(c, filePath)
			if err != nil {
				return nil, err
			}
			item.DefaultJobName = flag
		default:
			return nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "match allows setting(...), from_job_setting(...), and default_job_name(...)")
		}
	}
	if item.Setting == "" || item.FromJobSetting == "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "match requires setting(...) and from_job_setting(...)")
	}
	return item, nil
}

func parseRequiredSettingBlock(filePath string, b *conf.Block) (*RequiredSetting, error) {
	if b.ID != "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "required block must not have an identifier")
	}
	item := &RequiredSetting{}
	for _, stmt := range b.Body {
		switch s := stmt.(type) {
		case *conf.Call:
			if s.Name != "setting" {
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "required allows setting(...) and when")
			}
			if item.Setting != "" {
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "required allows one setting(...)")
			}
			text, err := conf.SingleStringArg(s, filePath)
			if err != nil {
				return nil, err
			}
			if !manifestToken(text) {
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "setting must name a job setting")
			}
			item.Setting = text
		case *conf.Block:
			if s.Name != "when" || item.When != nil || item.Nonempty != "" {
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "required allows one when")
			}
			when, nonempty, err := parseRequiredWhenBlock(filePath, s)
			if err != nil {
				return nil, err
			}
			item.When = when
			item.Nonempty = nonempty
		default:
			return nil, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column, "required allows setting(...) and when")
		}
	}
	if item.Setting == "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "required requires setting(...)")
	}
	return item, nil
}

func parseRequiredWhenBlock(filePath string, b *conf.Block) (*HealthCheckWhen, string, error) {
	if b.ID != "" {
		return nil, "", conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "when block must not have an identifier")
	}
	var when *HealthCheckWhen
	var nonempty string
	for _, stmt := range b.Body {
		c, ok := stmt.(*conf.Call)
		if !ok {
			return nil, "", conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column, "when allows setting(...) or nonempty(...)")
		}
		switch c.Name {
		case "setting":
			if when != nil || nonempty != "" {
				return nil, "", conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "when allows one condition")
			}
			parsed, err := parseSettingCall(filePath, c)
			if err != nil {
				return nil, "", err
			}
			when = parsed
		case "nonempty":
			if when != nil || nonempty != "" {
				return nil, "", conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "when allows one condition")
			}
			text, err := conf.SingleStringArg(c, filePath)
			if err != nil {
				return nil, "", err
			}
			if !manifestToken(text) {
				return nil, "", conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "nonempty must name a job setting")
			}
			nonempty = text
		default:
			return nil, "", conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "when allows setting(...) or nonempty(...)")
		}
	}
	if when == nil && nonempty == "" {
		return nil, "", conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "when requires setting(...) or nonempty(...)")
	}
	return when, nonempty, nil
}

func emitConstraintsBlock(c *Constraints) *conf.Block {
	b := &conf.Block{Name: "constraints"}
	for _, setting := range c.Settings {
		args := append([]string{setting.Setting}, setting.Values...)
		b.Body = append(b.Body, conf.CallStmt("setting", args...))
	}
	for _, workers := range c.Workers {
		wb := &conf.Block{Name: "workers"}
		count := &conf.Call{Name: "count"}
		for _, n := range workers.Counts {
			count.Args = append(count.Args, conf.Arg{Value: &conf.NumberLit{
				Text: strconv.Itoa(n), Int: int64(n), Float: float64(n),
			}})
		}
		wb.Body = append(wb.Body, count)
		if workers.When != nil || workers.Contains != "" {
			when := &conf.Block{Name: "when"}
			if workers.Contains != "" {
				args := append([]string{workers.Contains}, workers.Values...)
				when.Body = append(when.Body, conf.CallStmt("contains", args...))
			} else {
				args := append([]string{workers.When.Setting}, workers.When.Values...)
				when.Body = append(when.Body, conf.CallStmt("setting", args...))
			}
			wb.Body = append(wb.Body, when)
		}
		b.Body = append(b.Body, wb)
	}
	for _, forbid := range c.Forbid {
		fb := &conf.Block{Name: "forbid"}
		args := append([]string{forbid.Setting}, forbid.Values...)
		fb.Body = append(fb.Body, conf.CallStmt("setting", args...))
		b.Body = append(b.Body, fb)
	}
	for _, required := range c.Required {
		rb := &conf.Block{Name: "required"}
		rb.Body = append(rb.Body, conf.CallStmt("setting", required.Setting))
		if required.When != nil || required.Nonempty != "" {
			when := &conf.Block{Name: "when"}
			if required.Nonempty != "" {
				when.Body = append(when.Body, conf.CallStmt("nonempty", required.Nonempty))
			} else {
				args := append([]string{required.When.Setting}, required.When.Values...)
				when.Body = append(when.Body, conf.CallStmt("setting", args...))
			}
			rb.Body = append(rb.Body, when)
		}
		b.Body = append(b.Body, rb)
	}
	for _, integer := range c.Integers {
		ib := &conf.Block{Name: "integer"}
		ib.Body = append(ib.Body, conf.CallStmt("setting", integer.Setting))
		ib.Body = append(ib.Body, conf.CallStmtInt("min", integer.Min))
		if integer.HasDef {
			ib.Body = append(ib.Body, conf.CallStmtInt("default", integer.Default))
		}
		if integer.When != nil {
			when := &conf.Block{Name: "when"}
			args := append([]string{integer.When.Setting}, integer.When.Values...)
			when.Body = append(when.Body, conf.CallStmt("setting", args...))
			ib.Body = append(ib.Body, when)
		}
		b.Body = append(b.Body, ib)
	}
	for _, match := range c.Matches {
		mb := &conf.Block{Name: "match"}
		mb.Body = append(mb.Body, conf.CallStmt("setting", match.Setting))
		mb.Body = append(mb.Body, conf.CallStmt("from_job_setting", match.FromJobSetting))
		if match.DefaultJobName {
			mb.Body = append(mb.Body, conf.CallStmtBool("default_job_name", true))
		}
		b.Body = append(b.Body, mb)
	}
	for _, pattern := range c.Patterns {
		pb := &conf.Block{Name: "pattern"}
		pb.Body = append(pb.Body, conf.CallStmt("setting", pattern.Setting))
		pb.Body = append(pb.Body, conf.CallStmt("re", pattern.RE))
		if pattern.HasDef {
			pb.Body = append(pb.Body, conf.CallStmt("default", pattern.Default))
		}
		if pattern.When != nil {
			when := &conf.Block{Name: "when"}
			args := append([]string{pattern.When.Setting}, pattern.When.Values...)
			when.Body = append(when.Body, conf.CallStmt("setting", args...))
			pb.Body = append(pb.Body, when)
		}
		b.Body = append(b.Body, pb)
	}
	return b
}
