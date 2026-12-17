// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"context"
	"fmt"

	"kive/bucket"
	"kive/data"
	"kive/hooks"
	"kive/store"
)

// deploymentRestartParallelism is max_concurrent_restarts. The catalog helper
// never returns a value below 1; tests replace this to exercise the floor.
var deploymentRestartParallelism = data.GetMaxConcurrentRestarts

func effectiveBatchSize(requested, total, hardCap int) int {
	n := total
	if requested >= 1 {
		n = requested
		if n > total {
			n = total
		}
	}
	if hardCap >= 1 && n > hardCap {
		n = hardCap
	}
	return n
}

// rolloutLifecycleFn runs makefile lifecycle for one worker with optional frozen version env.
type rolloutLifecycleFn func(workerIP string, env []string) error

func rolloutStartBatches(
	ctx context.Context,
	cat *catalogSession,
	rt *bucket.Runtime,
	bucketID, job string,
	candidates []string,
	force bool,
	lifecycleFn rolloutLifecycleFn,
	rsyncFn func(workerIP string) error,
) error {
	tx := cat.Tx()
	if len(candidates) == 0 {
		return nil
	}

	active, err := activeWorkers(candidates, tx, job)
	if err != nil {
		return err
	}
	if len(active) == 0 {
		return nil
	}

	resolved, err := ResolveRolloutOrder(tx, job, active)
	if err = injected(err); err != nil {
		return err
	}

	parallelism, err := data.GetMaxConcurrentStarts(tx, job)
	if err = injected(err); err != nil {
		return err
	}
	hardCap, err := maxConcurrentSyncs()
	if err = injected(err); err != nil {
		return err
	}
	batchSize := effectiveBatchSize(parallelism, len(resolved.Ordered), hardCap)
	totalBatches := hooks.BatchCount(len(resolved.Ordered), batchSize)

	for i := 0; i < len(resolved.Ordered); i += batchSize {
		end := i + batchSize
		if end > len(resolved.Ordered) {
			end = len(resolved.Ordered)
		}
		batch := resolved.Ordered[i:end]
		batchCtx := hooks.BatchContext{
			Job:             job,
			Phase:           deployPhaseNew,
			BatchIndex:      i / batchSize,
			BatchCount:      totalBatches,
			BatchAllocation: append([]string(nil), batch...),
			RolloutOrder:    resolved.FullOrder,
			OrderSource:     resolved.Source,
		}

		if err := runRolloutBatch(ctx, cat, rt, job, deployPhaseNew, batch, force, batchCtx,
			rsyncFn,
			func(snap batchVersionSnap, resume bool) error {
				if err := runParallelWorkers(ctx, batch, len(batch), func(workerIP string) error {
					env, err := allocationVersionEnvSnap(cat, snap, job, workerIP, resume)
					if err != nil {
						return err
					}
					return lifecycleFn(workerIP, env)
				}); err != nil {
					return err
				}
				return injected(executeAfterAllocationStarted(ctx, cat.Tx(), rt, job, batch, batchCtx))
			},
		); err != nil {
			return err
		}
	}

	return nil
}

func rolloutRestartBatches(
	ctx context.Context,
	cat *catalogSession,
	rt *bucket.Runtime,
	bucketID, job string,
	candidates []string,
	force bool,
	lifecycleFn rolloutLifecycleFn,
	rsyncFn func(workerIP string) error,
) error {
	tx := cat.Tx()
	if len(candidates) == 0 {
		return nil
	}

	active, err := activeWorkers(candidates, tx, job)
	if err != nil {
		return err
	}
	if len(active) == 0 {
		return nil
	}

	resolved, err := ResolveRolloutOrder(tx, job, active)
	if err = injected(err); err != nil {
		return err
	}

	parallelism, err := deploymentRestartParallelism(tx, job)
	if err != nil {
		return err
	}
	if parallelism < 1 {
		parallelism = 1
	}
	hardCap, err := maxConcurrentSyncs()
	if err = injected(err); err != nil {
		return err
	}
	parallelism = effectiveBatchSize(parallelism, len(resolved.Ordered), hardCap)
	totalBatches := hooks.BatchCount(len(resolved.Ordered), parallelism)

	for i := 0; i < len(resolved.Ordered); i += parallelism {
		end := i + parallelism
		if end > len(resolved.Ordered) {
			end = len(resolved.Ordered)
		}
		batch := resolved.Ordered[i:end]
		batchCtx := hooks.BatchContext{
			Job:             job,
			Phase:           deployPhaseUpdate,
			BatchIndex:      i / parallelism,
			BatchCount:      totalBatches,
			BatchAllocation: append([]string(nil), batch...),
			RolloutOrder:    resolved.FullOrder,
			OrderSource:     resolved.Source,
		}

		if err := runRolloutBatch(ctx, cat, rt, job, deployPhaseUpdate, batch, force, batchCtx,
			rsyncFn,
			func(snap batchVersionSnap, resume bool) error {
				if err := runParallelWorkers(ctx, batch, len(batch), func(workerIP string) error {
					env, err := allocationVersionEnvSnap(cat, snap, job, workerIP, resume)
					if err != nil {
						return err
					}
					return lifecycleFn(workerIP, env)
				}); err != nil {
					return err
				}
				return executeAfterAllocationRestarted(ctx, cat.Tx(), rt, job, batch, batchCtx)
			},
		); err != nil {
			return fmt.Errorf("restart updated allocations: %w", err)
		}
	}

	return nil
}

