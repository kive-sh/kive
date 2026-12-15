// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package build

import (
	"kive/data"
	"kive/livecat"
	"kive/store"
	"kive/workspace"
)

func BuildAllocations(tx store.Tx, _ *workspace.DefaultWorkspace) error {
	matches, versions, disable, err := livecat.LiveAllocationPlan()
	if err != nil {
		return err
	}
	if err := livecat.ReconcileAllocations(tx, matches, versions, disable); err != nil {
		return err
	}
	for _, m := range matches {
		if !workspace.AllocationDisabled(m.Host, m.Job, disable) {
			continue
		}
		allocID, err := data.GetAllocationID(tx, m.Host, m.Job)
		if err != nil {
			return err
		}
		if err := data.ClearAllocationLiveState(tx, allocID); err != nil {
			return err
		}
	}
	return nil
}
