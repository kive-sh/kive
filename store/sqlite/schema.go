// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package sqlite

import (
	"database/sql"
	"fmt"

	"kive/bucket"
	"kive/store"
)

func incompatibleSchemaError(currentVersion int) error {
	return fmt.Errorf(
		"%w: incompatible schema; remove data/kive.db and run kive init (database schema version %d, this binary supports %d)",
		bucket.ErrSchemaIncompatible,
		currentVersion,
		store.LatestSchemaVersion,
	)
}

// SchemaVersion implements store.Tx.
func (t *Tx) SchemaVersion() (int, error) {
	return readSchemaVersion(t.Tx)
}

// InitSchema creates the current catalog when the database is empty and
// rejects any stamp other than LatestSchemaVersion.
func (t *Tx) InitSchema() error {
	if err := ensureSchemaVersionTable(t.Tx); err != nil {
		return err
	}
	currentVersion, err := readSchemaVersion(t.Tx)
	if err != nil {
		return err
	}
	if currentVersion == store.LatestSchemaVersion {
		return nil
	}
	if currentVersion == 0 {
		if err := applyCurrentSchema(t.Tx); err != nil {
			return err
		}
		return writeSchemaVersion(t.Tx, store.LatestSchemaVersion)
	}
	return incompatibleSchemaError(currentVersion)
}

func readSchemaVersion(tx *sql.Tx) (int, error) {
	var tableCount int
	err := tx.QueryRow(
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema_version'`,
	).Scan(&tableCount)
	if err != nil {
		return 0, bucket.DatabaseError(err)
	}
	if tableCount == 0 {
		return 0, nil
	}
	var version int
	err = tx.QueryRow(`SELECT version FROM schema_version WHERE id = 1`).Scan(&version)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, bucket.DatabaseError(err)
	}
	return version, nil
}

func writeSchemaVersion(tx *sql.Tx, version int) error {
	_, err := tx.Exec(
		`INSERT INTO schema_version (id, version) VALUES (1, ?)
		 ON CONFLICT(id) DO UPDATE SET version = excluded.version`,
		version,
	)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	return nil
}

func ensureSchemaVersionTable(tx *sql.Tx) error {
	return execStatements(tx, []string{
		`CREATE TABLE IF NOT EXISTS schema_version (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			version INTEGER NOT NULL
		)`,
	})
}

func applyCurrentSchema(tx *sql.Tx) error {
	if err := execStatements(tx, baseTableDDL()); err != nil {
		return err
	}
	return execStatements(tx, uniqueIndexes())
}

func uniqueIndexes() []string {
	return []string{
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_bucket_bucket_id ON bucket(bucket_id) WHERE bucket_id IS NOT NULL AND bucket_id != ''`,
	}
}

func jobPortsDDL() string {
	return `CREATE TABLE IF NOT EXISTS job_ports (
			job_id TEXT NOT NULL,
			name TEXT NOT NULL,
			port INT,
			protocol TEXT NOT NULL DEFAULT 'tcp',
			exposure TEXT NOT NULL DEFAULT 'cluster',
			UNIQUE(job_id, name)
		)`
}

func jobCertsDDL() string {
	return `CREATE TABLE IF NOT EXISTS job_certs (
			job_id TEXT NOT NULL,
			name TEXT NOT NULL,
			pkcs8 INT,
			one INT,
			subject TEXT,
			external INT NOT NULL DEFAULT 0,
			UNIQUE(job_id, name)
		)`
}

func baseTableDDL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS public_id (
			kind TEXT NOT NULL,
			natural_key TEXT NOT NULL,
			public_id TEXT NOT NULL,
			PRIMARY KEY (kind, natural_key),
			UNIQUE (kind, public_id)
		)`,
		`CREATE TABLE IF NOT EXISTS bucket (
			bucket_id TEXT,
			generation INT,
			init_git_hash TEXT,
			build_git_hash TEXT,
			bundle_version INT NOT NULL DEFAULT 0,
			created_at TEXT,
			initialized_at TEXT
		)`,
		jobPortsDDL(),
		jobCertsDDL(),
		`CREATE TABLE IF NOT EXISTS key_value (
			key TEXT,
			value TEXT,
			namespace TEXT,
			version INT,
			ttl TEXT,
			created_date TEXT,
			deleted INT
		)`,
		`CREATE TABLE IF NOT EXISTS allocation_hashes (
			alloc_id TEXT PRIMARY KEY,
			pending_hash TEXT,
			applied_hash TEXT,
			applied_version TEXT
		)`,
		`CREATE TABLE IF NOT EXISTS allocation_file_hashes (
			alloc_id TEXT NOT NULL,
			path TEXT NOT NULL,
			pending_hash TEXT,
			applied_hash TEXT,
			PRIMARY KEY(alloc_id, path)
		)`,
		`CREATE TABLE IF NOT EXISTS build_hashes (
			namespace TEXT,
			key TEXT,
			pending_hash TEXT,
			applied_hash TEXT,
			PRIMARY KEY(namespace, key)
		)`,
	}
}

