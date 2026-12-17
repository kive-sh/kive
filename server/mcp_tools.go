// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (s *Server) mcpGetBucket(ctx context.Context, _ *mcp.CallToolRequest, in bucketIDInput) (*mcp.CallToolResult, bucketDetail, error) {
	if err := validateBucketID(in.BucketID); err != nil {
		return nil, bucketDetail{}, err
	}
	info, err := s.store.get(in.BucketID)
	if err != nil {
		return nil, bucketDetail{}, err
	}
	settings, err := s.store.readKiveSettings(in.BucketID)
	if err != nil {
		return nil, bucketDetail{}, err
	}
	out := bucketDetail{
		BucketID:         info.BucketID,
		Project:          info.Project,
		Name:             info.Name,
		Status:           info.Status,
		PromotionEnabled: settings.PromotionFeature(),
		ObserveEnabled:   settings.ObserveFeature(),
		SSHUser:          settings.SSHUser,
		Timezone:         settings.Timezone,
	}
	if info.Promotion != nil {
		out.SourceBucketID = info.Promotion.SourceBucketID
	}
	return nil, out, nil
}

func (s *Server) mcpListWorkers(ctx context.Context, _ *mcp.CallToolRequest, in workerListInput) (*mcp.CallToolResult, any, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, nil, err
	}
	workers, err := s.store.catWorkers(in.BucketID, strings.TrimSpace(in.Query), strings.TrimSpace(in.Labels), strings.TrimSpace(in.Zone))
	if err != nil {
		return nil, nil, err
	}
	doc, err := mcpDocument("workers", workers)
	if err != nil {
		return nil, nil, err
	}
	return nil, doc, nil
}

func (s *Server) mcpGetHealth(ctx context.Context, _ *mcp.CallToolRequest, in healthStatusInput) (*mcp.CallToolResult, any, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, nil, err
	}
	if !s.store.observeFeatureEnabled(in.BucketID) {
		return nil, nil, errObserveFeatureDisabled
	}
	job := strings.TrimSpace(in.Job)
	worker := strings.TrimSpace(in.Worker)
	if job != "" && worker != "" {
		return nil, nil, fmt.Errorf("specify either job or worker, not both")
	}
	var (
		payload map[string]any
		err     error
	)
	switch {
	case worker != "":
		payload, err = s.buildWorkerHealthStatusDetail(in.BucketID, worker)
	case job != "":
		payload, err = s.buildHealthStatusDetail(in.BucketID, job)
	default:
		payload, err = s.buildHealthStatusSummary(in.BucketID, mcpHealthLocation(in.Timezone))
	}
	if err != nil {
		return nil, nil, err
	}
	if err := mcpFits(payload); err != nil {
		return nil, nil, err
	}
	return nil, payload, nil
}

func (s *Server) mcpListRuns(ctx context.Context, _ *mcp.CallToolRequest, in listRunsInput) (*mcp.CallToolResult, runListOutput, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, runListOutput{}, err
	}
	snaps, _, _ := s.runs.listWithETag(in.BucketID, mcpLimit(in.Limit, 20, 100))
	out := runListOutput{Runs: make([]runView, 0, len(snaps))}
	for _, snap := range snaps {
		out.Runs = append(out.Runs, runViewFromSnapshot(snap))
	}
	return nil, out, nil
}

func (s *Server) mcpDeployHistory(ctx context.Context, _ *mcp.CallToolRequest, in deployHistoryInput) (*mcp.CallToolResult, any, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, nil, err
	}
	entries, err := s.store.catDeployHistory(in.BucketID, strings.TrimSpace(in.Jobs), mcpLimit(in.Limit, 50, 100))
	if err != nil {
		return nil, nil, err
	}
	doc, err := mcpDocument("entries", entries)
	if err != nil {
		return nil, nil, err
	}
	return nil, doc, nil
}

