// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"kive/bucket"
	"kive/conf"
	"kive/workspace"
)

// sanitizeSSHKeyFile checks the ssh key basename. Loading kive.conf already
// rejects a bad name, so this call only fails when tests replace it.
var sanitizeSSHKeyFile = bucket.SanitizeSSHKeyFilename

func (s bucketStore) workersPath(id string) string {
	return filepath.Join(s.path(id), "workspace", "workers.conf")
}

func (s bucketStore) sshKeyPath(id string) (string, string, error) {
	conf, err := bucket.GetKiveConfAt(s.path(id))
	if err != nil {
		return "", "", err
	}
	filename := conf.SSHKeyFile
	base, err := sanitizeSSHKeyFile(filename)
	if err != nil {
		return "", "", err
	}
	return filepath.Join(s.path(id), "secrets", base), base, nil
}

func (s bucketStore) sshKeyMeta(id string) (map[string]any, error) {
	if _, err := s.get(id); err != nil {
		return nil, err
	}
	path, name, err := s.sshKeyPath(id)
	if err != nil {
		return nil, err
	}
	_, err = os.Stat(path)
	return map[string]any{
		"configured": err == nil,
		"filename":   name,
	}, nil
}

func (s bucketStore) putSSHKey(id string, body []byte) error {
	if _, err := s.get(id); err != nil {
		return err
	}
	path, _, err := s.sshKeyPath(id)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, body, 0o600)
}

func (s bucketStore) deleteSSHKey(id string) error {
	path, _, err := s.sshKeyPath(id)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (s bucketStore) readKiveSettings(id string) (bucket.KiveConf, error) {
	return bucket.GetKiveConfAt(s.path(id))
}

func (s bucketStore) promotionFeatureEnabled(id string) bool {
	conf, err := s.readKiveSettings(id)
	return err == nil && conf.PromotionFeature()
}

func (s bucketStore) observeFeatureEnabled(id string) bool {
	conf, err := s.readKiveSettings(id)
	return err == nil && conf.ObserveFeature()
}

func (s bucketStore) patchKiveSettings(id string, patch map[string]any) (bucket.KiveConf, error) {
	conf, err := s.readKiveSettings(id)
	if err != nil {
		return conf, err
	}
	if err := applyKivePatch(&conf, patch); err != nil {
		return conf, err
	}
	data := []byte(bucket.EmitKiveConf(conf))
	path := filepath.Join(s.path(id), "kive.conf")
	if err := s.replace(path, data, 0o600); err != nil {
		return conf, err
	}
	return s.readKiveSettings(id)
}

func applyKivePatch(conf *bucket.KiveConf, patch map[string]any) error {
	if v, ok := patch["ssh_user"].(string); ok {
		conf.SSHUser = v
	}
	if v, ok := patch["ssh_key"].(string); ok {
		name, err := bucket.SanitizeSSHKeyFilename(v)
		if err != nil {
			return err
		}
		conf.SSHKeyFile = name
	}
	if v, ok := asInt(patch["ssh_port"]); ok {
		conf.SSHPort = v
	}
	if v, ok := patch["use_sudo"].(bool); ok {
		conf.UseSUDO = v
	}
	if v, ok := patch["strict_host_key_checking"].(string); ok {
		tmp := bucket.KiveConf{StrictHostKeyChecking: v}
		if _, err := tmp.SSHStrictHostKeyChecking(); err != nil {
			return err
		}
		bucket.WarnIfHostKeyCheckingDisabled(v)
		conf.StrictHostKeyChecking = v
	}
	if v, ok := patch["log_format"].(string); ok {
		conf.LogFormat = v
	}
	if v, ok := asInt(patch["log_run_retention_count"]); ok {
		conf.LogRunRetentionCount = v
	}
	if v, ok := asInt(patch["log_run_retention_days"]); ok {
		conf.LogRunRetentionDays = v
	}
	if v, ok := asInt(patch["health_wait_seconds"]); ok {
		conf.HealthWaitSeconds = v
	}
	if v, ok := patch["port_range"].(string); ok {
		pr, err := bucket.ParsePortRangeValue(v)
		if err != nil {
			return err
		}
		conf.PortRange = fmt.Sprintf("%d,%d", pr.Min, pr.Max)
	}
	if v, ok := asInt(patch["certs_ttl"]); ok {
		if v < 0 {
			return fmt.Errorf("certs_ttl must be >= 0")
		}
		if v == 0 {
			v = 60
		}
		conf.CertsTTL = v
	}
	if v, ok := asInt(patch["certs_renewal_buffer"]); ok {
		if v < 0 {
			return fmt.Errorf("certs_renewal_buffer must be >= 0")
		}
		conf.CertsRenewalBuffer = v
	}
	if v, ok := patch["jobs_profile"].(string); ok {
		profile, err := bucket.SanitizeJobsProfile(v)
		if err != nil {
			return err
		}
		conf.JobsProfile = profile
	}
	if v, ok := patch["timezone"].(string); ok {
		tz := strings.TrimSpace(v)
		if tz == "" {
			tz = bucket.DefaultTimezone
		}
		if _, err := time.LoadLocation(tz); err != nil {
			return fmt.Errorf("timezone: invalid IANA timezone %q", tz)
		}
		conf.Timezone = tz
	}
	return nil
}

func asInt(v any) (int, bool) {
	switch t := v.(type) {
	case float64:
		return int(t), true
	case int:
		return t, true
	case json.Number:
		i, err := t.Int64()
		return int(i), err == nil
	default:
		return 0, false
	}
}

func (s bucketStore) readBucketSettings(id string) (map[string]any, error) {
	path := filepath.Join(s.path(id), "workspace", "bucket.conf")
	data, err := conf.ReadBytes(path)
	if err != nil {
		return nil, err
	}
	raw, err := parseFlatConfMap(path, data)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func (s bucketStore) patchBucketSettings(id string, patch map[string]any) (map[string]any, error) {
	cur, err := s.readBucketSettings(id)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		cur = map[string]any{}
	}
	for k, v := range patch {
		cur[k] = v
	}
	data := []byte(emitFlatConfMap(cur))
	path := filepath.Join(s.path(id), "workspace", "bucket.conf")
	if err := s.replace(path, data, 0o644); err != nil {
		return nil, err
	}
	return s.readBucketSettings(id)
}

func (s bucketStore) jobResourcesPath(id, selector string) (string, error) {
	if selector == "" || selector == "default" {
		return filepath.Join(s.path(id), "workspace", "bucket.jobs.conf"), nil
	}
	sel, err := bucket.SanitizeJobsProfile(selector)
	if err != nil {
		return "", err
	}
	return filepath.Join(s.path(id), "workspace", bucket.JobsProfileFileName(sel)), nil
}

func (s bucketStore) listJobResourceFiles(id string) ([]string, error) {
	if _, err := s.get(id); err != nil {
		return nil, err
	}
	dir := filepath.Join(s.path(id), "workspace")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		name := e.Name()
		if name == "bucket.jobs.conf" || (strings.HasPrefix(name, "bucket.jobs.") && strings.HasSuffix(name, ".conf")) {
			names = append(names, name)
		}
	}
	return names, nil
}

