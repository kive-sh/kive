// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

// Package gc removes stale database rows after builds and manual cleanup.
package gc

import (
	"context"
	"log"

	"kive/bucket"
	"kive/data"
	"kive/kv"
	"kive/logs"
	"kive/store"
)

var (
	openBucketStoreFn      = data.OpenBucketStore
	pruneRunLogsFn         = logs.PruneRunLogsFromConfig
	requireKVStoreFn       = kv.RequireStore
	pruneHistoryForRunFn   = pruneHistoryForBucket
	checkReleaseStampFn    = data.CheckReleaseStamp
	kvInitializeFn         = kv.Initialize
	listRemovedAllocsFn    = listRemovedAllocations
	getBucketIDFn          = data.GetBucketID
	setupRuntimeFn         = bucket.SetupRuntime
	purgeWorkerDataFn      = purgeRemovedAllocationWorkerData
	purgeRefsFn            = purgeRemovedAllocationReferences
	purgeAllocsFn          = purgeRemovedAllocations
	beginBucketTxFn        = func(db store.DB, ctx context.Context) (store.Tx, error) { return db.Begin(ctx) }
	commitBucketTxFn       = func(tx store.Tx) error { return tx.Commit() }
	kvRetainDaysFn         = bucket.KVRetainDaysFromConfig
	purgeStaleKVVersionsFn = func(s *kv.Store, tx store.Tx, days int) error { return s.PurgeStaleVersions(tx, days) }
)

// Options configures a GC run.
type Options struct {
	RetainDays         int
	SourceRevisionPins []string
	Force              bool
}

// Execute purges removed allocations and stale key_value history.
// retainDays controls how long deleted KV rows are kept (0 = purge eligible rows immediately).
func Execute(retainDays int) error {
	return ExecuteOptions(context.Background(), Options{RetainDays: retainDays})
}

// ExecuteContext purges stale state and cancels active worker cleanup.
func ExecuteContext(ctx context.Context, retainDays int) error {
	return ExecuteOptions(ctx, Options{RetainDays: retainDays})
}

// ExecuteOptions runs GC with full options (including optional source-revision pins from server peers).
func ExecuteOptions(ctx context.Context, opts Options) error {
	retainDays := opts.RetainDays
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := bucket.RequireRelease(); err != nil {
		return err
	}
	db, err := openBucketStoreFn(true)
	if err != nil {
		return err
	}
	defer func() {
		_ = db.Close()
	}()

	tx, err := beginBucketTxFn(db, ctx)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if err := checkReleaseStampFn(tx); err != nil {
		return err
	}

	if err := kvInitializeFn(tx); err != nil {
		return err
	}

	removedAllocs, err := listRemovedAllocsFn(tx)
	if err != nil {
		return err
	}

	if err := checkRemovedAllocationsStopped(tx, removedAllocs, opts.Force); err != nil {
		return err
	}

	log.Printf("gc: starting retain_days=%d removed_allocations=%d force=%t", retainDays, len(removedAllocs), opts.Force)

	bucketID, err := getBucketIDFn(tx)
	if err != nil {
		return err
	}

	rt, err := setupRuntimeFn(bucketID, bucket.RunContextFrom(ctx, "gc", 0))
	if err != nil {
		return err
	}
	defer func() {
		_ = rt.Stop()
	}()

	if removed, err := pruneRunLogsFn(); err != nil {
		log.Printf("gc: prune run logs: %v", err)
	} else {
		log.Printf("gc: pruned run logs removed=%d", removed)
	}

	if len(removedAllocs) > 0 {
		if err := purgeWorkerDataFn(ctx, rt, tx, bucketID, removedAllocs); err != nil {
			return err
		}
		log.Printf("gc: worker job trees cleaned allocations=%d", len(removedAllocs))
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	store, err := requireKVStoreFn()
	if err != nil {
		return err
	}

	if len(removedAllocs) > 0 {
		if err := purgeRefsFn(tx, store, removedAllocs); err != nil {
			return err
		}
		log.Printf("gc: purged allocation references allocations=%d", len(removedAllocs))
	}

	if err := purgeAllocsFn(tx); err != nil {
		return err
	}
	log.Printf("gc: deleted removed allocations")

	if err := ctx.Err(); err != nil {
		return err
	}
	if err := purgeStaleKVVersionsFn(store, tx, retainDays); err != nil {
		return err
	}
	log.Printf("gc: purged stale kv versions retain_days=%d", retainDays)

	if err := ctx.Err(); err != nil {
		return err
	}

	if err := pruneHistoryForRunFn(tx, HistoryOptions{SourceRevisionPins: opts.SourceRevisionPins}); err != nil {
		log.Printf("gc: history: %v", err)
		return err
	}

	if err := commitBucketTxFn(tx); err != nil {
		return err
	}
	log.Printf("gc: completed")
	return nil
}

// Collect runs GC using kv_retain_days from workspace/bucket.conf (default 7).
func Collect() error {
	retainDays, err := kvRetainDaysFn()
	if err != nil {
		return err
	}
	return Execute(retainDays)
}
