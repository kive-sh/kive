// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/store"
	"kive/workspace"
)

// stageKubeUnit writes job.kube.tpl from the manifest before template render.
// A job that already has a kube unit keeps it.
func stageKubeUnit(tx store.Tx, jobDir, job string) error {
	manifest, err := workspace.Default().GetJobManifest(job)
	if err != nil {
		if errors.Is(err, bucket.ErrInvalidJob) && strings.Contains(err.Error(), "job.conf not found") {
			return nil
		}
		return err
	}
	if manifest.Kube == nil {
		return nil
	}
	rules, err := activeMemoryRules(job, manifest.Files, readKV)
	if err != nil {
		return err
	}
	if err := rootlessMemoryReadUIDs(rules); err != nil {
		return err
	}
	for _, pattern := range []string{"*.kube", "*.kube.tpl"} {
		matches, err := filepath.Glob(path.Join(jobDir, pattern))
		if err != nil {
			return err
		}
		for _, match := range matches {
			base := path.Base(match)
			// Deploy stages this tree twice. The first pass writes job.kube.tpl
			// and render writes job.kube. The second pass must replace those,
			// not treat them as a unit the job shipped.
			if len(rules) > 0 && (base == "job.kube" || base == "job.kube.tpl") {
				continue
			}
			if len(rules) > 0 {
				return fmt.Errorf("memory secrets require the generated job.kube; remove %s", base)
			}
			return nil
		}
	}
	vars := workspace.JobTemplateVars{JobName: job}
	if len(rules) > 0 {
		if tx == nil {
			return errors.New("memory secrets require a catalog bucket")
		}
		bucketID, err := data.GetBucketID(tx)
		if err != nil {
			return err
		}
		vars.BucketID = bucketID
	}
	yaml, err := kubeYAMLName(jobDir)
	if err != nil {
		return err
	}
	body := workspace.Transpile(kubeUnitYAML(*manifest.Kube, rules, yaml), vars)
	return os.WriteFile(path.Join(jobDir, "job.kube.tpl"), []byte(body), 0o644)
}

// kubeYAMLName is the rendered pod spec the generated unit plays. kube.yml
// wins when both forms exist. The quadlet scaffold ships kube.yaml.
func kubeYAMLName(jobDir string) (string, error) {
	for _, name := range []string{"kube.yml", "kube.yaml"} {
		matches, err := filepath.Glob(path.Join(jobDir, name+"*"))
		if err != nil {
			return "", err
		}
		if len(matches) > 0 {
			return name, nil
		}
	}
	return "kube.yml", nil
}

func kubeUnit(kube workspace.Kube, creds []workspace.FileRule) string {
	return kubeUnitYAML(kube, creds, "kube.yml")
}

func kubeUnitYAML(kube workspace.Kube, creds []workspace.FileRule, yaml string) string {
	start := kube.StartSec
	if start == 0 {
		start = 180
	}
	stop := kube.StopSec
	if stop == 0 {
		stop = 40
	}
	var b strings.Builder
	if kube.SHM != nil {
		fmt.Fprintf(&b, "{{- $memMB := int (get \"kive/job/[[job_name]]\" \"memory\" 0) -}}\n")
		fmt.Fprintf(&b, "{{- $sharedMB := div $memMB %d -}}\n", kube.SHM.Div)
		fmt.Fprintf(&b, "{{- $shmMB := add $sharedMB %d -}}\n", kube.SHM.AddMB)
	}
	b.WriteString("[Unit]\n")
	fmt.Fprintf(&b, "Description=Kive %s ([[job_name]])\n", kube.Description)
	b.WriteString("Documentation=man:podman-kube-play(1)\n")
	// The user manager has no network-online.target. A lingering session
	// starts after the host network is already up.
	b.WriteString("{{ if not .Rootless }}Requires=network-online.target\nAfter=network-online.target\n{{ end }}\n")
	b.WriteString("[Kube]\n")
	b.WriteString("{{ if .Rootless }}UserNS=keep-id\n{{ end }}")
	fmt.Fprintf(&b, "Yaml={{ .JobPath }}/%s\n", yaml)
	b.WriteString("SetWorkingDirectory=yaml\n")
	if kube.AutoUpdate {
		b.WriteString("AutoUpdate=local\n")
	}
	b.WriteString("LogDriver=json-file\n")
	if kube.LogMax != "" {
		fmt.Fprintf(&b, "PodmanArgs=--no-pod-prefix --log-opt=max-size=%s\n\n", kube.LogMax)
	} else {
		b.WriteString("PodmanArgs=--no-pod-prefix\n\n")
	}
	b.WriteString("[Service]\n")
	fmt.Fprintf(&b, "TimeoutStartSec=%d\n", start)
	fmt.Fprintf(&b, "TimeoutStopSec=%d\n", stop)
	b.WriteString("Restart=always\n")
	b.WriteString("RestartSec=2\n")
	if kube.OOMScore != 0 {
		fmt.Fprintf(&b, "OOMScoreAdjust=%d\n", kube.OOMScore)
	}
	b.WriteString("Delegate=yes\n")
	if kube.NoFile != 0 {
		fmt.Fprintf(&b, "LimitNOFILE=%d\n", kube.NoFile)
	}
	if kube.NProc != 0 {
		fmt.Fprintf(&b, "LimitNPROC=%d\n", kube.NProc)
	}
	if kube.Memlock {
		b.WriteString("LimitMEMLOCK=infinity\n")
	}
	if kube.SHM != nil {
		fmt.Fprintf(&b, "ExecStartPre=/bin/sh -c 'mkdir -p {{ .JobPath }}/%s; if [ \"$(id -u)\" -eq 0 ]; then mountpoint -q {{ .JobPath }}/%s || mount -t tmpfs -o size={{ $shmMB }}M,mode=1777 tmpfs {{ .JobPath }}/%s; fi'\n", kube.SHM.Path, kube.SHM.Path, kube.SHM.Path)
		fmt.Fprintf(&b, "ExecStopPost=/bin/sh -c 'if [ \"$(id -u)\" -eq 0 ]; then umount {{ .JobPath }}/%s 2>/dev/null || true; fi'\n", kube.SHM.Path)
	}
	writeMemoryCredentialUnit(&b, creds)
	b.WriteString("\n[Install]\n")
	b.WriteString("{{ if .Rootless }}WantedBy=default.target{{ else }}WantedBy=multi-user.target{{ end }}\n")
	return b.String()
}