func (s bucketStore) readJobResources(id, selector string) (map[string]any, error) {
	path, err := s.jobResourcesPath(id, selector)
	if err != nil {
		return nil, err
	}
	data, err := conf.ReadBytes(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, nil
		}
		return nil, err
	}
	jobs, err := bucket.ParseBucketJobsConf(path, data)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for job, settings := range jobs {
		m := map[string]any{}
		for k, v := range settings {
			m[k] = v
		}
		out[job] = m
	}
	return out, nil
}

func (s bucketStore) writeJobResources(id, selector string, m map[string]any) error {
	jobs := map[string]map[string]string{}
	for job, raw := range m {
		settings := map[string]string{}
		switch t := raw.(type) {
		case map[string]any:
			for k, v := range t {
				settings[k] = fmt.Sprint(v)
			}
		case map[string]string:
			settings = t
		default:
			return fmt.Errorf("job %s settings must be a map", job)
		}
		jobs[job] = settings
	}
	path, err := s.jobResourcesPath(id, selector)
	if err != nil {
		return err
	}
	return s.replace(path, []byte(emitBucketJobsConf(jobs)), 0o644)
}

func parseFlatConfMap(path string, data []byte) (map[string]any, error) {
	f, err := conf.Parse(path, data)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for _, stmt := range f.Stmts {
		c, ok := stmt.(*conf.Call)
		if !ok {
			return nil, conf.Err(path, stmt.Pos().Line, stmt.Pos().Column, "expected setting calls")
		}
		if c.Name == "port_range" {
			if len(c.Args) != 2 {
				return nil, conf.Err(path, c.NamePos.Line, c.NamePos.Column, "port_range expects two integers, e.g. port_range(30000,39999)")
			}
			minLit, okMin := c.Args[0].Value.(*conf.NumberLit)
			maxLit, okMax := c.Args[1].Value.(*conf.NumberLit)
			if !okMin || !okMax || minLit.IsFloat || maxLit.IsFloat {
				return nil, conf.Err(path, c.NamePos.Line, c.NamePos.Column, "port_range expects two integers, e.g. port_range(30000,39999)")
			}
			out[c.Name] = fmt.Sprintf("%d,%d", minLit.Int, maxLit.Int)
			continue
		}
		if len(c.Args) != 1 {
			return nil, conf.Err(path, c.NamePos.Line, c.NamePos.Column, c.Name+" expects one value")
		}
		switch v := c.Args[0].Value.(type) {
		case *conf.StringLit:
			out[c.Name] = v.Value
		case *conf.NumberLit:
			if v.IsFloat {
				out[c.Name] = v.Float
			} else {
				out[c.Name] = v.Int
			}
		case *conf.BoolLit:
			out[c.Name] = v.Value
		default:
			s, err := conf.AsString(c.Args[0].Value, path)
			if err != nil {
				return nil, err
			}
			out[c.Name] = s
		}
	}
	return out, nil
}

