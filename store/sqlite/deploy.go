// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package sqlite

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	"kive/store"
)

const (
	deployHistoryStatusSucceeded = "succeeded"
	deployHistoryRetention       = store.DeployHistoryRetention
)

func (t *Tx) InsertDeployHistory(record store.DeployHistoryRecord) error {
	if skip, err := skipIfMissing(t, "deploy_history"); err != nil || skip {
		return err
	}
	if strings.TrimSpace(record.RunID) == "" {
		return fmt.Errorf("deploy history run_id is required")
	}
	changed := false
	for _, job := range record.Jobs {
		if job.Outcome != "skipped" {
			changed = true
			break
		}
	}
	force := 0
	if record.Force {
		force = 1
	}
	changedInt := 0
	if changed {
		changedInt = 1
	}
	_, err := t.Exec(`
		INSERT INTO deploy_history (
			run_id, generation, started_at, ended_at, status,
			source_revision, build_git_hash, jobs_filter, force, changed, error
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		record.RunID,
		record.Generation,
		record.StartedAt.UTC().Format(time.RFC3339Nano),
		record.EndedAt.UTC().Format(time.RFC3339Nano),
		record.Status,
		strings.TrimSpace(record.SourceRevision),
		strings.TrimSpace(record.BuildGitHash),
		strings.TrimSpace(record.JobsFilter),
		force,
		changedInt,
		strings.TrimSpace(record.Error),
	)
	if err != nil {
		return dbErr(err)
	}
	for _, job := range record.Jobs {
		if strings.TrimSpace(job.Job) == "" {
			continue
		}
		_, err := t.Exec(`
			INSERT INTO deploy_history_jobs (
				run_id, job, outcome, reason, version, deployment_order
			) VALUES (?, ?, ?, ?, ?, ?)`,
			record.RunID, job.Job, job.Outcome, job.Reason, job.Version, job.DeploymentOrder,
		)
		if err != nil {
			return dbErr(err)
		}
	}
	return nil
}

func (t *Tx) PromotableSourceRevisions() ([]string, error) {
	if skip, err := skipIfMissing(t, "deploy_history"); err != nil || skip {
		return nil, err
	}
	rows, err := t.Query(`
		SELECT DISTINCT source_revision FROM deploy_history
		WHERE status = ? AND changed = 1 AND trim(source_revision) != ''`,
		deployHistoryStatusSucceeded)
	if err != nil {
		return nil, dbErr(err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]string, 0)
	for rows.Next() {
		var hash string
		if err := scanErr(rows.Scan(&hash)); err != nil {
			return nil, dbErr(err)
		}
		hash = strings.TrimSpace(hash)
		if hash != "" {
			out = append(out, hash)
		}
	}
	if err := rowsErr(rows); err != nil {
		return nil, dbErr(err)
	}
	return out, nil
}

func (t *Tx) DeployHistorySourceRevisions() ([]string, error) {
	if skip, err := skipIfMissing(t, "deploy_history"); err != nil || skip {
		return nil, err
	}
	rows, err := t.Query(`SELECT DISTINCT source_revision FROM deploy_history WHERE trim(source_revision) != ''`)
	if err != nil {
		return nil, dbErr(err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]string, 0)
	for rows.Next() {
		var hash string
		if err := scanErr(rows.Scan(&hash)); err != nil {
			return nil, dbErr(err)
		}
		hash = strings.TrimSpace(hash)
		if hash != "" {
			out = append(out, hash)
		}
	}
	if err := rowsErr(rows); err != nil {
		return nil, dbErr(err)
	}
	return out, nil
}

func (t *Tx) PruneDeployHistory(keep int) error {
	if skip, err := skipIfMissing(t, "deploy_history"); err != nil || skip {
		return err
	}
	if keep < 1 {
		keep = deployHistoryRetention
	}
	_, err := t.Exec(`
		DELETE FROM deploy_history_jobs
		WHERE run_id NOT IN (
			SELECT run_id FROM deploy_history
			ORDER BY ended_at DESC, generation DESC
			LIMIT ?
		)`, keep)
	if err != nil {
		return dbErr(err)
	}
	_, err = t.Exec(`
		DELETE FROM deploy_history
		WHERE run_id NOT IN (
			SELECT run_id FROM deploy_history
			ORDER BY ended_at DESC, generation DESC
			LIMIT ?
		)`, keep)
	return dbErr(err)
}

func (t *Tx) DeleteDeployHistoryRuns(runIDs []string) error {
	for _, runID := range runIDs {
		if strings.TrimSpace(runID) == "" {
			continue
		}
		if _, err := t.Exec(`DELETE FROM deploy_history_jobs WHERE run_id = ?`, runID); err != nil {
			return dbErr(err)
		}
		if _, err := t.Exec(`DELETE FROM deploy_history WHERE run_id = ?`, runID); err != nil {
			return dbErr(err)
		}
	}
	return nil
}

func (t *Tx) ListDeployHistoryMeta() ([]store.DeployHistoryRunMeta, error) {
	if skip, err := skipIfMissing(t, "deploy_history"); err != nil || skip {
		return nil, err
	}
	rows, err := t.Query(`SELECT run_id, source_revision, ended_at, generation FROM deploy_history`)
	if err != nil {
		return nil, dbErr(err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]store.DeployHistoryRunMeta, 0)
	for rows.Next() {
		var meta store.DeployHistoryRunMeta
		var endedAt string
		if err := scanErr(rows.Scan(&meta.RunID, &meta.SourceRevision, &endedAt, &meta.Generation)); err != nil {
			return nil, dbErr(err)
		}
		meta.EndedAt, _ = time.Parse(time.RFC3339Nano, endedAt)
		if meta.EndedAt.IsZero() {
			meta.EndedAt, _ = time.Parse(time.RFC3339, endedAt)
		}
		out = append(out, meta)
	}
	if err := rowsErr(rows); err != nil {
		return nil, dbErr(err)
	}
	return out, nil
}

func (t *Tx) NewestPromotableDeployMark(sourceRevision string) (time.Time, int, bool, error) {
	if skip, err := skipIfMissing(t, "deploy_history"); err != nil || skip {
		return time.Time{}, 0, false, err
	}
	sourceRevision = strings.TrimSpace(sourceRevision)
	if sourceRevision == "" {
		return time.Time{}, 0, false, nil
	}
	var endedAtStr string
	var generation int
	err := t.QueryRow(`
		SELECT ended_at, generation FROM deploy_history
		WHERE status = ? AND changed = 1 AND trim(source_revision) = ?
		ORDER BY ended_at DESC, generation DESC
		LIMIT 1`, deployHistoryStatusSucceeded, sourceRevision).Scan(&endedAtStr, &generation)
	if err == sql.ErrNoRows {
		return time.Time{}, 0, false, nil
	}
	if err != nil {
		return time.Time{}, 0, false, dbErr(err)
	}
	endedAt, _ := time.Parse(time.RFC3339Nano, endedAtStr)
	if endedAt.IsZero() {
		endedAt, _ = time.Parse(time.RFC3339, endedAtStr)
	}
	return endedAt, generation, true, nil
}

func (t *Tx) ListDeployHistory(limit int, jobsFilter []string) ([]store.DeployHistoryEntry, error) {
	if skip, err := skipIfMissing(t, "deploy_history"); err != nil || skip {
		return nil, err
	}
	if limit <= 0 {
		limit = deployHistoryRetention
	}
	jobsFilter = normalizeHistoryJobFilter(jobsFilter)
	query := `
		SELECT run_id, generation, started_at, ended_at, status,
			source_revision, build_git_hash, jobs_filter, force, changed, error
		FROM deploy_history`
	args := make([]any, 0, len(jobsFilter)+1)
	if len(jobsFilter) > 0 {
		placeholders := make([]string, len(jobsFilter))
		for i, job := range jobsFilter {
			placeholders[i] = "?"
			args = append(args, job)
		}
		query += `
		WHERE EXISTS (
			SELECT 1 FROM deploy_history_jobs AS history_jobs
			WHERE history_jobs.run_id = deploy_history.run_id
			  AND history_jobs.job IN (` + strings.Join(placeholders, ",") + `)
		)`
	}
	query += `
		ORDER BY ended_at DESC, generation DESC
		LIMIT ?`
	args = append(args, limit)
	rows, err := t.Query(query, args...)
	if err != nil {
		return nil, dbErr(err)
	}
	defer func() { _ = rows.Close() }()
	return t.collectDeployHistoryEntries(rows, limit, jobsFilter)
}

func (t *Tx) ListPromotableDeployHistory(limit int) ([]store.DeployHistoryEntry, error) {
	if skip, err := skipIfMissing(t, "deploy_history"); err != nil || skip {
		return nil, err
	}
	if limit <= 0 {
		limit = deployHistoryRetention
	}
	rows, err := t.Query(`
		SELECT run_id, generation, started_at, ended_at, status,
			source_revision, build_git_hash, jobs_filter, force, changed, error
		FROM deploy_history
		WHERE status = ? AND changed = 1 AND trim(source_revision) != ''
		ORDER BY ended_at DESC, generation DESC
		LIMIT ?`, deployHistoryStatusSucceeded, limit)
	if err != nil {
		return nil, dbErr(err)
	}
	defer func() { _ = rows.Close() }()
	return t.collectDeployHistoryEntries(rows, limit, nil)
}

func (t *Tx) collectDeployHistoryEntries(rows *sql.Rows, limit int, jobsFilter []string) ([]store.DeployHistoryEntry, error) {
	entries := make([]store.DeployHistoryEntry, 0)
	runIDs := make([]string, 0)
	for rows.Next() {
		var (
			entry              store.DeployHistoryEntry
			startedAt, endedAt string
			force, changed     int
		)
		if err := rows.Scan(
			&entry.RunID, &entry.Generation, &startedAt, &endedAt, &entry.Status,
			&entry.SourceRevision, &entry.BuildGitHash, &entry.JobsFilter,
			&force, &changed, &entry.Error,
		); err != nil {
			return nil, dbErr(err)
		}
		entry.StartedAt, _ = time.Parse(time.RFC3339Nano, startedAt)
		if entry.StartedAt.IsZero() {
			entry.StartedAt, _ = time.Parse(time.RFC3339, startedAt)
		}
		entry.EndedAt, _ = time.Parse(time.RFC3339Nano, endedAt)
		if entry.EndedAt.IsZero() {
			entry.EndedAt, _ = time.Parse(time.RFC3339, endedAt)
		}
		entry.Force = force != 0
		entry.Changed = changed != 0
		entries = append(entries, entry)
		runIDs = append(runIDs, entry.RunID)
	}
	if err := rowsErr(rows); err != nil {
		return nil, dbErr(err)
	}
	if len(entries) == 0 {
		return entries, nil
	}
	jobsByRun, err := t.loadDeployHistoryJobs(runIDs, jobsFilter)
	if err != nil {
		return nil, err
	}
	out := make([]store.DeployHistoryEntry, 0, len(entries))
	for _, entry := range entries {
		jobs := jobsByRun[entry.RunID]
		if len(jobsFilter) > 0 && len(jobs) == 0 {
			continue
		}
		entry.Jobs = jobs
		if entry.Jobs == nil {
			entry.Jobs = []store.DeployHistoryJob{}
		}
		out = append(out, entry)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (t *Tx) loadDeployHistoryJobs(runIDs, jobsFilter []string) (map[string][]store.DeployHistoryJob, error) {
	out := make(map[string][]store.DeployHistoryJob, len(runIDs))
	if len(runIDs) == 0 {
		return out, nil
	}
	filterSet := make(map[string]struct{}, len(jobsFilter))
	for _, job := range jobsFilter {
		filterSet[job] = struct{}{}
	}
	placeholders := make([]string, len(runIDs))
	args := make([]any, len(runIDs))
	for i, id := range runIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	query := `
		SELECT run_id, job, outcome, reason, version, deployment_order
		FROM deploy_history_jobs
		WHERE run_id IN (` + strings.Join(placeholders, ",") + `)
		ORDER BY deployment_order ASC, job ASC`
	rows, err := t.Query(query, args...)
	if err != nil {
		return nil, dbErr(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var job store.DeployHistoryJob
		var runID string
		if err := scanErr(rows.Scan(&runID, &job.Job, &job.Outcome, &job.Reason, &job.Version, &job.DeploymentOrder)); err != nil {
			return nil, dbErr(err)
		}
		if len(filterSet) > 0 {
			if _, ok := filterSet[job.Job]; !ok {
				continue
			}
		}
		out[runID] = append(out[runID], job)
	}
	if err := rowsErr(rows); err != nil {
		return nil, dbErr(err)
	}
	return out, nil
}

func normalizeHistoryJobFilter(jobs []string) []string {
	if len(jobs) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(jobs))
	out := make([]string, 0, len(jobs))
	for _, job := range jobs {
		job = strings.TrimSpace(job)
		if job == "" {
			continue
		}
		if _, ok := seen[job]; ok {
			continue
		}
		seen[job] = struct{}{}
		out = append(out, job)
	}
	return out
}
