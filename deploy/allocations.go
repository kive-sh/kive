// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"context"
	"fmt"
	"log"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/hooks"
	"kive/rollout"
	"kive/store"
	"kive/utils"
)

func handleNewAllocations(ctx context.Context, cat *catalogSession, rt *bucket.Runtime, bucketID, job string, force bool) error {
	tx := cat.Tx()
	newAllocations, err := data.GetNewAllocations(tx, job)
	if err != nil {
		return err
	}
	if len(newAllocations) == 0 {
		return nil
	}
	// Existing nodes still have the previous transport allow-list. A spare
	// cannot join until that list includes it, and restarting those nodes
	// first would drop the cluster below quorum.
	if err := publishMembershipACLs(ctx, tx, rt, bucketID, job, force); err != nil {
		return err
	}

	lifecycleFn := func(workerIP string, env []string) error {
		if len(env) == 0 {
			var err error
			env, err = allocationVersionEnv(tx, job, workerIP)
			if err != nil {
				return err
			}
		}
		return runRolloutCommand(ctx, rt, bucketID, workerIP, job, rolloutActionStart, env)
	}
	rsyncFn := func(workerIP string) error {
		return syncWorkerFiles(ctx, rt, bucketID, workerIP, []string{job}, true)
	}

	if err := rolloutStartBatches(ctx, cat, rt, bucketID, job, newAllocations, force, lifecycleFn, rsyncFn); err != nil {
		return fmt.Errorf("start new allocations: %w", err)
	}
	return nil
}

func publishMembershipACLs(ctx context.Context, tx store.Tx, rt *bucket.Runtime, bucketID, job string, force bool) error {
	updated, err := allocationsNeedingRestart(tx, job, force)
	if err != nil {
		return err
	}
	// A peer job keeps its own firewall. New members of this job cannot join
	// until that firewall lists them, and the peer is often skipped until
	// after this job's health check has already failed.
	peers, err := clusterPeerJobs(tx, job)
	if err != nil {
		return err
	}
	if err := applyMembershipACLs(ctx, rt, bucketID, job, updated); err != nil {
		return err
	}
	for _, peer := range peers {
		existing, err := deployedAllocations(tx, peer)
		if err != nil {
			return err
		}
		if err := applyMembershipACLs(ctx, rt, bucketID, peer, existing); err != nil {
			return err
		}
	}
	return nil
}

func applyMembershipACLs(ctx context.Context, rt *bucket.Runtime, bucketID, job string, workers []string) error {
	if len(workers) == 0 {
		return nil
	}
	staged := path.Join(bucket.GetTempWorkerPath(workers[0]), "jobs", job)
	matches, err := filepath.Glob(path.Join(staged, "*-acl.env"))
	if err != nil {
		return err
	}
	if len(matches) == 0 {
		return nil
	}
	return runMetricsACLForWorkers(ctx, rt, bucketID, job, workers)
}

// runMetricsACLForWorkers rsyncs the job tree, then reapplies nftables metrics-acl on each worker.
func runMetricsACLForWorkers(ctx context.Context, rt *bucket.Runtime, bucketID, job string, workers []string) error {
	if len(workers) == 0 {
		return nil
	}
	for _, workerIP := range workers {
		if err := injected(syncWorkerFiles(ctx, rt, bucketID, workerIP, []string{job}, true)); err != nil {
			return err
		}
		if err := runMetricsACLCommand(ctx, rt, bucketID, job, workerIP); err != nil {
			return err
		}
	}
	return nil
}

func runMetricsACLCommand(ctx context.Context, rt *bucket.Runtime, bucketID, job, workerIP string) error {
	cmd := "make -C " + bucket.WorkerJobPath(bucketID, job) + " metrics-acl"
	return runWorkerCommand(ctx, rt, workerIP, bucket.CommandContext{
		Job:    job,
		Phase:  "rollout",
		Action: "metrics-acl",
		Cmd:    cmd,
	}, []string{cmd}, nil)
}

