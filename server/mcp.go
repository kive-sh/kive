// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"kive/buildinfo"
	"kive/collect"
)

const mcpMaxLogBytes = 32 << 10

func (s *Server) mountMCP() {
	instructions := "Kive server tools. Async actions return run_id; poll get_run and get_run_logs. " +
		"Action tools are disabled until mcp_actions is enabled."
	if s.opts.MCPActions {
		instructions = "Kive server tools. Async actions return run_id; poll get_run and get_run_logs. " +
			"deploy dry_run defaults to true; a real deploy, force, promote, cancel_run, run_command, hooks, job_start, job_stop, job_restart, gc, source_rollback, and delete_promotion_marker require confirm=true."
	}
	mcpServer := mcp.NewServer(&mcp.Implementation{
		Name:    "kive",
		Version: buildinfo.VersionLabel(),
	}, &mcp.ServerOptions{Instructions: instructions})
	s.registerMCPTools(mcpServer)
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return mcpServer
	}, nil)
	// Method-specific patterns avoid a conflict with the UI catch-all GET /{path...}.
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
		s.handleRouteHandler(routeReadOnly, method+" /mcp", handler)
	}
}

func (s *Server) registerMCPTools(mcpServer *mcp.Server) {
	mcp.AddTool(mcpServer, readOnlyMCPTool("list_buckets", "List buckets on this kive server."), s.mcpListBuckets)
	mcp.AddTool(mcpServer, readOnlyMCPTool("get_bucket", "Read one bucket: name, feature flags, and promotion source."), s.mcpGetBucket)
	mcp.AddTool(mcpServer, readOnlyMCPTool("list_workers", "List workers in a bucket. Optional q, labels, and zone filters."), s.mcpListWorkers)
	mcp.AddTool(mcpServer, readOnlyMCPTool("get_health", "Read health status for the fleet, one job, or one worker IP."), s.mcpGetHealth)
	mcp.AddTool(mcpServer, readOnlyMCPTool("list_runs", "List recent runs for a bucket, newest first."), s.mcpListRuns)
	mcp.AddTool(mcpServer, readOnlyMCPTool("get_run", "Read one async run (status, op, error)."), s.mcpGetRun)
	mcp.AddTool(mcpServer, readOnlyMCPTool("get_run_logs", "Read run logs. Returns at most 32KB, keeping the newest lines. Pass cursor back as after."), s.mcpGetRunLogs)
	mcp.AddTool(mcpServer, readOnlyMCPTool("deploy_history", "List deploy history for a bucket."), s.mcpDeployHistory)
	mcp.AddTool(mcpServer, readOnlyMCPTool("list_runbooks", "List runbook job and slug pairs in a bucket."), s.mcpListRunbooks)
	mcp.AddTool(mcpServer, readOnlyMCPTool("get_runbook", "Read one runbook. HTML is capped at 32KB."), s.mcpGetRunbook)
	mcp.AddTool(mcpServer, readOnlyMCPTool("cat", "Read catalog rows: workers, jobs, allocations, deployments, hooks, ports, kv, certs, or prometheus. kv values stay redacted. Declared ports only; use cat_ports for listeners."), s.mcpCat)
	mcp.AddTool(mcpServer, readOnlyMCPTool("get_worker", "Read one worker by IP."), s.mcpGetWorker)
	mcp.AddTool(mcpServer, readOnlyMCPTool("bucket_info", "Read bucket counts: workers, jobs, allocations, deployments, and schema."), s.mcpBucketInfo)
	mcp.AddTool(mcpServer, readOnlyMCPTool("get_kive_settings", "Read kive.conf settings for a bucket."), s.mcpGetKiveSettings)
	mcp.AddTool(mcpServer, readOnlyMCPTool("get_bucket_settings", "Read bucket.conf settings for a bucket."), s.mcpGetBucketSettings)
	mcp.AddTool(mcpServer, readOnlyMCPTool("list_job_resources", "List bucket job resource selector files."), s.mcpListJobResources)
	mcp.AddTool(mcpServer, readOnlyMCPTool("get_job_resources", "Read one job resource selector file."), s.mcpGetJobResources)
	mcp.AddTool(mcpServer, readOnlyMCPTool("list_dashboards", "List dashboard plugins in a bucket."), s.mcpListDashboards)
	mcp.AddTool(mcpServer, readOnlyMCPTool("get_dashboard", "Read one dashboard plugin source. Source is capped at 32KB."), s.mcpGetDashboard)
	mcp.AddTool(mcpServer, readOnlyMCPTool("list_job_files", "List source files for one job. Optional prefix."), s.mcpListJobFiles)
	mcp.AddTool(mcpServer, readOnlyMCPTool("get_job_file", "Read one job source file. Content is capped at 32KB."), s.mcpGetJobFile)
	mcp.AddTool(mcpServer, readOnlyMCPTool("list_source_revisions", "List retained source revisions for a bucket."), s.mcpListSourceRevisions)
	mcp.AddTool(mcpServer, readOnlyMCPTool("list_promotion_markers", "List promotion markers recorded on a source bucket."), s.mcpListPromotionMarkers)
	mcp.AddTool(mcpServer, readOnlyMCPTool("get_promotion_marker", "Read one promotion marker by consumer bucket id."), s.mcpGetPromotionMarker)
	mcp.AddTool(mcpServer, readOnlyMCPTool("get_promotion", "Read promotion config, state, and the next eligible revision."), s.mcpGetPromotion)
	mcp.AddTool(mcpServer, readOnlyMCPTool("get_deploy_schedule", "Read the deploy schedule window for a bucket."), s.mcpGetDeploySchedule)
	mcp.AddTool(mcpServer, readOnlyOpenMCPTool("prometheus_status", "Check whether Prometheus is configured and reachable for a bucket."), s.mcpPrometheusStatus)
	mcp.AddTool(mcpServer, readOnlyOpenMCPTool("clickhouse_status", "Check whether ClickHouse is configured and reachable for a bucket."), s.mcpClickHouseStatus)
	mcp.AddTool(mcpServer, readOnlyMCPTool("cat_ports", "List allocation listener endpoints (kive cat ports --listeners). One row per allocation and declared port, including endpoint as worker_ip:port. Optional jobs and workers filters. Result is capped at 32KB."), s.mcpCatPorts)
	mcp.AddTool(mcpServer, readOnlyMCPTool("cat_connect", "Resolved client connection cards from job connect blocks (kive cat connect). Optional jobs filter and app name for certificate filenames."), s.mcpCatConnect)
	mcp.AddTool(mcpServer, readOnlyOpenMCPTool("observe_alerts", "Read firing and pending Prometheus alerts for a bucket."), s.mcpObserveAlerts)
	mcp.AddTool(mcpServer, readOnlyOpenMCPTool("observe_alert_history", "Read Prometheus alert state transitions recorded for a bucket."), s.mcpObserveAlertHistory)
	mcp.AddTool(mcpServer, readOnlyOpenMCPTool("observe_alert_analytics", "Summarize recorded Prometheus alert transitions for a bucket over 24h, 7d, or 30d. The top list includes up to 100 alert names by firing count."), s.mcpObserveAlertAnalytics)
	mcp.AddTool(mcpServer, readOnlyOpenMCPTool("clickhouse_logs", "Read ClickHouse logs for one job. Set allocation to one allocation id or worker IP. Omit sql for the guided query. Read-only SQL only. Result is capped at 32KB."), s.mcpClickHouseLogs)
	mcp.AddTool(mcpServer, readOnlyOpenMCPTool("prometheus_metrics", "List live Prometheus metric names for one job. Call this before prometheus_query. job is required. Optional q is a case-insensitive substring filter. If truncated is true, pass q to narrow the list. Result is capped at 32KB."), s.mcpPrometheusMetrics)
	mcp.AddTool(mcpServer, readOnlyOpenMCPTool("prometheus_query", "Run PromQL for one job. Call prometheus_metrics first to discover names. Set allocation to scope instance to that worker. Omit query to check up. Set start, end, and step together for a range query. Result is capped at 32KB."), s.mcpPrometheusQuery)
	mcp.AddTool(mcpServer, readOnlyMCPTool("list_run_command_scripts", "List workspace/commands scripts installed in a bucket."), s.mcpListRunCommandScripts)
	if !s.opts.MCPActions {
		return
	}
	mcp.AddTool(mcpServer, actionMCPTool("build", "Start a bucket build. Returns run_id."), s.mcpBuild)
	mcp.AddTool(mcpServer, actionMCPTool("deploy", "Start a deploy. dry_run defaults to true. A real deploy or force requires confirm=true. Returns run_id."), s.mcpDeploy)
	mcp.AddTool(mcpServer, actionMCPTool("health_check", "Start a one-shot health check. Returns run_id."), s.mcpHealthCheck)
	mcp.AddTool(mcpServer, actionMCPTool("promote", "Start a promotion into this bucket. Requires confirm=true. Returns run_id."), s.mcpPromote)
	mcp.AddTool(mcpServer, actionMCPTool("cancel_run", "Cancel a running async run. Requires confirm=true."), s.mcpCancelRun)
	mcp.AddTool(mcpServer, actionMCPTool("run_command", "Run a shell command or named script on workers (kive run_command). Requires confirm=true. Returns run_id."), s.mcpRunCommand)
	mcp.AddTool(mcpServer, actionMCPTool("worker_facts", "Collect worker facts over SSH (kive worker facts). Returns run_id."), s.mcpWorkerFacts)
	mcp.AddTool(mcpServer, actionMCPTool("worker_uptime", "Collect worker uptime over SSH (kive worker uptime). Returns run_id."), s.mcpWorkerUptime)
	mcp.AddTool(mcpServer, actionMCPTool("worker_sysstat", "Collect worker sysstat over SSH (kive worker sysstat). Returns run_id."), s.mcpWorkerSysstat)
	mcp.AddTool(mcpServer, actionMCPTool("hooks", "Run a cli-event hook across allocations (kive hooks). Requires confirm=true. Returns run_id."), s.mcpHooks)
	mcp.AddTool(mcpServer, actionMCPTool("job_status", "Start kive job status for one job and return run_id. Set allocation to one allocation id or worker IP; omit it to check every allocation of the job. Poll get_run and get_run_logs."), s.mcpJobStatus)
	mcp.AddTool(mcpServer, actionMCPTool("job_start", "Start one job (kive job start). Requires confirm=true. Returns run_id."), s.mcpJobStart)
	mcp.AddTool(mcpServer, actionMCPTool("job_stop", "Stop one job (kive job stop). Set forget=true to forget allocations. Requires confirm=true. Returns run_id."), s.mcpJobStop)
	mcp.AddTool(mcpServer, actionMCPTool("job_restart", "Restart one job (kive job restart). Requires confirm=true. Returns run_id."), s.mcpJobRestart)
	mcp.AddTool(mcpServer, actionMCPTool("gc", "Start bucket garbage collection. Optional retain_days. Requires confirm=true. Returns run_id."), s.mcpGC)
	mcp.AddTool(mcpServer, actionMCPTool("source_rollback", "Roll the bucket source back to a retained revision. Omit revision to use the last successful push. Requires confirm=true. Returns run_id."), s.mcpSourceRollback)
	mcp.AddTool(mcpServer, actionMCPTool("delete_promotion_marker", "Delete one consumer promotion marker on a source bucket. Requires confirm=true."), s.mcpDeletePromotionMarker)
}

