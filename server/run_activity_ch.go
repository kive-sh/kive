// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	runActivityInsertTimeout = 10 * time.Second
	runActivityMaxBytes      = 32 << 20
	runActivityTimeLayout    = "2006-01-02 15:04:05.000"
)

const runActivityCreateDB = `CREATE DATABASE IF NOT EXISTS kive`

const runActivityCreateTable = `CREATE TABLE IF NOT EXISTS kive.run_activity (
  BucketID String,
  RunID String,
  Chunk UInt32,
  Op LowCardinality(String),
  Status LowCardinality(String),
  StartedAt DateTime64(3, 'UTC'),
  EndedAt DateTime64(3, 'UTC'),
  Error String,
  Result String,
  InitiatedBy LowCardinality(String),
  Audit Array(String),
  Files Map(String, String)
) ENGINE = ReplacingMergeTree(EndedAt)
ORDER BY (BucketID, RunID, Chunk)`

type runActivityRow struct {
	BucketID  string            `json:"BucketID"`
	RunID     string            `json:"RunID"`
	Chunk     uint32            `json:"Chunk"`
	Op        string            `json:"Op"`
	Status    string            `json:"Status"`
	StartedAt string            `json:"StartedAt"`
	EndedAt   string            `json:"EndedAt"`
	Error       string            `json:"Error"`
	Result      string            `json:"Result"`
	InitiatedBy string            `json:"InitiatedBy"`
	Audit       []string          `json:"Audit"`
	Files     map[string]string `json:"Files"`
}

const runActivityUnreachableCooldown = time.Minute

type runActivityArchive struct {
	server *Server
	ddlMu  sync.Mutex
	ddlOK  map[string]struct{}

	skipMu    sync.Mutex
	skipUntil map[string]time.Time
}

func newRunActivityArchive(s *Server) *runActivityArchive {
	return &runActivityArchive{
		server:    s,
		ddlOK:     make(map[string]struct{}),
		skipUntil: make(map[string]time.Time),
	}
}

func clickHouseSweepAbort(err error) bool {
	return isUnreachableErr(err) || isTimeoutErr(err)
}

func (a *runActivityArchive) skipSweep(dsn string) bool {
	if a == nil || dsn == "" {
		return false
	}
	a.skipMu.Lock()
	defer a.skipMu.Unlock()
	until, ok := a.skipUntil[dsn]
	return ok && time.Now().Before(until)
}

func (a *runActivityArchive) markUnreachable(dsn string) {
	if a == nil || dsn == "" {
		return
	}
	a.skipMu.Lock()
	defer a.skipMu.Unlock()
	if a.skipUntil == nil {
		a.skipUntil = make(map[string]time.Time)
	}
	a.skipUntil[dsn] = time.Now().Add(runActivityUnreachableCooldown)
}

func (a *runActivityArchive) dsnFor(bucketID string) string {
	if a == nil || a.server == nil {
		return ""
	}
	dsn, _, err := resolveBucketClickHouseDSN(a.server.store.path(bucketID), a.server.opts.ClickHouseDSN)
	if err != nil || strings.TrimSpace(dsn) == "" {
		return ""
	}
	return dsn
}

func (a *runActivityArchive) ensureDDL(ctx context.Context, bucketDir, dsn string) error {
	a.ddlMu.Lock()
	if _, ok := a.ddlOK[dsn]; ok {
		a.ddlMu.Unlock()
		return nil
	}
	a.ddlMu.Unlock()
	if _, err := a.server.clickHouseExec(ctx, bucketDir, dsn, runActivityCreateDB, nil, nil, ""); err != nil {
		return err
	}
	if _, err := a.server.clickHouseExec(ctx, bucketDir, dsn, runActivityCreateTable, nil, nil, ""); err != nil {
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

func formatRunActivityTime(t time.Time) string {
	if t.IsZero() {
		return "1970-01-01 00:00:00.000"
	}
	return t.UTC().Format(runActivityTimeLayout)
}

func parseRunActivityTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	layouts := []string{
		runActivityTimeLayout,
		"2006-01-02 15:04:05",
		time.RFC3339Nano,
		time.RFC3339,
	}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed.UTC()
		}
	}
	return time.Time{}
}

