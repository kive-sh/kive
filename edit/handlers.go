// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package edit

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"kive/bucket"
	"kive/conf"
	"kive/data"
	"kive/jobsign"
	"kive/push"
	"kive/server"
	"kive/workspace"
)

// readEditWorkers loads workers.conf. Tests replace it to return a nil slice,
// which ReadWorkersFile does not produce on success.
var readEditWorkers = workspace.ReadWorkersFile

// readSSHUpload reads an uploaded SSH key. The multipart file is already
// buffered, so a real read error is not reachable without replacing this.
var readSSHUpload = io.ReadAll

func (s *Server) handleGetWorkers(w http.ResponseWriter, r *http.Request) {
	workers, err := readEditWorkers()
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if workers == nil {
		workers = []workspace.WorkerRecord{}
	}
	writeJSON(w, 200, workers)
}

func (s *Server) handlePutWorkers(w http.ResponseWriter, r *http.Request) {
	var workers []workspace.WorkerRecord
	if err := readJSON(r, &workers); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	err := s.withLock(func() error {
		return workspace.WriteWorkersFile(workers)
	})
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, workers)
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	ws := workspace.Default()
	names, err := ws.GetJobs()
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	out := make([]map[string]any, 0, len(names))
	for _, name := range names {
		item, err := jobSummary(name)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		out = append(out, item)
	}
	writeJSON(w, 200, out)
}

func jobSummary(name string) (map[string]any, error) {
	ws := workspace.Default()
	m, err := ws.GetJobManifest(name)
	if err != nil {
		return nil, err
	}
	selectors := workspace.PlacementSelectors(name, m)
	sig := "unsigned"
	if _, err := os.Stat(path.Join(workspace.JobFilePath(name), jobsign.SignatureFileName)); err == nil {
		sig = "signed"
	}
	return map[string]any{
		"name":        name,
		"version":     m.Version,
		"description": m.Description,
		"selectors":   selectors,
		"memory_min":  m.Resources.Memory.Min,
		"memory_max":  m.Resources.Memory.Max,
		"cpu_min":     m.Resources.CPU.Min,
		"cpu_max":     m.Resources.CPU.Max,
		"signature":   sig,
	}, nil
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	summary, err := jobSummary(name)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	active := activeJobsProfile()
	profile := active
	if _, ok := r.URL.Query()["profile"]; ok {
		profile, err = resolveJobsProfile(r.URL.Query().Get("profile"))
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
	}
	overrides, err := jobOverrides(name, profile)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	varsDefaults, err := loadJobVarsDefaults(name)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	raw, _ := workspace.LoadJobConfBytes(name)
	summary["overrides"] = overrides
	summary["vars_defaults"] = varsDefaults
	summary["job_conf"] = string(raw)
	summary["profile"] = profile
	summary["active_profile"] = active
	summary["profiles"] = listJobsProfiles()
	workers, _ := workspace.ReadWorkersFile()
	sels, _ := summary["selectors"].([]string)
	summary["matching_hosts"] = matchingHosts(sels, workers)
	writeJSON(w, 200, summary)
}

func matchingHosts(selectors []string, workers []workspace.WorkerRecord) []string {
	var hosts []string
	for _, w := range workers {
		labels := map[string]struct{}{}
		for _, l := range w.Labels {
			labels[l] = struct{}{}
		}
		labels["worker"] = struct{}{}
		ok := true
		for _, sel := range selectors {
			if _, has := labels[sel]; !has {
				ok = false
				break
			}
		}
		if ok {
			hosts = append(hosts, w.Host)
		}
	}
	return hosts
}

func loadJobVarsDefaults(name string) (map[string]string, error) {
	p := path.Join(workspace.JobFilePath(name), workspace.JobVarsFileName)
	raw, err := conf.ReadBytes(p)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]string{}, nil
		}
		return nil, err
	}
	return bucket.ParseVarsConf(p, raw)
}

func jobOverrides(name, profile string) (map[string]string, error) {
	jobs, err := loadBucketJobsMap(profile)
	if err != nil {
		return nil, err
	}
	if jobs[name] == nil {
		return map[string]string{}, nil
	}
	return jobs[name], nil
}

func activeJobsProfile() string {
	kc, err := bucket.GetKiveConf()
	if err != nil {
		return ""
	}
	return kc.JobsProfile
}

func resolveJobsProfile(raw string) (string, error) {
	return bucket.SanitizeJobsProfile(raw)
}

