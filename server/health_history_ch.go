// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"kive/data"
	"kive/healthcheck"
)

const (
	healthHistoryKindJob    = "job"
	healthHistoryKindWorker = "worker"
	healthHistoryLimitCap   = 400
)

const healthCheckHistoryCreateTable = `CREATE TABLE IF NOT EXISTS kive.health_check_history (
  BucketID String,
  RunID String,
  CheckedAt DateTime64(3, 'UTC'),
  Kind LowCardinality(String),
  Job String,
  AllocationID String,
  WorkerIP String,
  Status LowCardinality(String),
  Liveness LowCardinality(String),
  Readiness LowCardinality(String),
  Detail String
) ENGINE = MergeTree
ORDER BY (BucketID, Kind, Job, AllocationID, WorkerIP, CheckedAt, RunID)
TTL CheckedAt + INTERVAL 30 DAY`

type healthCheckHistoryRow struct {
	BucketID     string `json:"BucketID"`
	RunID        string `json:"RunID"`
	CheckedAt    string `json:"CheckedAt"`
	Kind         string `json:"Kind"`
	Job          string `json:"Job"`
	AllocationID string `json:"AllocationID"`
	WorkerIP     string `json:"WorkerIP"`
	Status       string `json:"Status"`
	Liveness     string `json:"Liveness"`
	Readiness    string `json:"Readiness"`
	Detail       string `json:"Detail"`
}

type healthHourlyCHRow struct {
	Job       string `json:"Job"`
	WorkerIP  string `json:"WorkerIP"`
	Hour      string `json:"Hour"`
	Healthy   uint64 `json:"Healthy"`
	Unhealthy uint64 `json:"Unhealthy"`
}

type healthHistoryArchive struct {
	server *Server
	ddlMu  sync.Mutex
	ddlOK  map[string]struct{}
}

func newHealthHistoryArchive(s *Server) *healthHistoryArchive {
	return &healthHistoryArchive{
		server: s,
		ddlOK:  make(map[string]struct{}),
	}
}

func (a *healthHistoryArchive) dsnFor(bucketID string) string {
	if a == nil || a.server == nil {
		return ""
	}
	dsn, _, err := resolveBucketClickHouseDSN(a.server.store.path(bucketID), a.server.opts.ClickHouseDSN)
	if err != nil || strings.TrimSpace(dsn) == "" {
		return ""
	}
	return dsn
}

