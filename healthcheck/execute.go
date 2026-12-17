// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

// Package healthcheck runs built-in manifest probes and health hooks.
package healthcheck

import (
	"context"
	"fmt"
	"strings"
	"time"

	"kive/bucket"
	"kive/data"
	"kive/hooks"
	"kive/kv"
	"kive/rollout"
	"kive/store"
	"kive/utils"
	"kive/workspace"
)

const waitRetryInterval = time.Second

var (
	kvInitialize                  = kv.Initialize
	healthKindFilter              = kindFilter
	runHealthHookBatches          = hooks.RunHookInBatches
	persistJobResultsFn           = persistJobHealthResults
	resolveHealthWorkersFn        = resolveHealthCheckWorkers
	rolloutOrderForHooks          = rollout.ResolveOrder
	maxConcurrentRestartsForHooks = data.GetMaxConcurrentRestarts
	getJobHealthCheckFn           = data.GetJobHealthCheck
	getHealthHooksFn              = data.GetHooks
	runJobsWithOptionsFn          = RunJobsWithOptions
)

// healthAfterFailedOnce is invoked in tests after a failed wait-loop probe attempt.
var healthAfterFailedOnce func()

// healthWaitSleep waits between health wait retries; tests may replace it.
var healthWaitSleep = func(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// PrepareRuntime loads the KV store and starts the in-process hook runtime on tx.
// Call the returned cancel function when finished.
func PrepareRuntime(tx store.Tx) (context.CancelFunc, error) {
	if err := kvInitialize(tx); err != nil {
		return nil, err
	}
	return hooks.StartRuntimeAPI(tx), nil
}

// DeployHealthCheck runs health checks during deploy (deployed active allocations only).
func DeployHealthCheck(ctx context.Context, tx store.Tx, rt *bucket.Runtime, wait bool, job string, verbose bool) error {
	if testHooks != nil && testHooks.DeployHealthCheckInterceptor != nil {
		return testHooks.DeployHealthCheckInterceptor(ctx, tx, rt, wait, job, verbose)
	}
	return HealthCheckWithOptions(ctx, tx, rt, wait, job, verbose, CheckOptions{DeployMode: true})
}

// HealthCheck runs manifest probes and health commands for a job.
func HealthCheck(tx store.Tx, rt *bucket.Runtime, wait bool, job string, verbose bool) error {
	return HealthCheckWithOptions(context.Background(), tx, rt, wait, job, verbose, CheckOptions{})
}

// HealthCheckWithOptions runs health checks with optional manifest probe scoping.
// Liveness runs first (if configured); on failure readiness is skipped.
// Each configured kind has its own wait budget.
func HealthCheckWithOptions(
	ctx context.Context,
	tx store.Tx,
	rt *bucket.Runtime,
	wait bool,
	job string,
	verbose bool,
	opts CheckOptions,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.DeployMode && testHooks != nil && testHooks.DeployHealthCheckInterceptor != nil {
		return testHooks.DeployHealthCheckInterceptor(ctx, tx, rt, wait, job, verbose)
	}
	hasAllocations, err := jobHasHealthCheckTargets(tx, job, opts.DeployMode)
	if err != nil {
		return err
	}
	if !hasAllocations {
		logHealthCheckSkipped(job, "no allocations")
		return nil
	}

	spec, err := getJobHealthCheckFn(tx, job)
	if err != nil {
		return err
	}

	livenessHooks, err := getHealthHooksFn(tx, job, workspace.HealthKindLiveness)
	if err != nil {
		return err
	}
	readinessHooks, err := getHealthHooksFn(tx, job, workspace.HealthKindReadiness)
	if err != nil {
		return err
	}

	runLiveness, runReadiness, err := healthKindFilter(opts.Kind)
	if err != nil {
		return err
	}

	hasLiveness := runLiveness && (spec.HasLivenessProbes() || len(livenessHooks) > 0)
	hasReadiness := runReadiness && (spec.HasReadinessProbes() || len(readinessHooks) > 0)
	if !hasLiveness && !hasReadiness {
		logHealthCheckSkipped(job, "no health_check config or commands")
		if opts.Collect != nil && opts.RunID != "" {
			persistSkippedJob(opts.Collect, job, opts.RunID, "no health_check config or commands")
		}
		return nil
	}

	if opts.Collect != nil && opts.recorder == nil {
		opts.recorder = newStatusRecorder()
	}

	logPasses := func() error {
		if !verbose {
			logHealthCheckPassed(job, "")
			return nil
		}
		workerIPs, err := resolveHealthWorkersFn(tx, job, opts.DeployMode)
		if err != nil {
			return err
		}
		logHealthCheckPasses(job, workerIPs)
		return nil
	}

	if hasLiveness {
		if err := runHealthKind(ctx, tx, rt, job, wait, verbose, opts, workspace.HealthKindLiveness,
			spec, spec.LivenessChecks(), livenessHooks); err != nil {
			if opts.Collect != nil && opts.RunID != "" {
				if _, perr := persistJobResultsFn(tx, opts.Collect, job, opts.RunID, opts.recorder, err); perr != nil {
					return perr
				}
			}
			return err
		}
	}
	if hasReadiness {
		if err := runHealthKind(ctx, tx, rt, job, wait, verbose, opts, workspace.HealthKindReadiness,
			spec, spec.ReadinessChecks(), readinessHooks); err != nil {
			if opts.Collect != nil && opts.RunID != "" {
				if _, perr := persistJobResultsFn(tx, opts.Collect, job, opts.RunID, opts.recorder, err); perr != nil {
					return perr
				}
			}
			return err
		}
	}

	if err := logPasses(); err != nil {
		return err
	}
	if opts.Collect != nil && opts.RunID != "" {
		if _, err := persistJobResultsFn(tx, opts.Collect, job, opts.RunID, opts.recorder, nil); err != nil {
			return err
		}
	}
	return nil
}

func kindFilter(kind string) (liveness, readiness bool, err error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "", "all":
		return true, true, nil
	case workspace.HealthKindLiveness:
		return true, false, nil
	case workspace.HealthKindReadiness:
		return false, true, nil
	default:
		return false, false, fmt.Errorf("invalid health check kind %q (want liveness, readiness, or all)", kind)
	}
}

