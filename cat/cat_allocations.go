// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cat

import (
	"fmt"
	"strings"

	"kive/bucket"
	"kive/utils"

	"github.com/jedib0t/go-pretty/v6/table"
)

func Allocations(jobsCSV, workersCSV string) error {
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

	allocs, err := catListAllocations(tx)
	if err != nil {
		return err
	}

	allJobs := make([]string, 0, len(allocs))
	allWorkers := make([]string, 0, len(allocs))
	for _, a := range allocs {
		allJobs = append(allJobs, a.Job)
		allWorkers = append(allWorkers, a.WorkerIP)
	}
	if len(jobsFilter) > 0 && len(utils.Intersection(allJobs, jobsFilter)) == 0 {
		return fmt.Errorf("invalid input, jobs %v", jobsFilter)
	}
	if len(workersFilter) > 0 && len(utils.Intersection(allWorkers, workersFilter)) == 0 {
		return fmt.Errorf("invalid input, workers %v", workersFilter)
	}
	if len(allocs) == 0 {
		return bucket.NotFoundError("allocations")
	}

	jobSet := toSet(jobsFilter)
	workerSet := toSet(workersFilter)
	t := utils.GetTable(table.Row{"allocation_id", "worker_ip", "zone", "job", "disabled", "removed"})
	shown := 0
	for _, a := range allocs {
		if len(jobSet) > 0 && !jobSet[a.Job] {
			continue
		}
		if len(workerSet) > 0 && !workerSet[a.WorkerIP] {
			continue
		}
		t.AppendRows([]table.Row{{a.AllocID, a.WorkerIP, a.Zone, a.Job, a.Disabled, a.Removed}})
		shown++
	}
	if shown == 0 {
		return bucket.NotFoundError("allocations")
	}
	t.Render()

	if err = commitCatTx(tx); err != nil {
		return bucket.DatabaseError(err)
	}
	return nil
}

func toSet(values []string) map[string]bool {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]bool, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v != "" {
			out[v] = true
		}
	}
	return out
}
