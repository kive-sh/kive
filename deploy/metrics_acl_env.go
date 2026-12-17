// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"errors"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/kv"
	"kive/store"
	"kive/workspace"
)

// stageMetricsACLEnv renders metrics-acl.env from the manifest. A file the
// job already rendered is left alone. Jobs without metrics_acl are unchanged.
func stageMetricsACLEnv(tx store.Tx, jobDir, job, workerIP string) error {
	manifest, err := workspace.Default().GetJobManifest(job)
	if err != nil {
		if errors.Is(err, bucket.ErrInvalidJob) && strings.Contains(err.Error(), "job.conf not found") {
			return nil
		}
		return err
	}
	if manifest.MetricsACL == nil {
		return nil
	}
	dest := path.Join(jobDir, "metrics-acl.env")
	if _, err := os.Stat(dest); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	vars, err := data.NewJobTemplateVars(tx, job)
	if err = injected(err); err != nil {
		return err
	}
	body, err := renderMetricsACLEnv(job, workerIP, manifest.MetricsACL, vars, func(port string) (int, error) {
		return data.GetPortNumber(tx, job, port)
	}, readKV)
	if err != nil || body == "" {
		return err
	}
	return os.WriteFile(dest, []byte(body), 0o644)
}

func stageHostACLEnv(tx store.Tx, jobDir, job, workerIP string) error {
	manifest, err := workspace.Default().GetJobManifest(job)
	if err != nil {
		if errors.Is(err, bucket.ErrInvalidJob) && strings.Contains(err.Error(), "job.conf not found") {
			return nil
		}
		return err
	}
	if len(manifest.HostACLs) == 0 {
		return nil
	}
	vars, err := data.NewJobTemplateVars(tx, job)
	if err = injected(err); err != nil {
		return err
	}
	for i := range manifest.HostACLs {
		acl := &manifest.HostACLs[i]
		dest := path.Join(jobDir, acl.Name+"-acl.env")
		body, err := renderHostACLEnv(job, workerIP, acl, vars, func(port string) (int, error) {
			return data.GetPortNumber(tx, job, port)
		}, readKV)
		if err = injected(err); err != nil {
			return err
		}
		if body == "" {
			continue
		}
		if err := injected(os.WriteFile(dest, []byte(body), 0o644)); err != nil {
			return err
		}
	}
	return nil
}

// readKVGet is Store.Get. A missing key is ErrNotFound; tests replace this to
// return any other error, which readKV surfaces.
var readKVGet = func(st *kv.Store, namespace, key string) (kv.Entry, error) {
	return st.Get(namespace, key, 0)
}

func readKV(namespace, key string) (string, error) {
	store, err := kv.RequireStore()
	if err != nil {
		return "", err
	}
	entry, err := readKVGet(store, namespace, key)
	if err != nil {
		if errors.Is(err, kv.ErrNotFound) {
			return "", nil
		}
		return "", err
	}
	return entry.Value, nil
}

func renderMetricsACLEnv(job, workerIP string, acl *workspace.MetricsACL, vars workspace.JobTemplateVars, portNumber func(string) (int, error), get func(namespace, key string) (string, error)) (string, error) {
	if acl == nil || len(acl.Ports) == 0 {
		return "", nil
	}
	if !safeMakeToken(job) {
		return "", fmt.Errorf("metrics_acl: invalid job name %q", job)
	}
	if acl.Require != nil {
		value, err := get("vars/bucket/job/"+job, acl.Require.Setting)
		if err != nil {
			return "", err
		}
		if !acl.Require.Matches(value) {
			return "", fmt.Errorf("metrics_acl: %s=%q is not one of %s", acl.Require.Setting, value, strings.Join(acl.Require.Values, ", "))
		}
	}
	var ports []string
	for _, port := range acl.Ports {
		if port.When != nil {
			value, err := get("vars/bucket/job/"+job, port.When.Setting)
			if err = injected(err); err != nil {
				return "", err
			}
			if !port.When.Matches(value) {
				continue
			}
		}
		name := workspace.Transpile(port.Name, vars)
		number, err := portNumber(name)
		if err != nil {
			return "", err
		}
		ports = append(ports, strconv.Itoa(number))
	}
	if len(ports) == 0 {
		return "", nil
	}
	ips, err := metricsAllowIPs(job, workerIP, acl.Extra, get)
	if err = injected(err); err != nil {
		return "", err
	}
	return fmt.Sprintf("METRICS_ACL_TABLE=kive_metrics_%s\nMETRICS_PORTS=%s\nMETRICS_ALLOW_IPS=%s\n",
		job, strings.Join(ports, ","), strings.Join(ips, ",")), nil
}

func metricsAllowIPs(job, workerIP string, extra []string, get func(namespace, key string) (string, error)) ([]string, error) {
	parts := []string{"127.0.0.1", workerIP}
	workers, err := get("kive/worker", "worker_workers")
	if err != nil {
		return nil, err
	}
	parts = append(parts, splitCSV(workers)...)
	more, err := get("vars/bucket", "metrics_acl_extra_ips")
	if err != nil {
		return nil, err
	}
	parts = append(parts, splitCSV(more)...)
	probe, err := get(data.BucketKVNamespace, "probe_source_ips")
	if err != nil {
		return nil, err
	}
	parts = append(parts, splitCSV(probe)...)
	for _, key := range extra {
		value, err := get("vars/bucket/job/"+job, key)
		if err != nil {
			return nil, err
		}
		parts = append(parts, splitCSV(value)...)
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, len(parts))
	for _, ip := range parts {
		ip = strings.TrimSpace(ip)
		if ip == "" {
			continue
		}
		if _, ok := seen[ip]; ok {
			continue
		}
		seen[ip] = struct{}{}
		out = append(out, ip)
	}
	return out, nil
}

