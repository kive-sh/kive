// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

// Package jobcontrol runs start/stop/restart/status across job allocations,
// using registered job_control commands when present or runner.py otherwise.
package jobcontrol

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"kive/bucket"
	"kive/data"
	"kive/healthcheck"
	"kive/rollout"
	"kive/store"
	"kive/utils"
)

var (
	openBucketStoreFn          = data.OpenBucketStore
	checkReleaseStampFn        = data.CheckReleaseStamp
	beginBucketTxFn            = func(db store.DB, ctx context.Context) (store.Tx, error) { return db.Begin(ctx) }
	commitForgetTxFn           = func(tx store.Tx) error { return tx.Commit() }
	getDeployableJobsFn        = data.GetDeployableJobs
	getAllWorkersFn            = data.GetAllWorkers
	getBucketIDFn              = data.GetBucketID
	getBucketGenerationFn      = data.GetBucketGeneration
	setupJobControlRuntimeFn   = bucket.SetupRuntime
	prepareJobControlRuntimeFn = healthcheck.PrepareRuntime
	getWorkersFn               = data.GetWorkers
	validateBucketGenerationFn = data.ValidateBucketGenerationContext
	getMaxDeploymentSeqFn      = data.GetMaxDeploymentSeq
	getJobsByDeploymentSeqFn   = data.GetJobsByDeploymentSeq
	resolveRestartOrderFn      = rollout.ResolveOrder
	runJobControlHooksFn       = runJobControlHooks
	logJobControlRunBegin      = func(rt *bucket.Runtime, meta map[string]string) error { return rt.LogRunBegin(meta) }
	resolveControlWorkersFn    = resolveControlWorkers
	errIfNoControlTargetsFn    = errIfNoControlTargets
)

// Request configures a job control run.
type Request struct {
	JobsCSV     string
	WorkersCSV  string
	Target      Target
	HealthCheck bool
	// Forget clears promoted deploy state (applied_hash) after a successful stop
	// so the next deploy treats those allocations as start-pending and skips
	// pre-batch health on them. Only valid with TargetStop.
	Forget bool
	// ReverseSequence walks deployment sequence from high to low so a job stops
	// before the jobs it demands.
	ReverseSequence bool
	// HostSubset limits the run to WorkersCSV and skips jobs that have no active
	// allocation on those hosts. Workers in the list that do not run a job are
	// not an error for that job.
	HostSubset bool
}

// Execute runs job control for optional job and worker filters.
// jobsCSV and workersCSV are comma-separated; empty means all allocated jobs/workers.
func Execute(jobsCSV, workersCSV, target string, healthCheck bool) error {
	parsedTarget, err := ParseTarget(target)
	if err != nil {
		return err
	}
	return ExecuteRequest(Request{
		JobsCSV:     jobsCSV,
		WorkersCSV:  workersCSV,
		Target:      parsedTarget,
		HealthCheck: healthCheck,
	})
}

// ExecuteRequest is the structured entry point for job control.
func ExecuteRequest(req Request) error {
	return ExecuteRequestContext(context.Background(), req)
}

// ExecuteRequestContext is like ExecuteRequest but stops in-flight work when ctx is cancelled
// (e.g. serve Activity Cancel).
func ExecuteRequestContext(ctx context.Context, req Request) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if req.Forget && req.Target != TargetStop {
		return fmt.Errorf("--forget is only valid with stop")
	}
	if err := bucket.RequireRelease(); err != nil {
		return err
	}

	db, err := openBucketStoreFn(true)
	if err != nil {
		return err
	}
	defer func() {
		_ = db.Close()
	}()

	tx, err := beginBucketTxFn(db, ctx)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	if err := checkReleaseStampFn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	err = runControl(ctx, tx, req)
	// Persist forget writes even when some jobs failed: successful stops may have
	// already cleared applied_hash and must not be rolled back.
	if req.Forget {
		if commitErr := commitForgetTxFn(tx); commitErr != nil {
			if err != nil {
				return fmt.Errorf("%w; also failed to commit forgot deploy state: %v", err, commitErr)
			}
			return bucket.DatabaseError(commitErr)
		}
		committed = true
	}
	return err
}

func runControl(ctx context.Context, tx store.Tx, req Request) error {
	filters := ParseFilters(req.JobsCSV, req.WorkersCSV)

	allJobs, err := getDeployableJobsFn(tx)
	if err != nil {
		return err
	}
	allWorkers, err := getAllWorkersFn(tx)
	if err != nil {
		return err
	}
	if err := filters.validateAgainst(allJobs, allWorkers); err != nil {
		return err
	}

	bucketID, err := getBucketIDFn(tx)
	if err != nil {
		return err
	}

	generation, err := getBucketGenerationFn(tx)
	if err != nil {
		return err
	}

	rt, err := setupJobControlRuntimeFn(bucketID, bucket.RunContextFrom(ctx, "job", generation))
	if err != nil {
		return err
	}
	runStarted := time.Now()
	exitCode := 0
	defer func() {
		_ = rt.LogRunEnd(exitCode, time.Since(runStarted), nil)
		_ = rt.Stop()
	}()
	if err := logJobControlRunBegin(rt, nil); err != nil {
		return err
	}

	cancel, err := prepareJobControlRuntimeFn(tx)
	if err != nil {
		return err
	}
	defer cancel()

	workers, err := getWorkersFn(tx, nil)
	if err != nil {
		return err
	}
	if err := validateBucketGenerationFn(ctx, tx, rt, workers); err != nil {
		return err
	}

	err = controlJobs(ctx, tx, rt, bucketID, req)
	if err != nil {
		exitCode = 1
	}
	return err
}

