// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"

	"kive/bucket"
	"kive/data"
	"kive/prereq"
	"kive/store"
	"kive/worker"
	"kive/workspace"
)

type hostProbe struct {
	ProfileVersion   int
	OvercommitMemory int
	THPEnabled       string
	THPDefrag        string
	UserNoFile       int
	UserNoFileUnlim  bool
	UserNProc        int
	UserNProcUnlim   bool
	UserMemlockUnlim bool
	Sysctls          map[string]int
}

type workerJobHostCheck struct {
	workerIP string
	job      string
	manifest workspace.Manifest
}

func checkHostRequirements(ctx context.Context, rt *bucket.Runtime, tx store.Tx, jobs []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	allocs, err := data.ListJobWorkerAllocations(tx)
	if err != nil {
		return err
	}
	if len(allocs) == 0 {
		return nil
	}
	jobSet := make(map[string]struct{}, len(jobs))
	for _, job := range jobs {
		jobSet[job] = struct{}{}
	}
	var checks []workerJobHostCheck
	sysctlKeys := make(map[string]struct{})
	for _, row := range allocs {
		if _, ok := jobSet[row.Job]; !ok {
			continue
		}
		manifest, err := workspace.Default().GetJobManifest(row.Job)
		if err != nil {
			continue
		}
		if !jobNeedsHostProfile(manifest) {
			continue
		}
		checks = append(checks, workerJobHostCheck{
			workerIP: row.WorkerIP,
			job:      row.Job,
			manifest: manifest,
		})
		if manifest.HostProfile != nil {
			for _, rule := range manifest.HostProfile.Sysctls {
				sysctlKeys[rule.Key] = struct{}{}
			}
			for _, rule := range manifest.HostProfile.PreferSysctls {
				sysctlKeys[rule.Key] = struct{}{}
			}
		}
	}
	if len(checks) == 0 {
		return nil
	}
	kconf, err := bucket.GetKiveConf()
	if err != nil {
		return err
	}
	unmanaged := kconf.HostProfile.Unmanaged
	workers := uniqueWorkerIPs(checks)
	probes := probeWorkersHost(ctx, rt, workers, sysctlKeys)
	var (
		mu   sync.Mutex
		errs []error
	)
	for _, check := range checks {
		probe, ok := probes[check.workerIP]
		if !ok {
			mu.Lock()
			errs = append(errs, fmt.Errorf("host %s: probe failed for job %q", check.workerIP, check.job))
			mu.Unlock()
			continue
		}
		if err := validateWorkerJobHost(check.workerIP, check.job, check.manifest, probe, unmanaged, deployRootless()); err != nil {
			mu.Lock()
			errs = append(errs, err)
			mu.Unlock()
		}
	}
	if len(errs) == 0 {
		return nil
	}
	var b strings.Builder
	for _, err := range errs {
		fmt.Fprintf(&b, "%s\n", err.Error())
	}
	return fmt.Errorf("host requirements:\n%s", strings.TrimSpace(b.String()))
}

func uniqueWorkerIPs(checks []workerJobHostCheck) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, c := range checks {
		if _, ok := seen[c.workerIP]; ok {
			continue
		}
		seen[c.workerIP] = struct{}{}
		out = append(out, c.workerIP)
	}
	return out
}

func probeWorkersHost(ctx context.Context, rt *bucket.Runtime, workers []string, sysctlKeys map[string]struct{}) map[string]hostProbe {
	script := buildHostProbeScript(sysctlKeys)
	out := make(map[string]hostProbe, len(workers))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, ip := range workers {
		if err := ctx.Err(); err != nil {
			break
		}
		wg.Add(1)
		go func(workerIP string) {
			defer wg.Done()
			raw, err := runHostProbeScript(ctx, rt, workerIP, script)
			if err != nil {
				return
			}
			probe, err := parseHostProbeOutput(raw)
			if err != nil {
				return
			}
			mu.Lock()
			out[workerIP] = probe
			mu.Unlock()
		}(ip)
	}
	wg.Wait()
	return out
}

