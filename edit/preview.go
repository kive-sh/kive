// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package edit

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"kive/bucket"
	"kive/push"
	"kive/server"
	"kive/workspace"
)

func (s *Server) handlePreview(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	kind, _ := body["kind"].(string)
	pathName, content, err := emitPreview(kind, body)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"path": pathName, "content": content})
}

func emitPreview(kind string, body map[string]any) (string, string, error) {
	switch kind {
	case "workers":
		workers := decodeWorkers(body["workers"])
		return "workspace/workers.conf", workspace.EmitWorkersConf(workers), nil
	case "bucket":
		raw := map[string]string{}
		if v, ok := body["kv_retain_days"].(string); ok && v != "" {
			raw["kv_retain_days"] = v
		}
		if vars, ok := body["vars"].(map[string]any); ok {
			for k, v := range vars {
				raw[k] = stringify(v)
			}
		}
		return "workspace/bucket.conf", bucket.EmitBucketConfRaw(raw), nil
	case "kive":
		kc := decodeKive(body)
		return "kive.conf", bucket.EmitKiveConf(kc), nil
	case "push":
		cfg := push.Config{
			ServerURL: stringify(body["server"]),
			BucketID:  stringify(body["bucket_id"]),
		}
		return "push.conf", push.EmitPushConf(cfg), nil
	case "webhook":
		entries := decodeWebhookEntries(body["entries"])
		if len(entries) == 0 {
			if u := stringify(body["url"]); u != "" {
				entries = []bucket.WebhookEntry{{URL: u}}
			}
		}
		return "webhook.conf", bucket.EmitWebhookConf(bucket.WebhookConf{Entries: entries}), nil
	case "observe":
		cfg := bucket.ObserveConf{
			HasClickHouseDSN:        true,
			ClickHouseDSN:           stringify(body["clickhouse_dsn"]),
			HasPrometheusURL:        true,
			PrometheusURL:           stringify(body["prometheus_url"]),
			HasPrometheusTLSSkip:    true,
			PrometheusTLSSkipVerify: body["tls_skip_verify"] == true,
		}
		return "observe.conf", bucket.EmitObserveConf(cfg), nil
	case "promotion":
		cfg := server.BucketPromotionConfig{
			Enabled:        body["enabled"] == true,
			SourceBucketID: stringify(body["source_bucket_id"]),
			Soak:           intFrom(body["soak"]),
			SoakUnit:       stringify(body["soak_unit"]),
			Selection:      stringify(body["selection"]),
		}
		if cfg.SoakUnit == "" {
			cfg.SoakUnit = server.PromotionSoakUnitHours
		}
		if cfg.Selection == "" {
			cfg.Selection = server.PromotionSelectionLatest
		}
		return "promotion.conf", server.EmitPromotionConf(cfg), nil
	case "bucket_jobs":
		profile := activeJobsProfile()
		jobs, err := loadBucketJobsMap(profile)
		if err != nil {
			return "", "", err
		}
		fname := bucket.JobsProfileFileName(profile)
		return path.Join("workspace", fname), bucket.EmitBucketJobsConf(jobs), nil
	case "job":
		name := stringify(body["name"])
		if name == "" {
			return "", "", fmt.Errorf("job name is required")
		}
		profile := activeJobsProfile()
		if _, ok := body["profile"]; ok {
			p, err := resolveJobsProfile(stringify(body["profile"]))
			if err != nil {
				return "", "", err
			}
			profile = p
		}
		settings := map[string]string{}
		if v := stringify(body["memory"]); v != "" {
			settings["memory"] = v
		}
		if v := stringify(body["cpu"]); v != "" {
			settings["cpu"] = v
		}
		if vars, ok := body["vars"].(map[string]any); ok {
			for k, v := range vars {
				settings[k] = stringify(v)
			}
		}
		fname := bucket.JobsProfileFileName(profile)
		content := bucket.EmitBucketJobsConf(map[string]map[string]string{name: settings})
		return path.Join("workspace", fname) + " · job " + name, content, nil
	case "disabled":
		d := decodeDisabled(body)
		return "workspace/disabled.conf", workspace.EmitDisabledConf(d), nil
	default:
		return "", "", fmt.Errorf("unknown preview kind %q", kind)
	}
}