func (s *Server) mcpListRunbooks(ctx context.Context, _ *mcp.CallToolRequest, in bucketIDInput) (*mcp.CallToolResult, runbookListOutput, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, runbookListOutput{}, err
	}
	entries, err := s.store.listRunbooks(in.BucketID)
	if err != nil {
		return nil, runbookListOutput{}, err
	}
	// append onto a non-nil slice so a nil catalog list still marshals as [].
	return nil, runbookListOutput{Runbooks: append([]runbookEntry{}, entries...)}, nil
}

func (s *Server) mcpGetRunbook(ctx context.Context, _ *mcp.CallToolRequest, in runbookInput) (*mcp.CallToolResult, runbookOutput, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, runbookOutput{}, err
	}
	detail, err := s.store.getRunbook(in.BucketID, in.Job, in.Slug)
	if err != nil {
		return nil, runbookOutput{}, err
	}
	out := runbookOutput{Job: detail.Job, Slug: detail.Slug, Title: detail.Title, HTML: detail.HTML}
	if len(out.HTML) > mcpMaxLogBytes {
		out.HTML = out.HTML[:mcpMaxLogBytes]
		out.Truncated = true
	}
	return nil, out, nil
}

func (s *Server) mcpCat(ctx context.Context, _ *mcp.CallToolRequest, in catInput) (*mcp.CallToolResult, any, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, nil, err
	}
	resource := strings.TrimSpace(in.Resource)
	var (
		data any
		err  error
	)
	switch resource {
	case "workers":
		data, err = s.store.catWorkers(in.BucketID, strings.TrimSpace(in.Query), strings.TrimSpace(in.Labels), strings.TrimSpace(in.Zone))
	case "allocations":
		data, err = s.store.catAllocations(in.BucketID, strings.TrimSpace(in.Jobs), strings.TrimSpace(in.Workers), strings.TrimSpace(in.Query), in.Active, in.Disabled, in.Removed)
	case "deployments":
		data, err = s.store.catDeployments(in.BucketID, strings.TrimSpace(in.Jobs), strings.TrimSpace(in.Workers), strings.TrimSpace(in.Query), in.Active)
	case "jobs":
		data, err = s.store.catJobs(in.BucketID, strings.TrimSpace(in.Query))
	case "hooks":
		data, err = s.store.catHooks(in.BucketID)
	case "certs":
		data, err = s.store.catCerts(in.BucketID)
	case "kv":
		data, err = s.store.catKV(in.BucketID)
	case "prometheus":
		data, err = s.store.catPrometheus(in.BucketID)
	case "ports":
		data, err = s.store.catPorts(in.BucketID, false)
	default:
		return nil, nil, fmt.Errorf("resource must be workers, jobs, allocations, deployments, hooks, ports, kv, certs, or prometheus")
	}
	if err != nil {
		return nil, nil, err
	}
	doc, err := mcpDocument(resource, data)
	if err != nil {
		return nil, nil, err
	}
	return nil, doc, nil
}

func (s *Server) mcpCatConnect(ctx context.Context, _ *mcp.CallToolRequest, in catConnectInput) (*mcp.CallToolResult, any, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, nil, err
	}
	data, err := s.store.connectCatalog(in.BucketID, in.Jobs, in.App)
	if err != nil {
		return nil, nil, err
	}
	doc, err := mcpDocument("connect", data)
	if err != nil {
		return nil, nil, err
	}
	return nil, doc, nil
}

func (s *Server) mcpCatPorts(ctx context.Context, _ *mcp.CallToolRequest, in catPortsInput) (*mcp.CallToolResult, any, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, nil, err
	}
	data, err := s.store.catPorts(in.BucketID, true)
	if err != nil {
		return nil, nil, err
	}
	rows := mcpListenerRows(data)
	rows = filterPortListeners(rows, in.Jobs, in.Workers)
	doc, err := mcpDocument("listeners", rows)
	if err != nil {
		return nil, nil, err
	}
	return nil, doc, nil
}