func (a *healthHistoryArchive) ensureDDL(ctx context.Context, bucketDir, dsn string) error {
	a.ddlMu.Lock()
	if _, ok := a.ddlOK[dsn]; ok {
		a.ddlMu.Unlock()
		return nil
	}
	a.ddlMu.Unlock()
	if _, err := a.server.clickHouseExec(ctx, bucketDir, dsn, runActivityCreateDB, nil, nil, ""); err != nil {
		return err
	}
	if _, err := a.server.clickHouseExec(ctx, bucketDir, dsn, healthCheckHistoryCreateTable, nil, nil, ""); err != nil {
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

func (a *healthHistoryArchive) storeSample(ctx context.Context, bucketID, runID string, sample healthcheck.Sample) error {
	if a == nil || a.server == nil {
		return nil
	}
	dsn := a.dsnFor(bucketID)
	if dsn == "" {
		return nil
	}
	rows := healthSampleToCHRows(bucketID, runID, sample)
	if len(rows) == 0 {
		return nil
	}
	bucketDir := a.server.store.path(bucketID)
	if err := a.ensureDDL(ctx, bucketDir, dsn); err != nil {
		return err
	}
	payload := bytes.Buffer{}
	for _, row := range rows {
		data, err := marshalHealthHistoryRow(row)
		if err != nil {
			return err
		}
		payload.Write(data)
		payload.WriteByte('\n')
	}
	sql := "INSERT INTO kive.health_check_history FORMAT JSONEachRow"
	_, err := a.server.clickHouseExec(ctx, bucketDir, dsn, sql, nil, payload.Bytes(), "")
	return err
}

// marshalHealthHistoryRow is json.Marshal. A history row cannot fail to encode.
var marshalHealthHistoryRow = func(v any) ([]byte, error) {
	return json.Marshal(v)
}

func healthSampleToCHRows(bucketID, runID string, sample healthcheck.Sample) []healthCheckHistoryRow {
	out := make([]healthCheckHistoryRow, 0, len(sample.Jobs)+len(sample.Workers))
	for _, row := range sample.Jobs {
		id := strings.TrimSpace(row.RunID)
		if id == "" {
			id = runID
		}
		out = append(out, healthCheckHistoryRow{
			BucketID:     bucketID,
			RunID:        id,
			CheckedAt:    formatRunActivityTime(row.CheckedAt),
			Kind:         healthHistoryKindJob,
			Job:          row.Job,
			AllocationID: row.AllocationID,
			WorkerIP:     row.WorkerIP,
			Status:       row.Status,
			Liveness:     row.Liveness,
			Readiness:    row.Readiness,
			Detail:       row.Detail,
		})
	}
	for _, row := range sample.Workers {
		id := strings.TrimSpace(row.RunID)
		if id == "" {
			id = runID
		}
		out = append(out, healthCheckHistoryRow{
			BucketID:  bucketID,
			RunID:     id,
			CheckedAt: formatRunActivityTime(row.CheckedAt),
			Kind:      healthHistoryKindWorker,
			WorkerIP:  row.WorkerIP,
			Status:    row.Status,
			Detail:    row.Detail,
		})
	}
	return out
}

func decodeHealthCheckSample(result any) healthcheck.Sample {
	if result == nil {
		return healthcheck.Sample{}
	}
	if sample, ok := result.(healthcheck.Sample); ok {
		return sample
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return healthcheck.Sample{}
	}
	var sample healthcheck.Sample
	if err := json.Unmarshal(raw, &sample); err != nil {
		return healthcheck.Sample{}
	}
	return sample
}

func (reg *runRegistry) storeHealthCheckHistory(r *runRecord) {
	if reg == nil || r == nil || r.Op != WorkerOpHealthCheck {
		return
	}
	if reg.archive == nil || reg.archive.server == nil || reg.archive.server.healthHistory == nil {
		return
	}
	archive := reg.archive.server.healthHistory
	sample := decodeHealthCheckSample(r.Result)
	if len(sample.Jobs) == 0 && len(sample.Workers) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), runActivityInsertTimeout)
	defer cancel()
	if err := archive.storeSample(ctx, r.BucketID, r.ID, sample); err != nil {
		log.Printf("server health: clickhouse store %s: %v", r.ID, err)
	}
}

func (a *healthHistoryArchive) query(ctx context.Context, bucketID, sql string, params map[string]string) ([]byte, error) {
	if a == nil || a.server == nil {
		return nil, nil
	}
	dsn := a.dsnFor(bucketID)
	if dsn == "" {
		return nil, nil
	}
	bucketDir := a.server.store.path(bucketID)
	if err := a.ensureDDL(ctx, bucketDir, dsn); err != nil {
		return nil, err
	}
	return a.server.clickHouseExec(ctx, bucketDir, dsn, sql, params, nil, "JSONEachRow")
}

func (a *healthHistoryArchive) latestJobs(ctx context.Context, bucketID string) ([]data.HealthStatusRow, error) {
	sql := `SELECT Job, AllocationID, WorkerIP, Status, Liveness, Readiness, Detail, CheckedAt, RunID
FROM kive.health_check_history
WHERE BucketID = {bucket:String} AND Kind = {kind:String}
ORDER BY CheckedAt DESC
LIMIT 1 BY Job, AllocationID`
	body, err := a.query(ctx, bucketID, sql, map[string]string{
		"bucket": bucketID,
		"kind":   healthHistoryKindJob,
	})
	if err != nil {
		return nil, err
	}
	return decodeHealthStatusRows(body)
}

func (a *healthHistoryArchive) latestWorkers(ctx context.Context, bucketID string) ([]data.WorkerHealthStatusRow, error) {
	sql := `SELECT WorkerIP, Status, Detail, CheckedAt, RunID
FROM kive.health_check_history
WHERE BucketID = {bucket:String} AND Kind = {kind:String}
ORDER BY CheckedAt DESC
LIMIT 1 BY WorkerIP`
	body, err := a.query(ctx, bucketID, sql, map[string]string{
		"bucket": bucketID,
		"kind":   healthHistoryKindWorker,
	})
	if err != nil {
		return nil, err
	}
	return decodeWorkerHealthStatusRows(body)
}

