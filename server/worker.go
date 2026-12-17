// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"kive/bucket"
	"kive/build"
	"kive/collect"
	"kive/data"
	"kive/deploy"
	"kive/gc"
	"kive/healthcheck"
	"kive/hooks"
	"kive/initialize"
	"kive/jobcontrol"
	"kive/runcommand"
	"kive/snapshot"
	"kive/sourcerevision"
	"kive/store"
)

const (
	defaultWorkerLockFD    = 3
	defaultWorkerControlFD = 4
)

// RunOperationWorker reads one WorkerRequest from stdin and writes one
// WorkerResult to the dedicated control descriptor. Operation stdout/stderr are
// deliberately left untouched for the parent to collect as Activity.
func RunOperationWorker() (returnErr error) {
	control, controlFD, err := workerFileFromEnv(WorkerControlFDEnv, defaultWorkerControlFD, "control")
	if err != nil {
		return err
	}
	defer func() { _ = control.Close() }()
	// Keep the control FD out of child processes before any dispatch work.
	if err := setWorkerCloseOnExec(controlFD, "control"); err != nil {
		return err
	}

	result := WorkerResult{Version: WorkerProtocolVersion, Status: "failed"}
	wroteResult := false
	writeResult := func() error {
		if wroteResult {
			return nil
		}
		wroteResult = true
		return encodeWorkerResult(control, result)
	}
	fail := func(code string, err error) error {
		result.Status = "failed"
		result.Error = &WorkerError{Code: code, Message: err.Error()}
		return writeResult()
	}

	defer func() {
		if recovered := recover(); recovered != nil {
			panicErr := fmt.Errorf("panic: %v", recovered)
			_, _ = fmt.Fprintf(os.Stderr, "%v\n%s", panicErr, debug.Stack())
			result.Status = "failed"
			result.Error = &WorkerError{Code: "panic", Message: panicErr.Error()}
			if err := writeResult(); err != nil && returnErr == nil {
				returnErr = err
			}
		}
	}()

	request, err := decodeWorkerRequest(json.NewDecoder(os.Stdin))
	result.BucketID = request.BucketID
	result.RunID = request.RunID
	result.Op = request.Op
	if err != nil {
		return fail("invalid_request", err)
	}
	if err := request.Validate(); err != nil {
		return fail("invalid_request", err)
	}

	if request.Op == WorkerOpHealthCheck && strings.TrimSpace(os.Getenv(WorkerLockFDEnv)) == "" {
		// Health samples do not inherit the exclusive bucket flock.
	} else {
		lock, lockFD, err := workerFileFromEnv(WorkerLockFDEnv, defaultWorkerLockFD, "lock")
		if err != nil {
			return fail("invalid_fd", err)
		}
		defer func() { _ = lock.Close() }()
		if lockFD == controlFD {
			return fail("invalid_fd", fmt.Errorf("lock and control descriptors must differ"))
		}
		if err := setWorkerCloseOnExec(lockFD, "lock"); err != nil {
			return fail("invalid_fd", err)
		}
		if err := validateInheritedBucketLock(lock, request.BucketRoot); err != nil {
			return fail("invalid_fd", err)
		}
	}

	ctx, stop := workerNotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var operationResult any
	audit := make([]string, 0, 4)
	err = bucket.WithLocation(request.BucketRoot, func() error {
		if err := data.EnsureServerTablesAtLocation(); err != nil {
			return err
		}
		var dispatchErr error
		operationResult, dispatchErr = dispatchWorkerOperation(ctx, request, func(line string) {
			audit = append(audit, line)
			result.Audit = audit
		})
		return dispatchErr
	})
	result.Audit = audit
	result.Result = operationResult
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			result.Status = "cancelled"
			result.Error = &WorkerError{Code: "cancelled", Message: "operation cancelled"}
		} else {
			result.Status = "failed"
			result.Error = &WorkerError{Code: "operation_failed", Message: err.Error()}
		}
		return writeResult()
	}
	result.Status = "succeeded"
	result.Error = nil
	return writeResult()
}

// workerFcntlInt sets close-on-exec. Tests replace it; a live descriptor does not fail F_SETFD.
var workerFcntlInt = unix.FcntlInt

// workerNotifyContext installs the worker cancel signals. Tests replace it so the
// cancelled-result branch can run without signaling the test process.
var workerNotifyContext = signal.NotifyContext

