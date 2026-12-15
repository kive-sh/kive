// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"context"

	"kive/bucket"
	"kive/data"
	"kive/hooks"
	"kive/rollout"
	"kive/store"
)

func executePreHooks(ctx context.Context, tx store.Tx, rt *bucket.Runtime, jobs []string) error {
	for _, job := range jobs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := executePreHooksForJob(ctx, tx, rt, job); err != nil {
			return err
		}
	}
	return nil
}

type hookExtraEnvCtxKey struct{}

func contextWithHookExtraEnv(ctx context.Context, env []string) context.Context {
	return context.WithValue(ctx, hookExtraEnvCtxKey{}, env)
}

func hookExtraEnvFromContext(ctx context.Context) []string {
	env, _ := ctx.Value(hookExtraEnvCtxKey{}).([]string)
	return env
}

func executePreHooksForJob(ctx context.Context, tx store.Tx, rt *bucket.Runtime, job string) error {
	commands, err := data.GetHooks(tx, job, "pre_deploy")
	if err != nil {
		return &JobError{Job: job, Err: err}
	}
	if len(commands) == 0 {
		return nil
	}

	workerIPs, err := data.GetNonRemovedAllocations(tx, job)
	if err = injected(err); err != nil {
		return &JobError{Job: job, Err: err}
	}
	resolved, err := rollout.ResolveOrder(tx, job, workerIPs)
	if err = injected(err); err != nil {
		return &JobError{Job: job, Err: err}
	}
	batchSize, err := data.GetMaxConcurrentRestarts(tx, job)
	if err = injected(err); err != nil {
		return &JobError{Job: job, Err: err}
	}
	baseCtx := hooks.BatchContext{
		Phase:        "pre_deploy",
		RolloutOrder: resolved.FullOrder,
		OrderSource:  resolved.Source,
	}

	for _, command := range commands {
		if err := hooks.RunHookInBatches(
			ctx, tx, rt, job, command, "pre_deploy", resolved.Ordered, batchSize, baseCtx, true, hookExtraEnvFromContext(ctx), nil,
		); err != nil {
			return &PreDeployError{Job: job, Err: err}
		}
	}
	return nil
}

// runPostHookBatches runs one post_deploy hook. Tests replace it because a
// successful hook module is not available under deploy/.
var runPostHookBatches = hooks.RunHookInBatches

func executePostHooks(ctx context.Context, tx store.Tx, rt *bucket.Runtime, job string) error {
	commands, err := data.GetHooks(tx, job, "post_deploy")
	if err != nil {
		return &JobError{Job: job, Err: err}
	}
	if len(commands) == 0 {
		return nil
	}

	workerIPs, err := data.GetNonRemovedAllocations(tx, job)
	if err = injected(err); err != nil {
		return &JobError{Job: job, Err: err}
	}
	resolved, err := rollout.ResolveOrder(tx, job, workerIPs)
	if err = injected(err); err != nil {
		return &JobError{Job: job, Err: err}
	}
	batchSize, err := data.GetMaxConcurrentRestarts(tx, job)
	if err = injected(err); err != nil {
		return &JobError{Job: job, Err: err}
	}
	baseCtx := hooks.BatchContext{
		Phase:        "post_deploy",
		RolloutOrder: resolved.FullOrder,
		OrderSource:  resolved.Source,
	}

	for _, command := range commands {
		if err := runPostHookBatches(
			ctx, tx, rt, job, command, "post_deploy", resolved.Ordered, batchSize, baseCtx, true, nil, nil,
		); err != nil {
			return &PostDeployError{Job: job, Err: err}
		}
	}
	return nil
}