// ControlWithRuntime runs start or stop on an already open transaction and runtime.
// It does not open a nested job run. The caller prepares hook runtime when needed.
func ControlWithRuntime(ctx context.Context, tx store.Tx, rt *bucket.Runtime, bucketID string, req Request) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if req.Forget && req.Target != TargetStop {
		return fmt.Errorf("--forget is only valid with stop")
	}
	return controlJobs(ctx, tx, rt, bucketID, req)
}

func controlJobs(ctx context.Context, tx store.Tx, rt *bucket.Runtime, bucketID string, req Request) error {
	filters := ParseFilters(req.JobsCSV, req.WorkersCSV)

	maxDeploymentSequence, err := getMaxDeploymentSeqFn(tx)
	if err != nil {
		return err
	}

	seq := 0
	last := maxDeploymentSequence
	step := 1
	if req.ReverseSequence {
		seq = maxDeploymentSequence
		last = 0
		step = -1
	}

	var jobFailures []JobRunError
	for {
		if err := ctx.Err(); err != nil {
			return cancelControlResult(err, jobFailures)
		}
		jobsAtSeq, err := getJobsByDeploymentSeqFn(tx, seq)
		if err != nil {
			return err
		}

		selectedJobs := selectJobs(jobsAtSeq, filters.Jobs)
		seqFailures := runJobsInParallel(ctx, tx, rt, bucketID, selectedJobs, req, filters.Workers)
		jobFailures = append(jobFailures, seqFailures...)

		if seq == last {
			break
		}
		seq += step
	}

	if err := ctx.Err(); err != nil {
		return cancelControlResult(err, jobFailures)
	}
	return newControlError(jobFailures)
}

// cancelControlResult returns ctxErr plus any job failures that were not
// caused by the cancel itself.
func cancelControlResult(ctxErr error, failures []JobRunError) error {
	var real []JobRunError
	for _, f := range failures {
		if !utils.IsContextErr(f.Err) {
			real = append(real, f)
		}
	}
	return utils.CancelResult(ctxErr, newControlError(real))
}

// runJobsInParallel runs controlJob for each job on the caller goroutine.
// Jobs are sequential so a shared store.Tx is never used concurrently; worker SSH
// parallelism inside each job (runWorkerBatch) is unchanged.
func runJobsInParallel(
	ctx context.Context,
	tx store.Tx,
	rt *bucket.Runtime,
	bucketID string,
	jobs []string,
	req Request,
	workerFilter []string,
) []JobRunError {
	if len(jobs) == 0 {
		return nil
	}

	var failures []JobRunError
	for _, jobName := range jobs {
		if err := ctx.Err(); err != nil {
			failures = append(failures, JobRunError{Job: jobName, Target: req.Target, Err: err})
			break
		}
		if err := controlJob(ctx, tx, rt, bucketID, jobName, req, workerFilter); err != nil {
			var jobErr *JobRunError
			if asJobRun(err, &jobErr) {
				failures = append(failures, *jobErr)
				continue
			}
			failures = append(failures, JobRunError{Job: jobName, Target: req.Target, Err: err})
		}
	}
	return failures
}

func controlJob(
	ctx context.Context,
	tx store.Tx,
	rt *bucket.Runtime,
	bucketID, job string,
	req Request,
	workerFilter []string,
) error {
	if err := ctx.Err(); err != nil {
		return &JobRunError{Job: job, Target: req.Target, Err: err}
	}
	var selected []string
	if req.HostSubset {
		active, err := getActiveAllocationsFn(tx, job)
		if err != nil {
			return &JobRunError{Job: job, Target: req.Target, Err: err}
		}
		selected = filterWorkers(active, workerFilter)
		if len(selected) == 0 {
			return nil
		}
	} else {
		var err error
		selected, err = resolveControlWorkersFn(tx, job, workerFilter)
		if err != nil {
			return &JobRunError{Job: job, Target: req.Target, Err: err}
		}
		if err := errIfNoControlTargetsFn(tx, job, workerFilter, selected); err != nil {
			return &JobRunError{Job: job, Target: req.Target, Err: err}
		}
		if len(selected) == 0 {
			return nil
		}
	}

	if req.Target == TargetRestart {
		resolved, err := resolveRestartOrderFn(tx, job, selected)
		if err != nil {
			return &JobRunError{Job: job, Target: req.Target, Err: err}
		}
		selected = resolved.Ordered
	}

	log.Printf("jobcontrol: %s %s on %s", req.Target, job, strings.Join(selected, ", "))

	handled, err := runJobControlHooksFn(
		ctx,
		tx,
		rt,
		job,
		req.Target,
		req.HealthCheck,
		selected,
	)
	if err != nil {
		return err
	}
	if !handled {
		if err := runRunnerTarget(
			ctx,
			tx,
			rt,
			bucketID,
			job,
			req.Target,
			req.HealthCheck,
			selected,
		); err != nil {
			return err
		}
	}

	if req.Forget {
		if err := forgetDeployedState(tx, job, selected); err != nil {
			return &JobRunError{
				Job:    job,
				Target: req.Target,
				Err:    fmt.Errorf("job stopped but failed to forget deploy state: %w", err),
			}
		}
	}
	log.Printf("jobcontrol: %s %s completed", req.Target, job)
	return nil
}

func asJobRun(err error, target **JobRunError) bool {
	if err == nil {
		return false
	}
	if jobErr, ok := err.(*JobRunError); ok {
		*target = jobErr
		return true
	}
	return false
}