// encodeWorkerResult writes the worker control record. Tests replace it to force
// encode errors and a panic after the result flag is set.
var encodeWorkerResult = func(w io.Writer, v any) error {
	return json.NewEncoder(w).Encode(v)
}

func setWorkerCloseOnExec(fd int, label string) error {
	if _, err := workerFcntlInt(uintptr(fd), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
		return fmt.Errorf("%s descriptor CloseOnExec: %w", label, err)
	}
	return nil
}

func workerFileFromEnv(env string, defaultFD int, label string) (*os.File, int, error) {
	fd := defaultFD
	if raw := strings.TrimSpace(os.Getenv(env)); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 3 {
			return nil, 0, fmt.Errorf("%s descriptor %q is invalid", label, raw)
		}
		fd = parsed
	}
	file := os.NewFile(uintptr(fd), "kive-worker-"+label)
	if file == nil {
		return nil, 0, fmt.Errorf("%s descriptor %d is invalid", label, fd)
	}
	if _, err := file.Stat(); err != nil {
		return nil, 0, fmt.Errorf("%s descriptor %d is not open: %w", label, fd, err)
	}
	return file, fd, nil
}

func validateInheritedBucketLock(lock *os.File, bucketRoot string) error {
	lockInfo, err := lock.Stat()
	if err != nil {
		return fmt.Errorf("inspect lock descriptor: %w", err)
	}
	expectedInfo, err := os.Stat(filepath.Join(bucketRoot, "data", "kive.lock"))
	if err != nil {
		return fmt.Errorf("inspect bucket lock file: %w", err)
	}
	if !os.SameFile(lockInfo, expectedInfo) {
		return fmt.Errorf("lock descriptor does not reference the bucket lock")
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("lock descriptor does not hold the bucket lock: %w", err)
	}
	return nil
}

// scheduledDeployBuild and scheduledDeployDeploy are the build-then-deploy steps.
// Tests replace them to cover failure ordering without a fleet.
var (
	scheduledDeployBuild  = executeWorkerBuild
	scheduledDeployDeploy = func(ctx context.Context) error {
		return deploy.ExecuteContext(ctx, nil, deploy.Options{})
	}
	// These stand in for fleet and history calls whose success or failure
	// cannot be forced through the real implementations alone.
	workerBuildExecute       = build.ExecuteContext
	workerDeployExecute      = deploy.ExecuteContext
	workerRunCommandExecute  = runcommand.ExecuteContext
	workerTrustExecute       = collect.ExecuteTrustContext
	workerJobControlExecute  = jobcontrol.ExecuteRequestContext
	workerInitExecute        = initialize.ExecuteWithBucketIDContext
	workerEnsureServerTables = data.EnsureServerTablesAtLocation
	workerSetupRuntime       = bucket.SetupRuntime
	workerHistoryBegin       = func(h *bucket.Runtime, meta map[string]string) error {
		return h.LogRunBegin(meta)
	}
	workerHistoryStep = func(h *bucket.Runtime, phase, action string, extra map[string]string) error {
		return h.LogStepComplete(phase, action, extra)
	}
	// Backup removal, pointer updates, and capacity transactions fail only when
	// the filesystem or sqlite refuses a step the test cannot interpose on.
	removePushBackup     = os.RemoveAll
	mkdirAllFn           = os.MkdirAll
	setRevisionPointers  = setSourceRevisionPointers
	archivePushBackup    = archivePushBackupIntoRevisions
	savePromotionStateFn = savePromotionState
	beginPushCapacityTx  = func(db store.DB) (store.Tx, error) {
		return db.Begin(context.Background())
	}
)

func executeWorkerBuild(ctx context.Context, request WorkerRequest, audit func(string)) error {
	deleteSecretsKV := request.Args.Build != nil && request.Args.Build.DeleteSecretsKV
	if deleteSecretsKV {
		audit("starting build delete_secrets_kv=true")
	} else {
		audit("starting build")
	}
	signatureCounts := map[string]int{}
	err := build.ExecuteContext(ctx, build.Options{
		DeleteSecretsKV: deleteSecretsKV,
		OnJobSignature: func(item build.JobSignatureAudit) {
			signatureCounts[item.Status]++
			line := fmt.Sprintf("job signature: job=%s status=%s", item.Job, item.Status)
			if item.Signer != "" {
				line += fmt.Sprintf(" vendor=%q", item.Signer)
			}
			audit(line)
		},
	})
	if err != nil {
		_ = markCurrentSourceRevisionBuildResult(request.BucketRoot, "failed")
		return err
	}
	if err := markCurrentSourceRevisionBuildResult(request.BucketRoot, "succeeded"); err != nil {
		return err
	}
	audit(fmt.Sprintf("job signatures: signed=%d unsigned=%d invalid=%d",
		signatureCounts["signed"], signatureCounts["unsigned"], signatureCounts["invalid"]))
	auditPendingRolloutAfterBuild(audit)
	audit("build completed")
	return nil
}

