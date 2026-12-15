// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	alertSamplerInterval     = 15 * time.Second
	alertHistoryDefaultLimit = 100
	alertHistoryMaxLimit     = 500
	alertStateResolved       = "resolved"
)

const alertHistoryCreateTable = `CREATE TABLE IF NOT EXISTS kive.alert_history (
  BucketID String,
  ObservedAt DateTime64(3, 'UTC'),
  Fingerprint String,
  Name String,
  State LowCardinality(String),
  Labels Map(String, String),
  Annotations Map(String, String),
  Value String,
  ActiveAt DateTime64(3, 'UTC'),
  Severity LowCardinality(String)
) ENGINE = MergeTree
ORDER BY (BucketID, Fingerprint, ObservedAt)
TTL ObservedAt + INTERVAL 30 DAY`

type alertHistoryRow struct {
	BucketID    string            `json:"BucketID"`
	ObservedAt  string            `json:"ObservedAt"`
	Fingerprint string            `json:"Fingerprint"`
	Name        string            `json:"Name"`
	State       string            `json:"State"`
	Labels      map[string]string `json:"Labels"`
	Annotations map[string]string `json:"Annotations"`
	Value       string            `json:"Value"`
	ActiveAt    string            `json:"ActiveAt"`
	Severity    string            `json:"Severity"`
}

type alertSampleState struct {
	Fingerprint string
	Name        string
	State       string
	Labels      map[string]string
	Annotations map[string]string
	Value       string
	ActiveAt    time.Time
	Severity    string
}

type alertHistoryArchive struct {
	server *Server
	ddlMu  sync.Mutex
	ddlOK  map[string]struct{}

	sampleMu sync.Mutex
	last     map[string]map[string]alertSampleState
	seeded   map[string]bool

	flightMu sync.Mutex
	flight   map[string]*sync.Mutex

	schedMu   sync.Mutex
	schedStop chan struct{}
	schedDone chan struct{}
}

func newAlertHistoryArchive(s *Server) *alertHistoryArchive {
	return &alertHistoryArchive{
		server: s,
		ddlOK:  make(map[string]struct{}),
		last:   make(map[string]map[string]alertSampleState),
		seeded: make(map[string]bool),
	}
}

func (a *alertHistoryArchive) dsnFor(bucketID string) string {
	if a == nil || a.server == nil {
		return ""
	}
	dsn, _, err := resolveBucketClickHouseDSN(a.server.store.path(bucketID), a.server.opts.ClickHouseDSN)
	if err != nil || strings.TrimSpace(dsn) == "" {
		return ""
	}
	return dsn
}

func (a *alertHistoryArchive) ensureDDL(ctx context.Context, bucketDir, dsn string) error {
	a.ddlMu.Lock()
	if _, ok := a.ddlOK[dsn]; ok {
		a.ddlMu.Unlock()
		return nil
	}
	a.ddlMu.Unlock()
	if _, err := a.server.clickHouseExec(ctx, bucketDir, dsn, runActivityCreateDB, nil, nil, ""); err != nil {
		return err
	}
	if _, err := a.server.clickHouseExec(ctx, bucketDir, dsn, alertHistoryCreateTable, nil, nil, ""); err != nil {
		return err
	}
	a.ddlMu.Lock()
	if a.ddlOK == nil {
		a.ddlOK = map[string]struct{}{}
	}
	a.ddlOK[dsn] = struct{}{}
	a.ddlMu.Unlock()
	return nil
}

func (s *Server) startAlertSampler() {
	if s == nil || s.alertHistory == nil {
		return
	}
	s.alertHistory.start()
}

func (s *Server) stopAlertSampler() {
	if s == nil || s.alertHistory == nil {
		return
	}
	s.alertHistory.stop()
}

func (a *alertHistoryArchive) start() {
	a.schedMu.Lock()
	if a.schedStop != nil {
		a.schedMu.Unlock()
		return
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	a.schedStop = stop
	a.schedDone = done
	a.schedMu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(alertSamplerInterval)
		defer ticker.Stop()
		a.tick(time.Now())
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				a.tick(time.Now())
			}
		}
	}()
}

func (a *alertHistoryArchive) stop() {
	a.schedMu.Lock()
	stop := a.schedStop
	done := a.schedDone
	a.schedStop = nil
	a.schedDone = nil
	a.schedMu.Unlock()
	if stop == nil {
		return
	}
	close(stop)
	<-done
}

func (a *alertHistoryArchive) tick(now time.Time) {
	if a == nil || a.server == nil {
		return
	}
	buckets, err := a.server.store.list("")
	if err != nil {
		log.Printf("alert sampler: list buckets: %v", err)
		return
	}
	for _, info := range buckets {
		a.tickBucket(info.ID, now)
	}
}

