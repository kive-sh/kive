// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"kive/bucket"
	"kive/buildinfo"
	"kive/cat"
	"kive/certs"
	"kive/data"
	"kive/kv"
	"kive/livecat"
	"kive/sourcerevision"
	"kive/store"
	"kive/workspace"
)

func (s bucketStore) withDB(id string, fn func(tx store.Tx) error) error {
	db, err := data.OpenBucketStoreAt(s.path(id), true)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin(context.Background())
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s bucketStore) withLiveDB(id string, fn func(tx store.Tx) error) error {
	return bucket.WithLocation(s.path(id), func() error {
		return s.withDB(id, fn)
	})
}

// infoSchemaVersion reads the schema version inside infoJSON. Tests replace
// it because a database that fails this read also fails to open.
var infoSchemaVersion = data.SchemaVersion

func (s bucketStore) infoJSON(id string) (map[string]any, error) {
	out := map[string]any{"kive_build": buildinfo.Hash()}
	err := s.withLiveDB(id, func(tx store.Tx) error {
		bucketID, err := data.GetBucketID(tx)
		if err != nil {
			return err
		}
		generation, err := data.GetBucketGeneration(tx)
		if err != nil {
			return err
		}
		workers, jobs, allocs, err := livecat.Counts(tx)
		if err != nil {
			return err
		}
		depAll, err := data.CountAllocations(tx, false)
		if err != nil {
			return err
		}
		out["bucket_id"] = bucketID
		schemaVersion, err := infoSchemaVersion(tx)
		if err != nil {
			return err
		}
		out["schema_version"] = schemaVersion
		out["schema_expected"] = data.LatestSchemaVersion
		out["schema_incompatible"] = schemaVersion != data.LatestSchemaVersion
		out["generation"] = generation
		out["workers"] = workers
		out["jobs"] = jobs
		out["allocations"] = allocs
		out["deployments"] = depAll
		if meta, err := data.GetBundleMeta(tx); err == nil {
			out["initialized_by"] = meta.InitGitHash
			out["content_built_by"] = meta.BuildGitHash
			out["bundle_version"] = meta.BundleVersion
		}
		if ts, err := data.GetBucketTimestamps(tx); err == nil {
			if ts.CreatedAt != "" {
				out["created_at"] = ts.CreatedAt
			}
			if ts.InitializedAt != "" {
				out["initialized_at"] = ts.InitializedAt
			}
		}
		return nil
	})
	return out, err
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (s bucketStore) catWorkers(id string, q, labels, zone string) (any, error) {
	rows := make([]map[string]any, 0)
	err := s.withLiveDB(id, func(tx store.Tx) error {
		workers, err := livecat.ProjectWorkers(tx)
		if err != nil {
			return err
		}
		workers = livecat.FilterWorkers(workers, q, splitCSV(labels), zone)
		rows = livecat.WorkerAPIMaps(workers)
		return nil
	})
	return rows, err
}

func (s bucketStore) catWorkerByIP(id, workerIP string) (map[string]any, error) {
	workerIP = strings.TrimSpace(workerIP)
	if workerIP == "" {
		return nil, fmt.Errorf("worker not found")
	}
	rows, err := s.catWorkers(id, "", "", "")
	if err != nil {
		return nil, err
	}
	list, _ := rows.([]map[string]any)
	for _, row := range list {
		if ip, _ := row["worker_ip"].(string); ip == workerIP {
			return row, nil
		}
	}
	return nil, fmt.Errorf("worker not found")
}

func (s bucketStore) catJobs(id, q string) (any, error) {
	rows := make([]map[string]any, 0)
	err := s.withLiveDB(id, func(tx store.Tx) error {
		jobs, err := livecat.ProjectJobs(tx)
		if err != nil {
			return err
		}
		q = strings.ToLower(q)
		filtered := make([]livecat.Job, 0, len(jobs))
		for _, j := range jobs {
			if q != "" && !strings.Contains(strings.ToLower(j.Name+" "+j.JobID+" "+j.Version+" "+strings.Join(j.Selectors, ",")), q) {
				continue
			}
			filtered = append(filtered, j)
		}
		rows = livecat.JobAPIMaps(filtered)
		return nil
	})
	return rows, err
}

func (s bucketStore) catAllocations(id string, jobsCSV, workersCSV, q string, active, disabled, removed bool) (any, error) {
	rows := make([]map[string]any, 0)
	err := s.withLiveDB(id, func(tx store.Tx) error {
		allocs, err := livecat.ListAllocations(tx)
		if err != nil {
			return err
		}
		jobFilter := toSet(splitCSV(jobsCSV))
		workerFilter := toSet(splitCSV(workersCSV))
		q = strings.ToLower(q)
		filtered := make([]livecat.Allocation, 0, len(allocs))
		for _, a := range allocs {
			if len(jobFilter) > 0 && !jobFilter[a.Job] {
				continue
			}
			if len(workerFilter) > 0 && !workerFilter[a.WorkerIP] {
				continue
			}
			if active && (a.Removed != 0 || a.Disabled != 0) {
				continue
			}
			if disabled && a.Disabled == 0 {
				continue
			}
			if removed && a.Removed == 0 {
				continue
			}
			if q != "" {
				hay := strings.ToLower(a.AllocID + " " + a.Job + " " + a.WorkerIP + " " + a.Zone)
				if !strings.Contains(hay, q) {
					continue
				}
			}
			filtered = append(filtered, a)
		}
		rows = livecat.AllocationAPIMaps(filtered)
		return nil
	})
	return rows, err
}

func (s bucketStore) catDeployments(id string, jobsCSV, workersCSV, q string, activeOnly bool) (any, error) {
	rows := make([]map[string]any, 0)
	err := s.withLiveDB(id, func(tx store.Tx) error {
		recs, err := data.ListCatalogDeployments(tx)
		if err != nil {
			return err
		}
		jobFilter := toSet(splitCSV(jobsCSV))
		workerFilter := toSet(splitCSV(workersCSV))
		q = strings.ToLower(q)
		for _, rec := range recs {
			if len(jobFilter) > 0 && !jobFilter[rec.Job] {
				continue
			}
			if len(workerFilter) > 0 && !workerFilter[rec.WorkerIP] {
				continue
			}
			if activeOnly && (rec.Removed != 0 || rec.Disabled != 0) {
				continue
			}
			rollout := cat.RolloutStatus(rec.Disabled, rec.Removed, rec.PendingHash, rec.AppliedHash, rec.AppliedVersion, rec.Version)
			curVer := cat.DisplayVersion(rec.AppliedVersion)
			newVer := cat.DisplayVersion(rec.Version)
			if q != "" {
				hay := strings.ToLower(fmt.Sprintf("%s %s %s %s %s %s %s %s",
					rec.Job, rec.WorkerIP, rec.AllocID, rollout, rec.PendingHash, rec.AppliedHash, curVer, newVer))
				if !strings.Contains(hay, q) {
					continue
				}
			}
			rows = append(rows, map[string]any{
				"job":             rec.Job,
				"worker_ip":       rec.WorkerIP,
				"allocation_id":   rec.AllocID,
				"rollout":         rollout,
				"pending_hash":    rec.PendingHash,
				"applied_hash":    rec.AppliedHash,
				"applied_version": curVer,
				"version":         newVer,
				"disabled":        rec.Disabled != 0,
				"removed":         rec.Removed != 0,
			})
		}
		return nil
	})
	return rows, err
}

func (s bucketStore) catDeployHistory(id string, jobsCSV string, limit int) (any, error) {
	var entries []data.DeployHistoryEntry
	err := s.withDB(id, func(tx store.Tx) error {
		var listErr error
		entries, listErr = data.ListDeployHistory(tx, limit, splitCSV(jobsCSV))
		return listErr
	})
	if err != nil {
		return nil, err
	}
	entries = nilDeployHistory(entries)
	enrichDeployHistoryLabels(s.path(id), entries)
	return entries, nil
}

// enrichDeployHistoryLabels fills SourceRevisionLabel from retained source revisions.
func enrichDeployHistoryLabels(bucketDir string, entries []data.DeployHistoryEntry) {
	state, err := loadSourceRevisionState(bucketDir)
	if err != nil {
		return
	}
	labels := sourcerevision.LabelMap(state)
	if len(labels) == 0 {
		return
	}
	for i := range entries {
		if label := labels[entries[i].SourceRevision]; label != "" {
			entries[i].SourceRevisionLabel = label
		}
	}
}

func (s bucketStore) catHooks(id string) (any, error) {
	rows := make([]map[string]any, 0)
	err := s.withLiveDB(id, func(tx store.Tx) error {
		hooks, err := livecat.ProjectHooks(tx)
		if err != nil {
			return err
		}
		rows = livecat.HookAPIMaps(hooks)
		return nil
	})
	return rows, err
}

func (s bucketStore) catPorts(id string, listeners bool) (any, error) {
	rows := make([]map[string]any, 0)
	err := s.withLiveDB(id, func(tx store.Tx) error {
		portRows, err := tx.ListPorts()
		if err != nil {
			return err
		}
		type portRow struct {
			job, name, protocol, exposure string
			port                          int
		}
		ports := make([]portRow, 0, len(portRows))
		for _, jp := range portRows {
			job, err := tx.LookupNaturalKey(data.PublicIDKindJob, jp.JobID)
			if err != nil {
				return err
			}
			if job == "" {
				continue
			}
			protocol := jp.Protocol
			if protocol == "" {
				protocol = "tcp"
			}
			exposure := jp.Exposure
			if exposure == "" {
				exposure = "cluster"
			}
			ports = append(ports, portRow{
				job: job, name: jp.Name, port: jp.Port, protocol: protocol, exposure: exposure,
			})
		}
		sort.Slice(ports, func(i, j int) bool {
			if ports[i].job != ports[j].job {
				return ports[i].job < ports[j].job
			}
			return ports[i].name < ports[j].name
		})
		if !listeners {
			for _, r := range ports {
				rows = append(rows, map[string]any{
					"job":      r.job,
					"name":     r.name,
					"port":     r.port,
					"protocol": r.protocol,
					"exposure": r.exposure,
				})
			}
			return nil
		}
		allocs, err := livecat.ListAllocations(tx)
		if err != nil {
			return err
		}
		for _, a := range allocs {
			for _, r := range ports {
				if r.job != a.Job {
					continue
				}
				rows = append(rows, map[string]any{
					"allocation_id": a.AllocID,
					"worker_ip":     a.WorkerIP,
					"job":           a.Job,
					"name":          r.name,
					"port":          r.port,
					"protocol":      r.protocol,
					"exposure":      r.exposure,
					"endpoint":      fmt.Sprintf("%s:%d", a.WorkerIP, r.port),
				})
			}
		}
		return nil
	})
	return rows, err
}

// nilDeployHistory turns a missing-table nil slice into an empty list.
// ListDeployHistory returns a non-nil slice whenever the table exists.
func nilDeployHistory(entries []data.DeployHistoryEntry) []data.DeployHistoryEntry {
	if entries == nil {
		return []data.DeployHistoryEntry{}
	}
	return entries
}

// redactCatalogKVDisplay hides values that still carry the encrypted prefix.
// The catalog SQL already rewrites that prefix, so the branch is not reached
// from a real query result.
func redactCatalogKVDisplay(display string) string {
	if kv.IsEncryptedValue(display) {
		return "[encrypted]"
	}
	return display
}

func (s bucketStore) catKV(id string) (any, error) {
	rows := make([]map[string]any, 0)
	err := s.withDB(id, func(tx store.Tx) error {
		kvRows, err := tx.ListCatalogKV(store.CatalogKVFilter{})
		if err != nil {
			return err
		}
		for _, row := range kvRows {
			display := row.Value
			if strings.HasPrefix(row.Key, "certs/") {
				if i := strings.IndexByte(display, '\n'); i >= 0 {
					display = display[:i]
				}
			}
			display = redactCatalogKVDisplay(display)
			rows = append(rows, map[string]any{
				"namespace":    row.Namespace,
				"key":          row.Key,
				"value":        display,
				"version":      strconv.Itoa(row.Version),
				"ttl":          row.TTL,
				"created_date": strconv.FormatInt(row.CreatedDate, 10),
				"deleted":      row.Deleted != 0,
			})
		}
		return nil
	})
	return rows, err
}

func (s bucketStore) catKVGet(id, namespace, key string, reveal bool) (any, error) {
	var out map[string]any
	// Decrypt uses secrets/kv.key via bucket.SecretLocation; pin Location to this
	// bucket root (server cwd is the multi-bucket --root, not the bucket itself).
	err := bucket.WithLocation(s.path(id), func() error {
		return s.withDB(id, func(tx store.Tx) error {
			row, ok, err := tx.GetLatestKV(namespace, key)
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("key not found")
			}
			value := row.Value
			encrypted := kv.IsEncryptedValue(value)
			display := value
			if encrypted {
				if !reveal {
					display = "[encrypted]"
				} else {
					plain, err := kv.DecryptStoredValue(value)
					if err != nil {
						return fmt.Errorf("decrypt %s/%s: %w", namespace, key, err)
					}
					display = plain
				}
			}
			out = map[string]any{
				"namespace":    namespace,
				"key":          key,
				"value":        display,
				"version":      row.Version,
				"ttl":          row.TTL,
				"created_date": strconv.FormatInt(row.CreatedDate, 10),
				"deleted":      row.Deleted != 0,
				"encrypted":    encrypted,
				"revealed":     reveal && encrypted,
			}
			return nil
		})
	})
	return out, err
}

