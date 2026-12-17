// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const mcpClickHouseDefaultMaxRows = 50

// validateGeneratedObserveSQL checks the server-built query. Tests replace it
// because the generator does not emit SQL that fails validation.
var validateGeneratedObserveSQL = validateReadOnlyObserveSQL

// normalizeObserveColumns replaces a nil column list. execClickHouseQuery
// returns a non-nil slice, so tests call the default with nil.
var normalizeObserveColumns = func(columns []string) []string {
	if columns == nil {
		return []string{}
	}
	return columns
}

// normalizeObserveRows replaces a nil row list. execClickHouseQuery returns a
// non-nil slice, so tests call the default with nil.
var normalizeObserveRows = func(rows [][]any) [][]any {
	if rows == nil {
		return [][]any{}
	}
	return rows
}

type clickhouseLogsInput struct {
	BucketID       string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	SQL            string `json:"sql,omitempty" jsonschema:"optional read-only SQL; omit for the guided query scoped to job and allocation"`
	Job            string `json:"job,omitempty" jsonschema:"job name; required for the guided query and when allocation is set"`
	Allocation     string `json:"allocation,omitempty" jsonschema:"allocation id or worker IP; narrows the guided query to that allocation"`
	From           string `json:"from,omitempty" jsonschema:"optional range start, RFC3339 or YYYY-MM-DD HH:MM:SS"`
	To             string `json:"to,omitempty" jsonschema:"optional range end, RFC3339 or YYYY-MM-DD HH:MM:SS"`
	Search         string `json:"search,omitempty" jsonschema:"optional substring matched against the log body"`
	Preset         string `json:"preset,omitempty" jsonschema:"optional guided preset; errors selects severity error"`
	MaxRows        int    `json:"max_rows,omitempty" jsonschema:"maximum rows; default 50, max 2000"`
	AfterExclusive bool   `json:"after_exclusive,omitempty" jsonschema:"exclusive lower bound on the time range"`
}

type prometheusQueryInput struct {
	BucketID   string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Query      string `json:"query,omitempty" jsonschema:"PromQL expression; default up, scoped with kive_job and instance when job or allocation is set"`
	Job        string `json:"job,omitempty" jsonschema:"job name; scopes the query with the kive_job label"`
	Allocation string `json:"allocation,omitempty" jsonschema:"allocation id or worker IP; scopes instance to that worker. Requires job"`
	Start      string `json:"start,omitempty" jsonschema:"range start as a Prometheus timestamp; set with end and step"`
	End        string `json:"end,omitempty" jsonschema:"range end as a Prometheus timestamp; set with start and step"`
	Step       string `json:"step,omitempty" jsonschema:"range step in seconds; set with start and end"`
}

type prometheusMetricsInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Job      string `json:"job,omitempty" jsonschema:"job name; required. Lists series with this kive_job label"`
	Q        string `json:"q,omitempty" jsonschema:"optional case-insensitive substring filter on the metric name"`
}