func (a *alertHistoryArchive) tickBucket(bucketID string, now time.Time) {
	if !a.server.store.observeFeatureEnabled(bucketID) {
		a.forgetBucket(bucketID)
		return
	}
	a.server.maybeEnsureAutoObserveConf(bucketID)
	if a.dsnFor(bucketID) == "" {
		return
	}
	baseURL, _, err := a.server.resolveBucketPrometheusURL(bucketID)
	if err != nil || strings.TrimSpace(baseURL) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), observeAlertsTimeout)
	defer cancel()
	alerts, err := a.server.fetchPrometheusAlerts(ctx, bucketID, a.server.store.path(bucketID), baseURL)
	if err != nil {
		log.Printf("alert sampler: bucket %s: %v", bucketID, err)
		return
	}
	if err := a.recordTransitions(ctx, bucketID, alerts, now); err != nil {
		log.Printf("alert sampler: bucket %s store: %v", bucketID, err)
	}
}

// sampleAlertFromLive builds a sample from a live Prometheus alert. Tests replace
// it to reach the empty-fingerprint skip, which alertFingerprint never produces.
var sampleAlertFromLive = alertSampleFromLive

func (a *alertHistoryArchive) bucketFlight(bucketID string) *sync.Mutex {
	a.flightMu.Lock()
	defer a.flightMu.Unlock()
	if a.flight == nil {
		a.flight = map[string]*sync.Mutex{}
	}
	mu := a.flight[bucketID]
	if mu == nil {
		mu = &sync.Mutex{}
		a.flight[bucketID] = mu
	}
	return mu
}

func (a *alertHistoryArchive) recordTransitions(ctx context.Context, bucketID string, alerts []map[string]any, now time.Time) error {
	mu := a.bucketFlight(bucketID)
	mu.Lock()
	defer mu.Unlock()

	current := map[string]alertSampleState{}
	for _, row := range alerts {
		state := sampleAlertFromLive(row)
		if state.Fingerprint == "" {
			continue
		}
		current[state.Fingerprint] = state
	}
	if err := a.seedBucket(ctx, bucketID); err != nil {
		return err
	}

	dashboards, err := a.server.store.listDashboardPlugins(bucketID)
	if err != nil {
		log.Printf("alert sampler: bucket %s dashboards: %v", bucketID, err)
		dashboards = nil
	}

	a.sampleMu.Lock()
	prev := a.last[bucketID]
	if prev == nil {
		prev = map[string]alertSampleState{}
	}
	a.sampleMu.Unlock()

	observed := now.UTC()
	if observed.IsZero() {
		observed = time.Now().UTC()
	}
	var inserts []alertHistoryRow
	var webhookNotifies []alertWebhookPayload
	observedRFC := formatRunActivityTime(observed)
	for fp, cur := range current {
		old, ok := prev[fp]
		if !ok || old.State != cur.State {
			archived := enrichAlertSampleForArchive(bucketID, dashboards, cur)
			inserts = append(inserts, alertRowFromSample(bucketID, observed, archived))
			if cur.State == "firing" && (!ok || old.State != "firing") {
				webhookNotifies = append(webhookNotifies, alertWebhookPayloadFromSample(bucketID, webhookEventAlertFiring, observedRFC, archived))
			}
		}
	}
	for fp, old := range prev {
		if old.State == alertStateResolved {
			continue
		}
		if _, ok := current[fp]; !ok {
			resolved := old
			resolved.State = alertStateResolved
			archived := enrichAlertSampleForArchive(bucketID, dashboards, resolved)
			inserts = append(inserts, alertRowFromSample(bucketID, observed, archived))
			if old.State == "firing" {
				webhookNotifies = append(webhookNotifies, alertWebhookPayloadFromSample(bucketID, webhookEventAlertResolved, observedRFC, archived))
			}
			current[fp] = resolved
		}
	}
	// Keep resolved fingerprints out of the live map so a later firing is a new transition.
	live := map[string]alertSampleState{}
	for fp, cur := range current {
		if cur.State == alertStateResolved {
			continue
		}
		live[fp] = cur
	}

	if len(inserts) > 0 {
		if err := a.insert(ctx, bucketID, inserts); err != nil {
			return err
		}
		bucketDir := a.server.store.path(bucketID)
		defaults := a.server.opts.WebhookEntries
		for _, payload := range webhookNotifies {
			notifyAlertWebhookAsync(context.Background(), bucketDir, defaults, payload)
		}
	}
	a.sampleMu.Lock()
	if a.last == nil {
		a.last = map[string]map[string]alertSampleState{}
	}
	a.last[bucketID] = live
	a.sampleMu.Unlock()
	return nil
}