// mcpListenerRows normalizes a catalog ports payload. catPorts returns a
// non-nil slice, so a nil assertion result is not produced by the store.
func mcpListenerRows(data any) []map[string]any {
	rows, _ := data.([]map[string]any)
	if rows == nil {
		return []map[string]any{}
	}
	return rows
}

func filterPortListeners(rows []map[string]any, jobsCSV, workersCSV string) []map[string]any {
	jobs := toSet(splitCSV(jobsCSV))
	workers := toSet(splitCSV(workersCSV))
	if len(jobs) == 0 && len(workers) == 0 {
		return rows
	}
	filtered := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		job, _ := row["job"].(string)
		ip, _ := row["worker_ip"].(string)
		if len(jobs) > 0 && !jobs[job] {
			continue
		}
		if len(workers) > 0 && !workers[ip] {
			continue
		}
		filtered = append(filtered, row)
	}
	return filtered
}

func (s *Server) mcpObserveAlerts(ctx context.Context, _ *mcp.CallToolRequest, in bucketIDInput) (*mcp.CallToolResult, observeAlertsOutput, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, observeAlertsOutput{}, err
	}
	if !s.store.observeFeatureEnabled(in.BucketID) {
		return nil, observeAlertsOutput{}, errObserveFeatureDisabled
	}
	s.maybeEnsureAutoObserveConf(in.BucketID)
	baseURL, source, err := s.resolveBucketPrometheusURL(in.BucketID)
	if err != nil {
		return nil, observeAlertsOutput{}, err
	}
	if baseURL == "" {
		return nil, observeAlertsOutput{Configured: false, Source: source, Alerts: []observeAlert{}}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, observeAlertsTimeout)
	defer cancel()
	rows, err := s.fetchPrometheusAlerts(ctx, in.BucketID, s.store.path(in.BucketID), baseURL)
	if err != nil {
		return nil, observeAlertsOutput{}, err
	}
	alerts := make([]observeAlert, 0, len(rows))
	for _, row := range rows {
		alert := observeAlert{
			State: fmt.Sprint(row["state"]),
			Name:  fmt.Sprint(row["name"]),
			Value: fmt.Sprint(row["value"]),
		}
		if labels, ok := row["labels"].(map[string]string); ok {
			alert.Labels = labels
		}
		if annotations, ok := row["annotations"].(map[string]string); ok {
			alert.Annotations = annotations
		}
		if active, ok := row["active_at"].(string); ok {
			alert.ActiveAt = active
		}
		alerts = append(alerts, alert)
	}
	out := observeAlertsOutput{
		Configured:    true,
		Source:        source,
		PrometheusURL: redactURLPassword(baseURL),
		Alerts:        alerts,
	}
	if err := mcpFits(out); err != nil {
		return nil, observeAlertsOutput{}, err
	}
	return nil, out, nil
}

func (s *Server) mcpObserveAlertHistory(ctx context.Context, _ *mcp.CallToolRequest, in observeAlertHistoryInput) (*mcp.CallToolResult, observeAlertHistoryOutput, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, observeAlertHistoryOutput{}, err
	}
	if !s.store.observeFeatureEnabled(in.BucketID) {
		return nil, observeAlertHistoryOutput{}, errObserveFeatureDisabled
	}
	s.maybeEnsureAutoObserveConf(in.BucketID)
	limit := in.Limit
	if limit <= 0 {
		limit = alertHistoryDefaultLimit
	}
	since := time.Time{}
	if raw := strings.TrimSpace(in.Since); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return nil, observeAlertHistoryOutput{}, fmt.Errorf("since must be RFC3339")
		}
		since = parsed.UTC()
	}
	out := observeAlertHistoryOutput{History: []observeAlertHistoryItem{}}
	if s.alertHistory == nil {
		return nil, out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, observeQueryTimeout)
	defer cancel()
	rows, err := s.alertHistory.listHistory(ctx, in.BucketID, since, limit)
	if err != nil {
		return nil, observeAlertHistoryOutput{}, err
	}
	for _, row := range rows {
		item := observeAlertHistoryItem{
			ObservedAt:  parseRunActivityTime(row.ObservedAt).Format(time.RFC3339Nano),
			Fingerprint: row.Fingerprint,
			Name:        row.Name,
			State:       row.State,
			Labels:      row.Labels,
			Annotations: row.Annotations,
			Value:       row.Value,
			Severity:    row.Severity,
		}
		if at := parseRunActivityTime(row.ActiveAt); !at.IsZero() {
			item.ActiveAt = at.Format(time.RFC3339Nano)
		}
		out.History = append(out.History, item)
	}
	if err := mcpFitsFn(out); err != nil {
		return nil, observeAlertHistoryOutput{}, err
	}
	return nil, out, nil
}

