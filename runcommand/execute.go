// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

// Package runcommand runs shell commands on bucket workers via the kive container.
package runcommand

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"kive/bucket"
	"kive/data"
	"kive/healthcheck"
	"kive/prereq"
	"kive/store"
	"kive/utils"
	"kive/worker"

	"github.com/google/uuid"
)

const healthCheckDelay = 10 * time.Second

var (
	runJobsHealthCheck            = healthcheck.RunJobsWithOptions
	checkRunCommandPrerequisites  = worker.CheckRunCommandPrerequisitesWithRuntime
	openBucketStoreFn             = data.OpenBucketStore
	checkLocalRunCommandFn        = prereq.CheckLocalRunCommand
	getWorkersFn                  = data.GetWorkers
	getJobsFn                     = data.GetJobs
	prepareHealthCheckRuntimeFn   = healthcheck.PrepareRuntime
	logRunBeginFn                 = func(rt *bucket.Runtime, extra map[string]string) error { return rt.LogRunBegin(extra) }
	mkdirTempDirFn                = os.MkdirAll
	checkReleaseStampFn           = data.CheckReleaseStamp
	getBucketGenerationFn         = data.GetBucketGeneration
	setupRuncommandRuntimeFn      = bucket.SetupRuntime
	beginBucketStoreTxFn          = func(db store.DB, ctx context.Context) (store.Tx, error) { return db.Begin(ctx) }
	runScriptWorkerSlotAcquiredFn func(context.Context, string)
)

// Execute runs a shell script on selected workers. Provide either shellCommand
// (inline text) or scriptName (workspace/commands/<name>.sh), not both.
//
// Workers are limited to batchSize (-c) concurrent SSH sessions. Without
// --health_check, workers start as slots free (streaming). With --health_check,
// workers run in fixed batches; worker SSH and jobs are health-checked after
// each batch (SSH dials retry until they pass). With rolling, batchSize is an
// optional cap on hosts per wave (0 means each job uses max_concurrent_restarts).
func Execute(workerCSV, labelCSV string, batchSize int, shellCommand, scriptName string, runHealthChecks, ignoreFailure, rolling bool) error {
	return ExecuteContext(context.Background(), workerCSV, labelCSV, batchSize, shellCommand, scriptName, runHealthChecks, ignoreFailure, rolling)
}