func (a *alertHistoryArchive) seedBucket(ctx context.Context, bucketID string) error {
	a.sampleMu.Lock()
	if a.seeded[bucketID] {
		a.sampleMu.Unlock()
		return nil
	}
	a.sampleMu.Unlock()

	rows, err := a.latestByFingerprint(ctx, bucketID)
	if err != nil {
		return err
	}
	seed := map[string]alertSampleState{}
	for _, row := range rows {
		if row.State == alertStateResolved {
			continue
		}
		state := alertSampleState{
			Fingerprint: row.Fingerprint,
			Name:        row.Name,
			State:       row.State,
			Labels:      row.Labels,
			Annotations: row.Annotations,
			Value:       row.Value,
			ActiveAt:    parseRunActivityTime(row.ActiveAt),
			Severity:    row.Severity,
		}
		seed[row.Fingerprint] = state
	}
	a.sampleMu.Lock()
	if a.last == nil {
		a.last = map[string]map[string]alertSampleState{}
	}
	if a.seeded == nil {
		a.seeded = map[string]bool{}
	}
	if !a.seeded[bucketID] {
		if a.last[bucketID] == nil {
			a.last[bucketID] = seed
		}
		a.seeded[bucketID] = true
	}
	a.sampleMu.Unlock()
	return nil
}

func (a *alertHistoryArchive) forgetBucket(bucketID string) {
	a.sampleMu.Lock()
	delete(a.last, bucketID)
	delete(a.seeded, bucketID)
	a.sampleMu.Unlock()
}

var marshalAlertHistoryRow = json.Marshal

// parseAlertActiveAt parses an active_at value that the shared time parser
// rejected. Tests replace it; the default is time.Parse.
var parseAlertActiveAt = func(layout, raw string) (time.Time, error) {
	return time.Parse(layout, raw)
}

// alertWindowAt resolves an analytics window. The HTTP handler only calls it
// after normalize succeeds, so tests replace it to reach the spec error.
var alertWindowAt = alertAnalyticsWindowAt

func (a *alertHistoryArchive) insert(ctx context.Context, bucketID string, rows []alertHistoryRow) error {
	dsn := a.dsnFor(bucketID)
	if dsn == "" || len(rows) == 0 {
		return nil
	}
	bucketDir := a.server.store.path(bucketID)
	if err := a.ensureDDL(ctx, bucketDir, dsn); err != nil {
		return err
	}
	payload := bytes.Buffer{}
	for _, row := range rows {
		if row.Labels == nil {
			row.Labels = map[string]string{}
		}
		if row.Annotations == nil {
			row.Annotations = map[string]string{}
		}
		data, err := marshalAlertHistoryRow(row)
		if err != nil {
			return err
		}
		payload.Write(data)
		payload.WriteByte('\n')
	}
	sql := "INSERT INTO kive.alert_history FORMAT JSONEachRow"
	_, err := a.server.clickHouseExec(ctx, bucketDir, dsn, sql, nil, payload.Bytes(), "")
	return err
}

func (a *alertHistoryArchive) latestByFingerprint(ctx context.Context, bucketID string) ([]alertHistoryRow, error) {
	sql := `SELECT BucketID, ObservedAt, Fingerprint, Name, State, Labels, Annotations, Value, ActiveAt, Severity
FROM kive.alert_history
WHERE BucketID = {bucket:String}
ORDER BY ObservedAt DESC
LIMIT 1 BY Fingerprint`
	return a.selectRows(ctx, bucketID, sql, map[string]string{"bucket": bucketID})
}

func (a *alertHistoryArchive) listHistory(ctx context.Context, bucketID string, since time.Time, limit int) ([]alertHistoryRow, error) {
	if limit <= 0 {
		limit = alertHistoryDefaultLimit
	}
	if limit > alertHistoryMaxLimit {
		limit = alertHistoryMaxLimit
	}
	params := map[string]string{"bucket": bucketID}
	sql := `SELECT BucketID, ObservedAt, Fingerprint, Name, State, Labels, Annotations, Value, ActiveAt, Severity
FROM kive.alert_history
WHERE BucketID = {bucket:String}`
	if !since.IsZero() {
		sql += ` AND ObservedAt >= {since:DateTime64(3, 'UTC')}`
		params["since"] = formatRunActivityTime(since)
	}
	sql += fmt.Sprintf(`
ORDER BY ObservedAt DESC
LIMIT %d`, limit)
	return a.selectRows(ctx, bucketID, sql, params)
}