var runHostProbeScript = func(ctx context.Context, rt *bucket.Runtime, workerIP, script string) (string, error) {
	return worker.RunRemoteScriptCombinedLogged(ctx, rt, workerIP, bucket.CommandContext{
		Phase:  "validate",
		Action: "host",
		Quiet:  true,
	}, strings.NewReader(script))
}

func buildHostProbeScript(sysctlKeys map[string]struct{}) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\nset -eu\n")
	marker := prereq.HostProfileMarkerPath()
	b.WriteString("if [ -r " + marker + " ]; then\n")
	b.WriteString("  . " + marker + "\n")
	b.WriteString("fi\n")
	b.WriteString("echo \"PROFILE_VERSION=${version:-0}\"\n")
	b.WriteString("echo \"OVERCOMMIT=$(sysctl -n vm.overcommit_memory 2>/dev/null || echo 0)\"\n")
	b.WriteString("echo \"THP_ENABLED=$(cat /sys/kernel/mm/transparent_hugepage/enabled 2>/dev/null || true)\"\n")
	b.WriteString("echo \"THP_DEFRAG=$(cat /sys/kernel/mm/transparent_hugepage/defrag 2>/dev/null || true)\"\n")
	b.WriteString("uid=1000\n")
	b.WriteString("pid=$(systemctl show -p MainPID --value \"user@${uid}.service\" 2>/dev/null || true)\n")
	b.WriteString("if [ -n \"$pid\" ] && [ \"$pid\" != 0 ] && [ -r \"/proc/$pid/limits\" ]; then\n")
	b.WriteString("  " + procLimitsAwk() + " \"/proc/$pid/limits\"\n")
	b.WriteString("fi\n")
	for key := range sysctlKeys {
		escaped := strings.ReplaceAll(key, "'", "'\\''")
		fmt.Fprintf(&b, "v=$(sysctl -n '%s' 2>/dev/null || echo 0); echo \"SYSCTL %s $v\"\n", escaped, escaped)
	}
	return b.String()
}

func parseHostProbeOutput(raw string) (hostProbe, error) {
	p := hostProbe{Sysctls: make(map[string]int)}
	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "SYSCTL ") {
			fields := strings.Fields(line)
			if len(fields) >= 3 {
				n, _ := strconv.Atoi(fields[2])
				p.Sysctls[fields[1]] = n
			}
			continue
		}
		if !strings.Contains(line, "=") {
			continue
		}
		k, v, _ := strings.Cut(line, "=")
		switch k {
		case "PROFILE_VERSION":
			p.ProfileVersion, _ = strconv.Atoi(strings.TrimSpace(v))
		case "OVERCOMMIT":
			p.OvercommitMemory, _ = strconv.Atoi(strings.TrimSpace(v))
		case "THP_ENABLED":
			p.THPEnabled = strings.TrimSpace(v)
		case "THP_DEFRAG":
			p.THPDefrag = strings.TrimSpace(v)
		case "USER_NOFILE":
			parseLimitPair(v, &p.UserNoFile, &p.UserNoFileUnlim)
		case "USER_NPROC":
			parseLimitPair(v, &p.UserNProc, &p.UserNProcUnlim)
		case "USER_MEMLOCK":
			var ignored int
			parseLimitPair(v, &ignored, &p.UserMemlockUnlim)
		}
	}
	return p, nil
}

// procLimitsAwk prints the hard value of each user-manager limit.
// /proc/pid/limits rows end with a units word. Limit names are not the same
// width: "Max processes" is two words, so $4 is the hard limit and $5 is
// "processes". $(NF-1) is the hard limit on every row.
func procLimitsAwk() string {
	return `awk '/^Max open files/{print "USER_NOFILE="$(NF-1)} /^Max processes/{print "USER_NPROC="$(NF-1)} /^Max locked memory/{print "USER_MEMLOCK="$(NF-1)}'`
}