// EnsureServerTables implements store.Tx.
func (t *Tx) EnsureServerTables() error {
	return execStatements(t.Tx, serverTablesDDL())
}

func serverTablesDDL() []string {
	return deployHistoryDDL()
}

func catalogTableExists(tx *sql.Tx, name string) (bool, error) {
	var count int
	if err := tx.QueryRow(
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`,
		name,
	).Scan(&count); err != nil {
		return false, bucket.DatabaseError(err)
	}
	return count > 0, nil
}

// TableExists implements store.Tx.
func (t *Tx) TableExists(name string) (bool, error) {
	return catalogTableExists(t.Tx, name)
}

func deployBatchIntentDDL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS deploy_batch_intent (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			job TEXT NOT NULL DEFAULT '',
			phase TEXT NOT NULL DEFAULT '',
			workers TEXT NOT NULL DEFAULT '[]',
			current_version TEXT NOT NULL DEFAULT '',
			new_version TEXT NOT NULL DEFAULT '',
			pending_hash TEXT NOT NULL DEFAULT '',
			state TEXT NOT NULL DEFAULT '',
			worker_versions TEXT NOT NULL DEFAULT '{}'
		)`,
	}
}

func deployHistoryDDL() []string {
	out := deployBatchIntentDDL()
	out = append(out,
		`CREATE TABLE IF NOT EXISTS deploy_history (
			run_id TEXT PRIMARY KEY,
			generation INT NOT NULL,
			started_at TEXT NOT NULL,
			ended_at TEXT NOT NULL,
			status TEXT NOT NULL,
			source_revision TEXT NOT NULL DEFAULT '',
			build_git_hash TEXT NOT NULL DEFAULT '',
			jobs_filter TEXT NOT NULL DEFAULT '',
			force INT NOT NULL DEFAULT 0,
			changed INT NOT NULL DEFAULT 0,
			error TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS deploy_history_jobs (
			run_id TEXT NOT NULL,
			job TEXT NOT NULL,
			outcome TEXT NOT NULL,
			reason TEXT NOT NULL DEFAULT '',
			version TEXT NOT NULL DEFAULT '',
			deployment_order INT NOT NULL DEFAULT 0,
			PRIMARY KEY(run_id, job),
			FOREIGN KEY (run_id) REFERENCES deploy_history(run_id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_deploy_history_ended_at ON deploy_history(ended_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_deploy_history_jobs_job ON deploy_history_jobs(job, run_id)`,
	)
	return out
}

func execStatements(tx *sql.Tx, statements []string) error {
	for _, statement := range statements {
		if _, err := tx.Exec(statement); err != nil {
			return bucket.DatabaseError(err)
		}
	}
	return nil
}

func skipIfMissing(t *Tx, name string) (bool, error) {
	ok, err := t.TableExists(name)
	if err != nil {
		return false, err
	}
	return !ok, nil
}
