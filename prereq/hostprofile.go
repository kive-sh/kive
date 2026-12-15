// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package prereq

import (
	"fmt"
	"path"
	"strings"

	"kive/bucket"
)

// HostProfileVersion is written to /opt/kive/host-profile on workers.
const HostProfileVersion = 1

const (
	hostSysctlDropin       = "/etc/sysctl.d/99-kive.conf"
	hostLimitsDropinDir    = "/etc/systemd/system/user@.service.d"
	hostLimitsDropin       = hostLimitsDropinDir + "/99-kive-limits.conf"
	hostTHPUnit            = "/etc/systemd/system/kive-thp.service"
	defaultOvercommitMem   = 2
	defaultOvercommitRatio = 80
)

// HostProfileMarkerPath is the worker stamp written by setup.
// It lives under bucket.WorkerInstallRoot so it cannot drift from the probe.
func HostProfileMarkerPath() string {
	return path.Join(bucket.WorkerInstallRoot, "host-profile")
}

// HostProfileOptions selects bucket-wide vm overcommit knobs for the worker profile.
// OvercommitManaged false leaves the live overcommit sysctls unchanged.
type HostProfileOptions struct {
	OvercommitManaged bool
	OvercommitMemory  int
	OvercommitRatio   int
}

// DefaultHostProfileOptions is mode 2 and ratio 80.
func DefaultHostProfileOptions() HostProfileOptions {
	return HostProfileOptions{
		OvercommitManaged: true,
		OvercommitMemory:  defaultOvercommitMem,
		OvercommitRatio:   defaultOvercommitRatio,
	}
}

// NormalizeHostProfileOptions validates overcommit mode. It does not treat 0 as unset.
func NormalizeHostProfileOptions(opts HostProfileOptions) (HostProfileOptions, error) {
	if !opts.OvercommitManaged {
		return opts, nil
	}
	switch opts.OvercommitMemory {
	case 0, 1, 2:
	default:
		return HostProfileOptions{}, fmt.Errorf("host profile: overcommit_memory must be 0, 1, 2, or \"unmanaged\" (got %d)", opts.OvercommitMemory)
	}
	if opts.OvercommitMemory == 2 && opts.OvercommitRatio < 1 {
		return HostProfileOptions{}, fmt.Errorf("host profile: overcommit_ratio must be >= 1 (got %d)", opts.OvercommitRatio)
	}
	return opts, nil
}

// SysctlDropinContent returns the contents of /etc/sysctl.d/99-kive.conf.
func SysctlDropinContent(opts HostProfileOptions) string {
	opts, err := NormalizeHostProfileOptions(opts)
	if err != nil {
		panic(err)
	}
	over := ""
	if opts.OvercommitManaged {
		over = fmt.Sprintf("vm.overcommit_memory = %d\n", opts.OvercommitMemory)
		if opts.OvercommitMemory == 2 {
			over += fmt.Sprintf("vm.overcommit_ratio = %d\n", opts.OvercommitRatio)
		}
	}
	return fmt.Sprintf(`# kive worker host profile v%d
vm.max_map_count = 262144
vm.swappiness = 1
vm.dirty_background_ratio = 5
vm.dirty_ratio = 20
vm.zone_reclaim_mode = 0
%sfs.file-max = 2097152
fs.aio-max-nr = 1048576
net.core.somaxconn = 4096
net.ipv4.tcp_max_syn_backlog = 4096
net.ipv4.tcp_retries2 = 5
net.ipv4.tcp_tw_reuse = 1
net.ipv4.tcp_keepalive_time = 60
net.ipv4.tcp_keepalive_intvl = 10
net.ipv4.tcp_keepalive_probes = 6
`, HostProfileVersion, over)
}

const limitsDropinContent = `[Service]
LimitNOFILE=1048576
LimitNPROC=65536
LimitMEMLOCK=infinity
`

const thpUnitContent = `[Unit]
Description=Kive transparent hugepages never
After=local-fs.target

[Service]
Type=oneshot
ExecStart=/bin/sh -c 'echo never > /sys/kernel/mm/transparent_hugepage/enabled 2>/dev/null || true; echo never > /sys/kernel/mm/transparent_hugepage/defrag 2>/dev/null || true'
RemainAfterExit=yes

[Install]
WantedBy=multi-user.target
`

func hostProfileMarkerContent(opts HostProfileOptions) string {
	opts, _ = NormalizeHostProfileOptions(opts)
	if !opts.OvercommitManaged {
		return fmt.Sprintf("version=%d\novercommit_memory=unmanaged\n", HostProfileVersion)
	}
	return fmt.Sprintf("version=%d\novercommit_memory=%d\novercommit_ratio=%d\n", HostProfileVersion, opts.OvercommitMemory, opts.OvercommitRatio)
}

