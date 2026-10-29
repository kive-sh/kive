// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"time"

	"kive/store"
	"kive/workspace"
)

const (
	HealthStatusHealthy   = "healthy"
	HealthStatusUnhealthy = "unhealthy"
	HealthStatusSkipped   = "skipped"

	HealthKindPass    = "pass"
	HealthKindFail    = "fail"
	HealthKindSkip    = "skip"
	HealthColorGray   = "gray"
	HealthColorGreen  = "green"
	HealthColorYellow = "yellow"
	HealthColorRed    = "red"
)

// HealthStatusRow is one job-allocation health sample.
type HealthStatusRow = store.HealthStatusRow

// HealthHistoryRow is one append-only health check result.
type HealthHistoryRow = store.HealthHistoryRow

// HealthDayBucket is one job-day aggregate of check outcomes.
type HealthDayBucket = store.HealthDayBucket

// HealthHourBucket is one job-hour aggregate of check outcomes.
type HealthHourBucket = store.HealthHourBucket

// HealthUptimeCounts totals check outcomes across a window.
type HealthUptimeCounts = store.HealthUptimeCounts

// DeployedAllocationTarget is one deployed active allocation eligible for health checks.
type DeployedAllocationTarget struct {
	Job          string
	AllocationID string
	WorkerIP     string
}

// ListDeployedHealthTargets returns deployed active allocations for jobs with health config.
func ListDeployedHealthTargets(tx store.Tx) ([]DeployedAllocationTarget, error) {
	jobs, err := ListJobsWithHealthConfig(tx)
	if err != nil {
		return nil, err
	}
	out := make([]DeployedAllocationTarget, 0)
	for _, job := range jobs {
		workers, err := GetHealthCheckActiveAllocations(tx, job)
		if err != nil {
			return nil, err
		}
		for _, workerIP := range workers {
			allocID, err := GetAllocationID(tx, workerIP, job)
			if err != nil {
				return nil, err
			}
			out = append(out, DeployedAllocationTarget{
				Job:          job,
				AllocationID: allocID,
				WorkerIP:     workerIP,
			})
		}
	}
	return out, nil
}

// ListJobsWithHealthConfig returns deployed jobs that define probes or health hooks.
func ListJobsWithHealthConfig(tx store.Tx) ([]string, error) {
	deployed, err := GetDeployedJobs(tx)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(deployed))
	for _, job := range deployed {
		ok, err := JobHasHealthConfig(tx, job)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, job)
		}
	}
	return out, nil
}

// JobHasHealthConfig reports whether a job defines manifest probes or health hooks.
func JobHasHealthConfig(tx store.Tx, job string) (bool, error) {
	spec, err := GetJobHealthCheck(tx, job)
	if err != nil {
		return false, err
	}
	if spec != nil && (spec.HasLivenessProbes() || spec.HasReadinessProbes()) {
		return true, nil
	}
	livenessHooks, err := jobHooks(tx, job, workspace.HealthKindLiveness)
	if err != nil {
		return false, err
	}
	if len(livenessHooks) > 0 {
		return true, nil
	}
	readinessHooks, err := jobHooks(tx, job, workspace.HealthKindReadiness)
	if err != nil {
		return false, err
	}
	return len(readinessHooks) > 0, nil
}

// JobHealthRollup summarizes allocation health for one job.
type JobHealthRollup struct {
	Color                string
	Reason               string
	AllocationsTotal     int
	AllocationsHealthy   int
	AllocationsUnhealthy int
	LastCheckedAt        time.Time
	RunID                string
}

// RollupJobHealthColor computes gray/green/yellow/red from allocation snapshots.
func RollupJobHealthColor(total, healthy, unhealthy int) string {
	if total == 0 || (healthy == 0 && unhealthy == 0) {
		return HealthColorGray
	}
	if unhealthy == 0 && healthy > 0 {
		return HealthColorGreen
	}
	if healthy == 0 && unhealthy > 0 {
		return HealthColorRed
	}
	if healthColorMixed(healthy, unhealthy) {
		return HealthColorYellow
	}
	return HealthColorGray
}

// SummarizeJobHealth builds rollup counts for one job against deployed targets.
func SummarizeJobHealth(targets []DeployedAllocationTarget, snapshots []HealthStatusRow) JobHealthRollup {
	rollup := JobHealthRollup{Color: HealthColorGray, Reason: "never_checked"}
	if len(targets) == 0 {
		rollup.Reason = "no_allocations"
		return rollup
	}
	rollup.AllocationsTotal = len(targets)
	byAlloc := map[string]HealthStatusRow{}
	for _, snap := range snapshots {
		byAlloc[snap.AllocationID] = snap
	}
	var latest time.Time
	for _, target := range targets {
		snap, ok := byAlloc[target.AllocationID]
		if !ok {
			continue
		}
		switch snap.Status {
		case HealthStatusHealthy:
			rollup.AllocationsHealthy++
		case HealthStatusUnhealthy:
			rollup.AllocationsUnhealthy++
		}
		if snap.CheckedAt.After(latest) {
			latest = snap.CheckedAt
			rollup.RunID = snap.RunID
		}
	}
	rollup.Color = RollupJobHealthColor(rollup.AllocationsTotal, rollup.AllocationsHealthy, rollup.AllocationsUnhealthy)
	if !latest.IsZero() {
		rollup.LastCheckedAt = latest
		rollup.Reason = "last_check"
	}
	return rollup
}
