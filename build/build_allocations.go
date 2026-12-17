// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package build

import (
	"kive/livecat"
	"kive/store"
	"kive/workspace"
)

func BuildAllocations(tx store.Tx, _ *workspace.DefaultWorkspace) error {
	matches, versions, disable, err := livecat.LiveAllocationPlan()
	if err != nil {
		return err
	}
	return livecat.ReconcileAllocations(tx, matches, versions, disable)
}