const (
	alertAnalyticsWindow24h = "24h"
	alertAnalyticsWindow7d  = "7d"
	alertAnalyticsWindow30d = "30d"
	alertAnalyticsTopLimit  = 100
)

type alertAnalyticsTotals struct {
	Pending  int `json:"pending" jsonschema:"pending transitions in the window"`
	Firing   int `json:"firing" jsonschema:"firing transitions in the window"`
	Resolved int `json:"resolved" jsonschema:"resolved transitions in the window"`
	Alerts   int `json:"alerts" jsonschema:"distinct alert names in the window"`
}

type alertAnalyticsBucket struct {
	Bucket   string `json:"bucket" jsonschema:"UTC hour or 8-hour start YYYY-MM-DDTHH, or day YYYY-MM-DD"`
	Pending  int    `json:"pending" jsonschema:"pending transitions in this bucket"`
	Firing   int    `json:"firing" jsonschema:"firing transitions in this bucket"`
	Resolved int    `json:"resolved" jsonschema:"resolved transitions in this bucket"`
}

type alertAnalyticsTop struct {
	Name            string `json:"name" jsonschema:"alert name"`
	Severity        string `json:"severity,omitempty" jsonschema:"most common non-empty severity in the window"`
	Firing          int    `json:"firing" jsonschema:"firing transitions"`
	Resolved        int    `json:"resolved" jsonschema:"resolved transitions"`
	MedianResolveMs *int64 `json:"median_resolve_ms,omitempty" jsonschema:"median milliseconds from each firing to the next resolved row for this name"`
}

type alertAnalyticsResult struct {
	Window          string                 `json:"window" jsonschema:"24h, 7d, or 30d"`
	Since           string                 `json:"since" jsonschema:"RFC3339 start of the window"`
	Unit            string                 `json:"unit" jsonschema:"hour, 8h, or day"`
	Totals          alertAnalyticsTotals   `json:"totals" jsonschema:"transition counts for the window"`
	MedianResolveMs *int64                 `json:"median_resolve_ms,omitempty" jsonschema:"median milliseconds from each firing to the next resolved row; omitted when nothing resolved"`
	Series          []alertAnalyticsBucket `json:"series" jsonschema:"one bucket per hour, 8 hours, or day, oldest first, gaps filled with zeros"`
	Top             []alertAnalyticsTop    `json:"top" jsonschema:"up to 100 alert names by firing count, then name"`
}

type alertAnalyticsTotalsRow struct {
	Pending  uint64 `json:"Pending"`
	Firing   uint64 `json:"Firing"`
	Resolved uint64 `json:"Resolved"`
	Alerts   uint64 `json:"Alerts"`
}

type alertAnalyticsSeriesRow struct {
	Bucket   string `json:"Bucket"`
	Pending  uint64 `json:"Pending"`
	Firing   uint64 `json:"Firing"`
	Resolved uint64 `json:"Resolved"`
}

type alertAnalyticsTopRow struct {
	Name     string `json:"Name"`
	Severity string `json:"Severity"`
	Firing   uint64 `json:"Firing"`
	Resolved uint64 `json:"Resolved"`
}

type alertAnalyticsEventRow struct {
	Name        string `json:"Name"`
	Fingerprint string `json:"Fingerprint"`
	ObservedAt  string `json:"ObservedAt"`
	State       string `json:"State"`
}

type alertAnalyticsWindow struct {
	Name  string
	Since time.Time
	Until time.Time
	Unit  string
	Keys  []string
}

func normalizeAlertAnalyticsWindow(raw string) (string, error) {
	switch strings.TrimSpace(raw) {
	case "", alertAnalyticsWindow24h:
		return alertAnalyticsWindow24h, nil
	case alertAnalyticsWindow7d, alertAnalyticsWindow30d:
		return strings.TrimSpace(raw), nil
	default:
		return "", fmt.Errorf("window must be 24h, 7d, or 30d")
	}
}