func executeScheduledDeploy(ctx context.Context, request WorkerRequest, audit func(string)) error {
	audit("starting scheduled deploy")
	if err := scheduledDeployBuild(ctx, request, audit); err != nil {
		return err
	}
	audit("starting deploy")
	if err := scheduledDeployDeploy(ctx); err != nil {
		return err
	}
	audit("scheduled deploy completed")
	return nil
}

func dispatchWorkerOperation(ctx context.Context, request WorkerRequest, audit func(string)) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx = bucket.WithLogRunID(ctx, request.RunID)
	if request.Op != WorkerOpInit {
		if err := requireServerSchema(); err != nil {
			return nil, err
		}
	}

	switch request.Op {
	case WorkerOpBuild:
		if err := executeWorkerBuild(ctx, request, audit); err != nil {
			return nil, err
		}
		return nil, nil

	case WorkerOpScheduledDeploy:
		if err := executeScheduledDeploy(ctx, request, audit); err != nil {
			return nil, err
		}
		return nil, nil

	case WorkerOpDeploy:
		a := request.Args.Deploy
		jobs := csvValues(a.Jobs)
		audit("starting deploy")
		if a.DryRun {
			result, err := deploy.DryRunContext(ctx, jobs, deploy.Options{Force: a.Force})
			if err == nil {
				audit("dry-run completed")
			}
			return result, err
		}
		if err := workerDeployExecute(ctx, jobs, deploy.Options{Force: a.Force}); err != nil {
			return nil, err
		}
		audit("deploy completed")
		return nil, nil

	case WorkerOpHealthCheck:
		a := request.Args.HealthCheck
		if a.Scheduled {
			audit("starting scheduled health_check")
		} else {
			audit("starting health_check")
		}
		sample, err := healthcheck.ExecuteContextSample(ctx, false, a.Verbose, a.Jobs, a.Kind, request.RunID)
		if err != nil {
			return sample, err
		}
		audit("health_check completed")
		return sample, nil

	case WorkerOpRunCommand:
		a := request.Args.RunCommand
		if !a.Rolling || a.Concurrency != 0 {
			a.Concurrency = clampAPIConcurrency(a.Concurrency)
		}
		summary := a.Command
		if summary == "" && a.Script != "" {
			summary = "workspace/commands/" + a.Script + ".sh"
		}
		if summary == "" {
			summary = "(empty)"
		}
		audit("starting run_command: " + summary)
		if err := workerRunCommandExecute(ctx, a.Workers, a.Labels, a.Concurrency, a.Command, a.Script, a.HealthCheck, a.IgnoreFailure, a.Rolling); err != nil {
			return nil, err
		}
		audit("run_command completed")
		return nil, nil

	case WorkerOpHooks:
		a := request.Args.Hooks
		verbose := true
		if a.Verbose != nil {
			verbose = *a.Verbose
		}
		summary := a.Hook
		if a.Job != "" {
			summary += " job=" + a.Job
		}
		audit("starting hooks: " + summary)
		if err := hooks.ExecuteContext(ctx, a.Hook, a.Job, "cli", verbose, nil, a.Args); err != nil {
			return nil, err
		}
		audit("hooks completed")
		return nil, nil

	case WorkerOpWorkerFacts:
		return nil, executeWorkerCollect(ctx, "worker facts", request.Args.WorkerFacts, collect.ExecuteContext, audit)
	case WorkerOpWorkerUptime:
		return nil, executeWorkerCollect(ctx, "worker uptime", request.Args.WorkerUptime, collect.ExecuteUptimeContext, audit)
	case WorkerOpWorkerSysstat:
		return nil, executeWorkerCollect(ctx, "worker sysstat", request.Args.WorkerSysstat, collect.ExecuteSysstatContext, audit)
	case WorkerOpWorkerSetup:
		return nil, executeWorkerCollect(ctx, "worker setup", request.Args.WorkerSetup, collect.ExecuteSetupContext, audit)

	case WorkerOpWorkerTrust:
		a := request.Args.WorkerTrust
		concurrency := clampAPIConcurrency(a.Concurrency)
		audit("starting worker trust")
		err := workerTrustExecute(ctx, collect.Options{
			WorkerCSV: a.Workers, LabelCSV: a.Labels, Concurrency: concurrency,
		}, a.Force)
		if err == nil {
			audit("worker trust completed")
		}
		return nil, err

	case WorkerOpJobStart, WorkerOpJobStop, WorkerOpJobStopForget, WorkerOpJobRestart, WorkerOpJobStatus:
		return nil, executeWorkerJobAction(ctx, request, audit)

	case WorkerOpGC:
		retainDays := request.Args.GC.RetainDays
		if retainDays < 0 {
			retainDays = 0
		}
		force := request.Args.GC.Force
		audit(fmt.Sprintf("starting gc retain_days=%d peer_pins=%d force=%t", retainDays, len(request.Args.GC.SourceRevisionPins), force))
		if err := gc.ExecuteOptions(ctx, gc.Options{
			RetainDays:         retainDays,
			SourceRevisionPins: request.Args.GC.SourceRevisionPins,
			Force:              force,
		}); err != nil {
			return nil, err
		}
		audit("gc completed")
		return nil, nil

	case WorkerOpInit:
		audit("starting kive init")
		if err := workerInitExecute(ctx, request.BucketID); err != nil {
			return nil, err
		}
		if err := workerEnsureServerTables(); err != nil {
			return nil, err
		}
		audit("kive init completed")
		return nil, nil

	case WorkerOpPush:
		return nil, executeWorkerPush(ctx, request, audit)
	case WorkerOpSourceRollback:
		return nil, executeWorkerSourceRollback(ctx, request, audit)
	case WorkerOpPromote:
		return nil, executeWorkerPromote(ctx, request, audit)
	}
	return nil, fmt.Errorf("unsupported operation %q", request.Op)
}

