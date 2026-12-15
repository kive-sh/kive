// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"os"
	"path"

	"kive/bucket"
	"kive/data"
	"kive/promconfig"
	"kive/store"
	"kive/workspace"
)

func assemblePrometheusAlertRules(tx store.Tx, _ /* prometheusJob */, prometheusJobDir, _ /* workerIP */ string) error {
	entries, err := data.ListPrometheusAlertFiles(tx)
	if err = injected(err); err != nil {
		return err
	}

	eligible := make(map[string]bool)
	for _, entry := range entries {
		ok, err := jobHasPrometheusAssembleAllocations(tx, entry.Job, eligible)
		if err = injected(err); err != nil {
			return err
		}
		if !ok {
			continue
		}
		content, err := data.GetJobFileContent(tx, entry.Path)
		if err = injected(err); err != nil {
			return err
		}
		vars, err := data.NewJobTemplateVars(tx, entry.Job)
		if err = injected(err); err != nil {
			return err
		}
		_, outContent, _ := workspace.MaterializeJobTemplate(entry.Path, content, vars)
		rel := entry.Rel
		if unwrapped, ok := workspace.UnwrapPath(rel); ok {
			rel = unwrapped
		}
		dest := path.Join(prometheusJobDir, "rules", entry.Job, path.Base(rel))
		if err := injected(os.MkdirAll(path.Dir(dest), 0o755)); err != nil {
			return bucket.UnexpectedError(err)
		}
		if err := injected(os.WriteFile(dest, []byte(outContent), 0o644)); err != nil {
			return bucket.UnexpectedError(err)
		}
	}
	if err := injected(writeKiveCertAlertRules(prometheusJobDir)); err != nil {
		return err
	}
	return nil
}

func writeKiveCertAlertRules(prometheusJobDir string) error {
	dest := path.Join(prometheusJobDir, "rules", promconfig.KiveAlertsJob, promconfig.KiveCertAlertsFile)
	if err := os.MkdirAll(path.Dir(dest), 0o755); err != nil {
		return bucket.UnexpectedError(err)
	}
	if err := os.WriteFile(dest, promconfig.KiveCertAlertsYAML, 0o644); err != nil {
		return bucket.UnexpectedError(err)
	}
	return nil
}
