// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/store"
	"kive/workspace"
)

//go:embed backup-metrics.sh
var backupMetricsScript []byte

//go:embed backup-status.service.tpl
var backupStatusService []byte

//go:embed backup-status.timer.tpl
var backupStatusTimer []byte

//go:embed backup-metrics.socket.tpl
var backupMetricsSocket []byte

//go:embed backup-metrics@.service.tpl
var backupMetricsService []byte

// stageBackupUnitFiles writes the shared backup status and metrics units
// before template render. A job that already has a file keeps it. backup.sh
// and backup-status.sh stay in the job; they decide what a backup is.
func stageBackupUnitFiles(jobDir, job string) error {
	has, err := jobHasBackup(jobDir)
	if err != nil || !has {
		return err
	}
	files := []struct {
		name string
		body []byte
		mode os.FileMode
	}{
		{"backup-metrics.sh", backupMetricsScript, 0o755},
		{"backup-status.service.tpl", backupStatusService, 0o644},
		{"backup-status.timer.tpl", backupStatusTimer, 0o644},
		{"backup-metrics.socket.tpl", backupMetricsSocket, 0o644},
		{"backup-metrics@.service.tpl", backupMetricsService, 0o644},
	}
	vars := workspace.JobTemplateVars{JobName: job}
	for _, file := range files {
		dest := path.Join(jobDir, file.name)
		if _, err := os.Stat(dest); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return err
		}
		body := workspace.Transpile(string(file.body), vars)
		if err := injected(os.WriteFile(dest, []byte(body), file.mode)); err != nil {
			return err
		}
	}
	return nil
}

func jobHasBackup(jobDir string) (bool, error) {
	for _, name := range []string{"backup.sh", "backup.sh.tpl", "backup.service.tpl", "backup.service"} {
		_, err := os.Stat(path.Join(jobDir, name))
		if err == nil {
			return true, nil
		}
		if !os.IsNotExist(err) {
			return false, err
		}
	}
	return false, nil
}

// stageBackupSchedule writes backup.service and backup.timer from the manifest
// before template render. A job that already has the unit keeps it.
func stageBackupSchedule(tx store.Tx, jobDir, job string) error {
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
	has, err := jobHasBackup(jobDir)
	if err = injected(err); err != nil {
		return err
	}
	if !has {
		return fmt.Errorf("backup: %s has a backup block and no backup.sh", job)
	}
	bucketID, err := data.GetBucketID(tx)
	if err = injected(err); err != nil {
		return err
	}
	creds, err := activeMemoryRules(job, manifest.Files, readKV)
	if err = injected(err); err != nil {
		return err
	}
	vars := workspace.JobTemplateVars{JobName: job, BucketID: bucketID}
	files := []struct {
		name string
		body string
	}{
		{"backup.service.tpl", backupServiceUnit(*manifest.Backup, creds)},
		{"backup.timer.tpl", backupTimerUnit(*manifest.Backup)},
	}
	if manifest.Backup.OnFailure {
		files = append(files, struct {
			name string
			body string
		}{"backup-failed.service.tpl", backupFailedUnit(*manifest.Backup)})
	}
	for _, file := range files {
		dest := path.Join(jobDir, file.name)
		if _, err := os.Stat(dest); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return err
		}
		body := workspace.Transpile(file.body, vars)
		if err := os.WriteFile(dest, []byte(body), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func backupServiceUnit(backup workspace.Backup, creds []workspace.FileRule) string {
	var b strings.Builder
	b.WriteString("[Unit]\n")
	fmt.Fprintf(&b, "Description=Kive %s ([[job_name]])\n", backup.Description)
	b.WriteString("After=network-online.target [[bucket_id]]-[[job_name]].service\n\n")
	b.WriteString("[Service]\n")
	b.WriteString("Type=oneshot\n")
	b.WriteString("WorkingDirectory={{ .JobPath }}\n")
	b.WriteString("ExecStart={{ .JobPath }}/backup.sh\n")
	for _, rule := range creds {
		name := path.Base(rule.Path)
		fmt.Fprintf(&b, "LoadCredentialEncrypted=[[bucket_id]]-[[job_name]]-%s:{{ .JobPath }}/credstore/%s\n", name, name)
	}
	if backup.Timeout != "" {
		fmt.Fprintf(&b, "TimeoutStartSec=%s\n", backup.Timeout)
	}
	if backup.OnFailure {
		b.WriteString("OnFailure=[[bucket_id]]-[[job_name]]-backup-failed.service\n")
	}
	b.WriteString("Nice=10\n")
	b.WriteString("IOSchedulingClass=idle\n")
	return b.String()
}

func backupTimerUnit(backup workspace.Backup) string {
	return "[Unit]\n" +
		fmt.Sprintf("Description=Kive %s timer ([[job_name]])\n\n", backup.Description) +
		"[Timer]\n" +
		"OnCalendar=daily\n" +
		"Persistent=true\n" +
		fmt.Sprintf("RandomizedDelaySec=%s\n\n", backup.Delay) +
		"[Install]\n" +
		"WantedBy=timers.target\n"
}

func backupFailedUnit(backup workspace.Backup) string {
	return "[Unit]\n" +
		fmt.Sprintf("Description=Kive %s failure ([[job_name]])\n\n", backup.Description) +
		"[Service]\n" +
		"Type=oneshot\n" +
		"ExecStart=/bin/sh -c 'echo \"[[job_name]] backup failed; see journalctl -u [[bucket_id]]-[[job_name]]-backup.service and {{ .JobPath }}/logs/backup.last\"'\n"
}