func runHealthKind(
	ctx context.Context,
	tx store.Tx,
	rt *bucket.Runtime,
	job string,
	wait bool,
	verbose bool,
	opts CheckOptions,
	kind string,
	spec *workspace.ManifestHealthCheck,
	probes []workspace.HealthCheckProbe,
	commands []string,
) error {
	if opts.recorder != nil {
		opts.recorder.noteKind(kind)
	}
	runOnce := func() error {
		var errs []error
		if len(probes) > 0 {
			if err := runManifestProbes(ctx, tx, rt, job, probes, probeTimeout(spec), opts); err != nil {
				errs = append(errs, err)
			}
		}
		if len(commands) > 0 {
			if err := runHealthHooks(ctx, tx, rt, job, kind, commands, verbose, opts.DeployMode); err != nil {
				errs = append(errs, err)
			}
		}
		return joinProbeErrors(errs)
	}

	if !wait {
		if err := runOnce(); err != nil {
			logKindFailures(kind, job, err)
			if opts.recorder != nil {
				for ip := range failedWorkerIPs(err) {
					opts.recorder.failWorker(ip, kind, allocationFailureDetail(err, ip))
				}
			}
			return &HealthCheckError{Job: job, Err: err}
		}
		if opts.recorder != nil {
			workers, werr := resolveHealthWorkersFn(tx, job, opts.DeployMode)
			if werr == nil {
				for _, ip := range workers {
					opts.recorder.passWorker(ip, kind)
				}
			}
		}
		return nil
	}

	attempts, interval, err := waitConfig(spec, kind)
	if err != nil {
		return err
	}
	var lastErr error
	var waitStarted time.Time
	var lastStatus time.Time
	for attempt := 1; attempt <= attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		lastErr = runOnce()
		if healthAfterFailedOnce != nil && lastErr != nil {
			healthAfterFailedOnce()
		}
		if lastErr == nil {
			if opts.recorder != nil {
				workers, werr := resolveHealthWorkersFn(tx, job, opts.DeployMode)
				if werr == nil {
					for _, ip := range workers {
						opts.recorder.passWorker(ip, kind)
					}
				}
			}
			return nil
		}
		if err := maybeReportDeployJobStatus(ctx, tx, rt, job, opts.DeployMode, lastErr, &waitStarted, &lastStatus); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if attempt == attempts {
			break
		}
		logKindFailedRetrying(kind, job, healthCheckFailureWorkerIP(lastErr), attempt, attempts)
		if err := healthWaitSleep(ctx, interval); err != nil {
			return err
		}
	}
	logKindFailures(kind, job, lastErr)
	if opts.recorder != nil {
		for ip := range failedWorkerIPs(lastErr) {
			opts.recorder.failWorker(ip, kind, allocationFailureDetail(lastErr, ip))
		}
	}
	return &HealthCheckError{Job: job, Err: lastErr}
}

