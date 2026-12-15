// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"kive/store"
)

// AllocationNeedsVersionRollout reports whether running and target versions differ for one allocation.
func AllocationNeedsVersionRollout(tx store.Tx, job, workerIP string) (bool, error) {
	allocID, err := GetAllocationID(tx, workerIP, job)
	if err != nil {
		return false, err
	}
	versions, err := GetAllocationVersions(tx, allocID)
	if err != nil {
		return false, err
	}
	return versions.AppliedVersion != versions.Version, nil
}