// clusterPeerJobs returns other jobs that share a cluster() list with job.
func clusterPeerJobs(tx store.Tx, job string) ([]string, error) {
	names, err := data.GetJobs(tx)
	if err != nil {
		return nil, err
	}
	lists := make(map[string][]string, len(names))
	for _, name := range names {
		raw, err := readKV("vars/bucket/job/"+name, "cluster")
		if err != nil {
			return nil, err
		}
		list := splitCSV(raw)
		if len(list) == 0 {
			list = []string{name}
		}
		lists[name] = list
	}
	seen := map[string]struct{}{}
	var peers []string
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || name == job {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		if _, ok := lists[name]; !ok {
			return
		}
		seen[name] = struct{}{}
		peers = append(peers, name)
	}
	for _, name := range lists[job] {
		add(name)
	}
	for _, name := range names {
		for _, member := range lists[name] {
			if member == job {
				add(name)
			}
		}
	}
	sort.Strings(peers)
	return peers, nil
}

func deployedAllocations(tx store.Tx, job string) ([]string, error) {
	current, err := data.GetNonRemovedAllocations(tx, job)
	if err != nil {
		return nil, err
	}
	fresh, err := data.GetNewAllocations(tx, job)
	if err != nil {
		return nil, err
	}
	return utils.Difference(current, fresh), nil
}

func handleUpdatedAllocations(ctx context.Context, cat *catalogSession, rt *bucket.Runtime, bucketID, job string, opts Options) error {
	tx := cat.Tx()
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

	restartWorkers := make([]string, 0)
	reloadWorkers := make([]string, 0)
	syncWorkers := make([]string, 0)
	aclSyncWorkers := make(map[string]struct{})

	for _, workerIP := range updatedAllocations {
		allocID, err := data.GetAllocationID(tx, workerIP, job)
		if err != nil {
			return err
		}

		current, previous, ok, err := data.GetAllocationHash(tx, allocID)
		if err != nil {
			return err
		}
		hashChanged := ok && previous != "" && previous != current

		needsVersion, err := data.AllocationNeedsVersionRollout(tx, job, workerIP)
		if err != nil {
			return err
		}
		versionOnly := needsVersion && !hashChanged

		manifests, err := data.GetAllocationFileManifests(tx, allocID)
		if err != nil {
			return err
		}

		changed := data.DiffFileManifests(manifests.Applied, manifests.Pending)
		action, _ := resolveUpdateAction(
			policy, restartGlobs, reloadGlobs,
			manifests.Applied, manifests.Pending,
			hashChanged, versionOnly,
		)
		if action == rolloutActionSync {
			syncWorkers = append(syncWorkers, workerIP)
			if onlyACLEnvChanged(changed) {
				aclSyncWorkers[workerIP] = struct{}{}
			}
			continue
		}
		if action == rolloutActionRestart {
			restartWorkers = append(restartWorkers, workerIP)
		} else {
			reloadWorkers = append(reloadWorkers, workerIP)
		}
	}

	if len(reloadWorkers) > 0 {
		reloadCmd := runnerCommand(bucketID, rolloutActionReload, job)
		lifecycleFn := func(workerIP string, env []string) error {
			if len(env) == 0 {
				var err error
				env, err = allocationVersionEnv(tx, job, workerIP)
				if err = injected(err); err != nil {
					return err
				}
			}
			return runWorkerCommand(ctx, rt, workerIP, runnerCmdCtx(job, "rollout", rolloutActionReload, bucketID), []string{reloadCmd}, env)
		}
		rsyncFn := func(workerIP string) error {
			return syncWorkerFiles(ctx, rt, bucketID, workerIP, []string{job}, true)
		}
		if err := rolloutRestartBatches(ctx, cat, rt, bucketID, job, reloadWorkers, opts.Force, lifecycleFn, rsyncFn); err != nil {
			return err
		}
	}

	if len(restartWorkers) > 0 {
		lifecycleFn := func(workerIP string, env []string) error {
			if len(env) == 0 {
				var err error
				env, err = allocationVersionEnv(tx, job, workerIP)
				if err != nil {
					return err
				}
			}
			return runRolloutCommand(ctx, rt, bucketID, workerIP, job, rolloutActionRestart, env)
		}
		rsyncFn := func(workerIP string) error {
			return syncWorkerFiles(ctx, rt, bucketID, workerIP, []string{job}, true)
		}
		if err := rolloutRestartBatches(ctx, cat, rt, bucketID, job, restartWorkers, opts.Force, lifecycleFn, rsyncFn); err != nil {
			return err
		}
	}

	if len(syncWorkers) > 0 {
		rsyncFn := func(workerIP string) error {
			return syncWorkerFiles(ctx, rt, bucketID, workerIP, []string{job}, true)
		}
		if err := rolloutSyncBatches(ctx, cat, rt, bucketID, job, syncWorkers, aclSyncWorkers, opts.Force, rsyncFn); err != nil {
			return err
		}
	}

	return nil
}