func (s bucketStore) catCerts(id string) (any, error) {
	rows := make([]map[string]any, 0)
	// ListCertMetrics reads secrets/ca.crt and certs settings via bucket.Location.
	err := bucket.WithLocation(s.path(id), func() error {
		return s.withDB(id, func(tx store.Tx) error {
			entries, err := certs.ListCertMetrics(tx, nil, nil)
			if err != nil {
				return err
			}
			for _, e := range entries {
				rows = append(rows, map[string]any{
					"scope":           e.Scope,
					"job":             e.Job,
					"worker":          e.WorkerIP,
					"cert":            e.CertName,
					"common_name":     e.CommonName,
					"not_after":       e.NotAfter.UTC().Format("2006-01-02 15:04:05 UTC"),
					"days_left":       e.DaysLeft,
					"days_to_renewal": e.DaysToRenewal,
					"status":          e.Status,
				})
			}
			return nil
		})
	})
	return rows, err
}

func toSet(ss []string) map[string]bool {
	m := map[string]bool{}
	for _, s := range ss {
		m[s] = true
	}
	return m
}

type templateInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

func (s bucketStore) listTemplates(id string) ([]templateInfo, error) {
	if _, err := s.get(id); err != nil {
		return nil, err
	}
	dir := filepath.Join(s.path(id), "templates")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []templateInfo{}, nil
		}
		return nil, err
	}
	out := make([]templateInfo, 0)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		out = append(out, templateInfo{
			Name:        name,
			Description: readTemplateDescription(filepath.Join(dir, name), name),
		})
	}
	return out, nil
}

