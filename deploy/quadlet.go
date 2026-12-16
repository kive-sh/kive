// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	_ "embed"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

//go:embed quadlet.mk
var quadletMakefile []byte

//go:embed metrics-acl.sh
var metricsACLScript []byte

//go:embed backup-prom.sh
var backupPromScript []byte

//go:embed reload-cert.py
var reloadCertScript []byte

func makefileIncludesQuadlet(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		// A leading tab is a recipe line. GNU make allows leading spaces on a directive.
		if strings.HasPrefix(line, "\t") {
			continue
		}
		line = strings.TrimSpace(line)
		if line == "include quadlet.mk" || line == "-include quadlet.mk" {
			return true
		}
	}
	return false
}

func stageQuadletMakefile(jobDir string) error {
	makefile, err := os.ReadFile(path.Join(jobDir, "Makefile"))
	if err = injected(err); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !makefileIncludesQuadlet(string(makefile)) {
		return nil
	}
	if err := injected(os.WriteFile(path.Join(jobDir, "quadlet.mk"), quadletMakefile, 0o644)); err != nil {
		return err
	}
	if err := injected(stageMetricsACLScript(jobDir)); err != nil {
		return err
	}
	if err := stageBackupPromScript(jobDir, string(makefile)); err != nil {
		return err
	}
	return stageReloadCertScript(jobDir, string(makefile))
}

func stageReloadCertScript(jobDir, makefile string) error {
	if !strings.Contains(makefile, "reload-cert.py") {
		return nil
	}
	dest := path.Join(jobDir, "reload-cert.py")
	if _, err := os.Stat(dest); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.WriteFile(dest, reloadCertScript, 0o755)
}

// stageMetricsACLScript writes the engine nft allow-list when this job rendered
// an *-acl.env file and did not ship its own metrics-acl.sh.
func stageMetricsACLScript(jobDir string) error {
	matches, err := filepath.Glob(path.Join(jobDir, "*-acl.env"))
	if err != nil || len(matches) == 0 {
		return err
	}
	script := path.Join(jobDir, "metrics-acl.sh")
	if _, err := os.Stat(script); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.WriteFile(script, metricsACLScript, 0o755)
}

// stageBackupPromScript writes the shared backup metrics script when this job
// has backup.service and did not ship its own backup-prom.sh. PREFIX and JOB
// in the rendered Makefile fill the backup unit name.
func stageBackupPromScript(jobDir, makefile string) error {
	service := path.Join(jobDir, "backup.service")
	if _, err := os.Stat(service); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	dest := path.Join(jobDir, "backup-prom.sh")
	if _, err := os.Stat(dest); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	bucketID := makefileAssign(makefile, "PREFIX")
	job := makefileAssign(makefile, "JOB")
	if !safeMakeToken(bucketID) || !safeMakeToken(job) {
		return fmt.Errorf("backup-prom: Makefile PREFIX and JOB must name the bucket and job")
	}
	script := strings.ReplaceAll(string(backupPromScript), "[[bucket_id]]", bucketID)
	script = strings.ReplaceAll(script, "[[job_name]]", job)
	return os.WriteFile(dest, []byte(script), 0o755)
}

func makefileAssign(content, name string) string {
	prefix := name + " := "
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(line, "\t") {
			continue
		}
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(line, prefix))
		}
	}
	return ""
}

func safeMakeToken(value string) bool {
	if value == "" || len(value) > 64 {
		return false
	}
	for _, r := range value {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' && r != '-' {
			return false
		}
	}
	return true
}