func (s *Server) mcpObserveAlertAnalytics(ctx context.Context, _ *mcp.CallToolRequest, in observeAlertAnalyticsInput) (*mcp.CallToolResult, alertAnalyticsResult, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, alertAnalyticsResult{}, err
	}
	if !s.store.observeFeatureEnabled(in.BucketID) {
		return nil, alertAnalyticsResult{}, errObserveFeatureDisabled
	}
	window, err := normalizeAlertAnalyticsWindow(in.Window)
	if err != nil {
		return nil, alertAnalyticsResult{}, err
	}
	s.maybeEnsureAutoObserveConf(in.BucketID)
	if s.alertHistory == nil {
		spec, specErr := alertWindowAt(window, time.Now())
		if specErr != nil {
			return nil, alertAnalyticsResult{}, specErr
		}
		return nil, emptyAlertAnalytics(spec), nil
	}
	ctx, cancel := context.WithTimeout(ctx, observeQueryTimeout)
	defer cancel()
	out, err := s.alertHistory.analytics(ctx, in.BucketID, window, time.Now())
	if err != nil {
		return nil, alertAnalyticsResult{}, err
	}
	if err := mcpFitsFn(out); err != nil {
		return nil, alertAnalyticsResult{}, err
	}
	return nil, out, nil
}

func (s *Server) mcpBuild(ctx context.Context, _ *mcp.CallToolRequest, in buildInput) (*mcp.CallToolResult, runAccepted, error) {
	if err := s.mcpRequireTool(ctx, "build", in.BucketID); err != nil {
		return nil, runAccepted{}, err
	}
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, runAccepted{}, err
	}
	run, err := s.runs.runBuild(ctx, in.BucketID, in.DeleteSecretsKV)
	if err != nil {
		return nil, runAccepted{}, err
	}
	return nil, acceptedRun(run), nil
}

func (s *Server) mcpDeploy(ctx context.Context, _ *mcp.CallToolRequest, in deployInput) (*mcp.CallToolResult, runAccepted, error) {
	if err := s.mcpRequireTool(ctx, "deploy", in.BucketID); err != nil {
		return nil, runAccepted{}, err
	}
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, runAccepted{}, err
	}
	dryRun := true
	if in.DryRun != nil {
		dryRun = *in.DryRun
	}
	if in.Force && !in.Confirm {
		return nil, runAccepted{}, fmt.Errorf("confirm must be true to force a deploy")
	}
	if !dryRun && !in.Confirm {
		return nil, runAccepted{}, fmt.Errorf("confirm must be true to deploy; dry_run defaults to true")
	}
	run, err := s.runs.runDeploy(ctx, in.BucketID, strings.TrimSpace(in.Jobs), in.Force, dryRun)
	if err != nil {
		return nil, runAccepted{}, err
	}
	return nil, acceptedRun(run), nil
}