func profileFromJobsFileName(name string) (string, bool) {
	if name == "bucket.jobs.conf" {
		return "", true
	}
	const prefix = "bucket.jobs."
	const suffix = ".conf"
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
		return "", false
	}
	mid := strings.TrimSuffix(strings.TrimPrefix(name, prefix), suffix)
	if mid == "" {
		return "", false
	}
	if _, err := bucket.SanitizeJobsProfile(mid); err != nil {
		return "", false
	}
	return mid, true
}

func listJobsProfiles() []string {
	active := activeJobsProfile()
	seen := map[string]struct{}{active: {}}
	if entries, err := os.ReadDir(bucket.WorkspaceLocation); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if profile, ok := profileFromJobsFileName(e.Name()); ok {
				seen[profile] = struct{}{}
			}
		}
	}
	out := make([]string, 0, len(seen))
	if _, ok := seen[""]; ok {
		out = append(out, "")
		delete(seen, "")
	}
	rest := make([]string, 0, len(seen))
	for p := range seen {
		rest = append(rest, p)
	}
	sort.Strings(rest)
	return append(out, rest...)
}

func loadBucketJobsMap(profile string) (map[string]map[string]string, error) {
	profile, err := resolveJobsProfile(profile)
	if err != nil {
		return nil, err
	}
	name := bucket.JobsProfileFileName(profile)
	p := path.Join(bucket.WorkspaceLocation, name)
	raw, err := conf.ReadBytes(p)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]map[string]string{}, nil
		}
		return nil, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return map[string]map[string]string{}, nil
	}
	return bucket.ParseBucketJobsConf(p, raw)
}

func writeBucketJobsMap(profile string, jobs map[string]map[string]string) error {
	profile, err := resolveJobsProfile(profile)
	if err != nil {
		return err
	}
	name := bucket.JobsProfileFileName(profile)
	p := path.Join(bucket.WorkspaceLocation, name)
	return os.WriteFile(p, []byte(bucket.EmitBucketJobsConf(jobs)), 0o644)
}

func (s *Server) handlePutJob(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := workspace.ValidateJobName(name); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	var body struct {
		Profile *string           `json:"profile"`
		Memory  string            `json:"memory"`
		CPU     string            `json:"cpu"`
		Vars    map[string]string `json:"vars"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	profile := activeJobsProfile()
	if body.Profile != nil {
		p, err := resolveJobsProfile(*body.Profile)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		profile = p
	}
	err := s.withLock(func() error {
		jobs, err := loadBucketJobsMap(profile)
		if err != nil {
			return err
		}
		settings := map[string]string{}
		if body.Memory != "" {
			settings["memory"] = body.Memory
		}
		if body.CPU != "" {
			settings["cpu"] = body.CPU
		}
		for k, v := range body.Vars {
			k = strings.TrimSpace(k)
			if k == "" || k == "memory" || k == "cpu" {
				continue
			}
			settings[k] = v
		}
		jobs[name] = settings
		return writeBucketJobsMap(profile, jobs)
	})
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	q := r.URL.Query()
	q.Set("profile", profile)
	r.URL.RawQuery = q.Encode()
	s.handleGetJob(w, r)
}

func (s *Server) handleDeleteJob(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	err := s.withLock(func() error {
		if err := workspace.RemoveJobDir(name); err != nil {
			return err
		}
		profile := activeJobsProfile()
		jobs, err := loadBucketJobsMap(profile)
		if err != nil {
			return err
		}
		delete(jobs, name)
		return writeBucketJobsMap(profile, jobs)
	})
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]string{"status": "ok"})
}

func (s *Server) handleCloneJob(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Template string `json:"template"`
		Name     string `json:"name"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	err := s.withLock(func() error {
		if err := workspace.CopyJobFromTemplate(body.Template, body.Name); err != nil {
			return err
		}
		return seedJobOverrides(body.Name)
	})
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 201, map[string]string{"name": body.Name})
}

func (s *Server) handleListTemplates(w http.ResponseWriter, r *http.Request) {
	root := bucket.TemplatesLocation
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, 200, []any{})
			return
		}
		writeError(w, 400, err.Error())
		return
	}
	out := make([]map[string]any, 0)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if err := workspace.ValidateJobName(name); err != nil {
			continue
		}
		item := map[string]any{"name": name}
		tplDir := path.Join(root, name)
		raw, err := workspace.LoadJobConfBytesAt(tplDir, name)
		if err == nil {
			if m, err := workspace.ParseJobConf(path.Join(tplDir, workspace.JobConfName), raw); err == nil {
				item["version"] = m.Version
				item["description"] = m.Description
			}
		}
		out = append(out, item)
	}
	writeJSON(w, 200, out)
}

