// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package promconfig

import (
	"fmt"
	"path"
	"strings"

	"kive/data"
	"kive/store"
	"kive/workspace"
)

var (
	ruleFilesListPrometheusAlerts       = data.ListPrometheusAlertFiles
	ruleFilesJobHasPrometheusServer     = data.JobHasPrometheusServerConfig
	ruleFilesJobHasNonRemovedAllocation = data.JobHasNonRemovedAllocations
	ruleFilesAppendLine                 = func(b *strings.Builder, format string, a ...any) error {
		_, err := fmt.Fprintf(b, format, a...)
		return err
	}
)

// RenderRuleFilesYAML returns a rule_files YAML fragment listing assembled alert paths.
// Paths are relative to the prometheus config file: rules/<job>/<file>.yaml
// (*.yaml.bt catalog entries are unwrapped to match assemble output).
// Jobs without at least one non-removed allocation are omitted (same gate as assemble).
func RenderRuleFilesYAML(tx store.Tx) (string, error) {
	entries, err := ruleFilesListPrometheusAlerts(tx)
	if err != nil {
		return "", err
	}
	hasPrometheusJob, err := ruleFilesJobHasPrometheusServer(tx, data.PrometheusServerJobName)
	if err != nil {
		return "", err
	}

	eligible := make(map[string]bool)
	filtered := make([]data.PrometheusAlertFileEntry, 0, len(entries))
	for _, entry := range entries {
		ok, cached := eligible[entry.Job]
		if !cached {
			ok, err = ruleFilesJobHasNonRemovedAllocation(tx, entry.Job)
			if err != nil {
				return "", err
			}
			eligible[entry.Job] = ok
		}
		if ok {
			filtered = append(filtered, entry)
		}
	}

	if len(filtered) == 0 && !hasPrometheusJob {
		return "", nil
	}

	var b strings.Builder
	b.WriteString("rule_files:\n")
	if hasPrometheusJob {
		if err := ruleFilesAppendLine(&b, "  - rules/%s/%s\n", KiveAlertsJob, KiveCertAlertsFile); err != nil {
			return "", err
		}
	}
	for _, entry := range filtered {
		base := path.Base(entry.Rel)
		if unwrapped, ok := workspace.UnwrapPath(base); ok {
			base = unwrapped
		}
		if err := ruleFilesAppendLine(&b, "  - rules/%s/%s\n", entry.Job, base); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}

// RuleFilesGlob returns a filepath.Glob pattern for kive-assembled rules (one job directory level).
func RuleFilesGlob(absolute bool) string {
	if absolute {
		return "/etc/prometheus/rules/*/*.yaml"
	}
	return "rules/*/*.yaml"
}
