// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"kive/store"
)

// IsActiveAllocation reports whether an allocation may be started on deploy
// (removed=0 and disabled=0). Disabled allocations remain in the catalog and
// receive build KV, certs, deploy staging, and hook fan-out for post_build,
// pre_deploy, post_deploy, health_check, and cli; only start/restart/rsync are skipped.
func IsActiveAllocation(removed, disabled int) bool {
	return removed == 0 && disabled == 0
}

// IsAllocationActive loads allocation flags and reports whether the row is active.
// allocationDisabled is IsAllocationDisabled. The second plan read cannot fail
// on its own after the first read in IsAllocationActive succeeded.
var allocationDisabled = IsAllocationDisabled

func IsAllocationActive(tx store.Tx, workerIP, job string) (bool, error) {
	removed, err := IsAllocationRemoved(tx, workerIP, job)
	if err != nil {
		return false, err
	}
	if removed == 1 {
		return false, nil
	}
	disabled, err := allocationDisabled(tx, workerIP, job)
	if err != nil {
		return false, err
	}
	return disabled == 0, nil
}

// StoppedAllocationAssumeDead reports whether a removed allocation's worker is off-catalog
// and SSH cleanup should best-effort when unreachable.
func StoppedAllocationAssumeDead(alloc StoppedAllocation, catalog WorkerCatalog) bool {
	return alloc.Removed && !catalog.Contains(alloc.WorkerIP)
}