func activeWorkers(workers []string, tx store.Tx, job string) ([]string, error) {
	active := make([]string, 0, len(workers))
	for _, workerIP := range workers {
		ok, err := data.IsAllocationActive(tx, workerIP, job)
		if err != nil {
			return nil, err
		}
		if ok {
			active = append(active, workerIP)
		}
	}
	return active, nil
}

func allocationsNeedingRestart(tx store.Tx, job string, force bool) ([]string, error) {
	newAllocations, err := data.GetNewAllocations(tx, job)
	if err != nil {
		return nil, err
	}

	if !force {
		updated, err := data.GetUpdatedAllocations(tx, job)
		if err = injected(err); err != nil {
			return nil, err
		}
		versionPending, err := data.GetVersionPendingAllocations(tx, job)
		if err = injected(err); err != nil {
			return nil, err
		}
		candidates := utils.Unique(append(updated, versionPending...))
		return utils.Difference(candidates, newAllocations), nil
	}
	active, err := data.GetActiveAllocations(tx, job)
	if err = injected(err); err != nil {
		return nil, err
	}
	return utils.Difference(active, newAllocations), nil
}

func handleStoppedAllocations(ctx context.Context, cat *catalogSession, rt *bucket.Runtime, bucketID string, jobs []string) error {
	tx := cat.Tx()
	jobFilter := make(map[string]struct{}, len(jobs))
	for _, job := range jobs {
		jobFilter[job] = struct{}{}
	}

	stopped, err := data.ListStoppedAllocations(tx)
	if err != nil {
		return err
	}

	grouped := make(map[string][]stoppedReconcileItem)
	for _, alloc := range stopped {
		if _, ok := jobFilter[alloc.Job]; !ok {
			continue
		}
		grouped[alloc.Job] = append(grouped[alloc.Job], stoppedReconcileItem{
			alloc:      alloc,
			assumeDead: false,
		})
	}

	for job, items := range grouped {
		if err := injected(reconcileStoppedAllocationsForJob(ctx, cat, rt, bucketID, job, items, Options{})); err != nil {
			return err
		}
	}
	return nil
}

type stoppedReconcileItem struct {
	alloc      data.StoppedAllocation
	assumeDead bool
}