func (a *healthHistoryArchive) jobHourly(ctx context.Context, bucketID string, since time.Time) ([]data.HealthHourBucket, error) {
	sql := `SELECT Job,
  formatDateTime(toStartOfHour(CheckedAt), '%Y-%m-%dT%H') AS Hour,
  countIf(Status = 'healthy') AS Healthy,
  countIf(Status = 'unhealthy') AS Unhealthy
FROM kive.health_check_history
WHERE BucketID = {bucket:String} AND Kind = {kind:String}
  AND Status IN ('healthy', 'unhealthy')
  AND CheckedAt >= {since:DateTime64(3, 'UTC')}
GROUP BY Job, Hour`
	body, err := a.query(ctx, bucketID, sql, map[string]string{
		"bucket": bucketID,
		"kind":   healthHistoryKindJob,
		"since":  formatRunActivityTime(since),
	})
	if err != nil {
		return nil, err
	}
	rows, err := decodeHealthHourlyRows(body)
	if err != nil {
		return nil, err
	}
	out := make([]data.HealthHourBucket, 0, len(rows))
	for _, row := range rows {
		out = append(out, data.HealthHourBucket{
			Job:       row.Job,
			Hour:      row.Hour,
			Healthy:   int(row.Healthy),
			Unhealthy: int(row.Unhealthy),
		})
	}
	return out, nil
}

func (a *healthHistoryArchive) workerHourly(ctx context.Context, bucketID string, since time.Time) ([]data.WorkerHealthHourBucket, error) {
	sql := `SELECT WorkerIP,
  formatDateTime(toStartOfHour(CheckedAt), '%Y-%m-%dT%H') AS Hour,
  countIf(Status = 'healthy') AS Healthy,
  countIf(Status = 'unhealthy') AS Unhealthy
FROM kive.health_check_history
WHERE BucketID = {bucket:String} AND Kind = {kind:String}
  AND Status IN ('healthy', 'unhealthy')
  AND CheckedAt >= {since:DateTime64(3, 'UTC')}
GROUP BY WorkerIP, Hour`
	body, err := a.query(ctx, bucketID, sql, map[string]string{
		"bucket": bucketID,
		"kind":   healthHistoryKindWorker,
		"since":  formatRunActivityTime(since),
	})
	if err != nil {
		return nil, err
	}
	rows, err := decodeHealthHourlyRows(body)
	if err != nil {
		return nil, err
	}
	out := make([]data.WorkerHealthHourBucket, 0, len(rows))
	for _, row := range rows {
		out = append(out, data.WorkerHealthHourBucket{
			WorkerIP:  row.WorkerIP,
			Hour:      row.Hour,
			Healthy:   int(row.Healthy),
			Unhealthy: int(row.Unhealthy),
		})
	}
	return out, nil
}

func (a *healthHistoryArchive) jobHistory(ctx context.Context, bucketID, job string, limit int) ([]data.HealthHistoryRow, error) {
	if limit <= 0 {
		limit = 20
	}
	sql := fmt.Sprintf(`SELECT RunID, Job, AllocationID, WorkerIP, Status, Liveness, Readiness, Detail, CheckedAt
FROM kive.health_check_history
WHERE BucketID = {bucket:String} AND Kind = {kind:String} AND Job = {job:String}
ORDER BY CheckedAt DESC
LIMIT %d`, clampHealthHistoryLimit(limit*20))
	body, err := a.query(ctx, bucketID, sql, map[string]string{
		"bucket": bucketID,
		"kind":   healthHistoryKindJob,
		"job":    job,
	})
	if err != nil {
		return nil, err
	}
	rows, err := decodeHealthStatusRows(body)
	if err != nil {
		return nil, err
	}
	out := make([]data.HealthHistoryRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, data.HealthHistoryRow{
			RunID:        row.RunID,
			Job:          row.Job,
			AllocationID: row.AllocationID,
			WorkerIP:     row.WorkerIP,
			Status:       row.Status,
			Liveness:     row.Liveness,
			Readiness:    row.Readiness,
			Detail:       row.Detail,
			CheckedAt:    row.CheckedAt,
		})
	}
	return limitHealthHistoryRuns(out, limit), nil
}