func seedJobOverrides(name string) error {
	profile := activeJobsProfile()
	jobs, err := loadBucketJobsMap(profile)
	if err != nil {
		return err
	}
	if _, ok := jobs[name]; ok {
		return nil
	}
	settings := map[string]string{}
	if m, err := workspace.Default().GetJobManifest(name); err == nil {
		if m.Resources.Memory.Min != "" {
			settings["memory"] = m.Resources.Memory.Min
		}
		if m.Resources.CPU.Min != "" {
			settings["cpu"] = m.Resources.CPU.Min
		}
	}
	jobs[name] = settings
	return writeBucketJobsMap(profile, jobs)
}

func (s *Server) handleGetBucketConf(w http.ResponseWriter, r *http.Request) {
	raw, err := loadBucketConfRawMap()
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	kvDays := raw["kv_retain_days"]
	vars := map[string]string{}
	for k, v := range raw {
		if k == "kv_retain_days" {
			continue
		}
		vars[k] = v
	}
	writeJSON(w, 200, map[string]any{"kv_retain_days": kvDays, "vars": vars})
}

func loadBucketConfRawMap() (map[string]string, error) {
	p := bucket.ConfPath()
	raw, err := conf.ReadBytes(p)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]string{}, nil
		}
		return nil, err
	}
	f, err := conf.Parse(p, raw)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, stmt := range f.Stmts {
		c, ok := stmt.(*conf.Call)
		if !ok {
			continue
		}
		if len(c.Args) != 1 {
			continue
		}
		s, err := conf.AsString(c.Args[0].Value, p)
		if err != nil {
			switch v := c.Args[0].Value.(type) {
			case *conf.NumberLit:
				s = v.Text
			case *conf.BoolLit:
				if v.Value {
					s = "true"
				} else {
					s = "false"
				}
			default:
				continue
			}
		}
		out[c.Name] = s
	}
	return out, nil
}

