// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package gc

import (
	"context"
	"log"

	"kive/bucket"
	"kive/data"
	"kive/store"
	"kive/worker"
)

var (
	loadWorkerCatalogFn = data.LoadWorkerCatalog
	removeJobTreeFn     = worker.RemoveJobTreeContext
	removeJobTreeDeadFn = worker.RemoveJobTreeOrAssumeDeadContext
)

func purgeRemovedAllocationWorkerData(
	ctx context.Context,
	rt *bucket.Runtime,
	tx store.Tx,
	bucketID string,
	allocs []removedAllocation,
) error {
	catalog, err := loadWorkerCatalogFn(tx)
	if err != nil {
		return err
	}

	for _, alloc := range allocs {
		if err := ctx.Err(); err != nil {
			return err
		}
		path := bucket.WorkerJobPath(bucketID, alloc.Job)
		if catalog.Contains(alloc.WorkerIP) {
			log.Printf("gc: removing worker job tree worker=%s job=%s path=%s", alloc.WorkerIP, alloc.Job, path)
			if err := removeJobTreeFn(ctx, rt, bucketID, alloc.WorkerIP, alloc.Job); err != nil {
				return err
			}
			log.Printf("gc: removed worker job tree worker=%s job=%s path=%s", alloc.WorkerIP, alloc.Job, path)
			continue
		}
		log.Printf("gc: removing worker job tree worker=%s job=%s path=%s (off-catalog)", alloc.WorkerIP, alloc.Job, path)
		if err := removeJobTreeDeadFn(ctx, rt, bucketID, alloc.WorkerIP, alloc.Job); err != nil {
			return err
		}
		log.Printf("gc: removed worker job tree worker=%s job=%s path=%s", alloc.WorkerIP, alloc.Job, path)
	}
	return nil
}
