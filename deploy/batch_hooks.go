// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"context"

	"kive/bucket"
	"kive/data"
	"kive/hooks"
	"kive/store"
)

const (
	deployPhaseNew    = "new"
	deployPhaseUpdate = "update"
	deployPhaseStop   = "stop"
)

// runAllocationHook runs one hook command. Tests replace it because a successful
// wasm hook module is not available to the deploy package tests.
var runAllocationHook = hooks.RunHookOnWorkers

func executeAllocationEventHooks(
	ctx context.Context,
	tx store.Tx,
	rt *bucket.Runtime,
	job, event string,
	workerIPs []string,
	batchCtx hooks.BatchContext,
) error {
	if len(workerIPs) == 0 {
		return nil
	}
	commands, err := data.GetHooks(tx, job, event)
	if err != nil {
		return err
	}
	if len(commands) == 0 {
		return nil
	}

	batchCtx.Job = job
	extraEnv := hooks.BatchEnv(batchCtx)

	for _, command := range commands {
		if err := runAllocationHook(
			ctx, tx, rt, job, command, event, workerIPs, len(workerIPs), true, extraEnv, nil,
		); err != nil {
			return err
		}
	}
	return nil
}

func executeAfterAllocationStarted(
	ctx context.Context,
	tx store.Tx,
	rt *bucket.Runtime,
	job string,
	workerIPs []string,
	batchCtx hooks.BatchContext,
) error {
	return executeAllocationEventHooks(ctx, tx, rt, job, "after_allocation_started", workerIPs, batchCtx)
}

func executeAfterAllocationRestarted(
	ctx context.Context,
	tx store.Tx,
	rt *bucket.Runtime,
	job string,
	workerIPs []string,
	batchCtx hooks.BatchContext,
) error {
	return executeAllocationEventHooks(ctx, tx, rt, job, "after_allocation_restarted", workerIPs, batchCtx)
}

func executeAfterAllocationStopped(
	ctx context.Context,
	tx store.Tx,
	rt *bucket.Runtime,
	job string,
	workerIPs []string,
	batchCtx hooks.BatchContext,
) error {
	return executeAllocationEventHooks(ctx, tx, rt, job, "after_allocation_stopped", workerIPs, batchCtx)
}