func reconcileStoppedAllocationsForJob(
	ctx context.Context,
	cat *catalogSession,
	rt *bucket.Runtime,
	bucketID, job string,
	items []stoppedReconcileItem,
	opts Options,
) error {
	stopItems := make([]stoppedReconcileItem, 0, len(items))
	stopIPs := make([]string, 0, len(items))

	for _, item := range items {
		// Disabled allocations are stopped on every deploy, even when never
		// promoted (empty applied_hash). Removed allocations still require a
		// prior promote so we do not stop workers that never received the job.
		if item.alloc.Disabled {
			stopItems = append(stopItems, item)
			stopIPs = append(stopIPs, item.alloc.WorkerIP)
			continue
		}
		wasDeployed, err := allocationWasDeployed(cat.Tx(), item.alloc.WorkerIP, job)
		if err != nil {
			return err
		}
		if wasDeployed {
			stopItems = append(stopItems, item)
			stopIPs = append(stopIPs, item.alloc.WorkerIP)
			continue
		}
		if err := reconcileSkippedStopAllocation(cat.Tx(), rt, item.alloc); err != nil {
			return fmt.Errorf("worker %s job %s: %w", item.alloc.WorkerIP, job, err)
		}
	}

	if len(stopItems) == 0 {
		return nil
	}

	resolved, err := rollout.ResolveOrder(cat.Tx(), job, stopIPs)
	if err = injected(err); err != nil {
		return err
	}

	batchSize, err := stopReconcileBatchSize(cat.Tx(), job, len(stopIPs))
	if err = injected(err); err != nil {
		return err
	}

	itemByIP := make(map[string]stoppedReconcileItem, len(stopItems))
	for _, item := range stopItems {
		itemByIP[item.alloc.WorkerIP] = item
	}

	stopCmd := runnerCommand(bucketID, "stop", job)
	batches := hooks.SplitWorkerBatches(resolved.Ordered, batchSize)
	for batchIndex, batch := range batches {
		for _, workerIP := range batch {
			if itemByIP[workerIP].alloc.Disabled {
				log.Printf("deploy: stop disabled allocation %s on %s", job, workerIP)
			}
		}

		if err := injected(preBatchHealthCheck(ctx, cat.Tx(), rt, job, opts.Force)); err != nil {
			return err
		}

		stopFn := func(workerIP string) error {
			item := itemByIP[workerIP]
			stopCtx := runnerCmdCtx(job, "reconcile", "stop", bucketID)
			if item.assumeDead {
				runWorkerCommandOrAssumeDead(ctx, rt, workerIP, stopCtx, []string{stopCmd}, nil)
			} else if err := runWorkerCommand(ctx, rt, workerIP, stopCtx, []string{stopCmd}, nil); err != nil {
				return err
			}
			if item.assumeDead {
				return nil
			}
			return syncWorkerFiles(ctx, rt, bucketID, workerIP, []string{job}, true)
		}
		if err := injected(runParallelWorkers(ctx, batch, len(batch), stopFn)); err != nil {
			return fmt.Errorf("worker batch job %s: %w", job, err)
		}

		batchCtx := hooks.BatchContext{
			Job:             job,
			Phase:           deployPhaseStop,
			BatchIndex:      batchIndex,
			BatchCount:      len(batches),
			BatchAllocation: append([]string(nil), batch...),
			RolloutOrder:    resolved.FullOrder,
			OrderSource:     resolved.Source,
		}
		if err := executeAfterAllocationStopped(ctx, cat.Tx(), rt, job, batch, batchCtx); err != nil {
			return fmt.Errorf("after_allocation_stopped job %s: %w", job, err)
		}

		promoteIPs := make([]string, 0, len(batch))
		for _, workerIP := range batch {
			if !itemByIP[workerIP].alloc.Disabled {
				promoteIPs = append(promoteIPs, workerIP)
			}
		}
		if err := injected(promoteThenHealthDurable(ctx, cat, rt, job, deployPhaseStop, promoteIPs, nil, nil)); err != nil {
			return err
		}
	}

	for _, item := range stopItems {
		if item.alloc.Removed {
			if err := removeJobDeployArtifactsFromWorker(
				ctx, rt, bucketID, item.alloc.WorkerIP, job, item.assumeDead,
			); err != nil {
				return err
			}
		}
		allocID, err := data.GetAllocationID(cat.Tx(), item.alloc.WorkerIP, job)
		if err = injected(err); err != nil {
			return err
		}
		if item.alloc.Removed {
			if err := injected(data.RemoveAllocationHash(cat.Tx(), allocID)); err != nil {
				return err
			}
			continue
		}
		if item.alloc.Disabled {
			if err := injected(data.ClearAllocationLiveState(cat.Tx(), allocID)); err != nil {
				return err
			}
		}
	}

	return nil
}

// stopReconcileBatchSize chooses stop concurrency for reconcile.
// Off-catalog jobs stop all workers in one parallel batch (still hard-capped).
// Catalog jobs honor max_concurrent_stops (0 = all stop targets at once, hard-capped).
func stopReconcileBatchSize(tx store.Tx, job string, stopCount int) (int, error) {
	if stopCount < 1 {
		return 1, nil
	}
	hardCap, err := maxConcurrentSyncs()
	if err = injected(err); err != nil {
		return 0, err
	}
	inCatalog, err := data.JobInCatalog(tx, job)
	if err = injected(err); err != nil {
		return 0, err
	}
	if !inCatalog {
		return effectiveBatchSize(0, stopCount, hardCap), nil
	}
	parallelism, err := data.GetMaxConcurrentStops(tx, job)
	if err != nil {
		return 0, err
	}
	return effectiveBatchSize(parallelism, stopCount, hardCap), nil
}