func runRolloutBatch(
	ctx context.Context,
	cat *catalogSession,
	rt *bucket.Runtime,
	job, phase string,
	batch []string,
	force bool,
	batchCtx hooks.BatchContext,
	rsyncFn func(workerIP string) error,
	lifecycle func(snap batchVersionSnap, resume bool) error,
) error {
	_ = batchCtx
	if err := preBatchHealthCheck(ctx, cat.Tx(), rt, job, force); err != nil {
		return err
	}
	rsyncBatch := func() error {
		return runParallelWorkers(ctx, batch, len(batch), rsyncFn)
	}
	return promoteThenHealthDurable(ctx, cat, rt, job, phase, batch, rsyncBatch, lifecycle)
}

// rolloutSyncBatches rsyncs sync-action workers (restart_policy never, hooks-only,
// ACL-only, or --force) without Makefile lifecycle, then promotes each batch.
// aclWorkers get make metrics-acl after rsync and before promote.
func rolloutSyncBatches(
	ctx context.Context,
	cat *catalogSession,
	rt *bucket.Runtime,
	bucketID, job string,
	candidates []string,
	aclWorkers map[string]struct{},
	force bool,
	rsyncFn func(workerIP string) error,
) error {
	tx := cat.Tx()
	if len(candidates) == 0 {
		return nil
	}

	active, err := activeWorkers(candidates, tx, job)
	if err != nil {
		return err
	}
	if len(active) == 0 {
		return nil
	}

	resolved, err := ResolveRolloutOrder(tx, job, active)
	if err = injected(err); err != nil {
		return err
	}

	parallelism, err := deploymentRestartParallelism(tx, job)
	if err != nil {
		return err
	}
	if parallelism < 1 {
		parallelism = 1
	}
	hardCap, err := maxConcurrentSyncs()
	if err = injected(err); err != nil {
		return err
	}
	parallelism = effectiveBatchSize(parallelism, len(resolved.Ordered), hardCap)

	for i := 0; i < len(resolved.Ordered); i += parallelism {
		end := i + parallelism
		if end > len(resolved.Ordered) {
			end = len(resolved.Ordered)
		}
		batch := resolved.Ordered[i:end]

		if err := preBatchHealthCheck(ctx, cat.Tx(), rt, job, force); err != nil {
			return err
		}
		rsyncBatch := func() error {
			return runParallelWorkers(ctx, batch, len(batch), func(workerIP string) error {
				if err := rsyncFn(workerIP); err != nil {
					return err
				}
				if _, ok := aclWorkers[workerIP]; ok {
					if err := runMetricsACLCommand(ctx, rt, bucketID, job, workerIP); err != nil {
						return err
					}
				}
				return nil
			})
		}
		if err := promoteThenHealthDurable(ctx, cat, rt, job, deployPhaseUpdate, batch, rsyncBatch, nil); err != nil {
			return err
		}
	}

	return nil
}

// JobNeedsRollout reports whether the job still needs a deploy wave: new workers,
// staged content or versions not yet promoted, or missing hash rows on active
// allocations. Disabled pairs are excluded from content/version rollout checks so
// a disable-only deploy can stop them in reconcile without re-promoting hashes.
// Successful reconcile stop clears applied_hash on disabled allocations; re-enable
// then uses GetNewAllocations. Reconcile stop for disabled allocations runs at the
// start of every deploy even when this returns false.
func JobNeedsRollout(tx store.Tx, job string) (bool, error) {
	workers, err := data.GetActiveAllocations(tx, job)
	if err != nil {
		return false, err
	}
	for _, workerIP := range workers {
		allocID, err := data.GetAllocationID(tx, workerIP, job)
		if err != nil {
			return false, err
		}
		_, _, _, ok, err := tx.GetAllocationHash(allocID)
		if err != nil {
			return false, err
		}
		if !ok {
			return true, nil
		}
	}

	newAllocations, err := data.GetNewAllocations(tx, job)
	if err != nil {
		return false, err
	}
	if len(newAllocations) > 0 {
		return true, nil
	}
	updatedAllocations, err := data.GetUpdatedAllocations(tx, job)
	if err = injected(err); err != nil {
		return false, err
	}
	if len(updatedAllocations) > 0 {
		return true, nil
	}

	versionPending, err := data.GetVersionPendingAllocations(tx, job)
	if err = injected(err); err != nil {
		return false, err
	}
	return len(versionPending) > 0, nil
}