func (s *Server) handlePutBucketConf(w http.ResponseWriter, r *http.Request) {
	var body struct {
		KVRetainDays string            `json:"kv_retain_days"`
		Vars         map[string]string `json:"vars"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	err := s.withLock(func() error {
		raw := map[string]string{}
		if strings.TrimSpace(body.KVRetainDays) != "" {
			raw["kv_retain_days"] = strings.TrimSpace(body.KVRetainDays)
		}
		for k, v := range body.Vars {
			k = strings.TrimSpace(k)
			if k == "" {
				continue
			}
			raw[k] = v
		}
		return os.WriteFile(bucket.ConfPath(), []byte(bucket.EmitBucketConfRaw(raw)), 0o644)
	})
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	s.handleGetBucketConf(w, r)
}

func (s *Server) handleGetKiveConf(w http.ResponseWriter, r *http.Request) {
	kc, err := bucket.GetKiveConf()
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, kc)
}

func (s *Server) handlePutKiveConf(w http.ResponseWriter, r *http.Request) {
	var kc bucket.KiveConf
	if err := readJSON(r, &kc); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	err := s.withLock(func() error {
		return bucket.ReplaceKiveConf(&kc)
	})
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, kc)
}

func (s *Server) handleGetPushConf(w http.ResponseWriter, r *http.Request) {
	cfg, present, err := push.LoadConfigOptional()
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"present":   present,
		"server":    cfg.ServerURL,
		"bucket_id": cfg.BucketID,
	})
}

func (s *Server) handlePutPushConf(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Server   string `json:"server"`
		BucketID string `json:"bucket_id"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if body.BucketID == "" {
		if id, err := localBucketID(); err == nil {
			body.BucketID = id
		}
	}
	err := s.withLock(func() error {
		return push.WriteConfig(push.Config{ServerURL: body.Server, BucketID: body.BucketID})
	})
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	s.handleGetPushConf(w, r)
}

func localBucketID() (string, error) {
	db, err := data.OpenDatabase(true)
	if err != nil {
		return "", err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	return data.GetBucketID(tx)
}

func threeStateWebhook(present bool, entries []bucket.WebhookEntry) string {
	if !present {
		return "unset"
	}
	if len(entries) == 0 {
		return "off"
	}
	return "on"
}

func webhookEntryJSON(e bucket.WebhookEntry) map[string]any {
	timeout := ""
	if e.Timeout > 0 {
		timeout = e.Timeout.String()
	}
	return map[string]any{
		"url":     e.URL,
		"timeout": timeout,
		"retry":   e.Retry,
		"events":  bucket.WebhookEventNames(e.EffectiveEvents()),
	}
}

func (s *Server) handleGetWebhook(w http.ResponseWriter, r *http.Request) {
	cfg, present, err := bucket.LoadWebhookConfOptional()
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	entries := make([]map[string]any, 0, len(cfg.Entries))
	for _, e := range cfg.Entries {
		entries = append(entries, webhookEntryJSON(e))
	}
	writeJSON(w, 200, map[string]any{
		"state":   threeStateWebhook(present, cfg.Entries),
		"entries": entries,
	})
}

func (s *Server) handlePutWebhook(w http.ResponseWriter, r *http.Request) {
	var body struct {
		State   string `json:"state"`
		URL     string `json:"url"`
		Entries []struct {
			URL     string   `json:"url"`
			Timeout string   `json:"timeout"`
			Retry   int      `json:"retry"`
			Events  []string `json:"events"`
		} `json:"entries"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	err := s.withLock(func() error {
		switch body.State {
		case "unset":
			return bucket.RemoveWebhookConf()
		case "off":
			return bucket.WriteWebhookConf(bucket.WebhookConf{})
		default:
			entries := make([]bucket.WebhookEntry, 0, len(body.Entries))
			if len(body.Entries) == 0 && strings.TrimSpace(body.URL) != "" {
				entries = append(entries, bucket.WebhookEntry{URL: strings.TrimSpace(body.URL)})
			}
			for _, raw := range body.Entries {
				e := bucket.WebhookEntry{URL: strings.TrimSpace(raw.URL), Retry: raw.Retry}
				if t := strings.TrimSpace(raw.Timeout); t != "" {
					d, err := time.ParseDuration(t)
					if err != nil {
						return fmt.Errorf("timeout: %w", err)
					}
					e.Timeout = d
				}
				if len(raw.Events) > 0 {
					bits, err := bucket.ParseWebhookEventNames(raw.Events)
					if err != nil {
						return err
					}
					e.Events = bits
				}
				entries = append(entries, e)
			}
			return bucket.WriteWebhookConf(bucket.WebhookConf{Entries: entries})
		}
	})
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	s.handleGetWebhook(w, r)
}

func (s *Server) handleDeleteWebhook(w http.ResponseWriter, r *http.Request) {
	err := s.withLock(bucket.RemoveWebhookConf)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]string{"state": "unset"})
}

func (s *Server) handleGetObserve(w http.ResponseWriter, r *http.Request) {
	cfg, present, err := bucket.LoadObserveConfOptional()
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	state := "unset"
	if present {
		if (!cfg.HasClickHouseDSN || cfg.ClickHouseDSN == "") && (!cfg.HasPrometheusURL || cfg.PrometheusURL == "") {
			state = "off"
		} else {
			state = "on"
		}
	}
	writeJSON(w, 200, map[string]any{
		"state":           state,
		"clickhouse_dsn":  cfg.ClickHouseDSN,
		"prometheus_url":  cfg.PrometheusURL,
		"tls_skip_verify": cfg.PrometheusTLSSkipVerify,
	})
}

func (s *Server) handlePutObserve(w http.ResponseWriter, r *http.Request) {
	var body struct {
		State         string `json:"state"`
		ClickHouseDSN string `json:"clickhouse_dsn"`
		PrometheusURL string `json:"prometheus_url"`
		TLSSkipVerify bool   `json:"tls_skip_verify"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	err := s.withLock(func() error {
		switch body.State {
		case "unset":
			return bucket.RemoveObserveConf()
		case "off":
			return bucket.WriteObserveConf(bucket.ObserveConf{
				HasClickHouseDSN: true, ClickHouseDSN: "",
				HasPrometheusURL: true, PrometheusURL: "",
			})
		default:
			cfg := bucket.ObserveConf{
				HasClickHouseDSN:        true,
				ClickHouseDSN:           body.ClickHouseDSN,
				HasPrometheusURL:        true,
				PrometheusURL:           body.PrometheusURL,
				HasPrometheusTLSSkip:    true,
				PrometheusTLSSkipVerify: body.TLSSkipVerify,
			}
			return bucket.WriteObserveConf(cfg)
		}
	})
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	s.handleGetObserve(w, r)
}

func (s *Server) handleDeleteObserve(w http.ResponseWriter, r *http.Request) {
	err := s.withLock(bucket.RemoveObserveConf)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]string{"state": "unset"})
}

func (s *Server) handleGetPromotion(w http.ResponseWriter, r *http.Request) {
	raw, err := os.ReadFile(bucket.PromotionConfPath())
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, 200, map[string]any{"state": "unset"})
			return
		}
		writeError(w, 400, err.Error())
		return
	}
	cfg, err := server.ParsePromotionConf(bucket.PromotionConfPath(), raw)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	state := "on"
	if !cfg.Enabled {
		state = "off"
	}
	writeJSON(w, 200, map[string]any{
		"state":            state,
		"enabled":          cfg.Enabled,
		"source_bucket_id": cfg.SourceBucketID,
		"soak":             cfg.Soak,
		"soak_unit":        cfg.SoakUnit,
		"selection":        cfg.Selection,
		"step_delay":       cfg.StepDelay,
		"step_delay_unit":  cfg.StepDelayUnit,
	})
}