func (s *Server) mcpHealthCheck(ctx context.Context, _ *mcp.CallToolRequest, in healthCheckInput) (*mcp.CallToolResult, runAccepted, error) {
	if err := s.mcpRequireTool(ctx, "health_check", in.BucketID); err != nil {
		return nil, runAccepted{}, err
	}
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, runAccepted{}, err
	}
	if !s.store.observeFeatureEnabled(in.BucketID) {
		return nil, runAccepted{}, errObserveFeatureDisabled
	}
	run, err := s.runs.runHealth(ctx, in.BucketID, false, strings.TrimSpace(in.Jobs), in.Verbose, strings.TrimSpace(in.Kind), false)
	if err != nil {
		return nil, runAccepted{}, err
	}
	return nil, acceptedRun(run), nil
}

func (s *Server) mcpPromote(ctx context.Context, _ *mcp.CallToolRequest, in promoteInput) (*mcp.CallToolResult, runAccepted, error) {
	if err := s.mcpRequireTool(ctx, "promote", in.BucketID); err != nil {
		return nil, runAccepted{}, err
	}
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, runAccepted{}, err
	}
	if !in.Confirm {
		return nil, runAccepted{}, fmt.Errorf("confirm must be true to promote")
	}
	run, err := s.startPromotion(ctx, in.BucketID, in.Force)
	if err != nil {
		return nil, runAccepted{}, err
	}
	return nil, acceptedRun(run), nil
}

func (s *Server) mcpCancelRun(ctx context.Context, _ *mcp.CallToolRequest, in cancelRunInput) (*mcp.CallToolResult, cancelRunOutput, error) {
	if err := s.mcpRequireTool(ctx, "cancel_run", in.BucketID); err != nil {
		return nil, cancelRunOutput{}, err
	}
	run, err := s.mcpRun(ctx, in.BucketID, in.RunID)
	if err != nil {
		return nil, cancelRunOutput{}, err
	}
	if !in.Confirm {
		return nil, cancelRunOutput{}, fmt.Errorf("confirm must be true to cancel a run")
	}
	if err := s.runs.cancel(run.ID); err != nil {
		return nil, cancelRunOutput{}, err
	}
	view := runViewFrom(run)
	return nil, cancelRunOutput{OK: true, RunID: view.ID, Status: view.Status}, nil
}

type bucketDetail struct {
	BucketID         string `json:"bucket_id" jsonschema:"6-character bucket id"`
	Project          string `json:"project" jsonschema:"project name"`
	Name             string `json:"name" jsonschema:"bucket name"`
	Status           string `json:"status" jsonschema:"bucket status"`
	PromotionEnabled bool   `json:"promotion_enabled" jsonschema:"true when features.promotion is enabled"`
	ObserveEnabled   bool   `json:"observe_enabled" jsonschema:"true when features.observe is enabled"`
	SSHUser          string `json:"ssh_user,omitempty" jsonschema:"ssh user from kive.conf"`
	Timezone         string `json:"timezone,omitempty" jsonschema:"bucket IANA timezone"`
	SourceBucketID   string `json:"source_bucket_id,omitempty" jsonschema:"promotion source bucket when configured"`
}

type workerListInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Query    string `json:"q,omitempty" jsonschema:"optional substring filter"`
	Labels   string `json:"labels,omitempty" jsonschema:"optional comma-separated label filter"`
	Zone     string `json:"zone,omitempty" jsonschema:"optional zone filter"`
}

type healthStatusInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Job      string `json:"job,omitempty" jsonschema:"job name; omit for the fleet summary"`
	Worker   string `json:"worker,omitempty" jsonschema:"worker IP; mutually exclusive with job"`
	Timezone string `json:"timezone,omitempty" jsonschema:"IANA timezone for the fleet summary; default UTC"`
}

type listRunsInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Limit    int    `json:"limit,omitempty" jsonschema:"maximum runs to return; default 20, max 100"`
}

type runListOutput struct {
	Runs []runView `json:"runs" jsonschema:"newest runs first"`
}

type deployHistoryInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Jobs     string `json:"jobs,omitempty" jsonschema:"optional comma-separated job filter"`
	Limit    int    `json:"limit,omitempty" jsonschema:"maximum entries; default 50, max 100"`
}