// ExecuteContext is like Execute but stops in-flight SSH sessions when ctx is cancelled
// (e.g. serve Activity Cancel).
func ExecuteContext(ctx context.Context, workerCSV, labelCSV string, batchSize int, shellCommand, scriptName string, runHealthChecks, ignoreFailure, rolling bool) (err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if rolling && (runHealthChecks || ignoreFailure) {
		return errRollingExclusive()
	}
	if rolling {
		if batchSize < 0 {
			return errConcurrencyTooLow()
		}
	} else if batchSize < 1 {
		return errConcurrencyTooLow()
	}
	if workerCSV != "" && labelCSV != "" {
		return errWorkersAndLabelsTogether()
	}
	if err := bucket.RequireRelease(); err != nil {
		return err
	}

	db, err := openBucketStoreFn(true)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = db.Close()
	}()

	tx, err := beginBucketStoreTxFn(db, ctx)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if err := checkReleaseStampFn(tx); err != nil {
		return err
	}

	bucketID, err := data.GetBucketID(tx)
	if err != nil {
		return err
	}

	targetWorkerIPs, err := resolveTargetWorkerIPs(tx, workerCSV, labelCSV)
	if err != nil {
		return err
	}
	if len(targetWorkerIPs) == 0 {
		return errNoTargetWorkers()
	}

	if err := checkLocalRunCommandFn(); err != nil {
		return err
	}

	conf, err := bucket.GetKiveConf()
	if err != nil {
		return err
	}

	scriptContent, err := resolveScriptContent(shellCommand, scriptName)
	if err != nil {
		return err
	}
	commandLabel := scriptCommandLabel(shellCommand, scriptName, scriptContent)

	if err := mkdirTempDirFn(bucket.TempLocation, os.ModePerm); err != nil {
		return bucket.UnexpectedError(err)
	}
	defer bucket.PruneTempDir()

	generation, err := getBucketGenerationFn(tx)
	if err != nil {
		return err
	}

	rt, err := setupRuncommandRuntimeFn(bucketID, bucket.RunContextFrom(ctx, "run_command", generation))
	if err != nil {
		return err
	}
	runStarted := time.Now()
	exitCode := 0
	defer func() {
		// Failures after the run opens — worker errors, health checks, cancel —
		// must record run_end exit=1. Several of those paths used to return
		// while exitCode was still 0, so the audit log said the run succeeded.
		if err != nil {
			exitCode = 1
		}
		_ = rt.LogRunEnd(exitCode, time.Since(runStarted), nil)
		_ = rt.Stop()
	}()
	if err := logRunBeginFn(rt, nil); err != nil {
		return err
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	if !ignoreFailure {
		if err := checkRunCommandPrerequisites(ctx, rt, targetWorkerIPs, conf.UseSUDO); err != nil {
			return err
		}
	}

	if rolling {
		return executeRolling(ctx, tx, rt, bucketID, scriptContent, commandLabel, targetWorkerIPs, batchSize)
	}

	var jobNames []string
	var cancelHealthCheck context.CancelFunc

	var onFailure func(string, error)
	if ignoreFailure {
		onFailure = printWorkerFailure
	}

	if runHealthChecks {
		jobNames, err = getJobsFn(tx)
		if err != nil {
			return err
		}
		cancelHealthCheck, err = prepareHealthCheckRuntimeFn(tx)
		if err != nil {
			return err
		}
		defer cancelHealthCheck()

		batchIterator := utils.NewBatchIterator(targetWorkerIPs, batchSize)
		var allFailures map[string]error
		for batchNumber := 1; ; batchNumber++ {
			if ctx.Err() != nil {
				return commandResult(ctx, allFailures)
			}
			workerBatch, hasMore := batchIterator()
			if !hasMore {
				break
			}

			failures := runScriptOnWorkers(ctx, rt, bucketID, scriptContent, commandLabel, workerBatch, len(workerBatch), onFailure)
			if ctx.Err() != nil {
				return commandResult(ctx, mergeWorkerFailures(allFailures, failures))
			}
			if ignoreFailure {
				allFailures = mergeWorkerFailures(allFailures, failures)
			} else if err := newRunCommandError(failures); err != nil {
				return err
			}

			if err := sleepContext(ctx, healthCheckDelay); err != nil {
				return commandResult(ctx, allFailures)
			}
			if err := runJobsHealthCheck(ctx, tx, rt, true, true, jobNames, healthcheck.CheckOptions{WaitWorkers: true}); err != nil {
				return fmt.Errorf("after worker batch %d: %w", batchNumber, err)
			}
		}

		if ignoreFailure {
			return newRunCommandError(allFailures)
		}
		return nil
	}

	failures := runScriptOnWorkers(ctx, rt, bucketID, scriptContent, commandLabel, targetWorkerIPs, batchSize, onFailure)
	return commandResult(ctx, failures)
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func resolveTargetWorkerIPs(tx store.Tx, workerCSV, labelCSV string) ([]string, error) {
	workerFilter := parseCSVList(workerCSV)
	labelFilter := parseCSVList(labelCSV)

	switch {
	case len(workerFilter) > 0:
		bucketWorkerIPs, err := getWorkersFn(tx, nil)
		if err != nil {
			return nil, err
		}

		unknownWorkers := utils.Difference(workerFilter, bucketWorkerIPs)
		if len(unknownWorkers) > 0 {
			return nil, errUnknownWorkers(unknownWorkers)
		}
		return utils.Unique(workerFilter), nil

	case len(labelFilter) > 0:
		workerIPs, err := getWorkersFn(tx, labelFilter)
		if err != nil {
			return nil, err
		}
		return utils.Unique(workerIPs), nil

	default:
		workerIPs, err := getWorkersFn(tx, nil)
		if err != nil {
			return nil, err
		}
		return utils.Unique(workerIPs), nil
	}
}

func parseCSVList(csv string) []string {
	if csv == "" {
		return nil
	}

	parts := strings.Split(csv, ",")
	values := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			values = append(values, part)
		}
	}
	return values
}