func encodeRunActivityResult(result any) string {
	if result == nil {
		return ""
	}
	data, err := json.Marshal(result)
	if err != nil {
		return ""
	}
	return string(data)
}

func decodeRunActivityResult(raw string) any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return raw
	}
	return out
}

func chunkRunActivityFiles(files map[string]string, maxBytes int) []map[string]string {
	if maxBytes <= 0 {
		maxBytes = runActivityMaxBytes
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)

	var chunks []map[string]string
	current := map[string]string{}
	size := 0
	flush := func() {
		if len(current) == 0 {
			return
		}
		chunks = append(chunks, current)
		current = map[string]string{}
		size = 0
	}
	for _, name := range names {
		body := files[name]
		if len(body) > maxBytes {
			flush()
			for off := 0; off < len(body); off += maxBytes {
				end := off + maxBytes
				if end > len(body) {
					end = len(body)
				}
				chunks = append(chunks, map[string]string{name: body[off:end]})
			}
			continue
		}
		if size+len(body) > maxBytes && len(current) > 0 {
			flush()
		}
		current[name] = body
		size += len(body)
	}
	flush()
	if len(chunks) == 0 {
		return []map[string]string{{}}
	}
	return chunks
}

func mergeRunActivityFiles(chunks []runActivityRow) map[string]string {
	out := map[string]string{}
	sort.SliceStable(chunks, func(i, j int) bool { return chunks[i].Chunk < chunks[j].Chunk })
	for _, row := range chunks {
		for name, body := range row.Files {
			out[name] += body
		}
	}
	return out
}

// chunkActivityFiles splits log files. Tests replace it to return a nil map.
var chunkActivityFiles = chunkRunActivityFiles

// marshalRunActivityItem encodes one activity row. A plain row cannot fail
// json.Marshal, so tests replace this to cover the error return.
var marshalRunActivityItem = json.Marshal

func (a *runActivityArchive) insert(ctx context.Context, bucketDir, dsn string, row runActivityRow, files map[string]string) error {
	if err := a.ensureDDL(ctx, bucketDir, dsn); err != nil {
		return err
	}
	parts := chunkActivityFiles(files, runActivityMaxBytes)
	payload := bytes.Buffer{}
	for i, part := range parts {
		item := row
		item.Chunk = uint32(i)
		item.Files = part
		if item.Audit == nil {
			item.Audit = []string{}
		}
		if item.Files == nil {
			item.Files = map[string]string{}
		}
		data, err := marshalRunActivityItem(item)
		if err != nil {
			return err
		}
		payload.Write(data)
		payload.WriteByte('\n')
	}
	sql := "INSERT INTO kive.run_activity FORMAT JSONEachRow"
	_, err := a.server.clickHouseExec(ctx, bucketDir, dsn, sql, nil, payload.Bytes(), "")
	return err
}

func (a *runActivityArchive) listMeta(ctx context.Context, bucketDir, dsn, bucketID string) ([]runActivityRow, error) {
	if err := a.ensureDDL(ctx, bucketDir, dsn); err != nil {
		return nil, err
	}
	sql := "SELECT BucketID, RunID, Op, Status, StartedAt, EndedAt, Error, Result, InitiatedBy, Audit " +
		"FROM kive.run_activity FINAL WHERE BucketID = {bucket:String} AND Chunk = 0"
	body, err := a.server.clickHouseExec(ctx, bucketDir, dsn, sql, map[string]string{"bucket": bucketID}, nil, "JSONEachRow")
	if err != nil {
		return nil, err
	}
	return decodeRunActivityRows(body)
}

func (a *runActivityArchive) loadFiles(ctx context.Context, bucketDir, dsn, bucketID, runID string) (map[string]string, error) {
	if err := a.ensureDDL(ctx, bucketDir, dsn); err != nil {
		return nil, err
	}
	sql := "SELECT Chunk, Files FROM kive.run_activity FINAL WHERE BucketID = {bucket:String} AND RunID = {run:String}"
	body, err := a.server.clickHouseExec(ctx, bucketDir, dsn, sql, map[string]string{
		"bucket": bucketID,
		"run":    runID,
	}, nil, "JSONEachRow")
	if err != nil {
		return nil, err
	}
	rows, err := decodeRunActivityRows(body)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return mergeRunActivityFiles(rows), nil
}