type collectExecutor func(context.Context, collect.Options) error

func executeWorkerCollect(ctx context.Context, label string, a *WorkerCollectArgs, execute collectExecutor, audit func(string)) error {
	concurrency := clampAPIConcurrency(a.Concurrency)
	audit("starting " + label)
	err := execute(ctx, collect.Options{
		WorkerCSV:       a.Workers,
		LabelCSV:        a.Labels,
		Concurrency:     concurrency,
		IgnoreFailure:   a.IgnoreFailure,
		GenerateWorkers: false,
	})
	if err == nil {
		audit(label + " completed")
	}
	return err
}

func executeWorkerJobAction(ctx context.Context, request WorkerRequest, audit func(string)) error {
	a := request.Args.JobAction
	action := strings.TrimPrefix(request.Op, "job_")
	forget := request.Op == WorkerOpJobStopForget
	if forget {
		action = "stop"
	}
	label := action
	if forget {
		label = "stop --forget"
	}
	scope := a.Job
	if a.Allocations != "" {
		scope += " @" + a.Allocations
	}
	audit(fmt.Sprintf("starting %s %s", label, scope))
	target, err := jobcontrol.ParseTarget(action)
	if err != nil {
		return err
	}
	err = workerJobControlExecute(ctx, jobcontrol.Request{
		JobsCSV: a.Job, WorkersCSV: a.Allocations, Target: target, Forget: forget,
	})
	if err == nil {
		audit(fmt.Sprintf("%s %s completed", label, scope))
	}
	return err
}

