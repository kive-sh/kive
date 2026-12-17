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

func applyUpgradeAfterBlock(m *Manifest, path string, b *conf.Block) error {
	if b.ID != "" {
		return conf.Err(path, b.NamePos.Line, b.NamePos.Column,
			"upgrade_after block must not have an identifier")
	}
	if m.UpgradeAfter == nil {
		m.UpgradeAfter = &JobRef{}
	}
	ref := m.UpgradeAfter
	known := []string{"job", "job_setting"}
	for _, stmt := range b.Body {
		call, ok := stmt.(*conf.Call)
		if !ok {
			return conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
				"upgrade_after body only allows job(...) and job_setting(...)")
		}
		switch call.Name {
		case "job":
			if ref.JobSetting != "" {
				return conf.Err(path, call.NamePos.Line, call.NamePos.Column,
					"upgrade_after.job and upgrade_after.job_setting cannot both be set")
			}
			name, err := conf.SingleStringArg(call, path)
			if err != nil {
				return err
			}
			name = strings.TrimSpace(name)
			if err := ValidateJobName(name); err != nil {
				return conf.Err(path, call.NamePos.Line, call.NamePos.Column,
					fmt.Sprintf("upgrade_after.job: %v", err))
			}
			ref.Job = name
		case "job_setting":
			if ref.Job != "" {
				return conf.Err(path, call.NamePos.Line, call.NamePos.Column,
					"upgrade_after.job and upgrade_after.job_setting cannot both be set")
			}
			key, fallback, err := parseJobSettingCall(path, call)
			if err != nil {
				return err
			}
			ref.JobSetting = key
			ref.JobDefault = fallback
		default:
			return conf.UnknownSetting(path, call.NamePos, call.Name, known)
		}
	}
	return nil
}

func emitUpgradeAfterStmts(m Manifest) []conf.Stmt {
	ref := m.UpgradeAfter
	if ref == nil || (ref.Job == "" && ref.JobSetting == "") {
		return nil
	}
	block := &conf.Block{Name: "upgrade_after"}
	if ref.JobSetting != "" {
		if ref.JobDefault != "" {
			block.Body = append(block.Body, conf.CallStmt("job_setting", ref.JobSetting, ref.JobDefault))
		} else {
			block.Body = append(block.Body, conf.CallStmt("job_setting", ref.JobSetting))
		}
	} else {
		block.Body = append(block.Body, conf.CallStmt("job", ref.Job))
	}
	return []conf.Stmt{block}
}

// resolveUpgradeAfter fills UpgradeAfter.Job from job_setting. A blank value
// leaves the job with no upgrade constraint. A direct job() is already set.
func (ws *DefaultWorkspace) resolveUpgradeAfter(manifest *Manifest, jobName string) error {
	if manifest == nil || manifest.UpgradeAfter == nil || manifest.UpgradeAfter.JobSetting == "" {
		return nil
	}
	settings, err := ws.mergedJobSettings(jobName)
	if err != nil {
		return err
	}
	ref := manifest.UpgradeAfter
	value := strings.TrimSpace(settings[strings.TrimSpace(ref.JobSetting)])
	if value == "" {
		value = strings.TrimSpace(ref.JobDefault)
	}
	if value == "" {
		ref.Job = ""
		return nil
	}
	if err := ValidateJobName(value); err != nil {
		return fmt.Errorf("%w: job %s upgrade_after.job_setting %q: %v",
			bucket.ErrInvalidUpgradeAfter, jobName, ref.JobSetting, err)
	}
	ref.Job = value
	return nil
}
