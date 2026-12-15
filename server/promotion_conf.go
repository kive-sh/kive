// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"fmt"
	"strings"

	"kive/conf"
	"kive/schedule"
)

// parsePromotionConfFile parses promotion.conf bytes. Tests replace it to inject
// a stray statement, which the conf parser never emits.
var parsePromotionConfFile = conf.Parse

// ParsePromotionConf lowers promotion.conf into BucketPromotionConfig.
func ParsePromotionConf(filePath string, data []byte) (BucketPromotionConfig, error) {
	f, err := parsePromotionConfFile(filePath, data)
	if err != nil {
		return BucketPromotionConfig{}, err
	}
	if len(f.Stmts) != 1 {
		pos := conf.Pos{Line: 1, Column: 1}
		if len(f.Stmts) > 0 {
			pos = f.Stmts[0].Pos()
		}
		return BucketPromotionConfig{}, conf.Err(filePath, pos.Line, pos.Column,
			`promotion.conf: expected exactly one promotion { ... } block`)
	}
	blocks := f.Blocks("promotion")
	if len(blocks) != 1 {
		return BucketPromotionConfig{}, conf.Err(filePath, f.Stmts[0].Pos().Line, f.Stmts[0].Pos().Column,
			`promotion.conf: expected exactly one promotion { ... } block`)
	}
	body := blocks[0].Body
	var cfg BucketPromotionConfig
	known := []string{"enabled", "source_bucket_id", "soak", "soak_unit", "selection", "step_delay", "step_delay_unit", "schedule", "freeze"}
	for _, stmt := range body {
		switch s := stmt.(type) {
		case *conf.Call:
			switch s.Name {
			case "enabled":
				v, err := conf.SingleBoolArg(s, filePath)
				if err != nil {
					return BucketPromotionConfig{}, err
				}
				cfg.Enabled = v
			case "source_bucket_id":
				str, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return BucketPromotionConfig{}, err
				}
				cfg.SourceBucketID = str
			case "soak":
				n, err := conf.SingleIntArg(s, filePath)
				if err != nil {
					return BucketPromotionConfig{}, err
				}
				cfg.Soak = n
			case "soak_unit":
				str, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return BucketPromotionConfig{}, err
				}
				cfg.SoakUnit = str
			case "selection":
				str, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return BucketPromotionConfig{}, err
				}
				cfg.Selection = str
			case "step_delay":
				n, err := conf.SingleIntArg(s, filePath)
				if err != nil {
					return BucketPromotionConfig{}, err
				}
				cfg.StepDelay = n
			case "step_delay_unit":
				str, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return BucketPromotionConfig{}, err
				}
				cfg.StepDelayUnit = str
			default:
				return BucketPromotionConfig{}, conf.UnknownSetting(filePath, s.NamePos, s.Name, known)
			}
		case *conf.Block:
			switch s.Name {
			case "schedule":
				sched, err := schedule.ParseBlock(filePath, s)
				if err != nil {
					return BucketPromotionConfig{}, err
				}
				cfg.Schedule = &sched
			case "freeze":
				fr, err := parsePromotionFreezeBlock(filePath, s)
				if err != nil {
					return BucketPromotionConfig{}, err
				}
				cfg.Freeze = &fr
			default:
				return BucketPromotionConfig{}, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column,
					fmt.Sprintf("unexpected block %q in promotion", s.Name)).
					WithHint(`use schedule { ... }; or freeze { ... };`)
			}
		default:
			return BucketPromotionConfig{}, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column,
				"promotion settings only allow calls and schedule/freeze blocks")
		}
	}
	return cfg, nil
}

func parsePromotionFreezeBlock(filePath string, b *conf.Block) (PromotionFreezeConfig, error) {
	var fr PromotionFreezeConfig
	fr.Enabled = true // freeze block present defaults to enabled
	known := []string{"enabled", "reason", "schedule"}
	for _, stmt := range b.Body {
		switch s := stmt.(type) {
		case *conf.Call:
			switch s.Name {
			case "enabled":
				v, err := conf.SingleBoolArg(s, filePath)
				if err != nil {
					return PromotionFreezeConfig{}, err
				}
				fr.Enabled = v
			case "reason":
				str, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return PromotionFreezeConfig{}, err
				}
				fr.Reason = str
			default:
				return PromotionFreezeConfig{}, conf.UnknownSetting(filePath, s.NamePos, s.Name, known)
			}
		case *conf.Block:
			if s.Name != "schedule" {
				return PromotionFreezeConfig{}, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column,
					fmt.Sprintf("unexpected block %q in freeze", s.Name)).
					WithHint(`use schedule { ... };`)
			}
			sched, err := schedule.ParseBlock(filePath, s)
			if err != nil {
				return PromotionFreezeConfig{}, err
			}
			fr.Schedule = &sched
		default:
			return PromotionFreezeConfig{}, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column,
				"freeze body only allows enabled(...), reason(...), and schedule { ... }")
		}
	}
	return fr, nil
}

// EmitPromotionConf serializes promotion config.
func EmitPromotionConf(cfg BucketPromotionConfig) string {
	b := &conf.Block{Name: "promotion"}
	b.Body = append(b.Body, conf.CallStmtBool("enabled", cfg.Enabled))
	if cfg.SourceBucketID != "" {
		b.Body = append(b.Body, conf.CallStmt("source_bucket_id", cfg.SourceBucketID))
	}
	if cfg.Soak != 0 {
		b.Body = append(b.Body, conf.CallStmtInt("soak", cfg.Soak))
	}
	if cfg.SoakUnit != "" {
		b.Body = append(b.Body, conf.CallStmt("soak_unit", cfg.SoakUnit))
	}
	if cfg.Selection != "" {
		b.Body = append(b.Body, conf.CallStmt("selection", cfg.Selection))
	}
	if cfg.StepDelay != 0 {
		b.Body = append(b.Body, conf.CallStmtInt("step_delay", cfg.StepDelay))
	}
	if cfg.StepDelayUnit != "" {
		b.Body = append(b.Body, conf.CallStmt("step_delay_unit", cfg.StepDelayUnit))
	}
	if cfg.Schedule != nil {
		b.Body = append(b.Body, schedule.EmitBlock(cfg.Schedule))
	}
	if cfg.Freeze != nil {
		b.Body = append(b.Body, emitPromotionFreezeBlock(cfg.Freeze))
	}
	return conf.Emit(&conf.File{Stmts: []conf.Stmt{b}}, conf.EmitOptions{})
}

func emitPromotionFreezeBlock(fr *PromotionFreezeConfig) *conf.Block {
	fb := &conf.Block{Name: "freeze"}
	fb.Body = append(fb.Body, conf.CallStmtBool("enabled", fr.Enabled))
	if reason := strings.TrimSpace(fr.Reason); reason != "" {
		fb.Body = append(fb.Body, conf.CallStmt("reason", reason))
	}
	if fr.Schedule != nil {
		fb.Body = append(fb.Body, schedule.EmitBlock(&PromotionSchedule{
			Timezone: fr.Schedule.Timezone,
			Windows:  fr.Schedule.Windows,
		}))
	}
	return fb
}
