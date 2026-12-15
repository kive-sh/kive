// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"errors"
	"fmt"
	"os"
	"path"
	"strings"

	"kive/bucket"
	"kive/workspace"
)

const backupStatusOff = `#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
# shellcheck source=/dev/null
. ./backup-prom.sh
expected=0
present=0
last_success=0
running=0
backup_running || true
write_backup_prom
`

func backupScriptOff(message string) string {
	return "#!/bin/bash\n" +
		"echo " + strconvQuote(message) + "\n" +
		"if [ -x ./backup-status.sh ]; then ./backup-status.sh || true; fi\n" +
		"exit 0\n"
}

// stageBackupStatus replaces the backup scripts when this allocation should
// not publish a backup. An invalid enabled setting or required setting fails
// the deploy.
func stageBackupStatus(jobDir, job string) error {
	manifest, err := workspace.Default().GetJobManifest(job)
	if err != nil {
		if errors.Is(err, bucket.ErrInvalidJob) && strings.Contains(err.Error(), "job.conf not found") {
			return nil
		}
		return err
	}
	if manifest.Backup == nil {
		return nil
	}
	if manifest.Backup.EnabledSetting == "" && manifest.Backup.Require == nil && len(manifest.Backup.StatusWhen) == 0 {
		return nil
	}
	statusDest := path.Join(jobDir, "backup-status.sh")
	scriptDest := path.Join(jobDir, "backup.sh")
	_, statusErr := os.Stat(statusDest)
	_, scriptErr := os.Stat(scriptDest)
	if os.IsNotExist(statusErr) && os.IsNotExist(scriptErr) {
		return nil
	}
	if statusErr != nil && !os.IsNotExist(statusErr) {
		return statusErr
	}
	if scriptErr != nil && !os.IsNotExist(scriptErr) {
		return scriptErr
	}
	skip, err := backupSkipReason(job, *manifest.Backup, readKV)
	if err != nil || skip == "" {
		return err
	}
	if statusErr == nil {
		if err := injected(os.WriteFile(statusDest, []byte(backupStatusOff), 0o755)); err != nil {
			return err
		}
	}
	if scriptErr == nil {
		if err := os.WriteFile(scriptDest, []byte(backupScriptOff(skip)), 0o755); err != nil {
			return err
		}
	}
	return nil
}

func backupSkipReason(job string, backup workspace.Backup, get func(namespace, key string) (string, error)) (string, error) {
	ns := "vars/bucket/job/" + job
	if backup.Require != nil {
		value, err := get(ns, backup.Require.Setting)
		if err != nil {
			return "", err
		}
		if !backup.Require.Matches(value) {
			return "", fmt.Errorf("backup: %s=%q is not one of %s", backup.Require.Setting, value, strings.Join(backup.Require.Values, ", "))
		}
	}
	if backup.EnabledSetting != "" {
		value, err := get(ns, backup.EnabledSetting)
		if err != nil {
			return "", err
		}
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "", "true":
		case "false":
			return "backup skipped: backup is false", nil
		default:
			return "", fmt.Errorf("backup: %s=%q is not true or false", backup.EnabledSetting, value)
		}
	}
	for _, when := range backup.StatusWhen {
		value, err := get(ns, when.Setting)
		if err != nil {
			return "", err
		}
		if !when.Matches(value) {
			return "backup skipped: this allocation is not a backup publisher", nil
		}
	}
	return "", nil
}

func strconvQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}
