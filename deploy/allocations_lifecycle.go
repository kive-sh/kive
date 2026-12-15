// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"context"

	"kive/bucket"
	"kive/data"
	"kive/store"
)

func handleUpdatedAllocationsWithPolicy(ctx context.Context, tx store.Tx, rt *bucket.Runtime, bucketID, job string, opts Options) error {
	updatedAllocations, err := allocationsNeedingRestart(tx, job, opts.Force)
	if err != nil {
		return err
	}
	if len(updatedAllocations) == 0 {
		return nil
	}

	policy, err := data.GetRestartPolicy(tx, job)
	if err = injected(err); err != nil {
		return err
	}
	restartGlobs, err := data.GetRestartGlobs(tx, job)
	if err = injected(err); err != nil {
		return err
	}
	reloadGlobs, err := data.GetReloadGlobs(tx, job)
	if err = injected(err); err != nil {
		return err
	}

	byAction := map[string][]string{
		rolloutActionRestart: nil,
		rolloutActionReload:  nil,
	}
	var aclWorkers []string

	for _, workerIP := range updatedAllocations {
		hashChanged, versionOnly, err := allocationRolloutReason(tx, job, workerIP, opts.Force)
		if err = injected(err); err != nil {
			return err
		}
		action, err := resolveWorkerLifecycleAction(tx, job, workerIP, opts, policy, restartGlobs, reloadGlobs, hashChanged, versionOnly)
		if err = injected(err); err != nil {
			return err
		}
		if action == rolloutActionSync {
			if hashChanged || versionOnly || opts.Force {
				allocID, err := data.GetAllocationID(tx, workerIP, job)
				if err != nil {
					return err
				}
				manifests, err := data.GetAllocationFileManifests(tx, allocID)
				if err != nil {
					return err
				}
				changed := data.DiffFileManifests(manifests.Applied, manifests.Pending)
				if onlyACLEnvChanged(changed) {
					aclWorkers = append(aclWorkers, workerIP)
				}
			}
			continue
		}
		byAction[action] = append(byAction[action], workerIP)
	}

	for _, action := range []string{rolloutActionRestart, rolloutActionReload} {
		if err := ctx.Err(); err != nil {
			return err
		}
		workers := byAction[action]
		if len(workers) == 0 {
			continue
		}
		lifecycleFn := func(workerIP string) error {
			env, err := allocationVersionEnv(tx, job, workerIP)
			if err = injected(err); err != nil {
				return err
			}
			return runRolloutCommand(ctx, rt, bucketID, workerIP, job, action, env)
		}
		rsyncFn := func(workerIP string) error {
			return syncWorkerFiles(ctx, rt, bucketID, workerIP, []string{job}, true)
		}
		if err := injected(rolloutRestartBatches(ctx, tx, rt, bucketID, job, workers, opts.Force, lifecycleFn, rsyncFn)); err != nil {
			return err
		}
	}
	if len(aclWorkers) > 0 {
		if err := runMetricsACLForWorkers(ctx, rt, bucketID, job, aclWorkers); err != nil {
			return err
		}
	}
	return nil
}

func allocationRolloutReason(tx store.Tx, job, workerIP string, force bool) (hashChanged, versionOnly bool, err error) {
	allocID, err := data.GetAllocationID(tx, workerIP, job)
	if err != nil {
		return false, false, err
	}
	current, previous, ok, err := data.GetAllocationHash(tx, allocID)
	if err != nil {
		return false, false, err
	}
	if ok && previous != "" && current != previous {
		return true, false, nil
	}
	needsVersion, err := data.AllocationNeedsVersionRollout(tx, job, workerIP)
	if err != nil {
		return false, false, err
	}
	if needsVersion {
		return false, true, nil
	}
	if force {
		return false, false, nil
	}
	return false, false, nil
}

func resolveWorkerLifecycleAction(
	tx store.Tx,
	job, workerIP string,
	opts Options,
	policy string,
	restartGlobs, reloadGlobs []string,
	hashChanged, versionOnly bool,
) (string, error) {
	action, _, _, err := resolveAllocationLifecycle(tx, job, workerIP, opts, policy, restartGlobs, reloadGlobs, hashChanged, versionOnly)
	return action, err
}