// writeHostProfileApply emits a POSIX sh function apply_host_profile for worker setup.
func writeHostProfileApply(b *strings.Builder, opts HostProfileOptions) {
	opts, err := NormalizeHostProfileOptions(opts)
	if err != nil {
		panic(err)
	}
	marker := HostProfileMarkerPath()
	b.WriteString("file_matches() {\n")
	b.WriteString("  f=$1\n")
	b.WriteString("  want=$2\n")
	b.WriteString("  if [ ! -f \"$f\" ]; then\n")
	b.WriteString("    return 1\n")
	b.WriteString("  fi\n")
	b.WriteString("  current=$(cat \"$f\" 2>/dev/null && printf x) || return 1\n")
	b.WriteString("  wantx=$(printf '%s' \"$want\" && printf x)\n")
	b.WriteString("  [ \"$current\" = \"$wantx\" ]\n")
	b.WriteString("}\n")
	b.WriteString("apply_host_profile() {\n")
	b.WriteString("  profile_ok=1\n")
	b.WriteString("  limits_changed=0\n")
	b.WriteString("  thp_changed=0\n")
	b.WriteString("  as_root mkdir -p " + bucket.WorkerInstallRoot + " " + hostLimitsDropinDir + " /etc/sysctl.d\n")
	b.WriteString("  want_sysctl=" + shellQuoteMultiline(SysctlDropinContent(opts)) + "\n")
	b.WriteString("  if ! file_matches " + hostSysctlDropin + " \"$want_sysctl\"; then\n")
	b.WriteString("    printf '%s' \"$want_sysctl\" | as_root tee " + hostSysctlDropin + " >/dev/null\n")
	b.WriteString("    if ! as_root sysctl -p " + hostSysctlDropin + " >/dev/null 2>&1; then\n")
	b.WriteString("      echo \"host-profile: sysctl -p " + hostSysctlDropin + " failed\" >&2\n")
	b.WriteString("      profile_ok=0\n")
	b.WriteString("    fi\n")
	b.WriteString("  fi\n")
	b.WriteString("  if ! printf '%s\\n' \"$want_sysctl\" | while IFS= read -r line; do\n")
	b.WriteString("    case \"$line\" in\n")
	b.WriteString("      ''|'#'*) continue ;;\n")
	b.WriteString("    esac\n")
	b.WriteString("    key=${line%%=*}\n")
	b.WriteString("    val=${line#*=}\n")
	b.WriteString("    while [ \"${key# }\" != \"$key\" ]; do key=${key# }; done\n")
	b.WriteString("    while [ \"${key% }\" != \"$key\" ]; do key=${key% }; done\n")
	b.WriteString("    while [ \"${val# }\" != \"$val\" ]; do val=${val# }; done\n")
	b.WriteString("    while [ \"${val% }\" != \"$val\" ]; do val=${val% }; done\n")
	b.WriteString("    have=$(sysctl -n \"$key\" 2>/dev/null || true)\n")
	b.WriteString("    if [ \"$have\" != \"$val\" ]; then\n")
	b.WriteString("      echo \"host-profile: $key want $val have ${have:-missing}\" >&2\n")
	b.WriteString("      echo mismatch\n")
	b.WriteString("    fi\n")
	b.WriteString("  done | {\n")
	b.WriteString("    saw=0\n")
	b.WriteString("    while IFS= read -r bad; do\n")
	b.WriteString("      [ \"$bad\" = mismatch ] && saw=1\n")
	b.WriteString("    done\n")
	b.WriteString("    [ \"$saw\" = 1 ] && exit 1\n")
	b.WriteString("    exit 0\n")
	b.WriteString("  }; then\n")
	b.WriteString("    profile_ok=0\n")
	b.WriteString("  fi\n")
	b.WriteString("  want_limits=" + shellQuoteMultiline(limitsDropinContent) + "\n")
	b.WriteString("  if ! file_matches " + hostLimitsDropin + " \"$want_limits\"; then\n")
	b.WriteString("    printf '%s' \"$want_limits\" | as_root tee " + hostLimitsDropin + " >/dev/null\n")
	b.WriteString("    limits_changed=1\n")
	b.WriteString("  fi\n")
	b.WriteString("  want_thp=" + shellQuoteMultiline(thpUnitContent) + "\n")
	b.WriteString("  if ! file_matches " + hostTHPUnit + " \"$want_thp\"; then\n")
	b.WriteString("    printf '%s' \"$want_thp\" | as_root tee " + hostTHPUnit + " >/dev/null\n")
	b.WriteString("    thp_changed=1\n")
	b.WriteString("  fi\n")
	b.WriteString("  if [ \"$thp_changed\" = 1 ]; then\n")
	b.WriteString("    as_root systemctl daemon-reload >/dev/null 2>&1 || true\n")
	b.WriteString("    as_root systemctl enable --now kive-thp.service >/dev/null 2>&1 || true\n")
	b.WriteString("  fi\n")
	b.WriteString("  if [ \"$profile_ok\" = 1 ]; then\n")
	b.WriteString("    want_marker=" + shellQuoteMultiline(hostProfileMarkerContent(opts)) + "\n")
	b.WriteString("    if ! file_matches " + marker + " \"$want_marker\"; then\n")
	b.WriteString("      printf '%s' \"$want_marker\" | as_root tee " + marker + " >/dev/null\n")
	b.WriteString("      as_root chmod 0644 " + marker + "\n")
	b.WriteString("    fi\n")
	b.WriteString("  else\n")
	b.WriteString("    echo \"host-profile: not marked; sysctl did not match\" >&2\n")
	b.WriteString("  fi\n")
	b.WriteString("  if [ \"$limits_changed\" = 1 ]; then\n")
	b.WriteString("    if id -u 1000 >/dev/null 2>&1; then\n")
	b.WriteString("      as_root systemctl restart user@1000.service >/dev/null 2>&1 || true\n")
	b.WriteString("      echo \"host-profile: v" + fmt.Sprint(HostProfileVersion) + " applied (restarted user@1000)\"\n")
	b.WriteString("    else\n")
	b.WriteString("      echo \"host-profile: v" + fmt.Sprint(HostProfileVersion) + " applied\"\n")
	b.WriteString("    fi\n")
	b.WriteString("  else\n")
	b.WriteString("    echo \"host-profile: v" + fmt.Sprint(HostProfileVersion) + " unchanged\"\n")
	b.WriteString("  fi\n")
	b.WriteString("}\n")
}

func shellQuoteMultiline(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}