func readTemplateDescription(templateDir, templateName string) string {
	data, err := workspace.LoadJobConfBytesAt(templateDir, templateName)
	if err != nil {
		return ""
	}
	m, err := workspace.ParseJobConf(filepath.Join(templateDir, workspace.JobConfName), data)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(m.Description)
}

func (s bucketStore) catPrometheus(id string) (any, error) {
	rows := make([]map[string]any, 0)
	err := bucket.WithLocation(s.path(id), func() error {
		return s.withDB(id, func(tx store.Tx) error {
			summaries, err := data.ListPrometheusJobSummaries(tx, nil)
			if err != nil {
				return err
			}
			for _, summary := range summaries {
				rows = append(rows, map[string]any{
					"job":        summary.Job,
					"scrape":     summary.Scrape,
					"alerts":     summary.Alerts,
					"runbooks":   summary.Runbooks,
					"dashboards": summary.Dashboards,
				})
			}
			return nil
		})
	})
	return rows, err
}

// resolvePrometheusConsoleBaseURL returns scheme://ip:port for the prometheus
// server job UI, or "" when the job is missing or not allocated.
func resolvePrometheusConsoleBaseURL(tx store.Tx) (string, error) {
	jobName, err := findPrometheusServerJob(tx)
	if err != nil || jobName == "" {
		return "", err
	}
	workers, err := data.GetNonRemovedAllocations(tx, jobName)
	if err != nil || len(workers) == 0 {
		return "", err
	}
	scheme, port, ok, err := resolvePrometheusHTTPPort(tx, jobName)
	if err != nil || !ok {
		return "", err
	}
	return fmt.Sprintf("%s://%s:%d", scheme, workers[0], port), nil
}