func (s *Server) mcpClickHouseLogs(ctx context.Context, _ *mcp.CallToolRequest, in clickhouseLogsInput) (*mcp.CallToolResult, any, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, nil, err
	}
	if !s.store.observeFeatureEnabled(in.BucketID) {
		return nil, nil, errObserveFeatureDisabled
	}

	maxRows := mcpLimit(in.MaxRows, mcpClickHouseDefaultMaxRows, observeHardMaxRows)
	search := strings.TrimSpace(in.Search)
	if len(search) > observeMaxSearchLen {
		return nil, nil, fmt.Errorf("search too long")
	}
	preset := strings.TrimSpace(in.Preset)
	if err := validateObservePreset(preset); err != nil {
		return nil, nil, err
	}
	fromUTC, err := parseObserveUTC(in.From)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid from: %s", err.Error())
	}
	toUTC, err := parseObserveUTC(in.To)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid to: %s", err.Error())
	}
	if fromUTC != "" && toUTC != "" && fromUTC >= toUTC {
		return nil, nil, fmt.Errorf("from must be earlier than to")
	}

	sqlText := strings.TrimSpace(in.SQL)
	job := strings.TrimSpace(in.Job)
	scope, err := s.resolveDebugAllocation(in.BucketID, job, in.Allocation)
	if err != nil {
		return nil, nil, err
	}
	if sqlText != "" && scope.ID != "" {
		return nil, nil, fmt.Errorf("allocation is not applied to custom sql; omit sql or filter Allocation in the statement")
	}
	if sqlText == "" && job == "" {
		return nil, nil, fmt.Errorf("job is required")
	}
	var execSQL, displaySQL string
	var params map[string]string
	if sqlText == "" {
		execSQL, displaySQL, params = buildDefaultObserveSQL(
			job, scope.ID, search, fromUTC, toUTC, maxRows, preset, in.AfterExclusive,
		)
		if err := validateGeneratedObserveSQL(execSQL); err != nil {
			return nil, nil, fmt.Errorf("internal: generated query failed validation: %s", err.Error())
		}
	} else {
		execSQL, displaySQL, err = prepareObserveSQL(sqlText, maxRows)
		if err != nil {
			return nil, nil, err
		}
	}

	s.maybeEnsureAutoObserveConf(in.BucketID)
	dsn, source, err := resolveBucketClickHouseDSN(s.store.path(in.BucketID), s.opts.ClickHouseDSN)
	if err != nil {
		return nil, nil, err
	}
	if dsn == "" {
		out := map[string]any{
			"configured": false,
			"source":     source,
			"columns":    []any{},
			"rows":       []any{},
			"row_count":  0,
			"elapsed_ms": 0,
			"truncated":  false,
			"sql":        "",
		}
		addDebugScope(out, job, scope)
		return nil, out, nil
	}

	if !s.observeQueryLimiter.tryAcquire(in.BucketID) {
		return nil, nil, fmt.Errorf("too many concurrent ClickHouse queries for this bucket; wait for one to finish")
	}
	defer s.observeQueryLimiter.release(in.BucketID)

	ctx, cancel := context.WithTimeout(ctx, observeQueryTimeout)
	defer cancel()
	columns, rows, elapsedMs, err := s.execClickHouseQuery(ctx, s.store.path(in.BucketID), dsn, execSQL, params)
	if err != nil {
		if ctx.Err() != nil || isTimeoutErr(err) {
			return nil, nil, fmt.Errorf("clickhouse query timed out")
		}
		return nil, nil, err
	}
	truncated := false
	if execSQL != displaySQL {
		truncated = len(rows) > maxRows
		if truncated {
			rows = rows[:maxRows]
		}
	} else if maxRows > 0 {
		truncated = len(rows) >= maxRows
	}
	columns = normalizeObserveColumns(columns)
	rows = normalizeObserveRows(rows)
	out := map[string]any{
		"configured": true,
		"source":     source,
		"columns":    columns,
		"rows":       rows,
		"row_count":  len(rows),
		"elapsed_ms": elapsedMs,
		"truncated":  truncated,
		"sql":        displaySQL,
	}
	addDebugScope(out, job, scope)
	if err := mcpFits(out); err != nil {
		return nil, nil, err
	}
	return nil, out, nil
}

func (s *Server) mcpPrometheusQuery(ctx context.Context, _ *mcp.CallToolRequest, in prometheusQueryInput) (*mcp.CallToolResult, any, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, nil, err
	}
	if !s.store.observeFeatureEnabled(in.BucketID) {
		return nil, nil, errObserveFeatureDisabled
	}

	job := strings.TrimSpace(in.Job)
	scope, err := s.resolveDebugAllocation(in.BucketID, job, in.Allocation)
	if err != nil {
		return nil, nil, err
	}
	query, err := scopePromQL(in.Query, debugPromMatchers(job, scope.WorkerIP))
	if err != nil {
		return nil, nil, err
	}
	if query == "" {
		return nil, nil, fmt.Errorf("query or job is required")
	}
	if len(query) > observePrometheusMaxQuery {
		return nil, nil, fmt.Errorf("query too long")
	}
	start := strings.TrimSpace(in.Start)
	end := strings.TrimSpace(in.End)
	step := strings.TrimSpace(in.Step)
	rangeQuery := start != "" || end != "" || step != ""
	if rangeQuery {
		var err error
		start, end, step, err = parseObservePrometheusRangeParams(url.Values{
			"start": {start},
			"end":   {end},
			"step":  {step},
		})
		if err != nil {
			return nil, nil, err
		}
	}

	s.maybeEnsureAutoObserveConf(in.BucketID)
	baseURL, source, err := s.resolveBucketPrometheusURL(in.BucketID)
	if err != nil {
		return nil, nil, err
	}
	resultType := "vector"
	promPath := observePrometheusPathQuery
	if rangeQuery {
		resultType = "matrix"
		promPath = observePrometheusPathRange
	}
	if baseURL == "" {
		out := map[string]any{
			"configured":     false,
			"source":         source,
			"prometheus_url": "",
			"status":         "success",
			"query":          query,
			"data": map[string]any{
				"resultType": resultType,
				"result":     []any{},
			},
		}
		addDebugScope(out, job, scope)
		return nil, out, nil
	}

	ctx, cancel := context.WithTimeout(ctx, observePrometheusTimeout)
	defer cancel()
	payload, err := s.fetchPrometheusQuery(ctx, in.BucketID, s.store.path(in.BucketID), baseURL, promPath, buildPromParams(rangeQuery, query, start, end, step))
	if err != nil {
		if errors.Is(err, errPrometheusBusy) {
			return nil, nil, err
		}
		if ctx.Err() != nil || isTimeoutErr(err) {
			return nil, nil, fmt.Errorf("prometheus query timed out")
		}
		return nil, nil, fmt.Errorf("%s", prometheusReachabilityError(err))
	}
	data, err := decodePrometheusData(payload.Data)
	if err != nil {
		return nil, nil, fmt.Errorf("decode prometheus json: %w", err)
	}
	if data == nil {
		data = map[string]any{}
	}
	out := map[string]any{
		"configured":     true,
		"source":         source,
		"prometheus_url": redactURLPassword(baseURL),
		"status":         payload.Status,
		"query":          query,
		"data":           data,
	}
	addDebugScope(out, job, scope)
	if payload.Error != "" {
		out["error"] = payload.Error
	}
	if payload.ErrorType != "" {
		out["errorType"] = payload.ErrorType
	}
	if err := mcpFits(out); err != nil {
		return nil, nil, err
	}
	return nil, out, nil
}