func executeWorkerPush(ctx context.Context, request WorkerRequest, audit func(string)) (runErr error) {
	a := request.Args.Push
	defer func() { _ = os.RemoveAll(a.UploadDir) }()

	history, err := workerSetupRuntime("", bucket.RunContext{RunID: request.RunID, KiveCmd: "push"})
	if err != nil {
		return err
	}
	started := time.Now()
	historyMeta := map[string]string{
		"push_hash": a.Hash, "producer_build_hash": "unknown", "bundle_version": "unknown",
		"current_revision": "", "last_successful_revision": "",
	}
	if label := sourcerevision.NormalizeLabel(a.Label); label != "" {
		historyMeta["revision_label"] = label
	}
	buildResult := "not_run"
	if err := workerHistoryBegin(history, historyMeta); err != nil {
		return err
	}
	defer func() {
		exitCode := 0
		if runErr != nil {
			exitCode = 1
		}
		if state, err := loadSourceRevisionState(request.BucketRoot); err == nil {
			historyMeta["current_revision"] = state.Current
			historyMeta["last_successful_revision"] = state.LastSuccessful
		}
		endMeta := map[string]string{
			"push_hash": a.Hash, "producer_build_hash": historyMeta["producer_build_hash"],
			"bundle_version": historyMeta["bundle_version"], "build_result": buildResult,
			"current_revision":         historyMeta["current_revision"],
			"last_successful_revision": historyMeta["last_successful_revision"],
		}
		if label := historyMeta["revision_label"]; label != "" {
			endMeta["revision_label"] = label
		}
		if runErr != nil {
			endMeta["error"] = runErr.Error()
		}
		_ = history.LogRunEnd(exitCode, time.Since(started), endMeta)
		_ = history.Stop()
	}()

	audit("push: validating source bundle")
	if err := verifyWorkerPushHash(a.BundlePath, a.Hash); err != nil {
		return err
	}
	if err := checkPushRevisionCapacityAtRoot(request.BucketRoot); err != nil {
		return err
	}
	if err := snapshot.UnpackPushBundle(a.BundlePath, a.UploadDir, snapshot.MaxPushBundleBytes); err != nil {
		return fmt.Errorf("extract source bundle: %w", err)
	}
	meta, err := validatePushBundle(filepath.Join(a.UploadDir, snapshot.PushBundleMetaName))
	if err != nil {
		return err
	}
	historyMeta["producer_build_hash"] = meta.BuildGitHash
	historyMeta["bundle_version"] = strconv.Itoa(meta.BundleVersion)
	if err := workerHistoryStep(history, "push", "validate_bundle", historyMeta); err != nil {
		return err
	}

	audit("push: retaining immutable source revision")
	if err := persistPushRevision(request.BucketRoot, a.BundlePath, a.Hash, a.Label, meta); err != nil {
		return fmt.Errorf("retain source revision: %w", err)
	}
	if state, err := loadSourceRevisionState(request.BucketRoot); err == nil {
		if label := sourcerevision.LabelForRevision(state, a.Hash); label != "" {
			historyMeta["revision_label"] = label
		}
	}

	stage := filepath.Join(a.UploadDir, "source")
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return err
	}
	if err := snapshot.CopyPushTarSourceFiles(a.UploadDir, stage); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	audit("push: replacing bucket source")
	backup, err := commitPushedSource(filepath.Dir(request.BucketRoot), request.BucketID, stage)
	if err != nil {
		return err
	}
	if _, err := archivePushBackup(request.BucketRoot, backup); err != nil {
		_ = os.RemoveAll(backup)
		return fmt.Errorf("archive previous source revision: %w", err)
	}
	if err := removePushBackup(backup); err != nil {
		return err
	}
	if err := setRevisionPointers(request.BucketRoot, a.Hash, "", "pending"); err != nil {
		return fmt.Errorf("update source revision pointers: %w", err)
	}
	if state, err := loadSourceRevisionState(request.BucketRoot); err == nil {
		historyMeta["current_revision"] = state.Current
		historyMeta["last_successful_revision"] = state.LastSuccessful
	}
	audit(fmt.Sprintf("push: source committed current=%s", a.Hash))
	if err := workerHistoryStep(history, "push", "commit_source", historyMeta); err != nil {
		return err
	}

	runBuild := a.Build || a.Deploy
	if !runBuild {
		audit("push: skipping server build")
		return nil
	}

	audit("push: build started")
	buildResult = "failed"
	err = workerBuildExecute(ctx, build.Options{OnJobSignature: func(item build.JobSignatureAudit) {
		line := fmt.Sprintf("push: job signature: job=%s status=%s", item.Job, item.Status)
		if item.Signer != "" {
			line += fmt.Sprintf(" vendor=%q", item.Signer)
		}
		audit(line)
	}})
	if err != nil {
		_ = markSourceRevisionBuildResult(request.BucketRoot, a.Hash, "failed")
		return fmt.Errorf("build pushed source: %w", err)
	}
	buildResult = "succeeded"
	if err := markSourceRevisionBuildResult(request.BucketRoot, a.Hash, "succeeded"); err != nil {
		return fmt.Errorf("promote source revision: %w", err)
	}
	if state, err := loadSourceRevisionState(request.BucketRoot); err == nil {
		historyMeta["current_revision"] = state.Current
		historyMeta["last_successful_revision"] = state.LastSuccessful
	}
	audit("push: build succeeded")
	if err := workerHistoryStep(history, "push", "build", map[string]string{
		"build_result":             buildResult,
		"current_revision":         historyMeta["current_revision"],
		"last_successful_revision": historyMeta["last_successful_revision"],
	}); err != nil {
		return err
	}

	auditPendingRolloutAfterBuild(audit)

	if !a.Deploy {
		return nil
	}
	audit("push: deploy started")
	if err := workerDeployExecute(ctx, nil, deploy.Options{}); err != nil {
		return fmt.Errorf("deploy pushed source: %w", err)
	}
	audit("push: deploy succeeded")
	return workerHistoryStep(history, "push", "deploy", map[string]string{
		"build_result":             buildResult,
		"current_revision":         historyMeta["current_revision"],
		"last_successful_revision": historyMeta["last_successful_revision"],
	})
}