func emitFlatConfMap(m map[string]any) string {
	strMap := map[string]string{}
	for k, v := range m {
		switch t := v.(type) {
		case string:
			strMap[k] = t
		case bool:
			if t {
				strMap[k] = "true"
			} else {
				strMap[k] = "false"
			}
		default:
			strMap[k] = fmt.Sprint(v)
		}
	}
	// Prefer typed emit for known bool/int keys via Parse path — use string form for simplicity
	f := &conf.File{}
	keys := make([]string, 0, len(strMap))
	for k := range strMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := m[k]
		if k == "port_range" {
			s := strMap[k]
			if pr, err := bucket.ParsePortRangeValue(s); err == nil {
				f.Stmts = append(f.Stmts, &conf.Call{
					Name:        "port_range",
					TrailingSem: true,
					Args: []conf.Arg{
						{Value: conf.Int(pr.Min)},
						{Value: conf.Int(pr.Max)},
					},
				})
				continue
			}
		}
		switch t := v.(type) {
		case bool:
			f.Stmts = append(f.Stmts, conf.CallStmtBool(k, t))
		case int:
			f.Stmts = append(f.Stmts, conf.CallStmtInt(k, t))
		case int64:
			f.Stmts = append(f.Stmts, conf.CallStmtInt(k, int(t)))
		default:
			f.Stmts = append(f.Stmts, conf.CallStmt(k, strMap[k]))
		}
	}
	return conf.Emit(f, conf.EmitOptions{})
}

func emitBucketJobsConf(jobs map[string]map[string]string) string {
	f := &conf.File{}
	names := make([]string, 0, len(jobs))
	for n := range jobs {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		b := &conf.Block{Name: "job", ID: name}
		keys := make([]string, 0, len(jobs[name]))
		for k := range jobs[name] {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			b.Body = append(b.Body, conf.CallStmt(k, jobs[name][k]))
		}
		f.Stmts = append(f.Stmts, b)
	}
	return conf.Emit(f, conf.EmitOptions{})
}

func (s bucketStore) patchJobResources(id, selector string, patch map[string]any) (map[string]any, error) {
	cur, err := s.readJobResources(id, selector)
	if err != nil {
		return nil, err
	}
	for job, v := range patch {
		jobMap, _ := cur[job].(map[string]any)
		if jobMap == nil {
			jobMap = map[string]any{}
		}
		if pm, ok := v.(map[string]any); ok {
			for k, val := range pm {
				jobMap[k] = val
			}
			cur[job] = jobMap
		} else {
			cur[job] = v
		}
	}
	if err := s.writeJobResources(id, selector, cur); err != nil {
		return nil, err
	}
	return s.readJobResources(id, selector)
}

func (s bucketStore) readDisabled(id string) (any, error) {
	path := filepath.Join(s.path(id), "workspace", "disabled.conf")
	data, err := conf.ReadBytes(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, nil
		}
		return nil, err
	}
	d, err := workspace.ParseDisabledConf(path, data)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if len(d.Jobs) > 0 {
		jobs := map[string]any{}
		for name, entry := range d.Jobs {
			job := map[string]any{}
			if len(entry.Allocations) > 0 {
				job["allocations"] = entry.Allocations
			}
			jobs[name] = job
		}
		out["jobs"] = jobs
	}
	if len(d.Workers) > 0 {
		out["workers"] = d.Workers
	}
	return out, nil
}

func (s bucketStore) writeDisabled(id string, v any) error {
	d := workspace.DisabledAllocations{
		Jobs: map[string]struct {
			Allocations []string `json:"allocations"`
		}{},
	}
	if m, ok := v.(map[string]any); ok {
		if jobsRaw, ok := m["jobs"].(map[string]any); ok {
			for name, entry := range jobsRaw {
				allocs := []string{}
				if em, ok := entry.(map[string]any); ok {
					if a, ok := em["allocations"].([]any); ok {
						for _, x := range a {
							allocs = append(allocs, fmt.Sprint(x))
						}
					} else if a, ok := em["allocations"].([]string); ok {
						allocs = a
					}
				}
				d.Jobs[name] = struct {
					Allocations []string `json:"allocations"`
				}{Allocations: allocs}
			}
		}
		if wr, ok := m["workers"].([]any); ok {
			for _, x := range wr {
				d.Workers = append(d.Workers, fmt.Sprint(x))
			}
		} else if wr, ok := m["workers"].([]string); ok {
			d.Workers = append(d.Workers, wr...)
		}
	}
	path := filepath.Join(s.path(id), "workspace", "disabled.conf")
	return s.replace(path, []byte(workspace.EmitDisabledConf(d)), 0o644)
}

func (s bucketStore) readRawFile(id, rel string) ([]byte, error) {
	parts, err := authorizeSourceFile(rel)
	if err != nil {
		return nil, err
	}
	return s.readBucketFile(id, parts)
}
