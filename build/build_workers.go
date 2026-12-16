// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package build

import (
	"fmt"

	"kive/bucket"
	"kive/data"
	"kive/store"
	"kive/utils"
	"kive/workspace"
)

func BuildWorkers(tx store.Tx, jobWorkspace *workspace.DefaultWorkspace) ([]string, error) {
	workspaceWorkers, err := workspaceWorkersOf(jobWorkspace)
	if err != nil {
		return nil, err
	}

	workerIPs := make([]string, 0, len(workspaceWorkers))
	for _, worker := range workspaceWorkers {
		workerIPs = append(workerIPs, worker.Host)
	}

	if len(workerIPs) != len(utils.Unique(workerIPs)) {
		return nil, fmt.Errorf("%w: duplicate worker ip found", bucket.ErrInvalidWorkersConf)
	}

	bucketID, err := data.GetBucketID(tx)
	if err != nil {
		return nil, err
	}

	live := make(map[string]struct{}, len(workspaceWorkers))
	for _, worker := range workspaceWorkers {
		live[worker.Host] = struct{}{}
		if _, err := data.EnsurePublicID(tx, data.PublicIDKindWorker, worker.Host, data.WorkerPublicIDSeed(bucketID, worker.Host)); err != nil {
			return nil, err
		}

		availableMemoryMB, err := utils.ParseMemoryMB(worker.Memory)
		if err != nil {
			return nil, fmt.Errorf("%w: worker %s %w", bucket.ErrInvalidWorkersConf, worker.Host, err)
		}
		if availableMemoryMB < 0 {
			return nil, fmt.Errorf("%w: worker %s memory can't be less than 0", bucket.ErrInvalidWorkersConf, worker.Host)
		}

		availableCPUMHz, err := utils.ParseCPUMHz(worker.CPU)
		if err != nil {
			return nil, fmt.Errorf("%w: worker %s %w", bucket.ErrInvalidWorkersConf, worker.Host, err)
		}
		if availableCPUMHz < 0 {
			return nil, fmt.Errorf("%w: worker %s, cpu can't be less than 0", bucket.ErrInvalidWorkersConf, worker.Host)
		}

		labels := worker.Labels
		if len(labels) != len(utils.Unique(labels)) {
			return nil, fmt.Errorf("%w: worker %s have duplicate labels", bucket.ErrInvalidWorkersConf, worker.Host)
		}
	}

	stored, err := data.ListPublicIDs(tx, data.PublicIDKindWorker)
	if err != nil {
		return nil, err
	}
	removedWorkers := make([]string, 0)
	for _, rec := range stored {
		if _, ok := live[rec.NaturalKey]; ok {
			continue
		}
		removedWorkers = append(removedWorkers, rec.NaturalKey)
	}
	return removedWorkers, nil
}