func (a *healthHistoryArchive) workerHistory(ctx context.Context, bucketID, workerIP string, limit int) ([]data.WorkerHealthHistoryRow, error) {
	if limit <= 0 {
		limit = 20
	}
	sql := fmt.Sprintf(`SELECT RunID, WorkerIP, Status, Detail, CheckedAt
FROM kive.health_check_history
WHERE BucketID = {bucket:String} AND Kind = {kind:String} AND WorkerIP = {worker:String}
ORDER BY CheckedAt DESC
LIMIT %d`, clampHealthHistoryLimit(limit))
	body, err := a.query(ctx, bucketID, sql, map[string]string{
		"bucket": bucketID,
		"kind":   healthHistoryKindWorker,
		"worker": workerIP,
	})
	if err != nil {
		return nil, err
	}
	return decodeWorkerHealthHistoryRows(body)
}

func (a *healthHistoryArchive) workerHistoryAll(ctx context.Context, bucketID string, limit int) ([]data.WorkerHealthHistoryRow, error) {
	if limit <= 0 {
		limit = 40
	}
	sql := fmt.Sprintf(`SELECT RunID, WorkerIP, Status, Detail, CheckedAt
FROM kive.health_check_history
WHERE BucketID = {bucket:String} AND Kind = {kind:String}
ORDER BY CheckedAt DESC
LIMIT %d`, clampHealthHistoryLimit(limit))
	body, err := a.query(ctx, bucketID, sql, map[string]string{
		"bucket": bucketID,
		"kind":   healthHistoryKindWorker,
	})
	if err != nil {
		return nil, err
	}
	return decodeWorkerHealthHistoryRows(body)
}

func (a *healthHistoryArchive) jobUptimeSince(ctx context.Context, bucketID string, since time.Time) (data.HealthUptimeCounts, error) {
	sql := `SELECT
  countIf(Status = 'healthy') AS Healthy,
  countIf(Status = 'unhealthy') AS Unhealthy
FROM kive.health_check_history
WHERE BucketID = {bucket:String} AND Kind = {kind:String}
  AND Status IN ('healthy', 'unhealthy')
  AND CheckedAt >= {since:DateTime64(3, 'UTC')}`
	body, err := a.query(ctx, bucketID, sql, map[string]string{
		"bucket": bucketID,
		"kind":   healthHistoryKindJob,
		"since":  formatRunActivityTime(since),
	})
	if err != nil {
		return data.HealthUptimeCounts{}, err
	}
	return decodeUptimeCounts(body)
}

func (a *healthHistoryArchive) workerUptimeSince(ctx context.Context, bucketID string, since time.Time) (data.HealthUptimeCounts, error) {
	sql := `SELECT
  countIf(Status = 'healthy') AS Healthy,
  countIf(Status = 'unhealthy') AS Unhealthy
FROM kive.health_check_history
WHERE BucketID = {bucket:String} AND Kind = {kind:String}
  AND Status IN ('healthy', 'unhealthy')
  AND CheckedAt >= {since:DateTime64(3, 'UTC')}`
	body, err := a.query(ctx, bucketID, sql, map[string]string{
		"bucket": bucketID,
		"kind":   healthHistoryKindWorker,
		"since":  formatRunActivityTime(since),
	})
	if err != nil {
		return data.HealthUptimeCounts{}, err
	}
	return decodeUptimeCounts(body)
}

func (a *healthHistoryArchive) deleteBucket(ctx context.Context, bucketDir, dsn, bucketID string) error {
	if a == nil || strings.TrimSpace(dsn) == "" {
		return nil
	}
	if err := a.ensureDDL(ctx, bucketDir, dsn); err != nil {
		return err
	}
	sql := "ALTER TABLE kive.health_check_history DELETE WHERE BucketID = {bucket:String}"
	_, err := a.server.clickHouseExec(ctx, bucketDir, dsn, sql, map[string]string{"bucket": bucketID}, nil, "")
	return err
}

