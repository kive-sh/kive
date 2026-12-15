// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package build

import (
	"kive/data"
	"kive/store"
)

type allocationAppliedVersion struct {
	AllocID        string
	WorkerIP       string
	AppliedVersion string
}

func listAllocationAppliedVersions(tx store.Tx, jobName string) ([]allocationAppliedVersion, error) {
	hosts, err := data.GetNonRemovedAllocations(tx, jobName)
	if err != nil {
		return nil, err
	}
	allocations := make([]allocationAppliedVersion, 0, len(hosts))
	for _, host := range hosts {
		allocID, err := data.GetAllocationID(tx, host, jobName)
		if err != nil {
			return nil, err
		}
		versions, err := getAllocationVersions(tx, allocID)
		if err != nil {
			return nil, err
		}
		allocations = append(allocations, allocationAppliedVersion{
			AllocID:        allocID,
			WorkerIP:       host,
			AppliedVersion: versions.AppliedVersion,
		})
	}
	return allocations, nil
}