func readOnlyMCPTool(name, description string) *mcp.Tool {
	return &mcp.Tool{
		Name:        name,
		Description: description,
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    true,
			DestructiveHint: boolPtr(false),
			OpenWorldHint:   boolPtr(false),
		},
	}
}

func readOnlyOpenMCPTool(name, description string) *mcp.Tool {
	return &mcp.Tool{
		Name:        name,
		Description: description,
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    true,
			DestructiveHint: boolPtr(false),
			OpenWorldHint:   boolPtr(true),
		},
	}
}

func actionMCPTool(name, description string) *mcp.Tool {
	return &mcp.Tool{
		Name:        name,
		Description: description,
		Annotations: &mcp.ToolAnnotations{
			DestructiveHint: boolPtr(true),
			OpenWorldHint:   boolPtr(true),
		},
	}
}

func boolPtr(v bool) *bool { return &v }

type bucketIDInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
}

type listBucketsInput struct {
	Project string `json:"project,omitempty" jsonschema:"optional project name filter"`
}

type bucketSummary struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character bucket id"`
	Project  string `json:"project" jsonschema:"project name"`
	Name     string `json:"name" jsonschema:"bucket name"`
	Status   string `json:"status" jsonschema:"bucket status"`
}

type bucketListOutput struct {
	Buckets []bucketSummary `json:"buckets" jsonschema:"buckets on this server"`
}