func alertAnalyticsWindowAt(name string, now time.Time) (alertAnalyticsWindow, error) {
	name, err := normalizeAlertAnalyticsWindow(name)
	if err != nil {
		return alertAnalyticsWindow{}, err
	}
	now = now.UTC()
	switch name {
	case alertAnalyticsWindow24h:
		end := now.Truncate(time.Hour)
		start := end.Add(-23 * time.Hour)
		keys := make([]string, 0, 24)
		for t := start; !t.After(end); t = t.Add(time.Hour) {
			keys = append(keys, t.Format("2006-01-02T15"))
		}
		return alertAnalyticsWindow{Name: name, Since: start, Until: end.Add(time.Hour), Unit: "hour", Keys: keys}, nil
	case alertAnalyticsWindow7d:
		// Seven UTC calendar days, three bars per day aligned to 00:00, 08:00, and 16:00.
		end := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		start := end.AddDate(0, 0, -6)
		until := end.AddDate(0, 0, 1)
		keys := make([]string, 0, 21)
		for t := start; t.Before(until); t = t.Add(8 * time.Hour) {
			keys = append(keys, t.Format("2006-01-02T15"))
		}
		return alertAnalyticsWindow{Name: name, Since: start, Until: until, Unit: "8h", Keys: keys}, nil
	default:
		end := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		start := end.AddDate(0, 0, -(30 - 1))
		keys := make([]string, 0, 30)
		for t := start; !t.After(end); t = t.AddDate(0, 0, 1) {
			keys = append(keys, t.Format("2006-01-02"))
		}
		return alertAnalyticsWindow{Name: name, Since: start, Until: end.AddDate(0, 0, 1), Unit: "day", Keys: keys}, nil
	}
}

func emptyAlertAnalytics(spec alertAnalyticsWindow) alertAnalyticsResult {
	return alertAnalyticsResult{
		Window: spec.Name,
		Since:  spec.Since.UTC().Format(time.RFC3339),
		Unit:   spec.Unit,
		Series: fillAlertAnalyticsSeries(spec.Keys, nil, spec.Unit),
		Top:    []alertAnalyticsTop{},
	}
}

func (a *alertHistoryArchive) analytics(ctx context.Context, bucketID, window string, now time.Time) (alertAnalyticsResult, error) {
	spec, err := alertAnalyticsWindowAt(window, now)
	if err != nil {
		return alertAnalyticsResult{}, err
	}
	out := emptyAlertAnalytics(spec)
	if a == nil || a.dsnFor(bucketID) == "" {
		return out, nil
	}
	params := map[string]string{
		"bucket": bucketID,
		"since":  formatRunActivityTime(spec.Since),
		"until":  formatRunActivityTime(spec.Until),
	}
	totals, err := a.analyticsTotals(ctx, bucketID, params)
	if err != nil {
		return alertAnalyticsResult{}, err
	}
	if len(totals) > 0 {
		out.Totals = alertAnalyticsTotals{
			Pending:  int(totals[0].Pending),
			Firing:   int(totals[0].Firing),
			Resolved: int(totals[0].Resolved),
			Alerts:   int(totals[0].Alerts),
		}
	}
	series, err := a.analyticsSeries(ctx, bucketID, params, spec.Unit)
	if err != nil {
		return alertAnalyticsResult{}, err
	}
	out.Series = fillAlertAnalyticsSeries(spec.Keys, series, spec.Unit)
	tops, err := a.analyticsTop(ctx, bucketID, params)
	if err != nil {
		return alertAnalyticsResult{}, err
	}
	events, err := a.analyticsEvents(ctx, bucketID, params)
	if err != nil {
		return alertAnalyticsResult{}, err
	}
	global, byName := alertResolveMillis(events)
	out.MedianResolveMs = medianMillisPtr(global)
	out.Top = make([]alertAnalyticsTop, 0, len(tops))
	for _, row := range tops {
		item := alertAnalyticsTop{
			Name:            row.Name,
			Severity:        row.Severity,
			Firing:          int(row.Firing),
			Resolved:        int(row.Resolved),
			MedianResolveMs: medianMillisPtr(byName[row.Name]),
		}
		out.Top = append(out.Top, item)
	}
	return out, nil
}

func (a *alertHistoryArchive) analyticsTotals(ctx context.Context, bucketID string, params map[string]string) ([]alertAnalyticsTotalsRow, error) {
	sql := `SELECT
  countIf(State = 'pending') AS Pending,
  countIf(State = 'firing') AS Firing,
  countIf(State = 'resolved') AS Resolved,
  uniqExact(Name) AS Alerts
FROM kive.alert_history
WHERE BucketID = {bucket:String}
  AND ObservedAt >= {since:DateTime64(3, 'UTC')}
  AND ObservedAt < {until:DateTime64(3, 'UTC')}`
	return selectRowsGeneric[alertAnalyticsTotalsRow](a, ctx, bucketID, sql, params)
}