func executeWorkerSourceRollback(ctx context.Context, request WorkerRequest, audit func(string)) (runErr error) {
	a := request.Args.SourceRollback
	history, err := workerSetupRuntime("", bucket.RunContext{RunID: request.RunID, KiveCmd: "source_rollback"})
	if err != nil {
		return err
	}
	started := time.Now()
	state, err := loadSourceRevisionState(request.BucketRoot)
	if err != nil {
		_ = history.Stop()
		return err
	}
	target, err := resolveRollbackRevision(state, a.RevisionHash)
	if err != nil {
		_ = history.Stop()
		return err
	}
	if !revisionArtifactPresent(request.BucketRoot, target) {
		_ = history.Stop()
		return fmt.Errorf("source revision %s artifact missing", target)
	}
	fromRevision := state.Current
	historyMeta := map[string]string{
		"from_revision": fromRevision, "to_revision": target, "build_result": "not_run",
	}
	buildResult := "not_run"
	if err := workerHistoryBegin(history, historyMeta); err != nil {
		return err
	}
	defer func() {
		exitCode := 0
		if runErr != nil {
			exitCode = 1
		}
		if next, err := loadSourceRevisionState(request.BucketRoot); err == nil {
			historyMeta["current_revision"] = next.Current
			historyMeta["last_successful_revision"] = next.LastSuccessful
		}
		endMeta := map[string]string{
			"from_revision": fromRevision, "to_revision": target, "build_result": buildResult,
			"current_revision":         historyMeta["current_revision"],
			"last_successful_revision": historyMeta["last_successful_revision"],
		}
		if runErr != nil {
			endMeta["error"] = runErr.Error()
		}
		_ = history.LogRunEnd(exitCode, time.Since(started), endMeta)
		_ = history.Stop()
	}()

	audit(fmt.Sprintf("rollback: restoring source revision %s", target))
	stageParent, err := os.MkdirTemp(filepath.Dir(request.BucketRoot), pushUploadPrefix+"rollback-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stageParent) }()
	stage := filepath.Join(stageParent, "source")
	if err := mkdirAllFn(stage, 0o755); err != nil {
		return err
	}
	if err := materializeSourceRevision(request.BucketRoot, target, stage); err != nil {
		return fmt.Errorf("materialize source revision: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	backup, err := commitPushedSource(filepath.Dir(request.BucketRoot), request.BucketID, stage)
	if err != nil {
		return err
	}
	if _, err := archivePushBackup(request.BucketRoot, backup); err != nil {
		_ = os.RemoveAll(backup)
		return fmt.Errorf("archive previous source revision: %w", err)
	}
	if err := removePushBackup(backup); err != nil {
		return err
	}
	if err := setRevisionPointers(request.BucketRoot, target, "", "pending"); err != nil {
		return err
	}
	audit(fmt.Sprintf("rollback: source committed current=%s", target))
	if err := workerHistoryStep(history, "source_rollback", "commit_source", historyMeta); err != nil {
		return err
	}

	audit("rollback: build started")
	buildResult = "failed"
	err = workerBuildExecute(ctx, build.Options{OnJobSignature: func(item build.JobSignatureAudit) {
		line := fmt.Sprintf("rollback: job signature: job=%s status=%s", item.Job, item.Status)
		if item.Signer != "" {
			line += fmt.Sprintf(" vendor=%q", item.Signer)
		}
		audit(line)
	}})
	if err != nil {
		_ = markSourceRevisionBuildResult(request.BucketRoot, target, "failed")
		return fmt.Errorf("build rolled-back source: %w", err)
	}
	buildResult = "succeeded"
	if err := markSourceRevisionBuildResult(request.BucketRoot, target, "succeeded"); err != nil {
		return err
	}
	audit("rollback: build succeeded")
	auditPendingRolloutAfterBuild(audit)
	return workerHistoryStep(history, "source_rollback", "build", map[string]string{"build_result": buildResult})
}

func executeWorkerPromote(ctx context.Context, request WorkerRequest, audit func(string)) (runErr error) {
	a := request.Args.Promote
	history, err := workerSetupRuntime("", bucket.RunContext{RunID: request.RunID, KiveCmd: "promote"})
	if err != nil {
		return err
	}
	started := time.Now()
	historyMeta := map[string]string{
		"source_bucket_id": a.SourceBucketID,
		"source_revision":  a.SourceRevision,
		"source_run_id":    a.SourceRunID,
	}
	startedAt := time.Now().UTC().Format(time.RFC3339Nano)
	revisionLabel := ""
	if srcState, err := loadSourceRevisionState(a.SourceRoot); err == nil {
		revisionLabel = sourcerevision.LabelForRevision(srcState, a.SourceRevision)
	}
	histEntry := promotionHistoryEntry{
		RunID:               request.RunID,
		SourceBucketID:      a.SourceBucketID,
		SourceRevision:      a.SourceRevision,
		SourceRevisionLabel: revisionLabel,
		SourceRunID:         a.SourceRunID,
		Force:               a.Force,
		Status:              PromotionStatusRunning,
		StartedAt:           startedAt,
	}
	state, _ := loadPromotionState(request.BucketRoot)
	state.LastAttemptAt = startedAt
	state.LastStatus = PromotionStatusRunning
	state.LastError = ""
	upsertPromotionHistory(&state, histEntry)
	_ = savePromotionState(request.BucketRoot, state)

	if err := workerHistoryBegin(history, historyMeta); err != nil {
		return err
	}
	// Advance the high-water cursor on failure only after workspace/ is replaced,
	// so pre-copy failures (missing artifact, lock, materialize) can retry the
	// same revision. Post-replace build/deploy failures must advance to avoid
	// a scheduler dead-loop on the same candidate.
	workspaceReplaced := false
	defer func() {
		exitCode := 0
		endMeta := map[string]string{
			"source_bucket_id": a.SourceBucketID,
			"source_revision":  a.SourceRevision,
			"source_run_id":    a.SourceRunID,
		}
		next, _ := loadPromotionState(request.BucketRoot)
		if runErr != nil {
			exitCode = 1
			endMeta["error"] = runErr.Error()
			next.LastStatus = PromotionStatusFailed
			next.LastError = runErr.Error()
			if workspaceReplaced {
				next.LastSourceRevision = a.SourceRevision
				next.LastSourceRevisionLabel = revisionLabel
				next.LastSourceRunID = a.SourceRunID
			}
			histEntry.Status = PromotionStatusFailed
			histEntry.EndedAt = time.Now().UTC().Format(time.RFC3339Nano)
			histEntry.Error = runErr.Error()
			upsertPromotionHistory(&next, histEntry)
			_ = savePromotionState(request.BucketRoot, next)
		}
		_ = history.LogRunEnd(exitCode, time.Since(started), endMeta)
		_ = history.Stop()
	}()

	stageParent, err := os.MkdirTemp(filepath.Dir(request.BucketRoot), "kive-promote-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stageParent) }()

	audit(fmt.Sprintf("promote: materializing workspace from %s revision %s (deploy history; not live workspace)", a.SourceBucketID, a.SourceRevision))
	// Hold the source bucket's exclusive lock only for the artifact copy so a
	// concurrent push/rollback/GC on the source cannot prune the revision
	// artifact mid-materialization. The (potentially long) build below runs
	// against the local stage copy and never touches the source bucket, so the
	// source is not blocked for the whole promote. TryExclusive is non-blocking,
	// so this can never deadlock against the target lock already held.
	//
	// Consumer markers are written only after a successful promote (GC pins),
	// not at materialize time.
	var workspaceSrc string
	if err := bucket.WithExclusive(a.SourceRoot, func() error {
		if !revisionArtifactPresent(a.SourceRoot, a.SourceRevision) {
			return fmt.Errorf("source revision %s artifact missing on %s", a.SourceRevision, a.SourceBucketID)
		}
		ws, wsErr := materializeSourceWorkspace(a.SourceRoot, a.SourceRevision, stageParent)
		if wsErr != nil {
			return wsErr
		}
		workspaceSrc = ws
		return nil
	}); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	audit("promote: replacing workspace/")
	if err := replaceWorkspaceAtomically(request.BucketRoot, workspaceSrc); err != nil {
		return err
	}
	workspaceReplaced = true
	if err := workerHistoryStep(history, "promote", "copy_workspace", historyMeta); err != nil {
		return err
	}

	audit("promote: build started")
	err = workerBuildExecute(ctx, build.Options{OnJobSignature: func(item build.JobSignatureAudit) {
		line := fmt.Sprintf("promote: job signature: job=%s status=%s", item.Job, item.Status)
		if item.Signer != "" {
			line += fmt.Sprintf(" vendor=%q", item.Signer)
		}
		audit(line)
	}})
	if err != nil {
		return fmt.Errorf("build after promote: %w", err)
	}
	audit("promote: build succeeded")
	if err := workerHistoryStep(history, "promote", "build", historyMeta); err != nil {
		return err
	}
	auditPendingRolloutAfterBuild(audit)

	audit(fmt.Sprintf("promote: retaining source revision %s for downstream promotion", a.SourceRevision))
	if err := retainPromotedSourceRevision(request.BucketRoot, a.SourceRoot, a.SourceRevision); err != nil {
		return fmt.Errorf("retain promoted source revision: %w", err)
	}
	if err := workerHistoryStep(history, "promote", "retain_source_revision", historyMeta); err != nil {
		return err
	}

	audit("promote: deploy started")
	if err := workerDeployExecute(ctx, nil, deploy.Options{}); err != nil {
		return fmt.Errorf("deploy after promote: %w", err)
	}
	audit("promote: deploy succeeded")
	if err := workerHistoryStep(history, "promote", "deploy", historyMeta); err != nil {
		return err
	}

	next, _ := loadPromotionState(request.BucketRoot)
	finishedAt := time.Now().UTC().Format(time.RFC3339Nano)
	next.LastSourceRevision = a.SourceRevision
	next.LastSourceRevisionLabel = revisionLabel
	next.LastSourceRunID = a.SourceRunID
	next.LastSuccessAt = finishedAt
	next.LastStatus = PromotionStatusSucceeded
	next.LastError = ""
	histEntry.Status = PromotionStatusSucceeded
	histEntry.EndedAt = finishedAt
	histEntry.Error = ""
	upsertPromotionHistory(&next, histEntry)
	if err := savePromotionStateFn(request.BucketRoot, next); err != nil {
		return err
	}
	// Upstream marker is a GC pin / success audit, not the selection cursor.
	if err := bucket.WithExclusive(a.SourceRoot, func() error {
		return sourcerevision.AppendMarkerEntry(a.SourceRoot, request.BucketID, a.Selection, sourcerevision.MarkerEntry{
			SourceRevision: a.SourceRevision,
			SourceRunID:    a.SourceRunID,
			PromoteRunID:   request.RunID,
			PromotedAt:     finishedAt,
		})
	}); err != nil {
		return fmt.Errorf("write promotion marker: %w", err)
	}
	return nil
}

func verifyWorkerPushHash(path, expected string) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open source bundle: %w", err)
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return fmt.Errorf("hash source bundle: %w", err)
	}
	actual := fmt.Sprintf("%x", hash.Sum(nil))
	if actual != strings.ToLower(expected) {
		return fmt.Errorf("source bundle hash mismatch")
	}
	return nil
}

func checkPushRevisionCapacityAtRoot(bucketRoot string) error {
	hasMarkers, err := sourcerevision.HasAnyMarkers(bucketRoot)
	if err != nil {
		return err
	}
	if !hasMarkers {
		return nil
	}
	db, err := data.OpenBucketStoreAt(bucketRoot, true)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	tx, err := beginPushCapacityTx(db)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	count, err := data.CountPromotableSourceRevisions(tx)
	if err != nil {
		return err
	}
	if count >= sourcerevision.RetentionCount {
		return ErrPushRevisionCapacity
	}
	return nil
}

// auditPendingRolloutAfterBuild best-effort persists allocation plan hashes after
// build so cat/UI reflect content and KV changes. Failures are audited only.
func auditPendingRolloutAfterBuild(audit func(string)) {
	result, err := deploy.BestEffortPreviewAfterBuild()
	if err != nil {
		audit(fmt.Sprintf("build: pending rollout preview failed: %v", err))
		return
	}
	if result.Required {
		audit("build: deployment pending")
		return
	}
	audit("build: no pending rollout")
}

func csvValues(value string) []string {
	if value == "" {
		return nil
	}
	var values []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			values = append(values, item)
		}
	}
	return values
}