type runbookListOutput struct {
	Runbooks []runbookEntry `json:"runbooks" jsonschema:"runbook job and slug pairs"`
}

type runbookInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Job      string `json:"job" jsonschema:"job name"`
	Slug     string `json:"slug" jsonschema:"runbook slug"`
}

type runbookOutput struct {
	Job       string `json:"job" jsonschema:"job name"`
	Slug      string `json:"slug" jsonschema:"runbook slug"`
	Title     string `json:"title" jsonschema:"runbook title"`
	HTML      string `json:"html" jsonschema:"rendered runbook HTML, capped at 32KB"`
	Truncated bool   `json:"truncated" jsonschema:"true when html was truncated"`
}

type catConnectInput struct {
	BucketID string `json:"bucket_id" jsonschema:"required"`
	Jobs     string `json:"jobs,omitempty"`
	App      string `json:"app,omitempty"`
}

type catPortsInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Jobs     string `json:"jobs,omitempty" jsonschema:"optional comma-separated job names"`
	Workers  string `json:"workers,omitempty" jsonschema:"optional comma-separated worker IPs"`
}

type catInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Resource string `json:"resource" jsonschema:"workers, jobs, allocations, deployments, hooks, ports, kv, certs, or prometheus"`
	Query    string `json:"q,omitempty" jsonschema:"optional substring filter"`
	Labels   string `json:"labels,omitempty" jsonschema:"worker label filter; workers only"`
	Zone     string `json:"zone,omitempty" jsonschema:"worker zone filter; workers only"`
	Jobs     string `json:"jobs,omitempty" jsonschema:"comma-separated job filter"`
	Workers  string `json:"workers,omitempty" jsonschema:"comma-separated worker filter"`
	Active   bool   `json:"active,omitempty" jsonschema:"only active rows"`
	Disabled bool   `json:"disabled,omitempty" jsonschema:"include disabled allocations"`
	Removed  bool   `json:"removed,omitempty" jsonschema:"include removed allocations"`
}

type observeAlert struct {
	State       string            `json:"state" jsonschema:"firing or pending"`
	Name        string            `json:"name" jsonschema:"alertname label"`
	Labels      map[string]string `json:"labels,omitempty" jsonschema:"alert labels"`
	Annotations map[string]string `json:"annotations,omitempty" jsonschema:"alert annotations"`
	Value       string            `json:"value,omitempty" jsonschema:"alert value"`
	ActiveAt    string            `json:"active_at,omitempty" jsonschema:"RFC3339 time the alert became active"`
}

type observeAlertsOutput struct {
	Configured    bool           `json:"configured" jsonschema:"true when a Prometheus URL is configured"`
	Source        string         `json:"source" jsonschema:"observe.conf, allocation, or empty"`
	PrometheusURL string         `json:"prometheus_url,omitempty" jsonschema:"Prometheus base URL with any password redacted"`
	Alerts        []observeAlert `json:"alerts" jsonschema:"firing and pending alerts"`
}

type observeAlertHistoryInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Since    string `json:"since,omitempty" jsonschema:"optional RFC3339 lower bound"`
	Limit    int    `json:"limit,omitempty" jsonschema:"optional max rows, default 100"`
}

type observeAlertHistoryItem struct {
	ObservedAt  string            `json:"observed_at" jsonschema:"RFC3339 time the transition was recorded"`
	Fingerprint string            `json:"fingerprint" jsonschema:"sha256 of canonical labels"`
	Name        string            `json:"name" jsonschema:"alertname label"`
	State       string            `json:"state" jsonschema:"pending, firing, or resolved"`
	Labels      map[string]string `json:"labels,omitempty" jsonschema:"alert labels"`
	Annotations map[string]string `json:"annotations,omitempty" jsonschema:"alert annotations"`
	Value       string            `json:"value,omitempty" jsonschema:"alert value"`
	ActiveAt    string            `json:"active_at,omitempty" jsonschema:"RFC3339 time the alert became active"`
	Severity    string            `json:"severity,omitempty" jsonschema:"severity label"`
}