func (a *alertHistoryArchive) analyticsSeries(ctx context.Context, bucketID string, params map[string]string, unit string) ([]alertAnalyticsSeriesRow, error) {
	// formatDateTime's timezone argument keeps the key in UTC, matching the window keys.
	bucketExpr := "formatDateTime(toStartOfDay(ObservedAt), '%Y-%m-%d', 'UTC')"
	switch unit {
	case "hour":
		bucketExpr = "formatDateTime(toStartOfHour(ObservedAt), '%Y-%m-%dT%H', 'UTC')"
	case "8h":
		// Epoch-aligned 8-hour intervals land on 00:00, 08:00, and 16:00 UTC.
		bucketExpr = "formatDateTime(toStartOfInterval(ObservedAt, INTERVAL 8 HOUR), '%Y-%m-%dT%H', 'UTC')"
	}
	sql := fmt.Sprintf(`SELECT
  %s AS Bucket,
  countIf(State = 'pending') AS Pending,
  countIf(State = 'firing') AS Firing,
  countIf(State = 'resolved') AS Resolved
FROM kive.alert_history
WHERE BucketID = {bucket:String}
  AND ObservedAt >= {since:DateTime64(3, 'UTC')}
  AND ObservedAt < {until:DateTime64(3, 'UTC')}
GROUP BY Bucket
ORDER BY Bucket`, bucketExpr)
	return selectRowsGeneric[alertAnalyticsSeriesRow](a, ctx, bucketID, sql, params)
}

func (a *alertHistoryArchive) analyticsTop(ctx context.Context, bucketID string, params map[string]string) ([]alertAnalyticsTopRow, error) {
	sql := fmt.Sprintf(`SELECT
  Name,
  arrayElement(topKIf(1)(Severity, Severity != ''), 1) AS Severity,
  countIf(State = 'firing') AS Firing,
  countIf(State = 'resolved') AS Resolved
FROM kive.alert_history
WHERE BucketID = {bucket:String}
  AND ObservedAt >= {since:DateTime64(3, 'UTC')}
  AND ObservedAt < {until:DateTime64(3, 'UTC')}
GROUP BY Name
ORDER BY Firing DESC, Name ASC
LIMIT %d`, alertAnalyticsTopLimit)
	return selectRowsGeneric[alertAnalyticsTopRow](a, ctx, bucketID, sql, params)
}

func (a *alertHistoryArchive) analyticsEvents(ctx context.Context, bucketID string, params map[string]string) ([]alertAnalyticsEventRow, error) {
	sql := `SELECT Name, Fingerprint, ObservedAt, State
FROM kive.alert_history
WHERE BucketID = {bucket:String}
  AND ObservedAt >= {since:DateTime64(3, 'UTC')}
  AND ObservedAt < {until:DateTime64(3, 'UTC')}
  AND State IN ('firing', 'resolved')
ORDER BY Fingerprint, ObservedAt`
	return selectRowsGeneric[alertAnalyticsEventRow](a, ctx, bucketID, sql, params)
}

func selectRowsGeneric[T any](a *alertHistoryArchive, ctx context.Context, bucketID, sql string, params map[string]string) ([]T, error) {
	dsn := a.dsnFor(bucketID)
	if dsn == "" {
		return nil, nil
	}
	bucketDir := a.server.store.path(bucketID)
	if err := a.ensureDDL(ctx, bucketDir, dsn); err != nil {
		return nil, err
	}
	body, err := a.server.clickHouseExec(ctx, bucketDir, dsn, sql, params, nil, "JSONEachRow")
	if err != nil {
		return nil, err
	}
	return decodeJSONEachRow[T](body)
}

func canonicalAnalyticsBucket(raw, unit string) string {
	raw = strings.TrimSpace(strings.ReplaceAll(raw, " ", "T"))
	if (unit == "hour" || unit == "8h") && len(raw) >= 13 && raw[10] == 'T' {
		return raw[:13]
	}
	if len(raw) >= 10 {
		return raw[:10]
	}
	return raw
}

func fillAlertAnalyticsSeries(keys []string, rows []alertAnalyticsSeriesRow, unit string) []alertAnalyticsBucket {
	byKey := make(map[string]alertAnalyticsSeriesRow, len(rows))
	for _, row := range rows {
		key := canonicalAnalyticsBucket(row.Bucket, unit)
		cur := byKey[key]
		cur.Bucket = key
		cur.Pending += row.Pending
		cur.Firing += row.Firing
		cur.Resolved += row.Resolved
		byKey[key] = cur
	}
	out := make([]alertAnalyticsBucket, 0, len(keys))
	for _, key := range keys {
		row := byKey[key]
		out = append(out, alertAnalyticsBucket{
			Bucket:   key,
			Pending:  int(row.Pending),
			Firing:   int(row.Firing),
			Resolved: int(row.Resolved),
		})
	}
	return out
}

