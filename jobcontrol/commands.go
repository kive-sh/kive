// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package jobcontrol

import (
	"context"
	"fmt"

	"kive/bucket"
	"kive/data"
	"kive/healthcheck"
	"kive/hooks"
	"kive/rollout"
	"kive/store"
)

const jobControlEvent = "job_control"

var (
	resolveControlOrder         = rollout.ResolveOrder
	maxConcurrentRestartsForJob = data.GetMaxConcurrentRestarts
	runControlHookOnWorkers     = hooks.RunHookOnWorkers
)

// runJobControlHooks executes manifest job_control commands when registered; otherwise false.
func runJobControlHooks(
	ctx context.Context,
	tx store.Tx,
	rt *bucket.Runtime,
	job string,
	target Target,
	healthCheck bool,
	selected []string,
) (handled bool, err error) {
	commands, err := data.GetHooks(tx, job, jobControlEvent)
	if err != nil {
		return false, &JobRunError{Job: job, Target: target, Err: err}
	}
	if len(commands) == 0 {
		return false, nil
	}

	if len(selected) == 0 {
		return true, nil
	}

	resolved, err := resolveControlOrder(tx, job, selected)
	if err != nil {
		return false, &JobRunError{Job: job, Target: target, Err: err}
	}
	batchSize, err := maxConcurrentRestartsForJob(tx, job)
	if err != nil {
		return false, &JobRunError{Job: job, Target: target, Err: err}
	}
	if batchSize, err = capToMaxConcurrentSyncsFn(batchSize); err != nil {
		return false, &JobRunError{Job: job, Target: target, Err: err}
	}

	extraEnv := []string{fmt.Sprintf("TARGET=%s", target)}
	baseCtx := hooks.BatchContext{
		Phase:        jobControlEvent,
		RolloutOrder: resolved.FullOrder,
		OrderSource:  resolved.Source,
	}

	// All commands for a batch finish before the next batch, matching deploy.
	batches := hooks.SplitWorkerBatches(resolved.Ordered, batchSize)
	for i, batch := range batches {
		if err := ctx.Err(); err != nil {
			return true, &JobRunError{Job: job, Target: target, Err: err}
		}
		batchCtx := baseCtx
		batchCtx.Job = job
		batchCtx.BatchIndex = i
		batchCtx.BatchCount = len(batches)
		batchCtx.BatchAllocation = batch
		env := append(append([]string(nil), extraEnv...), hooks.BatchEnv(batchCtx)...)
		for _, command := range commands {
			if err := runControlHookOnWorkers(
				ctx, tx, rt, job, command, jobControlEvent, batch, len(batch), true, env, nil,
			); err != nil {
				return true, &JobRunError{Job: job, Target: target, Err: err}
			}
		}
	}

	if healthCheck {
		if err := postControlHealthCheck(ctx, tx, rt, true, job, true, healthcheck.CheckOptions{}); err != nil {
			return true, &JobRunError{Job: job, Target: target, Err: err}
		}
	}

	return true, nil
}