func (s *Server) mcpPrometheusMetrics(ctx context.Context, _ *mcp.CallToolRequest, in prometheusMetricsInput) (*mcp.CallToolResult, observePrometheusMetricsResult, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, observePrometheusMetricsResult{}, err
	}
	if !s.store.observeFeatureEnabled(in.BucketID) {
		return nil, observePrometheusMetricsResult{}, errObserveFeatureDisabled
	}
	out, err := s.listPrometheusJobMetrics(ctx, in.BucketID, in.Job, in.Q)
	if err != nil {
		if errors.Is(err, errPrometheusBusy) {
			return nil, observePrometheusMetricsResult{}, err
		}
		if ctx.Err() != nil || isTimeoutErr(err) {
			return nil, observePrometheusMetricsResult{}, fmt.Errorf("prometheus query timed out")
		}
		return nil, observePrometheusMetricsResult{}, fmt.Errorf("%s", prometheusReachabilityError(err))
	}
	return nil, out, nil
}

type debugAllocation struct {
	ID       string
	WorkerIP string
}

func (s *Server) resolveDebugAllocation(bucketID, job, allocation string) (debugAllocation, error) {
	allocation = strings.TrimSpace(allocation)
	if allocation == "" {
		return debugAllocation{}, nil
	}
	if strings.TrimSpace(job) == "" {
		return debugAllocation{}, fmt.Errorf("job is required when allocation is set")
	}
	raw, err := s.store.catAllocations(bucketID, job, "", "", false, false, false)
	if err != nil {
		return debugAllocation{}, err
	}
	rows, _ := raw.([]map[string]any)
	if found, ok := matchDebugAllocation(rows, allocation); ok {
		return found, nil
	}
	return debugAllocation{}, fmt.Errorf("allocation %q not found for job %q", allocation, job)
}

// decodePrometheusData unmarshals a Prometheus data payload. Tests call the
// default with a truncated document because a valid API body never is.
var decodePrometheusData = func(raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var data any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	return data, nil
}

// matchDebugAllocation finds a catalog row for an allocation id or worker IP.
// catAllocations does not emit blank ids, so tests call this with those rows.
func matchDebugAllocation(rows []map[string]any, allocation string) (debugAllocation, bool) {
	for _, row := range rows {
		id, _ := row["allocation_id"].(string)
		ip, _ := row["worker_ip"].(string)
		if allocation != id && allocation != ip {
			continue
		}
		if id == "" || ip == "" {
			continue
		}
		return debugAllocation{ID: id, WorkerIP: ip}, true
	}
	return debugAllocation{}, false
}

func addDebugScope(out map[string]any, job string, scope debugAllocation) {
	if job != "" {
		out["job"] = job
	}
	if scope.ID != "" {
		out["allocation_id"] = scope.ID
	}
	if scope.WorkerIP != "" {
		out["worker_ip"] = scope.WorkerIP
	}
}

func debugPromMatchers(job, workerIP string) []string {
	var matchers []string
	if job != "" {
		matchers = append(matchers, `kive_job="`+promLabelValue(job)+`"`)
	}
	if workerIP != "" {
		matchers = append(matchers, `instance=~"^`+promLabelValue(regexp.QuoteMeta(workerIP))+`:.*"`)
	}
	return matchers
}

func promLabelValue(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	return value
}

// scopePromQL inserts job and allocation matchers into a PromQL expression.
// An empty query with matchers becomes up{...}. An empty query without matchers stays empty.
func scopePromQL(query string, matchers []string) (string, error) {
	query = strings.TrimSpace(query)
	if len(matchers) == 0 {
		return query, nil
	}
	extra := strings.Join(matchers, ",")
	if query == "" {
		return "up{" + extra + "}", nil
	}
	inString := false
	escaped := false
	for i := 0; i < len(query); i++ {
		c := query[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			continue
		}
		if c == '{' {
			return query[:i+1] + extra + "," + query[i+1:], nil
		}
		if c == '[' {
			return query[:i] + "{" + extra + "}" + query[i:], nil
		}
	}
	start := 0
	for start < len(query) && !isPromIdent(query[start]) {
		start++
	}
	if start == len(query) {
		return "", fmt.Errorf("query has no metric to scope")
	}
	end := start
	for end < len(query) && isPromIdent(query[end]) {
		end++
	}
	return query[:end] + "{" + extra + "}" + query[end:], nil
}

func isPromIdent(c byte) bool {
	return c == '_' || c == ':' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}