type observeAlertHistoryOutput struct {
	History []observeAlertHistoryItem `json:"history" jsonschema:"recorded alert transitions, newest first"`
}

type observeAlertAnalyticsInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Window   string `json:"window,omitempty" jsonschema:"24h, 7d, or 30d; default 24h"`
}

type buildInput struct {
	BucketID        string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	DeleteSecretsKV bool   `json:"delete_secrets_kv,omitempty" jsonschema:"delete secrets KV during build; default false"`
}

type deployInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Jobs     string `json:"jobs,omitempty" jsonschema:"optional comma-separated jobs"`
	DryRun   *bool  `json:"dry_run,omitempty" jsonschema:"default true; set false with confirm to deploy"`
	Force    bool   `json:"force,omitempty" jsonschema:"force deploy; also requires confirm"`
	Confirm  bool   `json:"confirm,omitempty" jsonschema:"must be true for a real deploy or force"`
}

type healthCheckInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Jobs     string `json:"jobs,omitempty" jsonschema:"optional comma-separated jobs"`
	Verbose  bool   `json:"verbose,omitempty" jsonschema:"verbose health output"`
	Kind     string `json:"kind,omitempty" jsonschema:"optional health check kind"`
}

type promoteInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Force    bool   `json:"force,omitempty" jsonschema:"skip soak and schedule gates"`
	Confirm  bool   `json:"confirm" jsonschema:"must be true to promote"`
}

type cancelRunInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	RunID    string `json:"run_id" jsonschema:"run id to cancel"`
	Confirm  bool   `json:"confirm" jsonschema:"must be true to cancel"`
}

type cancelRunOutput struct {
	OK     bool   `json:"ok" jsonschema:"true when cancel was requested"`
	RunID  string `json:"run_id" jsonschema:"cancelled run id"`
	Status string `json:"status" jsonschema:"status observed when cancel was requested"`
}

func mcpHealthLocation(name string) *time.Location {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 80 {
		return time.UTC
	}
	loc, err := time.LoadLocation(name)
	if err != nil || loc == nil {
		return time.UTC
	}
	return loc
}

func mcpLimit(n, def, max int) int {
	if n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

func mcpDocument(key string, value any) (any, error) {
	if value == nil {
		value = []any{}
	}
	if err := mcpFitsFn(value); err != nil {
		return nil, fmt.Errorf("%s %w", key, err)
	}
	return map[string]any{key: value}, nil
}

// mcpFitsFn checks that a tool result fits the MCP log budget. Tests replace
// it because a normal catalog payload does not exceed the cap.
var mcpFitsFn = mcpFits

func mcpFits(value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(raw) > mcpMaxLogBytes {
		return fmt.Errorf("result is %d bytes; narrow the query", len(raw))
	}
	return nil
}

func runViewFromSnapshot(snap map[string]any) runView {
	out := runView{
		ID:       fmt.Sprint(snap["id"]),
		BucketID: fmt.Sprint(snap["bucket_id"]),
		Op:       fmt.Sprint(snap["op"]),
		Status:   fmt.Sprint(snap["status"]),
	}
	if errMsg, ok := snap["error"].(string); ok {
		out.Error = errMsg
	}
	if started, ok := snap["started_at"].(time.Time); ok && !started.IsZero() {
		out.StartedAt = started.UTC().Format(time.RFC3339Nano)
	}
	if ended, ok := snap["ended_at"].(*time.Time); ok && ended != nil && !ended.IsZero() {
		out.EndedAt = ended.UTC().Format(time.RFC3339Nano)
	}
	return out
}

func runViewFrom(run *runRecord) runView {
	return runViewFromSnapshot(run.snapshot())
}
