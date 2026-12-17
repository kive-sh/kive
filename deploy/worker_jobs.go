// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"kive/data"
	"kive/store"
)

// buildWorkerJobsList returns jobs.json entries for a worker, excluding removed allocations.
func buildWorkerJobsList(tx store.Tx, workerIP string) ([]WorkerJobs, error) {
	allocatedJobs, err := data.GetAllocatedJobs(tx, workerIP)
	if err != nil {
		return nil, err
	}

	workerJobs := make([]WorkerJobs, 0, len(allocatedJobs))
	for _, job := range allocatedJobs {
		removed, err := data.IsAllocationRemoved(tx, workerIP, job)
		if err = injected(err); err != nil {
			return nil, err
		}
		if removed == 1 {
			continue
		}
		disabled, err := data.IsAllocationDisabled(tx, workerIP, job)
		if err = injected(err); err != nil {
			return nil, err
		}
		workerJobs = append(workerJobs, WorkerJobs{Job: job, Disabled: disabled})
	}
	return workerJobs, nil
}
