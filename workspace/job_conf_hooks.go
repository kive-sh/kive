// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"fmt"
	"sort"
	"strings"

	"kive/conf"
	"kive/schedule"
)

func emitHookBlocks(m Manifest) []conf.Stmt {
	var stmts []conf.Stmt
	hookNames := make([]string, 0, len(m.Hooks))
	for name := range m.Hooks {
		hookNames = append(hookNames, name)
	}
	sort.Strings(hookNames)
	for _, name := range hookNames {
		h := m.Hooks[name]
		hb := &conf.Block{Name: "hook", ID: name}
		if len(h.ExecutedOn) > 0 {
			hb.Body = append(hb.Body, conf.CallStmt("executed_on", h.ExecutedOn...))
		}
		if h.Description != "" {
			hb.Body = append(hb.Body, conf.CallStmt("description", h.Description))
		}
		if len(h.Roles) > 0 {
			hb.Body = append(hb.Body, conf.CallStmt("roles", h.Roles...))
		}
		if h.Schedule != nil {
			hb.Body = append(hb.Body, schedule.EmitBlock(h.Schedule))
		}
		if h.Demands.Job != "" || h.Demands.JobSetting != "" || h.Demands.Hook != "" || len(h.Demands.Config) > 0 {
			hb.Body = append(hb.Body, emitDemandsBlock(h))
		}
		stmts = append(stmts, hb)
	}
	return stmts
}

func applyManifestHook(m *Manifest, path string, b *conf.Block) error {
	if b.ID == "" {
		return conf.Err(path, b.NamePos.Line, b.NamePos.Column, "hook block requires a name").
			WithHint("write hook hook_ready { ... };")
	}
	h := Hook{Name: b.ID}
	for _, stmt := range b.Body {
		switch s := stmt.(type) {
		case *conf.Call:
			switch s.Name {
			case "executed_on":
				ons, err := conf.AsStrings(s, path)
				if err != nil {
					return err
				}
				h.ExecutedOn = ons
			case "description":
				str, err := conf.SingleStringArg(s, path)
				if err != nil {
					return err
				}
				h.Description = str
			case "roles":
				roles, err := parseHookRoles(path, s)
				if err != nil {
					return err
				}
				h.Roles = roles
			default:
				return conf.UnknownSetting(path, s.NamePos, s.Name, []string{"executed_on", "description", "roles", "demands", "schedule"})
			}
		case *conf.Block:
			switch s.Name {
			case "schedule":
				sched, err := schedule.ParseBlock(path, s)
				if err != nil {
					return err
				}
				h.Schedule = &sched
			case "demands":
				if s.ID != "" {
					return conf.Err(path, s.NamePos.Line, s.NamePos.Column,
						"demands block must not have an identifier")
				}
				if err := applyManifestDemandsBlock(&h, path, s); err != nil {
					return err
				}
			default:
				return conf.Err(path, s.NamePos.Line, s.NamePos.Column,
					fmt.Sprintf("unexpected block %q in hook", s.Name)).
					WithHint(`use schedule { ... }; or demands { ... };`)
			}
		default:
			return conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
				"hook body only allows calls, schedule { ... }, and demands { ... }")
		}
	}
	if m.Hooks == nil {
		m.Hooks = map[string]Hook{}
	}
	m.Hooks[b.ID] = h
	return nil
}

func parseHookRoles(path string, c *conf.Call) ([]string, error) {
	roles, err := conf.AsStrings(c, path)
	if err != nil {
		return nil, err
	}
	if len(roles) == 0 {
		return nil, conf.Err(path, c.NamePos.Line, c.NamePos.Column, "roles requires at least one role").
			WithHint(`roles("master") or roles("master", "leader")`)
	}
	seen := make(map[string]struct{}, len(roles))
	out := make([]string, 0, len(roles))
	for _, role := range roles {
		role = strings.TrimSpace(role)
		if role == "" {
			return nil, conf.Err(path, c.NamePos.Line, c.NamePos.Column, "roles argument must not be empty")
		}
		if _, ok := seen[role]; ok {
			return nil, conf.Err(path, c.NamePos.Line, c.NamePos.Column, fmt.Sprintf("duplicate role %q", role))
		}
		seen[role] = struct{}{}
		out = append(out, role)
	}
	return out, nil
}

