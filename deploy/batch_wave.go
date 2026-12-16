// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"context"
	"fmt"
	"log"

	"kive/bucket"
	"kive/data"
	"kive/healthcheck"
	"kive/store"
)

const envUpgradeResume = "KIVE_UPGRADE_RESUME=1"

// batchVersionSnap carries frozen CURRENT/NEW for a rolling batch.
type batchVersionSnap map[string]data.AllocationVersions

func allocationVersionEnvSnap(cat *catalogSession, snap batchVersionSnap, job, workerIP string, resume bool) ([]string, error) {
	versions, ok := snap[workerIP]
	if !ok {
		return allocationVersionEnv(cat.Tx(), job, workerIP)
	}
	env := []string{
		fmt.Sprintf("CURRENT_VERSION=%s", versions.AppliedVersion),
		fmt.Sprintf("NEW_VERSION=%s", versions.Version),
	}
	if resume {
		env = append(env, envUpgradeResume)
	}
	return env, nil
}

func writeBatchIntent(tx store.Tx, job, phase, state string, batch []string, snap batchVersionSnap) error {
	intent := data.DeployBatchIntent{
		Job:            job,
		Phase:          phase,
		Workers:        append([]string(nil), batch...),
		State:          state,
		WorkerVersions: map[string]data.AllocationVersions(snap),
	}
	if len(batch) == 1 && len(snap) == 1 {
		if v, ok := snap[batch[0]]; ok {
			intent.CurrentVersion = v.AppliedVersion
			intent.NewVersion = v.Version
		}
	}
	return data.SetDeployBatchIntent(tx, intent)
}

// commitBatchIntent writes intent state and commits the catalog when durable.
func commitBatchIntent(ctx context.Context, cat *catalogSession, job, phase, state string, batch []string, snap batchVersionSnap) error {
	if cat == nil {
		return nil
	}
	if err := writeBatchIntent(cat.Tx(), job, phase, state, batch, snap); err != nil {
		return err
	}
	return cat.commitRenew(ctx)
}

// resumeUpgradeResume reports whether we are finishing lifecycle after a crash (hooks state).
func resumeUpgradeResume(cat *catalogSession, job string, batch []string) bool {
	if cat == nil || !cat.durable {
		return false
	}
	intent, ok, err := data.GetDeployBatchIntent(cat.Tx())
	if err != nil || !ok {
		return false
	}
	if intent.State != data.DeployIntentStateHooks {
		return false
	}
	if intent.Job != job || len(intent.Workers) != len(batch) {
		return false
	}
	for i := range batch {
		if intent.Workers[i] != batch[i] {
			return false
		}
	}
	return true
}

// durableBatchParams groups worker mutations between intent commits.
type durableBatchParams struct {
	Job   string
	Phase string
	Batch []string
	// Rsync runs after intent state=open is committed.
	Rsync func() error
	// Lifecycle runs after intent state=hooks is committed (make start/restart, hook scripts).
	Lifecycle func(snap batchVersionSnap, resume bool) error
}

func runDurableBatch(ctx context.Context, cat *catalogSession, params durableBatchParams) error {
	batch := params.Batch
	if len(batch) == 0 {
		return nil
	}
	snap, err := data.SnapshotAllocationVersionsForWorkers(cat.Tx(), params.Job, batch)
	if err != nil {
		return err
	}
	versionSnap := batchVersionSnap(snap)

	resume := resumeUpgradeResume(cat, params.Job, batch)
	if resume {
		intent, ok, err := data.GetDeployBatchIntent(cat.Tx())
		if err != nil {
			return err
		}
		if ok && len(intent.WorkerVersions) > 0 {
			versionSnap = batchVersionSnap(intent.WorkerVersions)
		}
	} else {
		if err := commitBatchIntent(ctx, cat, params.Job, params.Phase, data.DeployIntentStateOpen, batch, versionSnap); err != nil {
			return err
		}
	}

	if params.Rsync != nil {
		if err := injected(params.Rsync()); err != nil {
			return err
		}
	}

	if !resume {
		if err := commitBatchIntent(ctx, cat, params.Job, params.Phase, data.DeployIntentStateHooks, batch, versionSnap); err != nil {
			return err
		}
	}

	if params.Lifecycle != nil {
		if err := injected(params.Lifecycle(versionSnap, resume)); err != nil {
			return err
		}
	}

	if err := promoteAllocationWorkers(cat.Tx(), params.Job, batch); err != nil {
		return err
	}
	if err := data.ClearDeployBatchIntent(cat.Tx()); err != nil {
		return err
	}
	if err := cat.commitRenew(ctx); err != nil {
		return err
	}
	return nil
}

// promoteThenHealthDurable promotes after lifecycle with durable commits, then health-checks.
func promoteThenHealthDurable(
	ctx context.Context,
	cat *catalogSession,
	rt *bucket.Runtime,
	job, phase string,
	batch []string,
	rsync func() error,
	lifecycle func(snap batchVersionSnap, resume bool) error,
) error {
	params := durableBatchParams{
		Job: job, Phase: phase, Batch: batch,
		Rsync: rsync, Lifecycle: lifecycle,
	}
	if cat == nil || !cat.durable {
		if rsync != nil {
			if err := injected(rsync()); err != nil {
				return err
			}
		}
		if lifecycle != nil {
			if err := injected(lifecycle(nil, false)); err != nil {
				return err
			}
		}
		return promoteThenHealthLegacy(ctx, cat.Tx(), rt, job, batch)
	}
	if err := runDurableBatch(ctx, cat, params); err != nil {
		return err
	}
	if err := injected(healthcheck.DeployHealthCheck(deployCancelCtx(ctx), cat.Tx(), rt, true, job, true)); err != nil {
		if markErr := markHealthFailed(cat.Tx(), job, batch); markErr != nil {
			return fmt.Errorf("%v; mark health_failed: %w", err, markErr)
		}
		_ = cat.commitRenew(ctx)
		return err
	}
	return nil
}

func promoteThenHealthLegacy(ctx context.Context, tx store.Tx, rt *bucket.Runtime, job string, batch []string) error {
	if err := promoteAllocationWorkers(tx, job, batch); err != nil {
		return err
	}
	if err := injected(healthcheck.DeployHealthCheck(deployCancelCtx(ctx), tx, rt, true, job, true)); err != nil {
		if markErr := markHealthFailed(tx, job, batch); markErr != nil {
			return fmt.Errorf("%v; mark health_failed: %w", err, markErr)
		}
		return err
	}
	return nil
}

// resumePendingBatchIntent logs and returns intent metadata for the caller to finish the batch.
func resumePendingBatchIntent(cat *catalogSession) (data.DeployBatchIntent, bool, error) {
	if cat == nil || !cat.durable {
		return data.DeployBatchIntent{}, false, nil
	}
	intent, ok, err := data.GetDeployBatchIntent(cat.Tx())
	if err != nil || !ok {
		return data.DeployBatchIntent{}, false, err
	}
	log.Printf("deploy: resuming batch for job %q phase %q state %q", intent.Job, intent.Phase, intent.State)
	return intent, true, nil
}