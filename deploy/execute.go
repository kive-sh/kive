// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

// Package deploy pushes job artifacts to worker nodes via the bucket container.
//
// Pipeline: worker setup (tools + host profile) → commit generation bump → prepare worker metadata
// → plan hash refresh (all deployable jobs) → pre_deploy → refresh again (secrets written by
// pre_deploy land in this deploy's rendered files and pending hash) → reconcile (per-batch health/stop/rsync/
// hooks) → per deployment_seq rollout (per-batch rsync/lifecycle/health with durable catalog commits)
// → final worker metadata rsync → post_deploy.
//
// Soft cancel (Ctrl+C / Activity Cancel) only aborts while waiting on a health-check
// gate. Rsync, lifecycle, hooks, final worker metadata sync, and post_deploy ignore
// soft cancel; a second interrupt force-quits. Each rolling batch commits intent rows and
// promotions before post-batch health; SIGKILL cannot roll back committed promotes, generation,
// or hook KV. CURRENT_VERSION in hooks is the last committed applied_version (frozen in intent
// rows across crashes). Handled errors commit partial progress. Early returns before the first
// generation commit roll back so kive.db is unchanged. Never roll back promotes after workers
// have been mutated. The generation bump is reverted only on handled unclean runs; worker.json
// stamps a clean fleet generation only when every job deployed or skipped.
package deploy

import (
	"context"
	_ "embed"
	"errors"
	"log"
	"os"
	"time"

	"kive/bucket"
	"kive/certs"
	"kive/data"
	"kive/hooks"
	"kive/kv"
	"kive/store"
)

// vacuumAfterDeploy reclaims free pages after a committed deploy. Tests replace
// it because VACUUM cannot be failed once this process holds the only connection.
var vacuumAfterDeploy = data.VacuumStore

// refreshPlanHashesForJob, persistDeployKV, and executePostHooksFn are the
// production functions. Tests replace them to run cancel and persist-error
// branches that the work context and a healthy KV session never produce.
var (
	refreshPlanHashesForJob = refreshPlanHashesForJobPlan
	persistDeployKV         = persistHookKV
	executePostHooksFn      = executePostHooks
)

//go:embed runner.py
var runnerPy []byte

//go:embed worker.py
var workerPy []byte

// BumpGeneration increments the bucket generation in its own committed transaction.
func BumpGeneration(db store.DB) error {
	if db == nil {
		return bucket.DatabaseError(errors.New("database is nil"))
	}
	tx, err := db.Begin(context.Background())
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	generation, err := data.GetBucketGeneration(tx)
	if err != nil {
		return err
	}
	if err := data.SetBucketGeneration(tx, generation+1); err != nil {
		return err
	}
	return tx.Commit()
}

func bumpGenerationForDeploy(tx store.Tx, rt *bucket.Runtime, bumped *bool, previous *int) error {
	if *bumped {
		return nil
	}
	generation, err := data.GetBucketGeneration(tx)
	if err != nil {
		return err
	}
	*previous = generation
	if err := data.SetBucketGeneration(tx, generation+1); err != nil {
		return err
	}
	if rt != nil {
		rt.SetGeneration(generation + 1)
	}
	*bumped = true
	return nil
}

func revertGenerationForDeploy(tx store.Tx, rt *bucket.Runtime, previous int, bumped bool) error {
	if !bumped {
		return nil
	}
	if err := data.SetBucketGeneration(tx, previous); err != nil {
		return err
	}
	if rt != nil {
		rt.SetGeneration(previous)
	}
	return nil
}

// Execute deploys jobs to all workers, optionally filtered by job name.
// When opts.Force is true, jobs already promoted on all allocations are staged and
// restarted anyway, and pre-batch health gates are skipped (post-batch health still applies).
// Soft cancel (SIGINT/SIGTERM) only aborts while waiting on health-check gates;
// a second interrupt force-quits.
func Execute(jobsFilter []string, opts Options) error {
	ctx, stop := withDeployContext()
	defer stop()
	return execute(ctx, jobsFilter, opts)
}