// allocationSecretDir is where a Quadlet unit places decrypted memory secrets.
// A user manager's RuntimeDirectory lives under /run/user/1000.
func allocationSecretDir(bucketID, job string, rootless bool) string {
	name := "kive-" + bucketID + "-" + job
	if rootless {
		return path.Join("/run/user/1000", name)
	}
	return path.Join("/run", name)
}

func rootlessMemoryReadUIDs(rules []workspace.FileRule) error {
	for _, rule := range rules {
		for _, uid := range rule.Read {
			if err := rootlessCheckUID(uid); err != nil {
				return err
			}
		}
	}
	return nil
}

func deployRootless() bool {
	// use_sudo defaults to false when kive.conf is missing or the call is omitted.
	conf, err := bucket.GetKiveConf()
	if err != nil {
		return false
	}
	return !conf.UseSUDO
}

func writeMemoryCredentialUnit(b *strings.Builder, creds []workspace.FileRule) {
	if len(creds) == 0 {
		return
	}
	b.WriteString("RuntimeDirectory=kive-[[bucket_id]]-[[job_name]]\n")
	b.WriteString("RuntimeDirectoryMode=0755\n")
	for _, rule := range creds {
		name := path.Base(rule.Path)
		id := "[[bucket_id]]-[[job_name]]-" + name
		fmt.Fprintf(b, "LoadCredentialEncrypted=%s:{{ .JobPath }}/credstore/%s\n", id, name)
		// $CREDENTIALS_DIRECTORY is set for ExecStartPre. %d is expanded when
		// the unit is loaded, before that directory exists.
		fmt.Fprintf(b, "ExecStartPre=/bin/sh -c 'install %s \"$CREDENTIALS_DIRECTORY/%s\" {{ .SecretDir }}/%s'\n", installFlags(rule), id, name)
		if rule.SELinux != "" {
			fmt.Fprintf(b, "ExecStartPre=/bin/sh -c 'if [ -d /sys/fs/selinux ] && command -v chcon >/dev/null; then chcon -t %s -l s0 {{ .SecretDir }}/%s || true; fi'\n", rule.SELinux, name)
		}
		for _, uid := range rule.Read {
			// setpriv --clear-groups needs root. The rootless unit already
			// runs as uid 1000, so that check is a plain test.
			if uid == 0 || uid == 1000 {
				fmt.Fprintf(b, "ExecStartPre=/bin/sh -c '{{ if .Rootless }}test -r {{ .SecretDir }}/%s{{ else }}if command -v setpriv >/dev/null; then setpriv --reuid=%d --regid=%d --clear-groups -- test -r {{ .SecretDir }}/%s; fi{{ end }}'\n", name, uid, uid, name)
				continue
			}
			fmt.Fprintf(b, "ExecStartPre=/bin/sh -c 'if command -v setpriv >/dev/null; then setpriv --reuid=%d --regid=%d --clear-groups -- test -r {{ .SecretDir }}/%s; fi'\n", uid, uid, name)
		}
	}
}

func installFlags(rule workspace.FileRule) string {
	var flags []string
	// uid or gid 0 means the unit user. Rootful units run as root. Rootless
	// units run as the deploy user, who cannot chown to 0.
	if rule.UID != nil && *rule.UID != 0 {
		flags = append(flags, "-o", strconv.Itoa(*rule.UID))
	}
	if rule.GID != nil && *rule.GID != 0 {
		flags = append(flags, "-g", strconv.Itoa(*rule.GID))
	}
	flags = append(flags, "-m", secretFileModeString(rule.Mode))
	return strings.Join(flags, " ")
}
