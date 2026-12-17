// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package jobcontrol

import (
	"context"
	"fmt"
	"sync"

	"kive/bucket"
	"kive/data"
	"kive/deploy"
	"kive/healthcheck"
	"kive/store"
	"kive/worker"
)

var (
	postControlHealthCheck           = healthcheck.HealthCheckWithOptions
	maxConcurrentRestartsForRunnerFn = data.GetMaxConcurrentRestarts
	capToMaxConcurrentSyncsFn        = deploy.CapToMaxConcurrentSyncs
)

func runnerCommand(bucketID string, target Target, job string) string {
	return fmt.Sprintf(
		"python3 %s/bin/runner.py %s %s --jobs %s",
		bucket.WorkerBucketPath(bucketID), bucketID, target, job,
	)
}

// runRunnerTarget runs the default runner.py target on the given workers in parallel batches.
func runRunnerTarget(
	ctx context.Context,
	tx store.Tx,
	rt *bucket.Runtime,
	bucketID, job string,
	target Target,
	healthCheck bool,
	selected []string,
) error {
	if len(selected) == 0 {
		return nil
	}

	parallelBatchCount, err := maxConcurrentRestartsForRunnerFn(tx, job)
	if err != nil {
		return &JobRunError{Job: job, Target: target, Err: err}
	}
	parallelBatchCount, err = capToMaxConcurrentSyncsFn(parallelBatchCount)
	if err != nil {
		return &JobRunError{Job: job, Target: target, Err: err}
	}

	command := runnerCommand(bucketID, target, job)
	workerCount := len(selected)

	for i := 0; i < workerCount; i += parallelBatchCount {
		if err := ctx.Err(); err != nil {
			return &JobRunError{Job: job, Target: target, Err: err}
		}
		end := i + parallelBatchCount
		if end > workerCount {
			end = workerCount
		}
		batch := selected[i:end]

		if target == TargetStart || target == TargetRestart {
			for _, workerIP := range batch {
				if err := deploy.RestoreMemorySecrets(ctx, rt, bucketID, workerIP, job); err != nil {
					return &JobRunError{Job: job, Target: target, Err: err}
				}
			}
		}

		if err := runWorkerBatch(ctx, rt, job, target, batch, command); err != nil {
			return &JobRunError{Job: job, Target: target, Failures: err}
		}

		if healthCheck {
			if err := postControlHealthCheck(ctx, tx, rt, true, job, true, healthcheck.CheckOptions{}); err != nil {
				return &JobRunError{Job: job, Target: target, Err: err}
			}
		}
	}

	return nil
}

func filterWorkers(workers, workerFilter []string) []string {
	if len(workerFilter) == 0 {
		out := make([]string, len(workers))
		copy(out, workers)
		return out
	}
	selected := make([]string, 0, len(workers))
	for _, workerIP := range workers {
		if workerSelected(workerIP, workerFilter) {
			selected = append(selected, workerIP)
		}
	}
	return selected
}

func runWorkerBatch(ctx context.Context, rt *bucket.Runtime, job string, target Target, workerIPs []string, command string) []WorkerFailure {
	var (
		wg       sync.WaitGroup
		failures []WorkerFailure
		mu       sync.Mutex
	)

	cmdCtx := bucket.CommandContext{
		Job:    job,
		Phase:  "job_control",
		Action: string(target),
		Cmd:    command,
	}

	for _, workerIP := range workerIPs {
		if err := ctx.Err(); err != nil {
			mu.Lock()
			failures = append(failures, WorkerFailure{WorkerIP: workerIP, Err: err})
			mu.Unlock()
			continue
		}
		wg.Add(1)
		go func(ip string) {
			defer wg.Done()
			if err := worker.ExecuteCommand(ctx, rt, ip, cmdCtx, []string{command}, nil); err != nil {
				mu.Lock()
				failures = append(failures, WorkerFailure{WorkerIP: ip, Err: err})
				mu.Unlock()
			}
		}(workerIP)
	}

	wg.Wait()
	return failures
}