func runHealthHooks(
	ctx context.Context,
	tx store.Tx,
	rt *bucket.Runtime,
	job, event string,
	commands []string,
	verbose bool,
	deployMode bool,
) error {
	workerIPs, err := resolveHealthWorkersFn(tx, job, deployMode)
	if err != nil {
		return err
	}
	resolved, err := rolloutOrderForHooks(tx, job, workerIPs)
	if err != nil {
		return err
	}
	batchSize, err := maxConcurrentRestartsForHooks(tx, job)
	if err != nil {
		return err
	}
	baseCtx := hooks.BatchContext{
		Phase:        event,
		RolloutOrder: resolved.FullOrder,
		OrderSource:  resolved.Source,
	}
	var errs []error
	for _, commandName := range commands {
		if err := ctx.Err(); err != nil {
			return utils.CancelResult(err, joinProbeErrors(utils.NonContextErrors(errs)))
		}
		if err := runHealthHookBatches(
			ctx, tx, rt, job, commandName, event,
			resolved.Ordered, batchSize, baseCtx, verbose, nil, nil,
			hooks.WithContinueOnFailure(),
		); err != nil {
			errs = append(errs, err)
		}
	}
	return joinProbeErrors(errs)
}

// RunJobs health-checks multiple jobs using the same transaction and runtime.
// Waiting retries for per-job checks honor ctx cancellation. Worker SSH is a
// single pass unless WaitWorkers is set; either way it never blocks job checks.
func RunJobs(ctx context.Context, tx store.Tx, rt *bucket.Runtime, wait, verbose bool, jobNames []string) error {
	return RunJobsWithOptions(ctx, tx, rt, wait, verbose, jobNames, CheckOptions{})
}

// RunJobsWithOptions is like RunJobs with CheckOptions (e.g. Kind filter).
// Catalog worker SSH runs in parallel with job checks so it does not delay them.
// When WaitWorkers is set, failed SSH dials retry until they pass or
// health.wait_seconds is exhausted.
func RunJobsWithOptions(ctx context.Context, tx store.Tx, rt *bucket.Runtime, wait, verbose bool, jobNames []string, opts CheckOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}

	workers, sshPort, catalogErr := catalogWorkers(tx)
	type workerOutcome struct {
		err error
	}
	workerCh := make(chan workerOutcome, 1)
	go func() {
		if catalogErr != nil {
			workerCh <- workerOutcome{err: catalogErr}
			return
		}
		if len(workers) == 0 {
			fmt.Println("worker health check skipped: no workers")
			workerCh <- workerOutcome{}
			return
		}
		var rows []data.WorkerHealthStatusRow
		var err error
		if opts.WaitWorkers {
			rows, err = waitDialWorkers(ctx, workers, sshPort, opts.RunID)
		} else {
			rows, err = dialWorkers(ctx, workers, sshPort, opts.RunID)
		}
		opts.Collect.addWorkers(rows...)
		workerCh <- workerOutcome{err: err}
	}()

	jobNames = utils.Unique(jobNames)
	failures := make([]HealthCheckError, 0)
	for _, jobName := range jobNames {
		if err := ctx.Err(); err != nil {
			break
		}
		if err := HealthCheckWithOptions(ctx, tx, rt, wait, jobName, verbose, opts); err != nil {
			if hcErr, ok := err.(*HealthCheckError); ok {
				failures = append(failures, *hcErr)
			} else {
				failures = append(failures, HealthCheckError{Job: jobName, Err: err})
			}
		}
	}
	outcome := <-workerCh
	if err := ctx.Err(); err != nil {
		var real []HealthCheckError
		for _, f := range failures {
			if !utils.IsContextErr(f.Err) {
				real = append(real, f)
			}
		}
		return utils.CancelResult(err, newBatchHealthCheckError(real))
	}
	jobErr := newBatchHealthCheckError(failures)
	if catalogErr != nil && jobErr == nil {
		return catalogErr
	}
	return joinHealthRunErrors(outcome.err, jobErr)
}