func parseLimitPair(v string, hard *int, unlimited *bool) {
	fields := strings.Fields(strings.TrimSpace(v))
	if len(fields) == 0 {
		return
	}
	h := fields[len(fields)-1]
	if _, err := strconv.Atoi(h); err != nil && h != "unlimited" && len(fields) >= 2 {
		h = fields[len(fields)-2]
	}
	if h == "unlimited" {
		*unlimited = true
		return
	}
	n, err := strconv.Atoi(h)
	if err == nil {
		*hard = n
	}
}

func jobNeedsHostProfile(manifest workspace.Manifest) bool {
	if manifest.HostProfile != nil {
		return true
	}
	k := manifest.Kube
	if k == nil {
		return false
	}
	return k.NoFile > 0 || k.NProc > 0 || k.Memlock || k.THP
}

func thpActiveNever(raw string) bool {
	return strings.Contains(raw, "[never]")
}

func validateWorkerJobHost(workerIP, job string, manifest workspace.Manifest, probe hostProbe, unmanaged, rootless bool) error {
	var problems []string
	var warnings []string
	if jobNeedsHostProfile(manifest) && probe.ProfileVersion != prereq.HostProfileVersion {
		problems = append(problems, fmt.Sprintf("host profile v%d not applied (have v%d); run kive worker setup", prereq.HostProfileVersion, probe.ProfileVersion))
	}
	if h := manifest.HostProfile; h != nil {
		if len(h.Overcommit) > 0 {
			ok := false
			for _, want := range h.Overcommit {
				if probe.OvercommitMemory == want {
					ok = true
					break
				}
			}
			if !ok {
				msg := fmt.Sprintf("vm.overcommit_memory in %v (have %d); set host_profile { overcommit_memory(...); } in kive.conf", h.Overcommit, probe.OvercommitMemory)
				if unmanaged {
					warnings = append(warnings, fmt.Sprintf("overcommit in %v (have %d); unmanaged by host_profile", h.Overcommit, probe.OvercommitMemory))
				} else {
					problems = append(problems, msg)
				}
			}
		}
		for _, rule := range h.Sysctls {
			have := probe.Sysctls[rule.Key]
			if !workspace.EvalHostProfileSysctl(rule, have) {
				problems = append(problems, fmt.Sprintf("%s %s %d (have %d)", rule.Key, rule.Op, rule.Value, have))
			}
		}
		for _, rule := range h.PreferSysctls {
			have := probe.Sysctls[rule.Key]
			if !workspace.EvalHostProfileSysctl(rule, have) {
				warnings = append(warnings, fmt.Sprintf("prefer %s %s %d (have %d)", rule.Key, rule.Op, rule.Value, have))
			}
		}
	}
	if k := manifest.Kube; k != nil {
		if rootless {
			if k.NoFile > 0 {
				if !probe.UserNoFileUnlim && probe.UserNoFile < k.NoFile {
					problems = append(problems, fmt.Sprintf("user@.service LimitNOFILE >= %d (have %d); run kive worker setup", k.NoFile, probe.UserNoFile))
				}
			}
			if k.NProc > 0 {
				if !probe.UserNProcUnlim && probe.UserNProc < k.NProc {
					problems = append(problems, fmt.Sprintf("user@.service LimitNPROC >= %d (have %d); run kive worker setup", k.NProc, probe.UserNProc))
				}
			}
			if k.Memlock && !probe.UserMemlockUnlim {
				problems = append(problems, "user@.service LimitMEMLOCK=infinity required; run kive worker setup")
			}
		}
		if k.THP {
			if !thpActiveNever(probe.THPEnabled) || !thpActiveNever(probe.THPDefrag) {
				problems = append(problems, "transparent hugepages must be never")
			}
		}
	}
	for _, w := range warnings {
		log.Printf("host %s (%s): %s", workerIP, job, w)
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("host %s: %s: %s", workerIP, job, strings.Join(problems, "; "))
}