func reconcileSkippedStopAllocation(
	tx store.Tx,
	rt *bucket.Runtime,
	alloc data.StoppedAllocation,
) error {
	if alloc.Removed || alloc.Disabled {
		if rt != nil {
			_ = rt.LogEvent(alloc.WorkerIP, "reconcile_skip_stop", map[string]string{
				"job":      alloc.Job,
				"reason":   "not_deployed",
				"removed":  fmt.Sprintf("%t", alloc.Removed),
				"disabled": fmt.Sprintf("%t", alloc.Disabled),
			})
		}
	}

	if alloc.Removed {
		allocID, err := data.GetAllocationID(tx, alloc.WorkerIP, alloc.Job)
		if err != nil {
			return err
		}
		if err := data.RemoveAllocationHash(tx, allocID); err != nil {
			return err
		}
	}

	return nil
}

func reconcileStoppedAllocation(
	ctx context.Context,
	tx store.Tx,
	rt *bucket.Runtime,
	bucketID string,
	alloc data.StoppedAllocation,
	assumeDead bool,
) error {
	return reconcileStoppedAllocationsForJob(ctx, catalogForTx(tx), rt, bucketID, alloc.Job, []stoppedReconcileItem{{
		alloc:      alloc,
		assumeDead: assumeDead,
	}}, Options{})
}

func reconcileRemovedAndDisabledAllocations(
	ctx context.Context,
	cat *catalogSession,
	rt *bucket.Runtime,
	bucketID string,
	jobsFilter []string,
	opts Options,
) error {
	tx := cat.Tx()
	currentWorkers, err := data.LoadWorkerCatalog(tx)
	if err != nil {
		return err
	}

	stopped, err := data.ListStoppedAllocations(tx)
	if err != nil {
		return err
	}

	offCatalogWorkers := make(map[string]struct{})
	grouped := make(map[string][]stoppedReconcileItem)
	filteredStopped := make([]data.StoppedAllocation, 0, len(stopped))

	for _, alloc := range stopped {
		if !jobInFilter(alloc.Job, jobsFilter) {
			continue
		}
		filteredStopped = append(filteredStopped, alloc)

		wasRunning, err := allocationWasDeployed(tx, alloc.WorkerIP, alloc.Job)
		if err = injected(err); err != nil {
			return err
		}

		assumeDead := data.StoppedAllocationAssumeDead(alloc, currentWorkers)
		grouped[alloc.Job] = append(grouped[alloc.Job], stoppedReconcileItem{
			alloc:      alloc,
			assumeDead: assumeDead,
		})

		if alloc.Removed && !currentWorkers.Contains(alloc.WorkerIP) && wasRunning {
			offCatalogWorkers[alloc.WorkerIP] = struct{}{}
		}
	}

	for job, items := range grouped {
		if err := reconcileStoppedAllocationsForJob(ctx, cat, rt, bucketID, job, items, opts); err != nil {
			return err
		}
	}

	for workerIP := range offCatalogWorkers {
		if err := injected(removeWorkerBucketFromWorker(ctx, rt, bucketID, workerIP)); err != nil {
			return err
		}
	}

	return purgeHookKVForInactiveJobs(cat.Tx(), filteredStopped)
}

func allocationWasDeployed(tx store.Tx, workerIP, job string) (bool, error) {
	allocID, err := data.GetAllocationID(tx, workerIP, job)
	if err != nil {
		return false, err
	}
	appliedHash, err := data.GetAllocationAppliedHash(tx, allocID)
	if err != nil {
		return false, err
	}
	return appliedHash != "", nil
}

func countActiveAllocations(tx store.Tx, job string) (int, error) {
	workers, err := data.GetActiveAllocations(tx, job)
	if err != nil {
		return 0, err
	}
	return len(workers), nil
}
