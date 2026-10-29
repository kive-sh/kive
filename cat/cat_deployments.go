// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cat

import (
	"fmt"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/store"
	"kive/utils"

	"github.com/jedib0t/go-pretty/v6/table"
)

func Deployments(jobsCSV, workersCSV string, activeOnly bool) error {
	if err := bucket.RequireRelease(); err != nil {
		return err
	}
	db, err := openCatDatabase(true)
	if err != nil {
		return bucket.DatabaseError(err)
	}

	tx, err := beginCatTx(db)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	jobsFilter := parseCSVFilter(jobsCSV)
	workersFilter := parseCSVFilter(workersCSV)

	if err := validateDeploymentFilters(tx, jobsFilter, workersFilter); err != nil {
		return err
	}

	rows, err := catListCatalogDeployments(tx)
	if err != nil {
		return err
	}

	jobSet := toFilterSet(jobsFilter)
	workerSet := toFilterSet(workersFilter)

	t := utils.GetTable(table.Row{
		"job", "worker_ip", "allocation_id", "rollout",
		"pending_hash", "applied_hash",
		"applied_version", "version",
		"disabled", "removed",
	})

	rowCount := 0
	for _, rec := range rows {
		if len(jobSet) > 0 && !jobSet[rec.Job] {
			continue
		}
		if len(workerSet) > 0 && !workerSet[rec.WorkerIP] {
			continue
		}
		if activeOnly && (rec.Removed != 0 || rec.Disabled != 0) {
			continue
		}

		t.AppendRows([]table.Row{{
			rec.Job, rec.WorkerIP, rec.AllocID,
			RolloutStatus(rec.Disabled, rec.Removed, rec.PendingHash, rec.AppliedHash, rec.AppliedVersion, rec.Version),
			rec.PendingHash, rec.AppliedHash,
			DisplayVersion(rec.AppliedVersion), DisplayVersion(rec.Version),
			rec.Disabled, rec.Removed,
		}})
		rowCount++
	}
	if rowCount == 0 {
		return bucket.NotFoundError("deployments")
	}

	t.Render()

	if err := commitCatTx(tx); err != nil {
		return bucket.DatabaseError(err)
	}
	return nil
}

func toFilterSet(values []string) map[string]bool {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]bool, len(values))
	for _, v := range values {
		out[v] = true
	}
	return out
}

func parseCSVFilter(csv string) []string {
	if strings.TrimSpace(csv) == "" {
		return nil
	}
	parts := strings.Split(csv, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return utils.Unique(out)
}

func validateDeploymentFilters(tx store.Tx, jobsFilter, workersFilter []string) error {
	if len(jobsFilter) > 0 {
		allJobs, err := catGetAllAllocatedJobs(tx)
		if err != nil {
			return err
		}
		if len(utils.Intersection(allJobs, jobsFilter)) == 0 {
			return fmt.Errorf("invalid input, jobs %v", jobsFilter)
		}
	}
	if len(workersFilter) > 0 {
		allocatedWorkers, err := catGetAllocatedWorkerIPs(tx)
		if err != nil {
			return err
		}
		if len(utils.Intersection(allocatedWorkers, workersFilter)) == 0 {
			return fmt.Errorf("invalid input, workers %v", workersFilter)
		}
	}
	return nil
}

// RolloutStatus is the rollout column for kive cat deployments.
func RolloutStatus(disabled, removed int, pendingHash, appliedHash, currentVersion, newVersion string) string {
	if removed == 1 {
		return "removed"
	}
	if disabled == 1 {
		if appliedHash != "" && appliedHash != pendingHash {
			return "disabled_restart"
		}
		if DisplayVersion(currentVersion) != DisplayVersion(newVersion) {
			return "disabled_restart"
		}
		return "disabled"
	}
	if pendingHash == "" && appliedHash == "" {
		return "new"
	}
	if appliedHash == "" {
		return "new"
	}
	if appliedHash == data.HealthFailedAppliedHash {
		return "health_failed"
	}
	if appliedHash != pendingHash {
		return "restart"
	}
	if DisplayVersion(currentVersion) != DisplayVersion(newVersion) {
		return "restart"
	}
	return "promoted"
}

// DisplayVersion returns the allocation/job version shown in cat output.
// An empty value maps to DefaultAllocationVersion (0.0.0).
func DisplayVersion(version string) string {
	return data.NormalizeDeployVersion(version)
}