func decodeDisabled(body map[string]any) workspace.DisabledAllocations {
	d := workspace.DisabledAllocations{
		Jobs: map[string]struct {
			Allocations []string `json:"allocations"`
		}{},
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return d
	}
	_ = json.Unmarshal(raw, &d)
	if d.Jobs == nil {
		d.Jobs = map[string]struct {
			Allocations []string `json:"allocations"`
		}{}
	}
	return d
}

func decodeWorkers(v any) []workspace.WorkerRecord {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out []workspace.WorkerRecord
	_ = json.Unmarshal(raw, &out)
	return out
}

func decodeWebhookEntries(v any) []bucket.WebhookEntry {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]bucket.WebhookEntry, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		e := bucket.WebhookEntry{URL: stringify(m["url"]), Retry: intFrom(m["retry"])}
		if t := strings.TrimSpace(stringify(m["timeout"])); t != "" {
			if d, err := time.ParseDuration(t); err == nil {
				e.Timeout = d
			}
		}
		if ev, ok := m["events"].([]any); ok {
			names := make([]string, 0, len(ev))
			for _, x := range ev {
				names = append(names, stringify(x))
			}
			if bits, err := bucket.ParseWebhookEventNames(names); err == nil {
				e.Events = bits
			}
		}
		out = append(out, e)
	}
	return out
}

func decodeKive(body map[string]any) bucket.KiveConf {
	raw, err := json.Marshal(body)
	if err != nil {
		return bucket.KiveConf{}
	}
	var kc bucket.KiveConf
	_ = json.Unmarshal(raw, &kc)
	return kc
}

func stringify(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		if t == float64(int(t)) {
			return strconv.Itoa(int(t))
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		if t {
			return "true"
		}
		return "false"
	case nil:
		return ""
	default:
		b, _ := json.Marshal(t)
		return string(b)
	}
}

func intFrom(v any) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	default:
		return 0
	}
}

func (s *Server) handleReview(w http.ResponseWriter, r *http.Request) {
	files := []map[string]any{}
	add := func(rel, badge string) {
		p := filepath.Join(bucket.Location, rel)
		raw, err := os.ReadFile(p)
		if err != nil {
			if os.IsNotExist(err) {
				files = append(files, map[string]any{"path": rel, "content": "", "missing": true, "badge": badge})
				return
			}
			return
		}
		files = append(files, map[string]any{"path": rel, "content": string(raw), "badge": badge})
	}
	add("kive.conf", "")
	add("push.conf", "local-only")
	add("webhook.conf", "push-installed")
	add("observe.conf", "push-installed")
	add("promotion.conf", "push-installed")
	add("workspace/workers.conf", "")
	add("workspace/bucket.conf", "")
	add("workspace/apps.conf", "")
	kc, _ := bucket.GetKiveConf()
	add(path.Join("workspace", bucket.JobsProfileFileName(kc.JobsProfile)), "")
	add("workspace/disabled.conf", "")

	jobs, _ := workspace.Default().GetJobs()
	var templates []string
	if entries, err := os.ReadDir(bucket.TemplatesLocation); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				templates = append(templates, e.Name())
			}
		}
	}

	resp := map[string]any{
		"files":     files,
		"jobs":      jobs,
		"templates": templates,
	}
	if _, err := os.Stat(filepath.Join(bucket.Location, ".git")); err == nil {
		cmd := exec.Command("git", "-C", bucket.Location, "diff", "--",
			"kive.conf", "push.conf", "webhook.conf", "observe.conf", "promotion.conf",
			"workspace/workers.conf", "workspace/bucket.conf", "workspace/apps.conf", "workspace/bucket.jobs.conf",
			"workspace/disabled.conf")
		out, _ := cmd.CombinedOutput()
		resp["git_diff"] = string(out)
	}
	writeJSON(w, 200, resp)
}
