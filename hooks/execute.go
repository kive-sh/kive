// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

// Package hooks runs wasip1 manifest hooks on the CLI host across worker allocations.
package hooks

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"sync"

	"kive/bucket"
	"kive/data"
	"kive/kv"
	"kive/rollout"
	"kive/store"
	"kive/utils"
)

var (
	hookOpenBucketStore          = data.OpenBucketStore
	hookBeginStoreTx             = func(db store.DB, ctx context.Context) (store.Tx, error) { return db.Begin(ctx) }
	hookCheckRelease             = data.CheckReleaseStamp
	hookSetupRuntime             = bucket.SetupRuntime
	hookMkdirTemp                = os.MkdirAll
	hookPersistKV                = kv.PersistToSessionTransaction
	hookCommitStoreTx            = func(tx store.Tx) error { return tx.Commit() }
	hookPrepareWorkspaces        = prepareWorkerWorkspaces
	hookGetNonRemovedAllocations = data.GetNonRemovedAllocations
	hookGetHooks                 = data.GetHooks
	hookKVInitialize             = kv.Initialize
	hookResolveOrder             = rollout.ResolveOrder
	hookGetMaxConcurrentRestarts = data.GetMaxConcurrentRestarts
	hookIsAllocationDisabled     = data.IsAllocationDisabled
	hookGetAllocationID          = data.GetAllocationID
	hookGetBucketID              = data.GetBucketID
	hookRunHookInBatches         = RunHookInBatches
)

// RunHook runs hookName for jobName on all non-removed allocations for event.
func RunHook(
	ctx context.Context,
	tx store.Tx,
	rt *bucket.Runtime,
	jobName, hookName, event string,
	concurrency int,
	verbose bool,
	extraEnv []string,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	workerIPs, err := hookGetNonRemovedAllocations(tx, jobName)
	if err != nil {
		return err
	}
	return RunHookOnWorkers(ctx, tx, rt, jobName, hookName, event, workerIPs, concurrency, verbose, extraEnv, nil)
}

// RunHookOnWorkers runs hookName on the given worker IPs for event.
// scriptArgs are positional arguments for the hook script (CLI hooks only; pass nil otherwise).
func RunHookOnWorkers(
	ctx context.Context,
	tx store.Tx,
	rt *bucket.Runtime,
	jobName, hookName, event string,
	workerIPs []string,
	concurrency int,
	verbose bool,
	extraEnv []string,
	scriptArgs []string,
) error {
	allowedHooks, err := hookGetHooks(tx, jobName, event)
	if err != nil {
		return err
	}
	if !hookAllowed(allowedHooks, hookName) {
		return &NotFoundError{Job: jobName, Hook: hookName, Event: event}
	}

	if len(workerIPs) == 0 {
		return nil
	}
	workerIPs = utils.Unique(workerIPs)

	if err := validateHostRuntime(jobName, hookName); err != nil {
		return err
	}

	logHookPreparing(jobName, len(workerIPs), verbose)
	if err := hookPrepareWorkspaces(tx, jobName, workerIPs, event, hookName); err != nil {
		return err
	}

	if concurrency < 1 {
		concurrency = 1
	}

	return runHookOnWorkers(ctx, tx, rt, jobName, hookName, event, workerIPs, concurrency, verbose, extraEnv, scriptArgs)
}

func runHookOnWorkers(
	ctx context.Context,
	tx store.Tx,
	rt *bucket.Runtime,
	jobName, hookName, event string,
	workerIPs []string,
	concurrency int,
	verbose bool,
	extraEnv []string,
	scriptArgs []string,
) error {
	type allocation struct {
		id              string
		workerIP        string
		disabled        int
		allocationIndex string
		versionEnv      []string
	}

	allocations := make([]allocation, 0, len(workerIPs))
	for _, workerIP := range workerIPs {
		disabled, err := hookIsAllocationDisabled(tx, workerIP, jobName)
		if err != nil {
			return err
		}
		allocID, err := hookGetAllocationID(tx, workerIP, jobName)
		if err != nil {
			return err
		}
		allocationIndex, err := allocationIndexForHook(tx, jobName, workerIP)
		if err != nil {
			return err
		}
		versionEnv, err := allocationVersionEnvForHook(tx, jobName, workerIP)
		if err != nil {
			return err
		}
		allocations = append(allocations, allocation{
			id:              allocID,
			workerIP:        workerIP,
			disabled:        disabled,
			allocationIndex: allocationIndex,
			versionEnv:      versionEnv,
		})
	}

	var (
		waitGroup sync.WaitGroup
		failures  []WorkerFailure
		failureMu sync.Mutex
		semaphore = make(chan struct{}, concurrency)
	)

	for _, alloc := range allocations {
		if ctx.Err() != nil {
			break
		}

		waitGroup.Add(1)
		select {
		case <-ctx.Done():
			waitGroup.Done()
			continue
		case semaphore <- struct{}{}:
		}

		go func(alloc allocation) {
			defer waitGroup.Done()
			defer func() { <-semaphore }()

			workerEnv := append(append([]string(nil), extraEnv...), alloc.versionEnv...)

			err := runHookOnWorker(
				ctx,
				rt,
				alloc.id,
				jobName,
				alloc.workerIP,
				alloc.allocationIndex,
				alloc.disabled,
				hookName,
				event,
				verbose,
				workerEnv,
				scriptArgs,
			)
			if err != nil {
				failureMu.Lock()
				failures = append(failures, WorkerFailure{WorkerIP: alloc.workerIP, Err: err})
				failureMu.Unlock()
			}
		}(alloc)
	}

	waitGroup.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return newRunError(jobName, hookName, failures)
}