func findPrometheusServerJob(tx store.Tx) (string, error) {
	jobs, err := data.GetJobs(tx)
	if err != nil {
		return "", err
	}
	for _, jobName := range jobs {
		hasConfig, err := data.JobHasPrometheusServerConfig(tx, jobName)
		if err != nil {
			return "", err
		}
		if hasConfig {
			return jobName, nil
		}
	}
	return "", nil
}

func resolvePrometheusHTTPPort(tx store.Tx, jobName string) (scheme string, port int, ok bool, err error) {
	jobID, err := data.LookupPublicID(tx, data.PublicIDKindJob, jobName)
	if err != nil {
		return "", 0, false, err
	}
	if jobID == "" {
		return "", 0, false, nil
	}
	ports, err := tx.ListPortsForJob(jobID)
	if err != nil {
		return "", 0, false, err
	}
	sort.Slice(ports, func(i, j int) bool { return ports[i].Name < ports[j].Name })

	pick := func(r store.PortRow) (string, int, bool) {
		proto := strings.ToLower(strings.TrimSpace(r.Protocol))
		switch proto {
		case "https":
			return "https", r.Port, true
		default:
			return "http", r.Port, true
		}
	}

	for _, r := range ports {
		if r.Name == jobName+"_port_http" || r.Name == jobName+"_http_port" {
			scheme, port, _ := pick(r)
			return scheme, port, true, nil
		}
	}
	for _, r := range ports {
		name := strings.ToLower(r.Name)
		if strings.HasSuffix(name, "_http_port") || strings.HasSuffix(name, "_port_http") || strings.Contains(name, "http") {
			scheme, port, _ := pick(r)
			return scheme, port, true, nil
		}
	}
	for _, r := range ports {
		proto := strings.ToLower(strings.TrimSpace(r.Protocol))
		if proto == "http" || proto == "https" {
			scheme, port, _ := pick(r)
			return scheme, port, true, nil
		}
	}
	return "", 0, false, nil
}

func (s bucketStore) cloneJob(id, name, template string) error {
	return bucket.WithLocation(s.path(id), func() error {
		return workspace.CopyJobFromTemplate(template, name)
	})
}

func (s bucketStore) deleteJob(id, name string) error {
	return bucket.WithLocation(s.path(id), func() error {
		return workspace.RemoveJobDir(name)
	})
}

func (s bucketStore) listJobFiles(id, job, prefix string) ([]map[string]any, error) {
	if err := workspace.ValidateJobName(job); err != nil {
		return nil, err
	}
	return s.listJobSourceFiles(id, job, prefix)
}

func (s bucketStore) readJobFile(id, job, rel string) (map[string]any, error) {
	if err := workspace.ValidateJobName(job); err != nil {
		return nil, err
	}
	parts, err := splitRelativeFilePath(rel)
	if err != nil || workspace.ShouldSkipJobPath(rel) {
		return nil, errFileUnavailable
	}
	data, err := s.readBucketFile(id, append([]string{"workspace", "jobs", job}, parts...))
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"path":     rel,
		"content":  string(data),
		"encoding": "utf-8",
	}, nil
}