type scriptListOutput struct {
	Scripts []string `json:"scripts" jsonschema:"script basenames without .sh"`
}

type runRefInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	RunID    string `json:"run_id" jsonschema:"run id returned by an action tool"`
}

type runView struct {
	ID        string `json:"id" jsonschema:"run id"`
	BucketID  string `json:"bucket_id" jsonschema:"bucket that owns the run"`
	Op        string `json:"op" jsonschema:"operation name"`
	Status    string `json:"status" jsonschema:"running, succeeded, failed, or cancelled"`
	Error     string `json:"error,omitempty" jsonschema:"failure message when status is failed"`
	StartedAt string `json:"started_at" jsonschema:"RFC3339 start time"`
	EndedAt   string `json:"ended_at,omitempty" jsonschema:"RFC3339 end time when the run has finished"`
}

type runLogsInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	RunID    string `json:"run_id" jsonschema:"run id returned by an action tool"`
	After    int    `json:"after,omitempty" jsonschema:"byte cursor from a previous get_run_logs response; 0 reads from the start"`
}

type runLogsOutput struct {
	Cursor    int      `json:"cursor" jsonschema:"byte offset to pass as after on the next call"`
	Lines     []string `json:"lines" jsonschema:"log lines; newest lines are kept when the read exceeds 32KB"`
	EOF       bool     `json:"eof" jsonschema:"true when the run has finished and this cursor is at the end"`
	Truncated bool     `json:"truncated" jsonschema:"true when older lines from this read were omitted"`
}