func clampHealthHistoryLimit(n int) int {
	if n < 1 {
		return 1
	}
	if n > healthHistoryLimitCap {
		return healthHistoryLimitCap
	}
	return n
}

func limitHealthHistoryRuns(rows []data.HealthHistoryRow, limit int) []data.HealthHistoryRow {
	if limit <= 0 || len(rows) == 0 {
		return rows
	}
	seen := map[string]struct{}{}
	out := make([]data.HealthHistoryRow, 0, len(rows))
	for _, row := range rows {
		if _, ok := seen[row.RunID]; !ok {
			if len(seen) >= limit {
				break
			}
			seen[row.RunID] = struct{}{}
		}
		if _, ok := seen[row.RunID]; ok {
			out = append(out, row)
		}
	}
	return out
}

func decodeJSONEachRow[T any](body []byte) ([]T, error) {
	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		return nil, nil
	}
	var rows []T
	for _, line := range bytes.Split(body, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var row T
		if err := json.Unmarshal(line, &row); err != nil {
			return nil, fmt.Errorf("decode clickhouse row: %w", err)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func decodeHealthStatusRows(body []byte) ([]data.HealthStatusRow, error) {
	raw, err := decodeJSONEachRow[healthCheckHistoryRow](body)
	if err != nil {
		return nil, err
	}
	out := make([]data.HealthStatusRow, 0, len(raw))
	for _, row := range raw {
		out = append(out, data.HealthStatusRow{
			Job:          row.Job,
			AllocationID: row.AllocationID,
			WorkerIP:     row.WorkerIP,
			Status:       row.Status,
			Liveness:     row.Liveness,
			Readiness:    row.Readiness,
			Detail:       row.Detail,
			CheckedAt:    parseRunActivityTime(row.CheckedAt),
			RunID:        row.RunID,
		})
	}
	return out, nil
}

func decodeWorkerHealthStatusRows(body []byte) ([]data.WorkerHealthStatusRow, error) {
	raw, err := decodeJSONEachRow[healthCheckHistoryRow](body)
	if err != nil {
		return nil, err
	}
	out := make([]data.WorkerHealthStatusRow, 0, len(raw))
	for _, row := range raw {
		out = append(out, data.WorkerHealthStatusRow{
			WorkerIP:  row.WorkerIP,
			Status:    row.Status,
			Detail:    row.Detail,
			CheckedAt: parseRunActivityTime(row.CheckedAt),
			RunID:     row.RunID,
		})
	}
	return out, nil
}

func decodeWorkerHealthHistoryRows(body []byte) ([]data.WorkerHealthHistoryRow, error) {
	raw, err := decodeJSONEachRow[healthCheckHistoryRow](body)
	if err != nil {
		return nil, err
	}
	out := make([]data.WorkerHealthHistoryRow, 0, len(raw))
	for _, row := range raw {
		out = append(out, data.WorkerHealthHistoryRow{
			RunID:     row.RunID,
			WorkerIP:  row.WorkerIP,
			Status:    row.Status,
			Detail:    row.Detail,
			CheckedAt: parseRunActivityTime(row.CheckedAt),
		})
	}
	return out, nil
}

func decodeHealthHourlyRows(body []byte) ([]healthHourlyCHRow, error) {
	return decodeJSONEachRow[healthHourlyCHRow](body)
}

func decodeUptimeCounts(body []byte) (data.HealthUptimeCounts, error) {
	raw, err := decodeJSONEachRow[healthHourlyCHRow](body)
	if err != nil {
		return data.HealthUptimeCounts{}, err
	}
	if len(raw) == 0 {
		return data.HealthUptimeCounts{}, nil
	}
	return data.HealthUptimeCounts{
		Healthy:   int(raw[0].Healthy),
		Unhealthy: int(raw[0].Unhealthy),
	}, nil
}

func logHealthHistoryErr(bucketID, op string, err error) {
	if err == nil {
		return
	}
	log.Printf("server health: clickhouse %s %s: %v", op, bucketID, err)
}