func applyManifestDemandsBlock(h *Hook, path string, b *conf.Block) error {
	d := &h.Demands
	known := []string{"job", "job_setting", "hook", "config"}
	for _, stmt := range b.Body {
		switch s := stmt.(type) {
		case *conf.Call:
			switch s.Name {
			case "job":
				if d.JobSetting != "" {
					return conf.Err(path, s.NamePos.Line, s.NamePos.Column,
						"demands.job and demands.job_setting cannot both be set")
				}
				str, err := conf.SingleStringArg(s, path)
				if err != nil {
					return err
				}
				d.Job = str
			case "job_setting":
				if d.Job != "" {
					return conf.Err(path, s.NamePos.Line, s.NamePos.Column,
						"demands.job and demands.job_setting cannot both be set")
				}
				key, fallback, err := parseJobSettingCall(path, s)
				if err != nil {
					return err
				}
				d.JobSetting = key
				d.JobDefault = fallback
			case "hook":
				str, err := conf.SingleStringArg(s, path)
				if err != nil {
					return err
				}
				d.Hook = str
			default:
				return conf.UnknownSetting(path, s.NamePos, s.Name, known)
			}
		case *conf.Block:
			if s.Name != "config" {
				return conf.UnknownSetting(path, s.NamePos, s.Name, known)
			}
			if s.ID != "" {
				return conf.Err(path, s.NamePos.Line, s.NamePos.Column,
					"config block must not have an identifier")
			}
			if d.Config == nil {
				d.Config = map[string]interface{}{}
			}
			for _, inner := range s.Body {
				c, ok := inner.(*conf.Call)
				if !ok {
					return conf.Err(path, inner.Pos().Line, inner.Pos().Column,
						"config body only allows key(value) calls")
				}
				if len(c.Args) != 1 {
					return conf.Err(path, c.NamePos.Line, c.NamePos.Column,
						fmt.Sprintf("config.%s expects one value", c.Name))
				}
				switch v := c.Args[0].Value.(type) {
				case *conf.StringLit:
					d.Config[c.Name] = v.Value
				case *conf.NumberLit:
					if v.IsFloat {
						d.Config[c.Name] = v.Float
					} else {
						d.Config[c.Name] = v.Int
					}
				case *conf.BoolLit:
					d.Config[c.Name] = v.Value
				default:
					str, err := conf.AsString(c.Args[0].Value, path)
					if err != nil {
						return err
					}
					d.Config[c.Name] = str
				}
			}
		default:
			return conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
				"demands body only allows job(...), hook(...), and config { ... }")
		}
	}
	return nil
}

func parseJobSettingCall(path string, c *conf.Call) (key, fallback string, err error) {
	if len(c.Args) < 1 || len(c.Args) > 2 {
		return "", "", conf.Err(path, c.NamePos.Line, c.NamePos.Column,
			"job_setting expects a config key and an optional default job name").
			WithHint(`job_setting("zookeeper_job", "zookeeper")`)
	}
	key, err = conf.AsString(c.Args[0].Value, path)
	if err != nil {
		return "", "", err
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "", "", conf.Err(path, c.NamePos.Line, c.NamePos.Column, "job_setting key must not be empty")
	}
	if len(c.Args) == 2 {
		fallback, err = conf.AsString(c.Args[1].Value, path)
		if err != nil {
			return "", "", err
		}
		fallback = strings.TrimSpace(fallback)
		if err := ValidateJobName(fallback); err != nil {
			return "", "", conf.Err(path, c.NamePos.Line, c.NamePos.Column,
				fmt.Sprintf("job_setting default: %v", err))
		}
	}
	return key, fallback, nil
}

func emitDemandsBlock(h Hook) *conf.Block {
	d := h.Demands
	db := &conf.Block{Name: "demands"}
	if d.JobSetting != "" {
		if d.JobDefault != "" {
			db.Body = append(db.Body, conf.CallStmt("job_setting", d.JobSetting, d.JobDefault))
		} else {
			db.Body = append(db.Body, conf.CallStmt("job_setting", d.JobSetting))
		}
	} else if d.Job != "" {
		db.Body = append(db.Body, conf.CallStmt("job", d.Job))
	}
	if d.Hook != "" {
		db.Body = append(db.Body, conf.CallStmt("hook", d.Hook))
	}
	if len(d.Config) > 0 {
		cfg := &conf.Block{Name: "config"}
		cfgKeys := make([]string, 0, len(d.Config))
		for k := range d.Config {
			cfgKeys = append(cfgKeys, k)
		}
		sort.Strings(cfgKeys)
		for _, k := range cfgKeys {
			cfg.Body = append(cfg.Body, conf.CallStmt(k, fmt.Sprint(d.Config[k])))
		}
		db.Body = append(db.Body, cfg)
	}
	return db
}