type runAccepted struct {
	RunID  string `json:"run_id" jsonschema:"id of the accepted run"`
	Status string `json:"status" jsonschema:"running when the run was accepted"`
}

type runCommandInput struct {
	BucketID      string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Command       string `json:"command,omitempty" jsonschema:"inline shell command; mutually exclusive with script"`
	Script        string `json:"script,omitempty" jsonschema:"basename of workspace/commands/<script>.sh"`
	Workers       string `json:"workers,omitempty" jsonschema:"comma-separated worker hosts; mutually exclusive with labels"`
	Labels        string `json:"labels,omitempty" jsonschema:"comma-separated worker labels; mutually exclusive with workers"`
	Concurrency   int    `json:"concurrency,omitempty" jsonschema:"parallel SSH sessions from 1 to 64; default 1. With rolling, 0 means no fleet cap"`
	HealthCheck   bool   `json:"health_check,omitempty" jsonschema:"run a health check after the command"`
	IgnoreFailure bool   `json:"ignore_failure,omitempty" jsonschema:"continue when a worker command fails"`
	Rolling       bool   `json:"rolling,omitempty" jsonschema:"stop deployed jobs, run the command, wait for SSH, start jobs, and health-check each wave. Mutually exclusive with health_check and ignore_failure"`
	Confirm       bool   `json:"confirm" jsonschema:"must be true to execute a command on workers"`
}