func alertResolveMillis(events []alertAnalyticsEventRow) ([]int64, map[string][]int64) {
	byName := map[string][]int64{}
	if len(events) == 0 {
		return nil, byName
	}
	sorted := append([]alertAnalyticsEventRow(nil), events...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Fingerprint != sorted[j].Fingerprint {
			return sorted[i].Fingerprint < sorted[j].Fingerprint
		}
		return parseRunActivityTime(sorted[i].ObservedAt).Before(parseRunActivityTime(sorted[j].ObservedAt))
	})
	var global []int64
	var fingerprint string
	var open []alertAnalyticsEventRow
	for _, ev := range sorted {
		if ev.Fingerprint != fingerprint {
			fingerprint = ev.Fingerprint
			open = nil
		}
		switch ev.State {
		case "firing":
			open = append(open, ev)
		case alertStateResolved:
			resolvedAt := parseRunActivityTime(ev.ObservedAt)
			for _, firing := range open {
				start := parseRunActivityTime(firing.ObservedAt)
				if !resolvedAt.After(start) {
					continue
				}
				ms := resolvedAt.Sub(start).Milliseconds()
				global = append(global, ms)
				byName[firing.Name] = append(byName[firing.Name], ms)
			}
			open = nil
		}
	}
	return global, byName
}