// ExecuteContext is like Execute but soft-cancels when ctx is done (e.g. serve
// run cancel). Soft cancel only aborts while waiting on health-check gates.
func ExecuteContext(ctx context.Context, jobsFilter []string, opts Options) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return execute(ctx, jobsFilter, opts)
}

func execute(ctx context.Context, jobsFilter []string, opts Options) error {
	if !data.CatalogReady() {
		return bucket.ErrNotInitialized
	}
	if err := bucket.RequireRelease(); err != nil {
		return err
	}
	ctx = withDeployWorkContext(ctx)
	db, err := data.OpenBucketStoreForDeploy(true)
	if err != nil {
		return err
	}
	defer func() {
		_ = db.Close()
	}()

	if err := os.RemoveAll(bucket.TempLocation); err != nil {
		return bucket.UnexpectedError(err)
	}
	defer func() {
		_ = os.RemoveAll(bucket.TempLocation)
	}()

	tx, err := db.Begin(ctx)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	cat := newCatalogSession(db, tx, true)
	defer func() {
		if cat.Tx() != nil {
			_ = cat.Tx().Rollback()
		}
	}()
	if err := data.CheckReleaseStamp(cat.Tx()); err != nil {
		return err
	}
	if err := data.EnsureServerTables(cat.Tx()); err != nil {
		return err
	}

	if err := kv.Initialize(cat.Tx()); err != nil {
		return err
	}
	if _, resumed, err := resumePendingBatchIntent(cat); err != nil {
		return err
	} else if resumed {
		log.Println("deploy: continuing after committed batch intent from a prior crashed run")
	}

	bucketID, err := data.GetBucketID(cat.Tx())
	if err != nil {
		return err
	}

	workers, err := data.GetWorkers(cat.Tx(), nil)
	if err != nil {
		return err
	}

	generation, err := data.GetBucketGeneration(cat.Tx())
	if err != nil {
		return err
	}

	rt, err := setupDeployRuntime(bucketID, bucket.RunContextFrom(ctx, "deploy", generation))
	if err != nil {
		return err
	}
	cancel := hooks.StartRuntimeAPI(cat.Tx())
	runStarted := time.Now()
	exitCode := 0
	defer func() {
		cancel()
		if rt != nil {
			_ = rt.LogRunEnd(exitCode, time.Since(runStarted), nil)
			_ = rt.Stop()
		}
	}()
	if rt != nil {
		if err := rt.LogRunBegin(nil); err != nil {
			return err
		}
	}

	jobsFilter = normalizeJobFilter(jobsFilter)

	if err := setupDeployWorkers(ctx, rt, workers); err != nil {
		exitCode = 1
		return err
	}

	if err := finishPendingPromotedBatchHealth(ctx, cat, rt); err != nil {
		exitCode = 1
		return err
	}

	deployableJobs, err := listDeployableJobs(cat.Tx(), jobsFilter)
	if err = injected(err); err != nil {
		return err
	}

	var (
		deployFailures     []error
		generationBumped   bool
		generationPrevious int
		abortDeploy        bool
		jobOutcomes        = make(map[string]data.DeployHistoryJob, len(deployableJobs))
		prepareFailed      = make(map[string]bool, len(deployableJobs))
	)

	if err := bumpGenerationForDeploy(cat.Tx(), rt, &generationBumped, &generationPrevious); err != nil {
		return err
	}
	if err := cat.commitRenew(ctx); err != nil {
		return err
	}
	if err := prepareWorkersFiles(cat.Tx(), workers); err != nil {
		return err
	}

	if err := checkHostRequirements(ctx, rt, cat.Tx(), deployableJobs); err != nil {
		exitCode = 1
		return err
	}

	for _, job := range deployableJobs {
		if err := injected(refreshPlanHashesForJob(cat.Tx(), job)); err != nil {
			if isCancelled(err) {
				abortDeploy = true
				break
			}
			prepareFailed[job] = true
			jobErr := &JobError{Job: job, Err: err}
			deployFailures = append(deployFailures, jobErr)
			recordJobOutcome(cat.Tx(), jobOutcomes, job, data.DeployHistoryOutcomeFailed, jobErr.Error())
		}
	}
	if !abortDeploy && len(jobsFilter) > 0 {
		expanded, added, expandErr := expandUpgradeAfter(cat.Tx(), jobsFilter, deployableJobs)
		if expandErr != nil {
			if isCancelled(expandErr) {
				abortDeploy = true
			} else {
				deployFailures = append(deployFailures, expandErr)
				abortDeploy = true
			}
		} else if len(added) > 0 {
			for _, job := range added {
				log.Printf("deploy: adding %q because a selected job upgrades after it and it still needs a rollout", job)
			}
			deployableJobs = expanded
		}
	}

	if !abortDeploy {
		for _, job := range deployableJobs {
			if err := executePreHooksForJob(ctx, cat.Tx(), rt, job); err != nil {
				deployFailures = append(deployFailures, err)
				if isPreDeployError(err) || isCancelled(err) {
					abortDeploy = true
					break
				}
			}
			if err := pauseHookRuntimePersist(&cancel, cat, ctx, job); err != nil {
				deployFailures = append(deployFailures, err)
				abortDeploy = true
				break
			}
			// pre_deploy can stage new secrets. Render again so this deploy's
			// files and pending hash include them before JobNeedsRollout.
			if !prepareFailed[job] {
				if err := injected(refreshPlanHashesForJob(cat.Tx(), job)); err != nil {
					if isCancelled(err) {
						abortDeploy = true
						break
					}
					jobErr := &JobError{Job: job, Err: err}
					deployFailures = append(deployFailures, jobErr)
					recordJobOutcome(cat.Tx(), jobOutcomes, job, data.DeployHistoryOutcomeFailed, jobErr.Error())
					abortDeploy = true
					break
				}
			}
		}
	}

	if !abortDeploy {
		if err := reconcileRemovedAndDisabledAllocations(ctx, cat, rt, bucketID, jobsFilter, opts); err != nil {
			deployFailures = append(deployFailures, err)
			// Never return here: reconcile may have already stopped workers / promoted
			// hash rows in this tx. Commit below so kive.db matches worker-side work.
			abortDeploy = true
		}
	}

	rolloutOrder := deployableJobs
	if !abortDeploy {
		ordered, orderErr := orderForRollout(cat.Tx(), deployableJobs)
		if orderErr != nil {
			deployFailures = append(deployFailures, orderErr)
			abortDeploy = true
		} else {
			rolloutOrder = ordered
		}
	}

	for _, job := range rolloutOrder {
		if abortDeploy {
			break
		}
		if prepareFailed[job] {
			// Staging is incomplete (e.g. template error before certs/hash refresh).
			// Do not rsync or restart from a partial tree.
			continue
		}

		needsRollout, err := JobNeedsRollout(cat.Tx(), job)
		if err != nil {
			deployFailures = append(deployFailures, &JobError{Job: job, Err: err})
			recordJobOutcome(cat.Tx(), jobOutcomes, job, data.DeployHistoryOutcomeFailed, err.Error())
			abortDeploy = true
			break
		}

		if !opts.Force && !needsRollout {
			log.Printf("deploy: skip lifecycle for job %q (deploy complete on all allocations)", job)
			if rt != nil {
				_ = rt.LogEvent("", "deploy_skip", map[string]string{
					"job":    job,
					"reason": "deploy_complete",
				})
			}
			recordJobOutcome(cat.Tx(), jobOutcomes, job, data.DeployHistoryOutcomeSkipped, "deploy_complete")
			continue
		}

		if err := injected(refreshPlanHashesForJob(cat.Tx(), job)); err != nil {
			deployFailures = append(deployFailures, &JobError{Job: job, Err: err})
			abortDeploy = true
			break
		}
		if err := cat.commitRenew(ctx); err != nil {
			return err
		}

		deployErr := deployJob(ctx, cat, rt, bucketID, job, opts)
		if persistErr := pauseHookRuntimePersist(&cancel, cat, ctx, job); persistErr != nil {
			deployFailures = append(deployFailures, persistErr)
		}
		if deployErr != nil {
			deployFailures = append(deployFailures, deployErr)
			reason := deployErr.Error()
			outcome := data.DeployHistoryOutcomeFailed
			if isCancelled(deployErr) {
				outcome = data.DeployHistoryOutcomeAborted
			}
			recordJobOutcome(cat.Tx(), jobOutcomes, job, outcome, reason)
			log.Printf("deploy: aborting remaining jobs after failure of %q", job)
			abortDeploy = true
			break
		}
		recordJobOutcome(cat.Tx(), jobOutcomes, job, data.DeployHistoryOutcomeDeployed, "")
	}

	jobsClean := allJobsDeployedOrSkipped(deployableJobs, jobOutcomes)
	// Always refresh jobs.json/bin after a bumped run (including soft cancel).
	// worker.json is included only on a clean fleet generation.
	if generationBumped {
		if err := finalSyncWorkerMetadata(ctx, cat.Tx(), rt, bucketID, workers, jobsClean); err != nil {
			deployFailures = append(deployFailures, err)
		}
	}

	if !abortDeploy {
		for _, job := range rolloutOrder {
			hasPostDeploy, err := data.JobHasPostDeployCommands(cat.Tx(), job)
			if err = injected(err); err != nil {
				deployFailures = append(deployFailures, &JobError{Job: job, Err: err})
				continue
			}
			if hasPostDeploy {
				if err := executePostHooksFn(ctx, cat.Tx(), rt, job); err != nil {
					deployFailures = append(deployFailures, err)
					if isPostDeployError(err) || isCancelled(err) {
						break
					}
					if persistErr := pauseHookRuntimePersist(&cancel, cat, ctx, job); persistErr != nil {
						deployFailures = append(deployFailures, persistErr)
					}
					continue
				}
			}
			if err := finishJobSecretRotations(job); err != nil {
				deployFailures = append(deployFailures, &JobError{Job: job, Err: err})
			}
			if persistErr := pauseHookRuntimePersist(&cancel, cat, ctx, job); persistErr != nil {
				deployFailures = append(deployFailures, persistErr)
			}
		}
	}

	deployFailures = noteHealthCancel(deployFailures)

	// Persist the bump only when every job deployed/skipped. Keep it if worker.json
	// may already be on remotes after a clean metadata sync attempt.
	if generationBumped && !jobsClean {
		if err := injected(revertGenerationForDeploy(cat.Tx(), rt, generationPrevious, generationBumped)); err != nil {
			deployFailures = append(deployFailures, err)
		}
	}

	if generationBumped {
		if err := injected(writeDeployHistory(cat.Tx(), rt, runStarted, jobsFilter, opts, deployableJobs, jobOutcomes, deployFailures)); err != nil {
			deployFailures = append(deployFailures, err)
		}
	}

	cancel()
	if err := injected(cat.CommitOnly()); err != nil {
		return err
	}
	cat.clearTx()

	if vacErr := vacuumAfterDeploy(db); vacErr != nil {
		exitCode = 1
		if len(deployFailures) == 0 {
			return vacErr
		}
		deployFailures = append(deployFailures, vacErr)
	}

	err = joinErrors("deploy failed", deployFailures)
	if err != nil {
		exitCode = 1
		// Skip remote-write retries when deploy already failed so the real
		// prepare/lifecycle error is not buried under cert-metrics noise.
		return err
	}

	certs.PushMetricsContext(ctx, db)
	return nil
}

func listDeployableJobs(tx store.Tx, jobsFilter []string) ([]string, error) {
	orderedJobs, err := data.GetDeployableJobsInOrder(tx)
	if err != nil {
		return nil, err
	}
	allJobs := make([]string, 0, len(orderedJobs))
	for _, job := range orderedJobs {
		allJobs = append(allJobs, job.Name)
	}
	return selectJobsForDeploy(allJobs, jobsFilter), nil
}

// noteHealthCancel ensures a soft-cancel that aborted at a health gate is
// reported as CancelledError for stable CLI/history messaging.
func noteHealthCancel(failures []error) []error {
	cancelled := false
	hasCancelledError := false
	for _, err := range failures {
		if isCancelled(err) {
			cancelled = true
		}
		var c *CancelledError
		if errors.As(err, &c) {
			hasCancelledError = true
		}
	}
	if !cancelled {
		return failures
	}
	log.Println("deploy: cancelled during health check, committing partial progress...")
	if hasCancelledError {
		return failures
	}
	return append(failures, &CancelledError{})
}
