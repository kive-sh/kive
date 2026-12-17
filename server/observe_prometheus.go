// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kive/bucket"
	"kive/workspace"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	observePrometheusMaxQuery        = 8192
	observePrometheusMaxBody         = 16 << 20
	observePrometheusPathQuery       = "/api/v1/query"
	observePrometheusPathRange       = "/api/v1/query_range"
	observePrometheusPathReady       = "/-/ready"
	observePrometheusPathMetricNames = "/api/v1/label/__name__/values"
	observePrometheusMaxBatch        = 8
	observePrometheusMaxBatchBody    = 256 << 10
	observePrometheusBatchConcurrent = 4
	// observePrometheusMaxInFlightPerBucket is the process-wide cap on
	// concurrent PromQL (instant, range, label values, and /alerts) to one bucket's
	// Prometheus. Per-POST limits cannot protect the backend when many
	// tabs or users issue batches at once. The response cache and
	// single-flight collapse duplicate load, so this can stay modest.
	observePrometheusMaxInFlightPerBucket = 4
)

// errPrometheusBusy is returned when the per-bucket in-flight limit stays
// saturated past the acquire grace, so the caller fails fast (HTTP 429 / a
// per-item "busy" result) instead of holding a browser socket for the full
// query timeout.
var errPrometheusBusy = errors.New("prometheus busy, retry")

// Overridable in tests for timeout coverage.
var observePrometheusTimeout = 15 * time.Second

// observePrometheusAcquireGrace bounds how long a query waits for an in-flight
// slot before failing fast. Overridable in tests.
var observePrometheusAcquireGrace = 3 * time.Second

func (s *Server) handleObservePrometheusStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("bucketId")
	if _, err := s.store.get(id); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if !s.requireObserveFeature(w, id) {
		return
	}
	writeJSON(w, http.StatusOK, s.prometheusStatus(r.Context(), id))
}

func (s *Server) prometheusStatus(ctx context.Context, id string) map[string]any {
	s.maybeEnsureAutoObserveConf(id)
	baseURL, source, err := s.resolveBucketPrometheusURL(id)
	if err != nil {
		return map[string]any{
			"configured": false,
			"ok":         false,
			"source":     source,
			"error":      err.Error(),
		}
	}
	if baseURL == "" {
		return map[string]any{
			"configured": false,
			"ok":         false,
			"source":     source,
		}
	}
	ctx, cancel := context.WithTimeout(ctx, observePingTimeout)
	defer cancel()
	if err := s.pingPrometheus(ctx, s.store.path(id), baseURL); err != nil {
		return map[string]any{
			"configured": true,
			"ok":         false,
			"source":     source,
			"error":      prometheusReachabilityError(err),
		}
	}
	return map[string]any{
		"configured": true,
		"ok":         true,
		"source":     source,
	}
}

// newPromRequest builds a Prometheus HTTP request. http.NewRequest accepts
// "http://[", so tests replace this to cover the error return.
var newPromRequest = http.NewRequestWithContext

func (s *Server) pingPrometheus(ctx context.Context, bucketDir, baseURL string) error {
	ignoreValidation := false
	if cfg, err := loadBucketObserveConf(bucketDir); err == nil {
		ignoreValidation = cfg.PrometheusTLSSkipVerify
	}
	client, err := s.prometheusHTTPClient(bucketDir, baseURL, ignoreValidation)
	if err != nil {
		return err
	}
	client.Timeout = clientTimeoutFromContext(ctx, observePingTimeout)
	endpoint := strings.TrimRight(baseURL, "/") + observePrometheusPathReady
	req, err := newPromRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("prometheus request: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("prometheus: %s", resp.Status)
	}
	return nil
}

func (s *Server) handleObservePrometheusQuery(w http.ResponseWriter, r *http.Request) {
	s.handleObservePrometheusProxy(w, r, observePrometheusPathQuery, false)
}

func (s *Server) handleObservePrometheusQueryRange(w http.ResponseWriter, r *http.Request) {
	s.handleObservePrometheusProxy(w, r, observePrometheusPathRange, true)
}

