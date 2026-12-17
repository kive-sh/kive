// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package prereq

import (
	"fmt"
	"strings"

	"kive/bucket"
)

const (
	quadletGenerator  = "/usr/lib/systemd/system-generators/podman-system-generator"
	containersSystemd = "/etc/containers/systemd"
)

// InstallStatus is the status line from worker setup scripts.
type InstallStatus struct {
	Ready     bool
	Installed []string
	Missing   []string
}

// BuildWorkerInstallScript returns a POSIX sh script that installs only the
// packages needed for missing deploy tools, prepares /opt/kive, enables Podman
// units, and applies the host profile. The script always runs as root. The
// script prints "ready" or "installed: <tools>".
func BuildWorkerInstallScript(useSudo bool, profile HostProfileOptions, bucketUser string) string {
	bucketUser = strings.TrimSpace(bucketUser)
	if bucketUser == "" {
		bucketUser = "agent"
	}
	var b strings.Builder
	writeWorkerScriptPreamble(&b, useSudo, bucketUser)
	writeHostProfileApply(&b, profile)
	writeEnsureInstallRoot(&b)
	writeEnablePodmanUnits(&b)
	b.WriteString("finalize_worker_setup() {\n")
	b.WriteString("  ensure_install_root\n")
	b.WriteString("  enable_podman_units\n")
	b.WriteString("  if [ \"$family\" = rhel ]; then\n")
	b.WriteString("    as_root mkdir -p " + containersSystemd + "\n")
	b.WriteString("  fi\n")
	b.WriteString("}\n")
	b.WriteString("check_tools\n")
	b.WriteString("report=$missing\n")
	writePodmanReport(&b)
	b.WriteString("if [ -z \"$report\" ]; then\n")
	b.WriteString("  if [ \"$family\" = rhel ]; then\n")
	b.WriteString("    require_cgroup\n")
	b.WriteString("  fi\n")
	b.WriteString("  finalize_worker_setup\n")
	b.WriteString("  apply_host_profile\n")
	b.WriteString("  echo ready\n")
	b.WriteString("  exit 0\n")
	b.WriteString("fi\n")
	b.WriteString("if [ -z \"$family\" ]; then\n")
	b.WriteString("  echo \"unsupported OS ID=${ID:-unknown}\" >&2\n")
	b.WriteString("  exit 1\n")
	b.WriteString("fi\n")
	writeInstallMissingPackages(&b)
	b.WriteString("check_tools\n")
	b.WriteString("report=$missing\n")
	writePodmanReport(&b)
	b.WriteString("if [ -n \"$report\" ]; then\n")
	b.WriteString("  echo \"missing: $report\"\n")
	b.WriteString("  exit 1\n")
	b.WriteString("fi\n")
	b.WriteString("if [ \"$family\" = rhel ]; then\n")
	b.WriteString("  if ! command -v podman >/dev/null 2>&1; then\n")
	b.WriteString("    echo \"missing: podman\"\n")
	b.WriteString("    exit 1\n")
	b.WriteString("  fi\n")
	b.WriteString("  if [ ! -x " + quadletGenerator + " ]; then\n")
	b.WriteString("    echo \"missing: podman-system-generator\"\n")
	b.WriteString("    exit 1\n")
	b.WriteString("  fi\n")
	b.WriteString("  require_cgroup\n")
	b.WriteString("fi\n")
	b.WriteString("finalize_worker_setup\n")
	b.WriteString("apply_host_profile\n")
	b.WriteString("echo \"installed: $install_report\"\n")
	return b.String()
}

func writeWorkerScriptPreamble(b *strings.Builder, useSudo bool, bucketUser string) {
	b.WriteString("#!/bin/sh\n")
	b.WriteString("set -eu\n")
	b.WriteString("bucket_user=" + shellQuoteSingle(bucketUser) + "\n")
	b.WriteString("require_cgroup() {\n")
	b.WriteString("  fstype=$(stat -f -c %T /sys/fs/cgroup 2>/dev/null || true)\n")
	b.WriteString("  if [ \"$fstype\" != cgroup2fs ]; then\n")
	b.WriteString("    echo \"cgroup v2 required\" >&2\n")
	b.WriteString("    exit 1\n")
	b.WriteString("  fi\n")
	b.WriteString("}\n")
	b.WriteString("install_report=\"\"\n")
	b.WriteString("as_root() {\n")
	b.WriteString("  if [ \"$(id -u)\" -eq 0 ]; then\n")
	b.WriteString("    \"$@\"\n")
	b.WriteString("  else\n")
	b.WriteString("    sudo -n \"$@\"\n")
	b.WriteString("  fi\n")
	b.WriteString("}\n")
	writeToolChecks(b, useSudo)
	b.WriteString("ID=\"\"\n")
	b.WriteString("ID_LIKE=\"\"\n")
	b.WriteString("if [ -r /etc/os-release ]; then\n")
	b.WriteString("  . /etc/os-release\n")
	b.WriteString("fi\n")
	b.WriteString("family=\"\"\n")
	b.WriteString("ident=\" ${ID:-} ${ID_LIKE:-} \"\n")
	b.WriteString("case \"$ident\" in\n")
	b.WriteString("  *\" debian \"*|*" + "\" ubuntu \"*) family=debian ;;\n")
	b.WriteString("  *\" rhel \"*|*" + "\" fedora \"*|*" + "\" centos \"*) family=rhel ;;\n")
	b.WriteString("esac\n")
}