func (a *runActivityArchive) deleteRunIDs(ctx context.Context, bucketDir, dsn, bucketID string, runIDs []string) error {
	if len(runIDs) == 0 {
		return nil
	}
	if err := a.ensureDDL(ctx, bucketDir, dsn); err != nil {
		return err
	}
	for _, runID := range runIDs {
		sql := "ALTER TABLE kive.run_activity DELETE WHERE BucketID = {bucket:String} AND RunID = {run:String}"
		if _, err := a.server.clickHouseExec(ctx, bucketDir, dsn, sql, map[string]string{
			"bucket": bucketID,
			"run":    runID,
		}, nil, ""); err != nil {
			return err
		}
	}
	return nil
}

func (a *runActivityArchive) deleteBucket(ctx context.Context, bucketDir, dsn, bucketID string) error {
	if err := a.ensureDDL(ctx, bucketDir, dsn); err != nil {
		return err
	}
	sql := "ALTER TABLE kive.run_activity DELETE WHERE BucketID = {bucket:String}"
	_, err := a.server.clickHouseExec(ctx, bucketDir, dsn, sql, map[string]string{"bucket": bucketID}, nil, "")
	return err
}

func decodeRunActivityRows(body []byte) ([]runActivityRow, error) {
	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		return nil, nil
	}
	var rows []runActivityRow
	for _, line := range bytes.Split(body, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var row runActivityRow
		if err := json.Unmarshal(line, &row); err != nil {
			return nil, fmt.Errorf("decode run_activity: %w", err)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// clickHouseExec POSTs SQL to ClickHouse. When data is non-nil, sql is the
// query= parameter and data is the request body (INSERT FORMAT). format is
// default_format when set (JSONEachRow for reads).
// newClickHouseRequest builds a ClickHouse HTTP request. Tests replace it
// because http.NewRequest accepts the URLs this server builds.
var newClickHouseRequest = http.NewRequestWithContext

func (s *Server) clickHouseExec(ctx context.Context, bucketDir, dsn, sql string, params map[string]string, data []byte, format string) ([]byte, error) {
	u, err := url.Parse(strings.TrimSpace(dsn))
	if err != nil {
		return nil, fmt.Errorf("clickhouse dsn: %w", err)
	}
	var basicUser, basicPass string
	hasBasicAuth := false
	if u.User != nil {
		basicUser = u.User.Username()
		if pass, ok := u.User.Password(); ok {
			basicPass = pass
		}
		hasBasicAuth = true
	}

	q := u.Query()
	db := strings.Trim(u.Path, "/")
	if db != "" {
		q.Set("database", db)
	}
	if format != "" {
		q.Set("default_format", format)
	}
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 {
			q.Set("max_execution_time", fmt.Sprintf("%.3f", remaining.Seconds()))
		}
	}
	for name, value := range params {
		q.Set("param_"+name, value)
	}

	var reqBody io.Reader
	if data != nil {
		q.Set("query", sql)
		reqBody = bytes.NewReader(data)
	} else {
		reqBody = strings.NewReader(sql)
	}
	u.RawQuery = q.Encode()
	u.User = nil
	u.Path = "/"
	u.Fragment = ""

	req, err := newClickHouseRequest(ctx, http.MethodPost, u.String(), reqBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	if hasBasicAuth {
		req.SetBasicAuth(basicUser, basicPass)
	}
	client, err := s.clickHouseHTTPClient(bucketDir, dsn)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("clickhouse request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(observeMaxResponseBytes)+1))
	if err != nil {
		return nil, fmt.Errorf("read clickhouse response: %w", err)
	}
	if len(body) > observeMaxResponseBytes {
		return nil, fmt.Errorf("clickhouse response exceeded the %d MB limit", observeMaxResponseBytes>>20)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(body))
		if msg == "" {
			msg = resp.Status
		}
		return nil, fmt.Errorf("clickhouse: %s", msg)
	}
	return body, nil
}