func joinHealthRunErrors(workerErr, jobErr error) error {
	if workerErr == nil {
		return jobErr
	}
	if jobErr == nil {
		return workerErr
	}
	return fmt.Errorf("%w; %v", workerErr, jobErr)
}

// Execute runs health checks for jobs in the bucket (optionally filtered by name).
func Execute(wait, verbose bool, jobsComma string) error {
	return ExecuteContext(context.Background(), wait, verbose, jobsComma, "", "")
}

// ExecuteContext is like Execute but stops wait retries when ctx is cancelled
// (e.g. serve Activity Cancel). kind filters liveness/readiness/all.
func ExecuteContext(ctx context.Context, wait, verbose bool, jobsComma, kind, runID string) error {
	return executeContext(ctx, wait, verbose, jobsComma, kind, runID, nil)
}

// ExecuteContextSample runs the same probes as ExecuteContext and returns the
// collected rows for the server product to store in ClickHouse.
func ExecuteContextSample(ctx context.Context, wait, verbose bool, jobsComma, kind, runID string) (Sample, error) {
	collect := &sampleCollector{}
	err := executeContext(ctx, wait, verbose, jobsComma, kind, runID, collect)
	return collect.sample(), err
}

var (
	openBucketStoreForExecute   = data.OpenBucketStore
	beginBucketTxForExecute     = func(db store.DB, ctx context.Context) (store.Tx, error) { return db.Begin(ctx) }
	checkReleaseStampForExecute = data.CheckReleaseStamp
	getBucketIDForExecute       = data.GetBucketID
	setupRuntimeForExecute      = bucket.SetupRuntime
	getDeployedJobsForExecute   = data.GetDeployedJobs
)

func executeContext(ctx context.Context, wait, verbose bool, jobsComma, kind, runID string, collect *sampleCollector) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := bucket.RequireRelease(); err != nil {
		return err
	}

	db, err := openBucketStoreForExecute(true)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = db.Close()
	}()

	tx, err := beginBucketTxForExecute(db, ctx)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if err := checkReleaseStampForExecute(tx); err != nil {
		return err
	}

	cancel, err := PrepareRuntime(tx)
	if err != nil {
		return err
	}
	defer cancel()

	bucketID, err := getBucketIDForExecute(tx)
	if err != nil {
		return err
	}

	rt, err := setupRuntimeForExecute(bucketID, bucket.RunContextFrom(ctx, "healthcheck", 0))
	if err != nil {
		return err
	}
	defer func() {
		_ = rt.Stop()
	}()

	jobNames, err := getDeployedJobsForExecute(tx)
	if err != nil {
		return err
	}

	jobFilter := parseJobFilter(jobsComma)
	if len(jobFilter) > 0 {
		unknown := utils.Difference(jobFilter, jobNames)
		if len(unknown) > 0 {
			return fmt.Errorf("jobs not deployed: %v", unknown)
		}
		jobNames = jobFilter
	}

	opts := CheckOptions{Kind: kind, RunID: runID, Collect: collect}
	return runJobsWithOptionsFn(ctx, tx, rt, wait, verbose, jobNames, opts)
}

func jobHasHealthCheckTargets(tx store.Tx, job string, deployMode bool) (bool, error) {
	workers, err := resolveHealthWorkersFn(tx, job, deployMode)
	if err != nil {
		return false, err
	}
	return len(workers) > 0, nil
}

func resolveHealthCheckWorkers(tx store.Tx, job string, deployMode bool) ([]string, error) {
	if deployMode {
		return data.GetDeployedActiveAllocations(tx, job)
	}
	return data.GetHealthCheckActiveAllocations(tx, job)
}

func parseJobFilter(jobsComma string) []string {
	if strings.TrimSpace(jobsComma) == "" {
		return nil
	}

	parts := strings.Split(jobsComma, ",")
	names := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			names = append(names, part)
		}
	}
	return names
}
