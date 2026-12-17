// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"kive/bucket"
	"kive/store"
	"kive/store/sqlite"
)

// Deploy batch intent states (committed between worker mutations).
const (
	DeployIntentStateOpen     = "open"
	DeployIntentStateHooks    = "hooks"
	DeployIntentStatePromoted = "promoted"
)

// DeployBatchIntent records in-progress work for crash-safe deploy resume.
type DeployBatchIntent struct {
	Job             string
	Phase           string
	Workers         []string
	CurrentVersion  string
	NewVersion      string
	PendingHash     string
	State           string
	WorkerVersions  map[string]AllocationVersions
}

// GetDeployBatchIntent returns the committed intent row, if any.
func GetDeployBatchIntent(tx store.Tx) (DeployBatchIntent, bool, error) {
	sqlTx, ok := sqlite.SQLTx(tx)
	if !ok {
		return DeployBatchIntent{}, false, fmt.Errorf("deploy intent requires sqlite transaction")
	}
	exists, err := intentTableExists(sqlTx)
	if err != nil || !exists {
		return DeployBatchIntent{}, false, err
	}
	var (
		job, phase, workersJSON, cur, newV, pending, state, wvJSON string
	)
	err = sqlTx.QueryRow(`
SELECT job, phase, workers, current_version, new_version, pending_hash, state, worker_versions
FROM deploy_batch_intent WHERE id = 1`,
	).Scan(&job, &phase, &workersJSON, &cur, &newV, &pending, &state, &wvJSON)
	if errors.Is(err, sql.ErrNoRows) || state == "" {
		return DeployBatchIntent{}, false, nil
	}
	if err != nil {
		return DeployBatchIntent{}, false, bucket.DatabaseError(err)
	}
	var workers []string
	if workersJSON != "" && workersJSON != "[]" {
		if err := json.Unmarshal([]byte(workersJSON), &workers); err != nil {
			return DeployBatchIntent{}, false, bucket.DatabaseError(err)
		}
	}
	wv := map[string]AllocationVersions{}
	if wvJSON != "" && wvJSON != "{}" {
		raw := map[string]struct {
			Applied string `json:"applied"`
			Target  string `json:"target"`
		}{}
		if err := json.Unmarshal([]byte(wvJSON), &raw); err != nil {
			return DeployBatchIntent{}, false, bucket.DatabaseError(err)
		}
		for ip, pair := range raw {
			wv[ip] = AllocationVersions{AppliedVersion: pair.Applied, Version: pair.Target}
		}
	}
	return DeployBatchIntent{
		Job:            job,
		Phase:          phase,
		Workers:        workers,
		CurrentVersion: cur,
		NewVersion:     newV,
		PendingHash:    pending,
		State:          state,
		WorkerVersions: wv,
	}, true, nil
}

// SetDeployBatchIntent upserts the singleton intent row.
func SetDeployBatchIntent(tx store.Tx, intent DeployBatchIntent) error {
	sqlTx, ok := sqlite.SQLTx(tx)
	if !ok {
		return fmt.Errorf("deploy intent requires sqlite transaction")
	}
	workersJSON, err := json.Marshal(intent.Workers)
	if err != nil {
		return bucket.UnexpectedError(err)
	}
	wvRaw := make(map[string]map[string]string, len(intent.WorkerVersions))
	for ip, v := range intent.WorkerVersions {
		wvRaw[ip] = map[string]string{"applied": v.AppliedVersion, "target": v.Version}
	}
	wvJSON, err := json.Marshal(wvRaw)
	if err != nil {
		return bucket.UnexpectedError(err)
	}
	_, err = sqlTx.Exec(`
INSERT INTO deploy_batch_intent (id, job, phase, workers, current_version, new_version, pending_hash, state, worker_versions)
VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
  job = excluded.job,
  phase = excluded.phase,
  workers = excluded.workers,
  current_version = excluded.current_version,
  new_version = excluded.new_version,
  pending_hash = excluded.pending_hash,
  state = excluded.state,
  worker_versions = excluded.worker_versions`,
		intent.Job, intent.Phase, string(workersJSON), intent.CurrentVersion, intent.NewVersion,
		intent.PendingHash, intent.State, string(wvJSON),
	)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	return nil
}

// ClearDeployBatchIntent removes the intent row after a batch completes.
func ClearDeployBatchIntent(tx store.Tx) error {
	sqlTx, ok := sqlite.SQLTx(tx)
	if !ok {
		return fmt.Errorf("deploy intent requires sqlite transaction")
	}
	exists, err := intentTableExists(sqlTx)
	if err != nil || !exists {
		return err
	}
	_, err = sqlTx.Exec(`DELETE FROM deploy_batch_intent WHERE id = 1`)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	return nil
}

func intentTableExists(tx *sql.Tx) (bool, error) {
	var n int
	if err := tx.QueryRow(
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'deploy_batch_intent'`,
	).Scan(&n); err != nil {
		return false, bucket.DatabaseError(err)
	}
	return n > 0, nil
}

// SnapshotAllocationVersionsForWorkers records CURRENT (applied) and NEW (target) per worker.
func SnapshotAllocationVersionsForWorkers(tx store.Tx, job string, workers []string) (map[string]AllocationVersions, error) {
	out := make(map[string]AllocationVersions, len(workers))
	for _, workerIP := range workers {
		allocID, err := GetAllocationID(tx, workerIP, job)
		if err != nil {
			return nil, err
		}
		versions, err := GetAllocationVersions(tx, allocID)
		if err != nil {
			return nil, err
		}
		out[workerIP] = versions
	}
	return out, nil
}