type workerProbeInput struct {
	BucketID      string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Workers       string `json:"workers,omitempty" jsonschema:"comma-separated worker hosts; mutually exclusive with labels"`
	Labels        string `json:"labels,omitempty" jsonschema:"comma-separated worker labels; mutually exclusive with workers"`
	Concurrency   int    `json:"concurrency,omitempty" jsonschema:"parallel SSH sessions from 1 to 64; default 1"`
	IgnoreFailure bool   `json:"ignore_failure,omitempty" jsonschema:"continue when one worker fails"`
}

type hooksInput struct {
	BucketID string   `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Hook     string   `json:"hook" jsonschema:"hook name; must start with hook_"`
	Job      string   `json:"job,omitempty" jsonschema:"optional job name; omit to run on every job that registers this cli hook"`
	Args     []string `json:"args,omitempty" jsonschema:"positional arguments passed to the hook script"`
	Verbose  *bool    `json:"verbose,omitempty" jsonschema:"default true; set false for less-verbose output"`
	Confirm  bool     `json:"confirm" jsonschema:"must be true to run the hook"`
}

func (s *Server) mcpRequireBucket(ctx context.Context, bucketID string) error {
	if err := validateBucketID(bucketID); err != nil {
		return err
	}
	if p, ok := principalFromContext(ctx); ok && !p.AllowsBucket(bucketID) {
		return fmt.Errorf("forbidden")
	}
	if _, err := s.store.get(bucketID); err != nil {
		return err
	}
	return nil
}

func (s *Server) mcpListBuckets(ctx context.Context, _ *mcp.CallToolRequest, in listBucketsInput) (*mcp.CallToolResult, bucketListOutput, error) {
	if err := s.mcpRequireScope(ctx, ScopeRead, ""); err != nil {
		return nil, bucketListOutput{}, err
	}
	list, err := s.store.list(strings.TrimSpace(in.Project))
	if err != nil {
		return nil, bucketListOutput{}, err
	}
	p, _ := principalFromContext(ctx)
	out := bucketListOutput{Buckets: make([]bucketSummary, 0, len(list))}
	for _, info := range list {
		if !p.AllowsBucket(info.BucketID) {
			continue
		}
		out.Buckets = append(out.Buckets, bucketSummary{
			BucketID: info.BucketID,
			Project:  info.Project,
			Name:     info.Name,
			Status:   info.Status,
		})
	}
	return nil, out, nil
}

func (s *Server) mcpListRunCommandScripts(ctx context.Context, _ *mcp.CallToolRequest, in bucketIDInput) (*mcp.CallToolResult, scriptListOutput, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, scriptListOutput{}, err
	}
	names, err := s.listRunCommandScripts(in.BucketID)
	if err != nil {
		return nil, scriptListOutput{}, err
	}
	return nil, scriptListOutput{Scripts: names}, nil
}

func (s *Server) mcpGetRun(ctx context.Context, _ *mcp.CallToolRequest, in runRefInput) (*mcp.CallToolResult, runView, error) {
	run, err := s.mcpRun(ctx, in.BucketID, in.RunID)
	if err != nil {
		return nil, runView{}, err
	}
	return nil, runViewFrom(run), nil
}

func (s *Server) mcpGetRunLogs(ctx context.Context, _ *mcp.CallToolRequest, in runLogsInput) (*mcp.CallToolResult, runLogsOutput, error) {
	run, err := s.mcpRun(ctx, in.BucketID, in.RunID)
	if err != nil {
		return nil, runLogsOutput{}, err
	}
	cursor, lines, eof := s.runs.readLogs(run, in.After, 0)
	kept, truncated := tailLogLines(lines, mcpMaxLogBytes)
	return nil, runLogsOutput{
		Cursor:    cursor,
		Lines:     kept,
		EOF:       eof,
		Truncated: truncated,
	}, nil
}

func (s *Server) mcpRun(ctx context.Context, bucketID, runID string) (*runRecord, error) {
	if err := s.mcpRequireBucket(ctx, bucketID); err != nil {
		return nil, err
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return nil, fmt.Errorf("run_id is required")
	}
	run, ok := s.runs.get(runID)
	if !ok || run.BucketID != bucketID {
		return nil, fmt.Errorf("run not found")
	}
	return run, nil
}

func tailLogLines(lines []string, maxBytes int) ([]string, bool) {
	if len(lines) == 0 {
		return []string{}, false
	}
	total := 0
	start := len(lines)
	for i := len(lines) - 1; i >= 0; i-- {
		n := len(lines[i]) + 1
		if total+n > maxBytes && start < len(lines) {
			break
		}
		total += n
		start = i
		if total > maxBytes {
			break
		}
	}
	kept := append([]string{}, lines[start:]...)
	truncated := start > 0
	if len(kept) == 1 && len(kept[0]) > maxBytes {
		kept[0] = kept[0][len(kept[0])-maxBytes:]
		truncated = true
	}
	return kept, truncated
}

func (s *Server) mcpRunCommand(ctx context.Context, _ *mcp.CallToolRequest, in runCommandInput) (*mcp.CallToolResult, runAccepted, error) {
	if err := s.mcpRequireTool(ctx, "run_command", in.BucketID); err != nil {
		return nil, runAccepted{}, err
	}
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, runAccepted{}, err
	}
	if !in.Confirm {
		return nil, runAccepted{}, fmt.Errorf("confirm must be true to run a command")
	}
	command := strings.TrimSpace(in.Command)
	script := strings.TrimSpace(in.Script)
	if command != "" && script != "" {
		return nil, runAccepted{}, fmt.Errorf("specify either command or script, not both")
	}
	if command == "" && script == "" {
		return nil, runAccepted{}, fmt.Errorf("command or script is required")
	}
	workers := strings.TrimSpace(in.Workers)
	labels := strings.TrimSpace(in.Labels)
	if workers != "" && labels != "" {
		return nil, runAccepted{}, fmt.Errorf("workers and labels cannot be used together")
	}
	if in.Rolling && (in.HealthCheck || in.IgnoreFailure) {
		return nil, runAccepted{}, fmt.Errorf("rolling cannot be combined with health_check or ignore_failure")
	}
	var concurrency int
	if in.Rolling && in.Concurrency == 0 {
		concurrency = 0
	} else {
		var err error
		concurrency, err = normalizeAPIConcurrency(in.Concurrency)
		if err != nil {
			return nil, runAccepted{}, err
		}
	}
	run, err := s.runs.runRunCommand(ctx, in.BucketID, runCommandOpts{
		Command:       command,
		Script:        script,
		Workers:       workers,
		Labels:        labels,
		Concurrency:   concurrency,
		HealthCheck:   in.HealthCheck,
		IgnoreFailure: in.IgnoreFailure,
		Rolling:       in.Rolling,
	})
	if err != nil {
		return nil, runAccepted{}, err
	}
	return nil, acceptedRun(run), nil
}

func (s *Server) mcpWorkerFacts(ctx context.Context, _ *mcp.CallToolRequest, in workerProbeInput) (*mcp.CallToolResult, runAccepted, error) {
	return s.mcpWorkerProbe(ctx, "worker_facts", in, s.runs.runWorkerFacts)
}

func (s *Server) mcpWorkerUptime(ctx context.Context, _ *mcp.CallToolRequest, in workerProbeInput) (*mcp.CallToolResult, runAccepted, error) {
	return s.mcpWorkerProbe(ctx, "worker_uptime", in, s.runs.runWorkerUptime)
}

func (s *Server) mcpWorkerSysstat(ctx context.Context, _ *mcp.CallToolRequest, in workerProbeInput) (*mcp.CallToolResult, runAccepted, error) {
	return s.mcpWorkerProbe(ctx, "worker_sysstat", in, s.runs.runWorkerSysstat)
}

func (s *Server) mcpWorkerProbe(ctx context.Context, tool string, in workerProbeInput, start func(context.Context, string, collect.Options) (*runRecord, error)) (*mcp.CallToolResult, runAccepted, error) {
	if err := s.mcpRequireTool(ctx, tool, in.BucketID); err != nil {
		return nil, runAccepted{}, err
	}
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, runAccepted{}, err
	}
	workers := strings.TrimSpace(in.Workers)
	labels := strings.TrimSpace(in.Labels)
	if workers != "" && labels != "" {
		return nil, runAccepted{}, fmt.Errorf("workers and labels cannot be used together")
	}
	concurrency, err := normalizeAPIConcurrency(in.Concurrency)
	if err != nil {
		return nil, runAccepted{}, err
	}
	run, err := start(ctx, in.BucketID, collect.Options{
		WorkerCSV:     workers,
		LabelCSV:      labels,
		Concurrency:   concurrency,
		IgnoreFailure: in.IgnoreFailure,
	})
	if err != nil {
		return nil, runAccepted{}, err
	}
	return nil, acceptedRun(run), nil
}

func (s *Server) mcpHooks(ctx context.Context, _ *mcp.CallToolRequest, in hooksInput) (*mcp.CallToolResult, runAccepted, error) {
	if err := s.mcpRequireTool(ctx, "hooks", in.BucketID); err != nil {
		return nil, runAccepted{}, err
	}
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, runAccepted{}, err
	}
	if !in.Confirm {
		return nil, runAccepted{}, fmt.Errorf("confirm must be true to run a hook")
	}
	hook := strings.TrimSpace(in.Hook)
	if hook == "" {
		return nil, runAccepted{}, fmt.Errorf("hook is required")
	}
	run, err := s.runs.runHooks(ctx, in.BucketID, hooksOpts{
		Hook:       hook,
		Job:        strings.TrimSpace(in.Job),
		Verbose:    resolveHooksVerbose(in.Verbose),
		ScriptArgs: in.Args,
	})
	if err != nil {
		return nil, runAccepted{}, err
	}
	return nil, acceptedRun(run), nil
}

func (s *Server) mcpJobStatus(ctx context.Context, _ *mcp.CallToolRequest, in jobStatusInput) (*mcp.CallToolResult, runAccepted, error) {
	return s.mcpStartJobAction(ctx, "job_status", in.BucketID, in.Job, in.Allocation, in.Allocations, "status", false)
}

func (s *Server) mcpJobWorkers(bucketID, job, allocation, allocations string) (string, string, error) {
	job = strings.TrimSpace(job)
	if job == "" {
		return "", "", fmt.Errorf("job is required")
	}
	allocation = strings.TrimSpace(allocation)
	workers := strings.TrimSpace(allocations)
	if allocation != "" && workers != "" {
		return "", "", fmt.Errorf("specify either allocation or allocations, not both")
	}
	if allocation != "" {
		resolved, err := s.resolveDebugAllocation(bucketID, job, allocation)
		if err != nil {
			return "", "", err
		}
		workers = resolved.WorkerIP
	}
	return job, workers, nil
}

func (s *Server) mcpStartJobAction(ctx context.Context, tool, bucketID, job, allocation, allocations, action string, forget bool) (*mcp.CallToolResult, runAccepted, error) {
	if err := s.mcpRequireTool(ctx, tool, bucketID); err != nil {
		return nil, runAccepted{}, err
	}
	if err := s.mcpRequireBucket(ctx, bucketID); err != nil {
		return nil, runAccepted{}, err
	}
	job, workers, err := s.mcpJobWorkers(bucketID, job, allocation, allocations)
	if err != nil {
		return nil, runAccepted{}, err
	}
	run, err := s.runs.runJobAction(ctx, bucketID, job, action, forget, workers)
	if err != nil {
		return nil, runAccepted{}, err
	}
	return nil, acceptedRun(run), nil
}

func acceptedRun(run *runRecord) runAccepted {
	return runAccepted{RunID: run.ID, Status: string(runRunning)}
}

type jobStatusInput struct {
	BucketID    string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Job         string `json:"job" jsonschema:"job name"`
	Allocation  string `json:"allocation,omitempty" jsonschema:"one allocation id or worker IP; omit to check every allocation of the job"`
	Allocations string `json:"allocations,omitempty" jsonschema:"comma-separated worker IPs; omit when allocation is set"`
}
