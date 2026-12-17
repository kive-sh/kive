// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package gc

import (
	"fmt"

	"kive/data"
	"kive/kv"
	"kive/store"
)

var jobHasNonRemovedAllocationsFn = data.JobHasNonRemovedAllocations

func purgeRemovedAllocationReferences(
	tx store.Tx,
	store *kv.Store,
	allocs []removedAllocation,
) error {
	if len(allocs) == 0 {
		return nil
	}

	catalog, err := loadWorkerCatalogFn(tx)
	if err != nil {
		return err
	}

	offCatalogWorkers := make(map[string]struct{})
	for _, alloc := range allocs {
		store.PurgeNamespace(fmt.Sprintf("kive/job/%s/worker/%s", alloc.Job, alloc.WorkerIP))
		if !catalog.Contains(alloc.WorkerIP) {
			offCatalogWorkers[alloc.WorkerIP] = struct{}{}
		}
	}

	for workerIP := range offCatalogWorkers {
		store.PurgeNamespace(fmt.Sprintf("kive/worker/%s", workerIP))
		store.PurgeNamespace(fmt.Sprintf("kive/worker/%s/tags", workerIP))
	}

	if err := purgeRemovedJobNamespaces(tx, store, allocs); err != nil {
		return err
	}

	return kv.PersistToTransaction(tx, store)
}

func purgeRemovedJobNamespaces(tx store.Tx, store *kv.Store, allocs []removedAllocation) error {
	seen := make(map[string]struct{}, len(allocs))
	for _, alloc := range allocs {
		if _, ok := seen[alloc.Job]; ok {
			continue
		}
		seen[alloc.Job] = struct{}{}

		retained, err := jobHasNonRemovedAllocationsFn(tx, alloc.Job)
		if err != nil {
			return err
		}
		if retained {
			continue
		}

		for _, namespace := range data.JobKVNamespaces(alloc.Job) {
			store.PurgeNamespace(namespace)
		}
	}
	return nil
}