func (s *Server) handleObservePrometheusMetrics(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("bucketId")
	if _, err := s.store.get(id); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if !s.requireObserveFeature(w, id) {
		return
	}
	out, err := s.listPrometheusJobMetrics(r.Context(), id, r.URL.Query().Get("job"), r.URL.Query().Get("q"))
	if err != nil {
		writeObservePrometheusMetricsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func writeObservePrometheusMetricsError(w http.ResponseWriter, err error) {
	if errors.Is(err, errPrometheusBusy) {
		writeError(w, http.StatusTooManyRequests, errPrometheusBusy.Error())
		return
	}
	if isTimeoutErr(err) {
		writeError(w, http.StatusGatewayTimeout, "prometheus query timed out")
		return
	}
	if errors.Is(err, bucket.ErrInvalidJobName) || err.Error() == "job is required" {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	msg := err.Error()
	if strings.Contains(msg, "prometheus request") || strings.HasPrefix(msg, "prometheus:") ||
		strings.Contains(msg, "decode prometheus json") || strings.Contains(msg, "read prometheus response") {
		writeError(w, http.StatusBadGateway, prometheusReachabilityError(err))
		return
	}
	writeError(w, http.StatusBadRequest, msg)
}

func (s *Server) handleObservePrometheusProxy(w http.ResponseWriter, r *http.Request, promPath string, rangeQuery bool) {
	id := r.PathValue("bucketId")
	if _, err := s.store.get(id); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if !s.requireObserveFeature(w, id) {
		return
	}

	s.maybeEnsureAutoObserveConf(id)

	query := strings.TrimSpace(r.URL.Query().Get("query"))
	if query == "" {
		writeError(w, http.StatusBadRequest, "query is required")
		return
	}
	if len(query) > observePrometheusMaxQuery {
		writeError(w, http.StatusBadRequest, "query too long")
		return
	}

	var start, end, step string
	if rangeQuery {
		var err error
		start, end, step, err = parseObservePrometheusRangeParams(r.URL.Query())
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	baseURL, source, err := s.resolveBucketPrometheusURL(id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if baseURL == "" {
		resultType := "vector"
		if rangeQuery {
			resultType = "matrix"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"configured":     false,
			"source":         source,
			"prometheus_url": "",
			"status":         "success",
			"data": map[string]any{
				"resultType": resultType,
				"result":     []any{},
			},
		})
		return
	}

	params := buildPromParams(rangeQuery, query, start, end, step)

	ctx, cancel := context.WithTimeout(r.Context(), observePrometheusTimeout)
	defer cancel()
	payload, err := s.fetchPrometheusQuery(ctx, id, s.store.path(id), baseURL, promPath, params)
	if err != nil {
		if errors.Is(err, errPrometheusBusy) {
			writeError(w, http.StatusTooManyRequests, errPrometheusBusy.Error())
			return
		}
		if ctx.Err() != nil || isTimeoutErr(err) {
			writeError(w, http.StatusGatewayTimeout, "prometheus query timed out")
			return
		}
		writeError(w, http.StatusBadGateway, prometheusReachabilityError(err))
		return
	}

	out := map[string]any{
		"configured":     true,
		"source":         source,
		"prometheus_url": redactURLPassword(baseURL),
		"status":         payload.Status,
		"data":           payload.Data,
	}
	if payload.Error != "" {
		out["error"] = payload.Error
	}
	if payload.ErrorType != "" {
		out["errorType"] = payload.ErrorType
	}
	writeJSON(w, http.StatusOK, out)
}

func buildPromParams(rangeQuery bool, query, start, end, step string) url.Values {
	params := url.Values{}
	params.Set("query", query)
	if rangeQuery {
		params.Set("start", start)
		params.Set("end", end)
		params.Set("step", step)
	}
	return params
}

type observePrometheusBatchItem struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Query string `json:"query"`
	Start string `json:"start"`
	End   string `json:"end"`
	Step  string `json:"step"`
}

type observePrometheusBatchRequest struct {
	Queries []observePrometheusBatchItem `json:"queries"`
}

type observePrometheusBatchResult struct {
	ID        string          `json:"id"`
	Status    string          `json:"status"`
	Data      json.RawMessage `json:"data,omitempty"`
	Error     string          `json:"error,omitempty"`
	ErrorType string          `json:"errorType,omitempty"`
}

func (s *Server) handleObservePrometheusBatch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("bucketId")
	if _, err := s.store.get(id); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if !s.requireObserveFeature(w, id) {
		return
	}

	s.maybeEnsureAutoObserveConf(id)

	r.Body = http.MaxBytesReader(w, r.Body, observePrometheusMaxBatchBody)
	var reqBody observePrometheusBatchRequest
	if err := json.NewDecoder(r.Body).Decode(&reqBody); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	items := reqBody.Queries
	if len(items) == 0 {
		writeError(w, http.StatusBadRequest, "queries is required")
		return
	}
	if len(items) > observePrometheusMaxBatch {
		writeError(w, http.StatusBadRequest, "too many queries")
		return
	}

	rangeQueries := make([]bool, len(items))
	params := make([]url.Values, len(items))
	ids := make([]string, len(items))
	seen := make(map[string]bool, len(items))
	for i, it := range items {
		itemID := strings.TrimSpace(it.ID)
		if itemID == "" {
			writeError(w, http.StatusBadRequest, "id is required")
			return
		}
		if seen[itemID] {
			writeError(w, http.StatusBadRequest, "duplicate id")
			return
		}
		seen[itemID] = true
		ids[i] = itemID

		query := strings.TrimSpace(it.Query)
		if query == "" {
			writeError(w, http.StatusBadRequest, "query is required")
			return
		}
		if len(query) > observePrometheusMaxQuery {
			writeError(w, http.StatusBadRequest, "query too long")
			return
		}

		var start, end, step string
		switch it.Kind {
		case "instant":
			rangeQueries[i] = false
		case "range":
			rangeQueries[i] = true
			var err error
			start, end, step, err = parseObservePrometheusRangeParams(url.Values{
				"start": {it.Start},
				"end":   {it.End},
				"step":  {it.Step},
			})
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
		default:
			writeError(w, http.StatusBadRequest, "invalid kind")
			return
		}
		params[i] = buildPromParams(rangeQueries[i], query, start, end, step)
	}

	baseURL, source, err := s.resolveBucketPrometheusURL(id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	results := make([]observePrometheusBatchResult, len(items))
	if baseURL == "" {
		for i := range items {
			resultType := "vector"
			if rangeQueries[i] {
				resultType = "matrix"
			}
			results[i] = observePrometheusBatchResult{
				ID:     ids[i],
				Status: "success",
				Data:   json.RawMessage(`{"resultType":"` + resultType + `","result":[]}`),
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"configured":     false,
			"source":         source,
			"prometheus_url": "",
			"results":        results,
		})
		return
	}

	bucketDir := s.store.path(id)
	batchCtx, cancel := context.WithTimeout(r.Context(), observePrometheusTimeout)
	defer cancel()

	sem := make(chan struct{}, observePrometheusBatchConcurrent)
	var wg sync.WaitGroup
	for i := range items {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-batchCtx.Done():
				results[i] = observePrometheusBatchResult{
					ID: ids[i], Status: "error", Error: "prometheus query timed out",
				}
				return
			}

			promPath := observePrometheusPathQuery
			if rangeQueries[i] {
				promPath = observePrometheusPathRange
			}

			payload, err := s.fetchPrometheusQuery(batchCtx, id, bucketDir, baseURL, promPath, params[i])
			if err != nil {
				msg := prometheusReachabilityError(err)
				if batchCtx.Err() != nil || isTimeoutErr(err) {
					msg = "prometheus query timed out"
				}
				results[i] = observePrometheusBatchResult{ID: ids[i], Status: "error", Error: msg}
				return
			}
			results[i] = observePrometheusBatchResult{
				ID:        ids[i],
				Status:    "success",
				Data:      payload.Data,
				Error:     payload.Error,
				ErrorType: payload.ErrorType,
			}
		}(i)
	}
	wg.Wait()

	writeJSON(w, http.StatusOK, map[string]any{
		"configured":     true,
		"source":         source,
		"prometheus_url": redactURLPassword(baseURL),
		"results":        results,
	})
}

func parseObservePrometheusRangeParams(q url.Values) (start, end, step string, err error) {
	start = strings.TrimSpace(q.Get("start"))
	end = strings.TrimSpace(q.Get("end"))
	step = strings.TrimSpace(q.Get("step"))
	if start == "" || end == "" || step == "" {
		return "", "", "", fmt.Errorf("start, end, and step are required")
	}
	startF, err := strconv.ParseFloat(start, 64)
	if err != nil {
		return "", "", "", fmt.Errorf("invalid start")
	}
	endF, err := strconv.ParseFloat(end, 64)
	if err != nil {
		return "", "", "", fmt.Errorf("invalid end")
	}
	stepF, err := strconv.ParseFloat(step, 64)
	if err != nil {
		return "", "", "", fmt.Errorf("invalid step")
	}
	if stepF <= 0 {
		return "", "", "", fmt.Errorf("step must be positive")
	}
	if startF > endF {
		return "", "", "", fmt.Errorf("start must be <= end")
	}
	return start, end, step, nil
}

type prometheusQueryAPIResponse struct {
	Status    string          `json:"status"`
	Data      json.RawMessage `json:"data"`
	Error     string          `json:"error"`
	ErrorType string          `json:"errorType"`
}

// fetchPrometheusQuery serves the query from the short-TTL response cache when
// possible, collapses identical concurrent queries via single-flight, and
// otherwise fetches from Prometheus (bounded by the in-flight limiter).
func (s *Server) fetchPrometheusQuery(ctx context.Context, bucketID, bucketDir, baseURL, promPath string, params url.Values) (prometheusQueryAPIResponse, error) {
	key := promCacheKey(bucketID, promPath, params)
	ttl := promCacheTTL(promPath, params)
	resp, _, err := s.promCache.do(ctx, key, ttl, func() (prometheusQueryAPIResponse, error) {
		return s.fetchPrometheusQueryUncached(ctx, bucketID, bucketDir, baseURL, promPath, params)
	})
	return resp, err
}

func (s *Server) fetchPrometheusQueryUncached(ctx context.Context, bucketID, bucketDir, baseURL, promPath string, params url.Values) (prometheusQueryAPIResponse, error) {
	if err := s.prometheusLimiter.acquire(ctx, bucketID); err != nil {
		return prometheusQueryAPIResponse{}, err
	}
	defer s.prometheusLimiter.release(bucketID)

	endpoint := strings.TrimRight(baseURL, "/") + promPath + "?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return prometheusQueryAPIResponse{}, err
	}
	// Intentionally do not copy browser Cookie/Authorization headers.
	ignoreValidation := false
	if cfg, err := loadBucketObserveConf(bucketDir); err == nil {
		ignoreValidation = cfg.PrometheusTLSSkipVerify
	}
	client, err := s.prometheusHTTPClient(bucketDir, baseURL, ignoreValidation)
	if err != nil {
		return prometheusQueryAPIResponse{}, err
	}
	client.Timeout = clientTimeoutFromContext(ctx, observePrometheusTimeout)

	resp, err := client.Do(req)
	if err != nil {
		return prometheusQueryAPIResponse{}, fmt.Errorf("prometheus request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, observePrometheusMaxBody))
	if err != nil {
		return prometheusQueryAPIResponse{}, fmt.Errorf("read prometheus response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(body))
		if msg == "" {
			msg = resp.Status
		}
		return prometheusQueryAPIResponse{}, fmt.Errorf("prometheus: %s", msg)
	}
	var parsed prometheusQueryAPIResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return prometheusQueryAPIResponse{}, fmt.Errorf("decode prometheus json: %w", err)
	}
	if parsed.Status != "" && parsed.Status != "success" {
		msg := strings.TrimSpace(parsed.Error)
		if msg == "" {
			msg = parsed.Status
		}
		return prometheusQueryAPIResponse{}, fmt.Errorf("prometheus: %s", msg)
	}
	if len(parsed.Data) == 0 {
		parsed.Data = json.RawMessage(`{"resultType":"vector","result":[]}`)
	}
	return parsed, nil
}

type observePrometheusMetricsResult struct {
	Configured    bool     `json:"configured" jsonschema:"true when a Prometheus URL is configured"`
	Source        string   `json:"source" jsonschema:"observe.conf, allocation, or empty"`
	PrometheusURL string   `json:"prometheus_url" jsonschema:"Prometheus base URL with any password redacted"`
	Job           string   `json:"job" jsonschema:"job name used as the kive_job matcher"`
	Metrics       []string `json:"metrics" jsonschema:"sorted metric names"`
	Truncated     bool     `json:"truncated" jsonschema:"true when names were dropped to stay within 32KB; pass q to narrow"`
}

type prometheusLabelValuesAPIResponse struct {
	Status    string   `json:"status"`
	Data      []string `json:"data"`
	Error     string   `json:"error"`
	ErrorType string   `json:"errorType"`
}

func parsePrometheusMetricsJob(job string) (string, error) {
	job = strings.TrimSpace(job)
	if job == "" {
		return "", fmt.Errorf("job is required")
	}
	if err := workspace.ValidateJobName(job); err != nil {
		return "", err
	}
	return job, nil
}

func (s *Server) listPrometheusJobMetrics(ctx context.Context, bucketID, job, q string) (observePrometheusMetricsResult, error) {
	job, err := parsePrometheusMetricsJob(job)
	if err != nil {
		return observePrometheusMetricsResult{}, err
	}

	s.maybeEnsureAutoObserveConf(bucketID)
	baseURL, source, err := s.resolveBucketPrometheusURL(bucketID)
	if err != nil {
		return observePrometheusMetricsResult{}, err
	}
	if baseURL == "" {
		return observePrometheusMetricsResult{
			Configured:    false,
			Source:        source,
			PrometheusURL: "",
			Job:           job,
			Metrics:       []string{},
		}, nil
	}

	ctx, cancel := context.WithTimeout(ctx, observePrometheusTimeout)
	defer cancel()
	matcher := `{kive_job="` + promLabelValue(job) + `"}`
	names, err := s.fetchPrometheusLabelValues(ctx, bucketID, s.store.path(bucketID), baseURL, []string{matcher})
	if err != nil {
		return observePrometheusMetricsResult{}, err
	}
	out := observePrometheusMetricsResult{
		Configured:    true,
		Source:        source,
		PrometheusURL: redactURLPassword(baseURL),
		Job:           job,
		Metrics:       filterMetricNames(names, q),
	}
	return fitPrometheusMetrics(out), nil
}

func (s *Server) fetchPrometheusLabelValues(ctx context.Context, bucketID, bucketDir, baseURL string, matchers []string) ([]string, error) {
	if err := s.prometheusLimiter.acquire(ctx, bucketID); err != nil {
		return nil, err
	}
	defer s.prometheusLimiter.release(bucketID)

	params := url.Values{}
	for _, matcher := range matchers {
		params.Add("match[]", matcher)
	}
	endpoint := strings.TrimRight(baseURL, "/") + observePrometheusPathMetricNames
	if encoded := params.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}
	req, err := newPromRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	ignoreValidation := false
	if cfg, err := loadBucketObserveConf(bucketDir); err == nil {
		ignoreValidation = cfg.PrometheusTLSSkipVerify
	}
	client, err := s.prometheusHTTPClient(bucketDir, baseURL, ignoreValidation)
	if err != nil {
		return nil, err
	}
	client.Timeout = clientTimeoutFromContext(ctx, observePrometheusTimeout)

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("prometheus request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, observePrometheusMaxBody))
	if err != nil {
		return nil, fmt.Errorf("read prometheus response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(body))
		if msg == "" {
			msg = resp.Status
		}
		return nil, fmt.Errorf("prometheus: %s", msg)
	}
	var parsed prometheusLabelValuesAPIResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode prometheus json: %w", err)
	}
	if parsed.Status != "" && parsed.Status != "success" {
		msg := strings.TrimSpace(parsed.Error)
		if msg == "" {
			msg = parsed.Status
		}
		return nil, fmt.Errorf("prometheus: %s", msg)
	}
	if parsed.Data == nil {
		return []string{}, nil
	}
	return parsed.Data, nil
}

func filterMetricNames(names []string, q string) []string {
	q = strings.ToLower(strings.TrimSpace(q))
	out := make([]string, 0, len(names))
	for _, name := range names {
		if name == "" {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(name), q) {
			continue
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func fitPrometheusMetrics(out observePrometheusMetricsResult) observePrometheusMetricsResult {
	if out.Metrics == nil {
		out.Metrics = []string{}
	}
	if mcpFits(out) == nil {
		return out
	}
	names := out.Metrics
	lo, hi := 0, len(names)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		out.Metrics = names[:mid]
		out.Truncated = true
		if mcpFits(out) == nil {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	out.Truncated = true
	if lo == 0 {
		out.Metrics = []string{}
	} else {
		out.Metrics = names[:lo]
	}
	return out
}

// clientTimeoutFromContext bounds http.Client.Timeout to the remaining
// request deadline so queued batch queries cannot stack a fresh 15s each.
func clientTimeoutFromContext(ctx context.Context, fallback time.Duration) time.Duration {
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return time.Millisecond
		}
		return remaining
	}
	return fallback
}

// prometheusInFlightLimiter bounds concurrent PromQL from this process to one
// bucket's Prometheus (dashboard batches, single queries, label values, and alerts).
type promFlight struct {
	ch        chan struct{}
	inFlight  int
	forgotten bool
}

type prometheusInFlightLimiter struct {
	mu   sync.Mutex
	sems map[string]*promFlight
	max  int
}

func newPrometheusInFlightLimiter(max int) *prometheusInFlightLimiter {
	if max < 1 {
		max = 1
	}
	return &prometheusInFlightLimiter{sems: make(map[string]*promFlight), max: max}
}

// slot returns the bucket semaphore, creating it when missing. Tests use it to
// populate the map; acquire counts in-flight work through begin.
func (l *prometheusInFlightLimiter) slot(bucketID string) *promFlight {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sems[bucketID] == nil {
		l.sems[bucketID] = &promFlight{ch: make(chan struct{}, l.max)}
	}
	return l.sems[bucketID]
}

func (l *prometheusInFlightLimiter) begin(bucketID string) *promFlight {
	l.mu.Lock()
	defer l.mu.Unlock()
	slot := l.sems[bucketID]
	if slot == nil {
		slot = &promFlight{ch: make(chan struct{}, l.max)}
		l.sems[bucketID] = slot
	}
	slot.inFlight++
	return slot
}

func (l *prometheusInFlightLimiter) finish(bucketID string, slot *promFlight, releaseToken bool) {
	if slot == nil {
		return
	}
	if releaseToken {
		select {
		case <-slot.ch:
		default:
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if slot.inFlight > 0 {
		slot.inFlight--
	}
	if slot.forgotten && slot.inFlight == 0 && l.sems[bucketID] == slot {
		delete(l.sems, bucketID)
	}
}

func (l *prometheusInFlightLimiter) acquire(ctx context.Context, bucketID string) error {
	if l == nil {
		return nil
	}
	slot := l.begin(bucketID)
	acquired := false
	defer func() {
		if !acquired {
			l.finish(bucketID, slot, false)
		}
	}()
	select {
	case slot.ch <- struct{}{}:
		acquired = true
		return nil
	default:
	}
	grace := observePrometheusAcquireGrace
	if grace <= 0 {
		return errPrometheusBusy
	}
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case slot.ch <- struct{}{}:
		acquired = true
		return nil
	case <-timer.C:
		return errPrometheusBusy
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *prometheusInFlightLimiter) forget(bucketID string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	slot := l.sems[bucketID]
	if slot == nil {
		return
	}
	if slot.inFlight == 0 {
		delete(l.sems, bucketID)
		return
	}
	slot.forgotten = true
}

func (l *prometheusInFlightLimiter) release(bucketID string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	slot := l.sems[bucketID]
	l.mu.Unlock()
	l.finish(bucketID, slot, true)
}