func resolveScriptContent(shellCommand, scriptName string) ([]byte, error) {
	inline := strings.TrimSpace(shellCommand)
	name := strings.TrimSpace(scriptName)
	switch {
	case inline != "" && name != "":
		return nil, errCommandAndScriptTogether()
	case inline != "":
		return []byte(inline), nil
	case name != "":
		return loadNamedScript(name)
	default:
		return nil, errCommandRequired()
	}
}

// ListScripts returns sorted script names from workspace/commands/*.sh.
// A missing directory yields an empty list.
func ListScripts() ([]string, error) {
	entries, err := os.ReadDir(bucket.LiveCommandsLocation())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, bucket.UnexpectedError(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		fileName := entry.Name()
		if !strings.HasSuffix(fileName, ".sh") {
			continue
		}
		name := strings.TrimSuffix(fileName, ".sh")
		if err := data.ValidateCommandScriptName(name); err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

func loadNamedScript(name string) ([]byte, error) {
	if err := data.ValidateCommandScriptName(name); err != nil {
		return nil, err
	}
	commandFilePath := path.Join(bucket.LiveCommandsLocation(), name+".sh")
	content, err := os.ReadFile(commandFilePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, errUnknownScript(name)
		}
		return nil, bucket.UnexpectedError(err)
	}
	if len(strings.TrimSpace(string(content))) == 0 {
		return nil, errEmptyCommand()
	}
	return content, nil
}

// runScriptOnWorkers runs the script on workerIPs with at most concurrency parallel
// SSH sessions. The next worker starts as soon as a slot frees. Cancelling ctx stops
// in-flight SSH (CommandContext) and skips workers not yet started.
func runScriptOnWorkers(
	ctx context.Context,
	rt *bucket.Runtime,
	bucketID string,
	scriptContent []byte,
	commandLabel string,
	workerIPs []string,
	concurrency int,
	onFailure func(string, error),
) map[string]error {
	workerIPs = utils.Unique(workerIPs)
	if len(workerIPs) == 0 {
		return nil
	}
	if concurrency < 1 {
		concurrency = 1
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var waitGroup sync.WaitGroup
	var failureMu sync.Mutex
	failures := make(map[string]error, len(workerIPs))
	sem := make(chan struct{}, concurrency)

workerLoop:
	for _, workerIP := range workerIPs {
		if err := ctx.Err(); err != nil {
			break
		}

		waitGroup.Add(1)
		select {
		case <-ctx.Done():
			waitGroup.Done()
			break workerLoop
		case sem <- struct{}{}:
		}
		if runScriptWorkerSlotAcquiredFn != nil {
			runScriptWorkerSlotAcquiredFn(ctx, workerIP)
		}

		go func(targetWorkerIP string) {
			defer waitGroup.Done()
			defer func() { <-sem }()

			if err := ctx.Err(); err != nil {
				// Slot was acquired after cancel. The command never started.
				return
			}

			if err := runScriptOnWorker(ctx, rt, bucketID, scriptContent, commandLabel, targetWorkerIP); err != nil {
				failureMu.Lock()
				failures[targetWorkerIP] = err
				failureMu.Unlock()
				if onFailure != nil {
					onFailure(targetWorkerIP, err)
				}
			}
		}(workerIP)
	}

	waitGroup.Wait()
	return failures
}

func runScriptOnWorker(ctx context.Context, rt *bucket.Runtime, bucketID string, scriptContent []byte, commandLabel, targetWorkerIP string) error {
	commandFilePath, err := writeWorkerCommandScript(bucketID, targetWorkerIP, scriptContent)
	if err != nil {
		return fmt.Errorf("create command script: %w", err)
	}
	defer func() {
		_ = os.Remove(commandFilePath)
	}()

	if strings.TrimSpace(commandLabel) == "" {
		commandLabel = scriptCommandLabel("", "", scriptContent)
	}

	return worker.ExecuteFileCommand(ctx, rt, targetWorkerIP, bucket.CommandContext{
		Phase:  "run_command",
		Action: "ssh",
		Cmd:    commandLabel,
	}, commandFilePath, nil)
}

func writeWorkerCommandScript(bucketID, workerIP string, scriptContent []byte) (string, error) {
	// Unique name per invocation so concurrent workers never clobber the same script file.
	scriptFileName := fmt.Sprintf("command-%s-%s.sh", sanitizeWorkerIPForFilename(workerIP), uuid.NewString())
	scriptFilePath := path.Join(bucket.TempLocation, scriptFileName)

	// Start in the worker's bucket directory so relative paths (jobs/<job>/...) resolve as
	// expected. Fall back to the SSH login directory when the bucket has not been deployed
	// yet (e.g. host bootstrap via run_command before the first kive deploy).
	// HUP/INT/TERM kill the whole process group so cancel (SSH disconnect) stops children
	// like vmstat, not only the outer bash.
	prefix := strings.Join([]string{
		fmt.Sprintf("export BUCKET_ID=%s", shellQuote(bucketID)),
		fmt.Sprintf("export WORKER_IP=%s", shellQuote(workerIP)),
		fmt.Sprintf("cd %s 2>/dev/null || true", shellQuote(bucket.WorkerBucketPath(bucketID))),
		"trap 'kill 0 2>/dev/null' HUP INT TERM",
	}, "\n")

	fileContent := prefix + "\n" + string(scriptContent)
	if err := os.WriteFile(scriptFilePath, []byte(fileContent), 0o644); err != nil {
		return "", bucket.UnexpectedError(err)
	}

	return scriptFilePath, nil
}

func sanitizeWorkerIPForFilename(workerIP string) string {
	replacer := strings.NewReplacer(".", "_", ":", "_", "/", "_", " ", "_")
	return replacer.Replace(workerIP)
}

// shellQuote wraps a value for a single-quoted POSIX shell argument so
// catalog-derived values (bucket id, worker ip) cannot break out of the
// generated script prefix.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}

func scriptCommandLabel(shellCommand, scriptName string, content []byte) string {
	if name := strings.TrimSpace(scriptName); name != "" {
		return "workspace/commands/" + name + ".sh"
	}
	text := strings.TrimSpace(shellCommand)
	if text == "" {
		text = strings.TrimSpace(string(content))
	}
	if text == "" {
		return "run_command"
	}
	return bucket.SummarizeCommands([]string{text})
}

// commandResult is the error returned after a worker batch. Cancellation is
// the primary error so callers can detect it; real worker failures that
// already happened are still included. Workers that only failed because the
// run was cancelled are not reported as command failures.
func commandResult(ctx context.Context, failures map[string]error) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			if workerErr := newRunCommandError(nonContextFailures(failures)); workerErr != nil {
				return fmt.Errorf("%w\n%w", err, workerErr)
			}
			return err
		}
	}
	return newRunCommandError(failures)
}

func nonContextFailures(failures map[string]error) map[string]error {
	if len(failures) == 0 {
		return nil
	}
	out := make(map[string]error, len(failures))
	for workerIP, err := range failures {
		if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			continue
		}
		out[workerIP] = err
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func mergeWorkerFailures(into, from map[string]error) map[string]error {
	if len(from) == 0 {
		return into
	}
	if into == nil {
		into = make(map[string]error, len(from))
	}
	for workerIP, err := range from {
		into[workerIP] = err
	}
	return into
}
