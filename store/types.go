// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package store

import "time"

// BundleMeta identifies the binary and source bundle stored for a bucket.
type BundleMeta struct {
	InitGitHash   string
	BuildGitHash  string
	BundleVersion int
}

// BucketTimestamps holds wall-clock create and last-init times.
type BucketTimestamps struct {
	CreatedAt     string
	InitializedAt string
}

// PublicIDRecord is one public_id row.
type PublicIDRecord struct {
	Kind       string
	NaturalKey string
	PublicID   string
}

// KVRow is one key_value version row.
type KVRow struct {
	Namespace   string
	Key         string
	Value       string
	Version     int
	TTL         int
	CreatedDate int64
	Deleted     int
}

// PortRow is one job_ports row.
type PortRow struct {
	JobID    string
	Name     string
	Port     int
	Protocol string
	Exposure string
}

// CertRow is one job_certs row.
type CertRow struct {
	JobID    string
	Name     string
	PKCS8    int
	One      int
	Subject  string
	External int
}

// FileHashRow is one allocation_file_hashes row.
type FileHashRow struct {
	AllocID      string
	Path         string
	PendingHash  string
	AppliedHash  string
	PendingValid bool
	AppliedValid bool
}

// HealthStatusRow is the latest health snapshot for one allocation.
type HealthStatusRow struct {
	Job          string
	AllocationID string
	WorkerIP     string
	Status       string
	Liveness     string
	Readiness    string
	Detail       string
	CheckedAt    time.Time
	RunID        string
}

// HealthHistoryRow is one append-only health check result.
type HealthHistoryRow struct {
	ID           int64
	RunID        string
	Job          string
	AllocationID string
	WorkerIP     string
	Status       string
	Liveness     string
	Readiness    string
	Detail       string
	CheckedAt    time.Time
}

// HealthDayBucket is one job-day aggregate of check outcomes.
type HealthDayBucket struct {
	Job       string
	Day       string
	Healthy   int
	Unhealthy int
}

// HealthHourBucket is one job-hour aggregate of check outcomes.
type HealthHourBucket struct {
	Job       string
	Hour      string
	Healthy   int
	Unhealthy int
}

// HealthUptimeCounts totals check outcomes across a window.
type HealthUptimeCounts struct {
	Healthy   int
	Unhealthy int
}

// Total returns the number of checks that count toward uptime.
func (c HealthUptimeCounts) Total() int {
	return c.Healthy + c.Unhealthy
}

// Add returns the element-wise sum of two counts.
func (c HealthUptimeCounts) Add(other HealthUptimeCounts) HealthUptimeCounts {
	return HealthUptimeCounts{
		Healthy:   c.Healthy + other.Healthy,
		Unhealthy: c.Unhealthy + other.Unhealthy,
	}
}

// Ratio returns the healthy fraction (0..1) and whether any checks exist.
func (c HealthUptimeCounts) Ratio() (float64, bool) {
	total := c.Total()
	if total == 0 {
		return 0, false
	}
	return float64(c.Healthy) / float64(total), true
}

// WorkerHealthStatusRow is the latest SSH health snapshot for one worker.
type WorkerHealthStatusRow struct {
	WorkerIP  string
	Status    string
	Detail    string
	CheckedAt time.Time
	RunID     string
}

// WorkerHealthHistoryRow is one append-only worker SSH check result.
type WorkerHealthHistoryRow struct {
	ID        int64
	RunID     string
	WorkerIP  string
	Status    string
	Detail    string
	CheckedAt time.Time
}

// WorkerHealthDayBucket is one worker-day aggregate of SSH check outcomes.
type WorkerHealthDayBucket struct {
	WorkerIP  string
	Day       string
	Healthy   int
	Unhealthy int
}

// WorkerHealthHourBucket is one worker-hour aggregate of SSH check outcomes.
type WorkerHealthHourBucket struct {
	WorkerIP  string
	Hour      string
	Healthy   int
	Unhealthy int
}

// DeployHistoryJob is one job outcome within an overall deploy.
type DeployHistoryJob struct {
	Job             string `json:"job"`
	Outcome         string `json:"outcome"`
	Reason          string `json:"reason,omitempty"`
	Version         string `json:"version,omitempty"`
	DeploymentOrder int    `json:"deployment_order"`
}

// DeployHistoryEntry is one overall non-dry-run deploy with nested job outcomes.
type DeployHistoryEntry struct {
	RunID               string             `json:"run_id"`
	Generation          int                `json:"generation"`
	StartedAt           time.Time          `json:"started_at"`
	EndedAt             time.Time          `json:"ended_at"`
	Status              string             `json:"status"`
	SourceRevision      string             `json:"source_revision,omitempty"`
	SourceRevisionLabel string             `json:"source_revision_label,omitempty"`
	BuildGitHash        string             `json:"build_git_hash,omitempty"`
	JobsFilter          string             `json:"jobs_filter,omitempty"`
	Force               bool               `json:"force"`
	Changed             bool               `json:"changed"`
	Error               string             `json:"error,omitempty"`
	Jobs                []DeployHistoryJob `json:"jobs,omitempty"`
}

// DeployHistoryRecord is the payload written at the end of a deploy.
type DeployHistoryRecord struct {
	RunID          string
	Generation     int
	StartedAt      time.Time
	EndedAt        time.Time
	Status         string
	SourceRevision string
	BuildGitHash   string
	JobsFilter     string
	Force          bool
	Error          string
	Jobs           []DeployHistoryJob
}

// DeployHistoryRunMeta is enough to prune history without loading job rows.
type DeployHistoryRunMeta struct {
	RunID          string
	SourceRevision string
	EndedAt        time.Time
	Generation     int
}
