// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

// Package store is the durable SQLite catalog (data/kive.db).
package store

import (
	"context"
	"errors"
	"time"
)

// LatestSchemaVersion is the catalog schema stamp this binary expects.
// Fresh databases are created at this version. Any other stamp is rejected.
const LatestSchemaVersion = 1

const (
	// DefaultAllocationVersion is the running version before the first promote.
	DefaultAllocationVersion = "0.0.0"
	// HealthFailedAppliedHash marks an allocation that failed post-batch health.
	HealthFailedAppliedHash = "__kive_health_failed__"
	// MaxKVVersionsToKeep matches kv.MaxVersionsToKeep.
	MaxKVVersionsToKeep = 7
	// DeployHistoryRetention is the default number of deploy history rows kept.
	DeployHistoryRetention = 50
)

var (
	// ErrNotFound is returned when a requested record is missing.
	ErrNotFound = errors.New("store: not found")
	// ErrConflict is a uniqueness or version conflict.
	ErrConflict = errors.New("store: conflict")
)

// DB begins transactions against one bucket's durable state.
type DB interface {
	Begin(ctx context.Context) (Tx, error)
	Close() error
}

// Tx is one all-or-nothing catalog transaction.
type Tx interface {
	Commit() error
	Rollback() error

	SchemaVersion() (int, error)
	InitSchema() error
	EnsureServerTables() error
	TableExists(name string) (bool, error)

	BucketInitialized() (bool, error)
	InsertBucketRecord(bucketID string) error
	SetInitGitHash(hash string) error
	GetBucketTimestamps() (BucketTimestamps, error)
	SetBundleMeta(version int, hash string) error
	GetBundleMeta() (BundleMeta, error)
	GetBucketID() (string, error)
	GetBucketGeneration() (int, error)
	SetBucketGeneration(generation int) error

	LookupPublicID(kind, naturalKey string) (string, error)
	InsertPublicID(kind, naturalKey, id string) error
	DeletePublicID(kind, naturalKey string) error
	LookupNaturalKey(kind, publicID string) (string, error)
	ListPublicIDs(kind string) ([]PublicIDRecord, error)

	ListLatestKV() ([]KVRow, error)
	ListKV() ([]KVRow, error)
	InsertKV(row KVRow) error
	PurgeStaleKV(maxVersions, retainDays int) error
	HasEncryptedLatest(valuePrefix string) (bool, error)
	GetLatestKVValue(namespace, key string) (value string, ok bool, err error)
	GetLatestKV(namespace, key string) (KVRow, bool, error)
	ListCatalogKV(opts CatalogKVFilter) ([]KVRow, error)
	CountCatalogKV(opts CatalogKVFilter) (int, error)
	ListLatestKVMatching(namespaceLike, keyLike string) ([]KVRow, error)

	ListPorts() ([]PortRow, error)
	ListPortsForJob(jobID string) ([]PortRow, error)
	GetPort(jobID, name string) (port int, ok bool, err error)
	DeleteJobPorts(jobID string) error
	InsertPort(row PortRow) error

	ListCertsForJob(jobID string) ([]CertRow, error)
	DeleteJobCerts(jobID string) error
	InsertCert(row CertRow) error

	GetBuildHash(namespace, key string) (pending, applied string, ok bool, err error)
	UpsertBuildPendingHash(namespace, key, hash string) error
	PromoteBuildHash(namespace, key string) error
	DeleteBuildHash(namespace, key string) error

	GetAllocationHash(allocID string) (pending, applied, appliedVersion string, ok bool, err error)
	InsertAllocationHash(allocID, pendingHash, appliedVersion string) error
	UpdateAllocationPendingHash(allocID, hash string) error
	SetAllocationAppliedHash(allocID, applied string) error
	SetAllocationApplied(allocID, appliedHash, appliedVersion string) error
	ClearAllocationApplied(allocID string, clearVersion bool) error
	DeleteAllocationHash(allocID string) error
	ListAllocationFileHashes(allocID string) ([]FileHashRow, error)
	UpsertAllocationFileHash(row FileHashRow) error
	DeleteAllocationFileHash(allocID, path string) error
	PromoteAllocationFileHashes(allocID string) error
	ClearAllocationAppliedFiles(allocID string) error
	DeleteOrphanFileHashes(allocID string) error

	InsertDeployHistory(record DeployHistoryRecord) error
	ListDeployHistory(limit int, jobsFilter []string) ([]DeployHistoryEntry, error)
	ListPromotableDeployHistory(limit int) ([]DeployHistoryEntry, error)
	PromotableSourceRevisions() ([]string, error)
	DeployHistorySourceRevisions() ([]string, error)
	NewestPromotableDeployMark(sourceRevision string) (endedAt time.Time, generation int, found bool, err error)
	PruneDeployHistory(keep int) error
	DeleteDeployHistoryRuns(runIDs []string) error
	ListDeployHistoryMeta() ([]DeployHistoryRunMeta, error)
}

// CatalogKVFilter selects catalog KV projection rows.
type CatalogKVFilter struct {
	Namespaces  []string
	ActiveOnly  bool
	DeletedOnly bool
}
