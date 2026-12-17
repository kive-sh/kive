// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"fmt"

	"kive/data"
	"kive/kv"
	"kive/store"
)

func purgeHookKVForInactiveJobs(tx store.Tx, stopped []data.StoppedAllocation) error {
	if len(stopped) == 0 {
		return nil
	}

	store, err := kv.RequireStore()
	if err = injected(err); err != nil {
		return err
	}

	seen := make(map[string]struct{}, len(stopped))
	for _, alloc := range stopped {
		if _, ok := seen[alloc.Job]; ok {
			continue
		}
		seen[alloc.Job] = struct{}{}

		retained, err := data.JobHasNonRemovedAllocations(tx, alloc.Job)
		if err = injected(err); err != nil {
			return err
		}
		if retained {
			continue
		}

		for _, namespace := range data.JobKVNamespaces(alloc.Job) {
			store.PurgeNamespace(namespace)
		}
		workerIPs, err := data.GetAllocatedWorkers(tx, alloc.Job)
		if err = injected(err); err != nil {
			return err
		}
		for _, workerIP := range workerIPs {
			store.PurgeNamespace(fmt.Sprintf("kive/job/%s/worker/%s", alloc.Job, workerIP))
		}
	}

	return kv.PersistToTransaction(tx, store)
}
