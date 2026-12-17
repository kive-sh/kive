// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"fmt"

	"kive/data"
	"kive/store"
	"kive/workspace"
)

func allocationVersionEnv(tx store.Tx, job, workerIP string) ([]string, error) {
	allocID, err := data.GetAllocationID(tx, workerIP, job)
	if err != nil {
		return nil, err
	}
	versions, err := data.GetAllocationVersions(tx, allocID)
	if err != nil {
		return nil, err
	}
	return []string{
		fmt.Sprintf("CURRENT_VERSION=%s", versions.AppliedVersion),
		fmt.Sprintf("NEW_VERSION=%s", versions.Version),
	}, nil
}

func allocationVersionsForWorker(tx store.Tx, job, workerIP string) (data.AllocationVersions, error) {
	allocID, err := data.GetAllocationID(tx, workerIP, job)
	if err != nil {
		return data.AllocationVersions{}, err
	}
	return data.GetAllocationVersions(tx, allocID)
}

func versionMajor(version string) int {
	v, err := workspace.ParseVersion(version)
	if err != nil {
		return 0
	}
	return v.Major
}
