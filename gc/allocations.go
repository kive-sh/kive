// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package gc

import (
	"kive/data"
	"kive/store"
	"kive/workspace"
)

type removedAllocation struct {
	WorkerIP string
	Job      string
	AllocID  string
}

var (
	listRemovedAllocationsRows = data.ListRemovedAllocations
	removeAllocationHashFn     = data.RemoveAllocationHash
	liveWorkersFn              = func() ([]workspace.Worker, error) { return workspace.Live().GetWorkers() }
	liveJobsFn                 = func() ([]string, error) { return workspace.Live().GetJobs() }
	listPublicIDsFn            = data.ListPublicIDs
	deletePublicIDFn           = data.DeletePublicID
	tableExistsFn              = func(tx store.Tx, name string) (bool, error) { return tx.TableExists(name) }
)

func listRemovedAllocations(tx store.Tx) ([]removedAllocation, error) {
	rows, err := listRemovedAllocationsRows(tx)
	if err != nil {
		return nil, err
	}
	allocs := make([]removedAllocation, 0, len(rows))
	for _, row := range rows {
		allocs = append(allocs, removedAllocation{WorkerIP: row.WorkerIP, Job: row.Job, AllocID: row.AllocID})
	}
	return allocs, nil
}

func purgeRemovedAllocations(tx store.Tx) error {
	removedRows, err := listRemovedAllocationsRows(tx)
	if err != nil {
		return err
	}
	removed := make([]removedAllocation, 0, len(removedRows))
	for _, row := range removedRows {
		if err := removeAllocationHashFn(tx, row.AllocID); err != nil {
			return err
		}
		removed = append(removed, removedAllocation{WorkerIP: row.WorkerIP, Job: row.Job, AllocID: row.AllocID})
	}
	return prunePublicIDs(tx, removed)
}

func prunePublicIDs(tx store.Tx, removed []removedAllocation) error {
	skip, err := skipPublicIDTable(tx)
	if err != nil || skip {
		return err
	}
	for _, alloc := range removed {
		if err := deletePublicIDFn(tx, data.PublicIDKindAllocation, data.AllocationPublicIDKey(alloc.Job, alloc.WorkerIP)); err != nil {
			return err
		}
	}

	wsWorkers, err := liveWorkersFn()
	if err != nil {
		return err
	}
	wsJobs, err := liveJobsFn()
	if err != nil {
		return err
	}
	liveHosts := make(map[string]struct{}, len(wsWorkers))
	for _, w := range wsWorkers {
		liveHosts[w.Host] = struct{}{}
	}
	liveJobs := make(map[string]struct{}, len(wsJobs))
	for _, name := range wsJobs {
		liveJobs[name] = struct{}{}
	}

	remaining, err := listPublicIDsFn(tx, data.PublicIDKindAllocation)
	if err != nil {
		return err
	}
	allocHosts := make(map[string]struct{})
	allocJobs := make(map[string]struct{})
	for _, rec := range remaining {
		job, host, ok := data.SplitAllocationKey(rec.NaturalKey)
		if !ok {
			continue
		}
		allocHosts[host] = struct{}{}
		allocJobs[job] = struct{}{}
	}

	hosts := make(map[string]struct{})
	jobs := make(map[string]struct{})
	for _, alloc := range removed {
		hosts[alloc.WorkerIP] = struct{}{}
		jobs[alloc.Job] = struct{}{}
	}
	for host := range hosts {
		if _, ok := liveHosts[host]; ok {
			continue
		}
		if _, ok := allocHosts[host]; ok {
			continue
		}
		if err := deletePublicIDFn(tx, data.PublicIDKindWorker, host); err != nil {
			return err
		}
	}
	for jobName := range jobs {
		if _, ok := liveJobs[jobName]; ok {
			continue
		}
		if _, ok := allocJobs[jobName]; ok {
			continue
		}
		if err := deletePublicIDFn(tx, data.PublicIDKindJob, jobName); err != nil {
			return err
		}
	}
	return nil
}

func skipPublicIDTable(tx store.Tx) (bool, error) {
	ok, err := tableExistsFn(tx, "public_id")
	if err != nil {
		return false, err
	}
	return !ok, nil
}