// Execute is the CLI entry point: open DB, start the in-process hook runtime, and run the command.
// When jobName is empty, hookName runs on every job that registers it for the event.
// scriptArgs are passed as positional argv to the hook script (cli event only).
func Execute(hookName, jobName, event string, verbose bool, extraEnv, scriptArgs []string) error {
	return ExecuteContext(context.Background(), hookName, jobName, event, verbose, extraEnv, scriptArgs)
}

// ExecuteContext is like Execute but honors ctx cancellation between batches and workers.
func ExecuteContext(ctx context.Context, hookName, jobName, event string, verbose bool, extraEnv, scriptArgs []string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := bucket.RequireRelease(); err != nil {
		return err
	}

	db, err := hookOpenBucketStore(true)
	if err != nil {
		return err
	}
	defer func() {
		_ = db.Close()
	}()

	tx, err := hookBeginStoreTx(db, ctx)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if err := hookCheckRelease(tx); err != nil {
		return err
	}

	if err := hookKVInitialize(tx); err != nil {
		return err
	}

	jobs, err := resolveJobsForHook(tx, jobName, hookName, event)
	if err != nil {
		return err
	}
	if jobName == "" && len(jobs) == 0 {
		return nil
	}

	cancelServer := StartRuntimeAPI(tx)
	defer cancelServer()

	bucketID, err := hookGetBucketID(tx)
	if err != nil {
		return err
	}

	rt, err := hookSetupRuntime(bucketID, bucket.RunContextFrom(ctx, "hooks", 0))
	if err != nil {
		return err
	}
	defer func() {
		_ = rt.Stop()
	}()

	if err := hookMkdirTemp(bucket.TempLocation, 0o755); err != nil {
		return err
	}
	defer bucket.PruneTempDir()

	var batchOpts []BatchOption
	if len(scriptArgs) > 0 {
		batchOpts = append(batchOpts, WithScriptArgs(scriptArgs))
	}

	var runErrors []error
	for _, job := range jobs {
		if err := ctx.Err(); err != nil {
			runErrors = append(runErrors, err)
			break
		}
		if len(jobs) > 1 {
			log.Printf("hooks: %s", job)
		}
		workerIPs, err := hookGetNonRemovedAllocations(tx, job)
		if err != nil {
			runErrors = append(runErrors, fmt.Errorf("job %s: %w", job, err))
			continue
		}
		resolved, err := hookResolveOrder(tx, job, workerIPs)
		if err != nil {
			runErrors = append(runErrors, fmt.Errorf("job %s: %w", job, err))
			continue
		}
		batchSize, err := hookGetMaxConcurrentRestarts(tx, job)
		if err != nil {
			runErrors = append(runErrors, fmt.Errorf("job %s: %w", job, err))
			continue
		}
		baseCtx := BatchContext{
			Phase:        event,
			RolloutOrder: resolved.FullOrder,
			OrderSource:  resolved.Source,
		}
		if err := hookRunHookInBatches(
			ctx, tx, rt, job, hookName, event,
			resolved.Ordered, batchSize, baseCtx, verbose, extraEnv, nil,
			batchOpts...,
		); err != nil {
			if jobName == "" {
				var notFound *NotFoundError
				if errors.As(err, &notFound) {
					continue
				}
			}
			runErrors = append(runErrors, fmt.Errorf("job %s: %w", job, err))
		}
	}

	// Stop the runtime before touching tx outside the gate. Handlers share this transaction.
	cancelServer()
	if err := hookPersistKV(tx); err != nil {
		return err
	}

	if err := hookCommitStoreTx(tx); err != nil {
		return bucket.DatabaseError(err)
	}

	return errors.Join(runErrors...)
}

func resolveJobsForHook(tx store.Tx, jobName, hookName, event string) ([]string, error) {
	if jobName != "" {
		allowed, err := data.GetHooks(tx, jobName, event)
		if err != nil {
			return nil, err
		}
		if !hookAllowed(allowed, hookName) {
			return nil, &NotFoundError{Job: jobName, Hook: hookName, Event: event}
		}
		return []string{jobName}, nil
	}

	return data.GetJobsWithHook(tx, hookName, event)
}