func medianMillisPtr(vals []int64) *int64 {
	if len(vals) == 0 {
		return nil
	}
	sorted := append([]int64(nil), vals...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	n := len(sorted)
	var median int64
	if n%2 == 1 {
		median = sorted[n/2]
	} else {
		median = (sorted[n/2-1] + sorted[n/2]) / 2
	}
	return &median
}

func (a *alertHistoryArchive) selectRows(ctx context.Context, bucketID, sql string, params map[string]string) ([]alertHistoryRow, error) {
	dsn := a.dsnFor(bucketID)
	if dsn == "" {
		return nil, nil
	}
	bucketDir := a.server.store.path(bucketID)
	if err := a.ensureDDL(ctx, bucketDir, dsn); err != nil {
		return nil, err
	}
	body, err := a.server.clickHouseExec(ctx, bucketDir, dsn, sql, params, nil, "JSONEachRow")
	if err != nil {
		return nil, err
	}
	return decodeJSONEachRow[alertHistoryRow](body)
}

func (a *alertHistoryArchive) deleteBucket(ctx context.Context, bucketDir, dsn, bucketID string) error {
	if a == nil || strings.TrimSpace(dsn) == "" {
		return nil
	}
	if err := a.ensureDDL(ctx, bucketDir, dsn); err != nil {
		return err
	}
	sql := "ALTER TABLE kive.alert_history DELETE WHERE BucketID = {bucket:String}"
	_, err := a.server.clickHouseExec(ctx, bucketDir, dsn, sql, map[string]string{"bucket": bucketID}, nil, "")
	return err
}

func alertSampleFromLive(row map[string]any) alertSampleState {
	labels := stringMapFromAny(row["labels"])
	annotations := stringMapFromAny(row["annotations"])
	state := strings.ToLower(strings.TrimSpace(fmt.Sprint(row["state"])))
	name := strings.TrimSpace(fmt.Sprint(row["name"]))
	if name == "" {
		name = labels["alertname"]
	}
	severity := labels["severity"]
	activeAt := time.Time{}
	if raw, ok := row["active_at"].(string); ok {
		activeAt = parseRunActivityTime(raw)
		if activeAt.IsZero() {
			if parsed, err := parseAlertActiveAt(time.RFC3339Nano, raw); err == nil {
				activeAt = parsed.UTC()
			}
		}
	}
	return alertSampleState{
		Fingerprint: alertFingerprint(labels),
		Name:        name,
		State:       state,
		Labels:      labels,
		Annotations: annotations,
		Value:       fmt.Sprint(row["value"]),
		ActiveAt:    activeAt,
		Severity:    severity,
	}
}

func alertWebhookPayloadFromSample(bucketID, event, observedRFC string, state alertSampleState) alertWebhookPayload {
	labels := state.Labels
	if labels == nil {
		labels = map[string]string{}
	}
	annotations := state.Annotations
	if annotations == nil {
		annotations = map[string]string{}
	}
	activeAt := ""
	if !state.ActiveAt.IsZero() {
		activeAt = formatRunActivityTime(state.ActiveAt)
	}
	return alertWebhookPayload{
		Event:       event,
		BucketID:    bucketID,
		Name:        state.Name,
		Fingerprint: state.Fingerprint,
		Severity:    state.Severity,
		Labels:      labels,
		Annotations: annotations,
		Value:       state.Value,
		ActiveAt:    activeAt,
		ObservedAt:  observedRFC,
	}
}

func alertRowFromSample(bucketID string, observed time.Time, state alertSampleState) alertHistoryRow {
	activeAt := state.ActiveAt
	if activeAt.IsZero() {
		activeAt = observed
	}
	labels := state.Labels
	if labels == nil {
		labels = map[string]string{}
	}
	annotations := state.Annotations
	if annotations == nil {
		annotations = map[string]string{}
	}
	return alertHistoryRow{
		BucketID:    bucketID,
		ObservedAt:  formatRunActivityTime(observed),
		Fingerprint: state.Fingerprint,
		Name:        state.Name,
		State:       state.State,
		Labels:      labels,
		Annotations: annotations,
		Value:       state.Value,
		ActiveAt:    formatRunActivityTime(activeAt),
		Severity:    state.Severity,
	}
}

func alertFingerprint(labels map[string]string) string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(0)
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(labels[k])
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

func stringMapFromAny(v any) map[string]string {
	switch m := v.(type) {
	case map[string]string:
		out := make(map[string]string, len(m))
		for k, val := range m {
			out[k] = val
		}
		return out
	case map[string]any:
		out := make(map[string]string, len(m))
		for k, val := range m {
			out[k] = fmt.Sprint(val)
		}
		return out
	default:
		return map[string]string{}
	}
}

func (s *Server) handleObserveAlertAnalytics(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("bucketId")
	if _, err := s.store.get(id); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if !s.requireObserveFeature(w, id) {
		return
	}
	window, err := normalizeAlertAnalyticsWindow(r.URL.Query().Get("window"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.maybeEnsureAutoObserveConf(id)
	if s.alertHistory == nil {
		spec, specErr := alertWindowAt(window, time.Now())
		if specErr != nil {
			writeError(w, http.StatusBadRequest, specErr.Error())
			return
		}
		writeJSON(w, http.StatusOK, emptyAlertAnalytics(spec))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), observeQueryTimeout)
	defer cancel()
	result, err := s.alertHistory.analytics(ctx, id, window, time.Now())
	if err != nil {
		writeError(w, http.StatusBadGateway, "alert analytics unavailable")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleObserveAlertHistory(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("bucketId")
	if _, err := s.store.get(id); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if !s.requireObserveFeature(w, id) {
		return
	}
	s.maybeEnsureAutoObserveConf(id)
	limit := alertHistoryDefaultLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		limit = n
	}
	since := time.Time{}
	if raw := strings.TrimSpace(r.URL.Query().Get("since")); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "since must be RFC3339")
			return
		}
		since = parsed.UTC()
	}
	if s.alertHistory == nil {
		writeJSON(w, http.StatusOK, map[string]any{"history": []any{}})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), observeQueryTimeout)
	defer cancel()
	rows, err := s.alertHistory.listHistory(ctx, id, since, limit)
	if err != nil {
		writeError(w, http.StatusBadGateway, "alert history unavailable")
		return
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		item := map[string]any{
			"observed_at": parseRunActivityTime(row.ObservedAt).Format(time.RFC3339Nano),
			"fingerprint": row.Fingerprint,
			"name":        row.Name,
			"state":       row.State,
			"labels":      row.Labels,
			"annotations": row.Annotations,
			"value":       row.Value,
			"severity":    row.Severity,
		}
		if at := parseRunActivityTime(row.ActiveAt); !at.IsZero() {
			item["active_at"] = at.Format(time.RFC3339Nano)
		}
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"history": items})
}

func (s *Server) deleteObserveHistoryBucket(bucketID string) {
	if s == nil {
		return
	}
	bucketDir := s.store.path(bucketID)
	dsn, _, err := resolveBucketClickHouseDSN(bucketDir, s.opts.ClickHouseDSN)
	if err != nil || strings.TrimSpace(dsn) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), observeQueryTimeout)
	defer cancel()
	if s.healthHistory != nil {
		if err := s.healthHistory.deleteBucket(ctx, bucketDir, dsn, bucketID); err != nil {
			log.Printf("server health: clickhouse delete bucket %s: %v", bucketID, err)
		}
	}
	if s.alertHistory != nil {
		s.alertHistory.forgetBucket(bucketID)
		if err := s.alertHistory.deleteBucket(ctx, bucketDir, dsn, bucketID); err != nil {
			log.Printf("server alerts: clickhouse delete bucket %s: %v", bucketID, err)
		}
	}
}
