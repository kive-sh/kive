// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package gc

import (
	"fmt"
	"log"
	"strings"

	"kive/data"
	"kive/store"
)

var getAppliedHashFn = data.GetAllocationAppliedHash

func checkRemovedAllocationsStopped(tx store.Tx, allocs []removedAllocation, force bool) error {
	if len(allocs) == 0 {
		return nil
	}

	var unsafe []string
	for _, alloc := range allocs {
		applied, err := getAppliedHashFn(tx, alloc.AllocID)
		if err != nil {
			return err
		}
		if applied == "" {
			continue
		}
		if force {
			log.Printf("gc: forcing removal of worker job tree for applied allocation job=%s worker=%s", alloc.Job, alloc.WorkerIP)
			continue
		}
		unsafe = append(unsafe, fmt.Sprintf("%s@%s", alloc.Job, alloc.WorkerIP))
	}
	if len(unsafe) == 0 {
		return nil
	}
	return fmt.Errorf("gc: refusing to remove job trees for allocations still applied (run kive deploy to stop them first, or pass --force): %s",
		strings.Join(unsafe, ", "))
}