func writeEnsureInstallRoot(b *strings.Builder) {
	root := bucket.WorkerInstallRoot
	b.WriteString("ensure_install_root() {\n")
	b.WriteString("  if ! id -u \"$bucket_user\" >/dev/null 2>&1; then\n")
	b.WriteString("    echo \"bucket user $bucket_user does not exist\" >&2\n")
	b.WriteString("    exit 1\n")
	b.WriteString("  fi\n")
	b.WriteString("  as_root mkdir -p " + root + "\n")
	b.WriteString("  as_root chown \"$bucket_user:$bucket_user\" " + root + "\n")
	b.WriteString("}\n")
}

func writeEnablePodmanUnits(b *strings.Builder) {
	b.WriteString("enable_podman_units() {\n")
	b.WriteString("  if ! command -v systemctl >/dev/null 2>&1; then\n")
	b.WriteString("    return 0\n")
	b.WriteString("  fi\n")
	b.WriteString("  if ! systemctl is-enabled --quiet podman.service 2>/dev/null; then\n")
	b.WriteString("    as_root systemctl enable --now podman.service >/dev/null 2>&1 || true\n")
	b.WriteString("  fi\n")
	b.WriteString("  if ! systemctl is-enabled --quiet podman.socket 2>/dev/null; then\n")
	b.WriteString("    as_root systemctl enable --now podman.socket >/dev/null 2>&1 || true\n")
	b.WriteString("  fi\n")
	b.WriteString("}\n")
}

func writePodmanReport(b *strings.Builder) {
	b.WriteString("if ! command -v podman >/dev/null 2>&1; then\n")
	b.WriteString("  report=\"$report podman\"\n")
	b.WriteString("fi\n")
	b.WriteString("if [ \"$family\" = rhel ]; then\n")
	b.WriteString("  if command -v podman >/dev/null 2>&1 && [ ! -x " + quadletGenerator + " ]; then\n")
	b.WriteString("    report=\"$report podman-system-generator\"\n")
	b.WriteString("  fi\n")
	b.WriteString("fi\n")
	b.WriteString("report=${report# }\n")
}

func writeInstallMissingPackages(b *strings.Builder) {
	b.WriteString("tool_to_pkg() {\n")
	b.WriteString("  case \"$1\" in\n")
	b.WriteString("  timeout) echo coreutils ;;\n")
	b.WriteString("  podman-system-generator) echo podman ;;\n")
	b.WriteString("  *) echo \"$1\" ;;\n")
	b.WriteString("  esac\n")
	b.WriteString("}\n")
	b.WriteString("pkgs=\"\"\n")
	b.WriteString("for tool in $report; do\n")
	b.WriteString("  pkg=$(tool_to_pkg \"$tool\")\n")
	b.WriteString("  case \" $pkgs \" in\n")
	b.WriteString("    *\" $pkg \"*) ;;\n")
	b.WriteString("    *) pkgs=\"$pkgs $pkg\" ;;\n")
	b.WriteString("  esac\n")
	b.WriteString("done\n")
	b.WriteString("pkgs=${pkgs# }\n")
	b.WriteString("install_report=$report\n")
	b.WriteString("case \"$family\" in\n")
	b.WriteString("debian)\n")
	b.WriteString("  as_root env DEBIAN_FRONTEND=noninteractive apt-get update\n")
	b.WriteString("  as_root env DEBIAN_FRONTEND=noninteractive apt-get install -y $pkgs\n")
	b.WriteString("  ;;\n")
	b.WriteString("rhel)\n")
	b.WriteString("  if command -v dnf >/dev/null 2>&1; then\n")
	b.WriteString("    as_root dnf install -y $pkgs\n")
	b.WriteString("  else\n")
	b.WriteString("    as_root yum install -y $pkgs\n")
	b.WriteString("  fi\n")
	b.WriteString("  ;;\n")
	b.WriteString("esac\n")
}

func writeToolChecks(b *strings.Builder, useSudo bool) {
	b.WriteString("check_tools() {\n")
	b.WriteString("  missing=\"\"\n")
	commands := append([]string{}, DeployWorkerSpec.Commands...)
	if useSudo {
		commands = append(commands, "sudo")
	}
	for _, command := range commands {
		fmt.Fprintf(b, "  command -v %s >/dev/null 2>&1 || missing=\"$missing %s\"\n", command, command)
	}
	b.WriteString("  missing=${missing# }\n")
	b.WriteString("}\n")
}

func shellQuoteSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// ParseWorkerInstallOutput reads ready, installed, and missing lines.
// The boolean is false when output has none of those status lines.
func ParseWorkerInstallOutput(output string) (InstallStatus, bool) {
	var status InstallStatus
	found := false
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "ready":
			status.Ready = true
			found = true
		case strings.HasPrefix(line, "installed:"):
			status.Installed = strings.Fields(strings.TrimPrefix(line, "installed:"))
			found = true
		case strings.HasPrefix(line, "missing:"):
			status.Missing = strings.Fields(strings.TrimPrefix(line, "missing:"))
			found = true
		}
	}
	return status, found
}