func (s *Server) handlePutPromotion(w http.ResponseWriter, r *http.Request) {
	var body struct {
		State          string `json:"state"`
		Enabled        bool   `json:"enabled"`
		SourceBucketID string `json:"source_bucket_id"`
		Soak           int    `json:"soak"`
		SoakUnit       string `json:"soak_unit"`
		Selection      string `json:"selection"`
		StepDelay      int    `json:"step_delay"`
		StepDelayUnit  string `json:"step_delay_unit"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	err := s.withLock(func() error {
		if body.State == "unset" {
			err := os.Remove(bucket.PromotionConfPath())
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			return nil
		}
		cfg := server.BucketPromotionConfig{
			Enabled:        body.State != "off" && body.Enabled,
			SourceBucketID: body.SourceBucketID,
			Soak:           body.Soak,
			SoakUnit:       body.SoakUnit,
			Selection:      body.Selection,
			StepDelay:      body.StepDelay,
			StepDelayUnit:  body.StepDelayUnit,
		}
		if body.State == "off" {
			cfg.Enabled = false
		}
		if cfg.SoakUnit == "" {
			cfg.SoakUnit = server.PromotionSoakUnitHours
		}
		if cfg.Selection == "" {
			cfg.Selection = server.PromotionSelectionLatest
		}
		return os.WriteFile(bucket.PromotionConfPath(), []byte(server.EmitPromotionConf(cfg)), 0o644)
	})
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	s.handleGetPromotion(w, r)
}

func (s *Server) handleDeletePromotion(w http.ResponseWriter, r *http.Request) {
	err := s.withLock(func() error {
		err := os.Remove(bucket.PromotionConfPath())
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	})
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]string{"state": "unset"})
}

func (s *Server) handleGetDisabled(w http.ResponseWriter, r *http.Request) {
	d, err := workspace.Default().GetDisabled()
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, d)
}

func (s *Server) handlePutDisabled(w http.ResponseWriter, r *http.Request) {
	var d workspace.DisabledAllocations
	if err := readJSON(r, &d); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	err := s.withLock(func() error {
		if len(d.Jobs) == 0 && len(d.Workers) == 0 {
			return workspace.RemoveDisabledConf()
		}
		return workspace.WriteDisabledConf(d)
	})
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, d)
}

func (s *Server) handlePutSSHKey(w http.ResponseWriter, r *http.Request) {
	kc, err := bucket.GetKiveConf()
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	name := kc.SSHKeyFile
	if name == "" {
		name = "worker.key"
	}
	if err := r.ParseMultipartForm(1 << 20); err == nil {
		file, _, err := r.FormFile("file")
		if err != nil {
			writeError(w, 400, "file is required")
			return
		}
		defer func() { _ = file.Close() }()
		data, err := readSSHUpload(file)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		err = s.withLock(func() error {
			return os.WriteFile(filepath.Join(bucket.SecretLocation, name), data, 0o600)
		})
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"configured": true, "filename": name})
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	err = s.withLock(func() error {
		return os.WriteFile(filepath.Join(bucket.SecretLocation, name), body, 0o600)
	})
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"configured": true, "filename": name})
}