func renderHostACLEnv(job, workerIP string, acl *workspace.HostACL, vars workspace.JobTemplateVars, portNumber func(string) (int, error), get func(namespace, key string) (string, error)) (string, error) {
	if acl == nil {
		return "", nil
	}
	if !safeMakeToken(job) || !safeMakeToken(acl.Table) || !safeMakeToken(acl.Name) {
		return "", fmt.Errorf("host_acl: invalid job, table, or name")
	}
	jobNS := "vars/bucket/job/" + job
	if acl.Require != nil {
		value, err := get(jobNS, acl.Require.Setting)
		if err != nil {
			return "", err
		}
		if !acl.Require.Matches(value) {
			return "", fmt.Errorf("host_acl %s: %s=%q is not one of %s", acl.Name, acl.Require.Setting, value, strings.Join(acl.Require.Values, ", "))
		}
	}
	if acl.OmitUnless != "" {
		value, err := get(jobNS, acl.OmitUnless)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(value) == "" {
			return "", nil
		}
	}
	var ports []string
	for _, port := range acl.Ports {
		if port.When != nil {
			value, err := get(jobNS, port.When.Setting)
			if err != nil {
				return "", err
			}
			if !port.When.Matches(value) {
				continue
			}
		}
		name := workspace.Transpile(port.Name, vars)
		number, err := portNumber(name)
		if err != nil {
			return "", err
		}
		ports = append(ports, strconv.Itoa(number))
	}
	if len(ports) == 0 {
		return "", nil
	}
	ips, err := hostAllowIPs(job, workerIP, acl.Allow, get)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("METRICS_ACL_TABLE=%s_%s\nMETRICS_PORTS=%s\nMETRICS_ALLOW_IPS=%s\n",
		acl.Table, job, strings.Join(ports, ","), strings.Join(ips, ",")), nil
}

func hostAllowIPs(job, workerIP string, allow []string, get func(namespace, key string) (string, error)) ([]string, error) {
	jobNS := "vars/bucket/job/" + job
	role, err := get(jobNS, "role")
	if err != nil {
		return nil, err
	}
	role = strings.ToLower(strings.TrimSpace(role))
	var parts []string
	for _, token := range allow {
		switch token {
		case "loopback":
			parts = append(parts, "127.0.0.1")
		case "self":
			parts = append(parts, workerIP)
		case "bucket":
			workers, err := get("kive/worker", "worker_workers")
			if err != nil {
				return nil, err
			}
			parts = append(parts, splitCSV(workers)...)
		case "job":
			workers, err := get("kive/job/"+job, "workers")
			if err != nil {
				return nil, err
			}
			parts = append(parts, splitCSV(workers)...)
		case "metrics_extra":
			extra, err := get("vars/bucket", "metrics_acl_extra_ips")
			if err != nil {
				return nil, err
			}
			parts = append(parts, splitCSV(extra)...)
			probe, err := get(data.BucketKVNamespace, "probe_source_ips")
			if err != nil {
				return nil, err
			}
			parts = append(parts, splitCSV(probe)...)
		default:
			more, err := allowTokenIPs(job, role, token, get)
			if err != nil {
				return nil, err
			}
			parts = append(parts, more...)
		}
	}
	return dedupIPs(parts), nil
}

func allowTokenIPs(job, role, token string, get func(namespace, key string) (string, error)) ([]string, error) {
	jobNS := "vars/bucket/job/" + job
	parts := strings.Split(token, ":")
	switch parts[0] {
	case "setting":
		value, err := get(jobNS, parts[1])
		if err != nil {
			return nil, err
		}
		return splitCSV(value), nil
	case "cluster":
		value, err := get(jobNS, parts[1])
		if err != nil {
			return nil, err
		}
		names := splitCSV(value)
		if len(names) == 0 {
			names = []string{job}
		}
		var ips []string
		for _, name := range names {
			name = strings.TrimSpace(name)
			if !safeMakeToken(name) {
				return nil, fmt.Errorf("host_acl: cluster job %q is not a job name", name)
			}
			workers, err := get("kive/job/"+name, "workers")
			if err != nil {
				return nil, err
			}
			ips = append(ips, splitCSV(workers)...)
		}
		return ips, nil
	case "label", "catalog":
		if role != parts[1] {
			return nil, nil
		}
		peer, err := get(jobNS, parts[2])
		if err != nil {
			return nil, err
		}
		peer = strings.TrimSpace(peer)
		if peer == "" {
			return nil, fmt.Errorf("host_acl: %s requires %s", role, parts[2])
		}
		if !safeMakeToken(peer) {
			return nil, fmt.Errorf("host_acl: %s=%q is not a job name", parts[2], peer)
		}
		var namespace, key string
		if parts[0] == "label" {
			namespace, key = "kive/worker", peer+"_workers"
		} else {
			namespace, key = "kive/job/"+peer, "workers"
		}
		workers, err := get(namespace, key)
		if err != nil {
			return nil, err
		}
		return splitCSV(workers), nil
	default:
		return nil, fmt.Errorf("host_acl: unknown allow source %q", token)
	}
}

func dedupIPs(parts []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(parts))
	for _, ip := range parts {
		ip = strings.TrimSpace(ip)
		if ip == "" {
			continue
		}
		if _, ok := seen[ip]; ok {
			continue
		}
		seen[ip] = struct{}{}
		out = append(out, ip)
	}
	return out
}

func splitCSV(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return strings.Split(value, ",")
}
