// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package healthcheck

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"kive/bucket"
	"kive/data"
	"kive/store"
	"kive/worker"
)

var remoteShellLoggedForDeployStatus = worker.RemoteShellCommandLoggedContext

const (
	deployStatusSSHTimeout = 15 * time.Second
)

// deployStatusReportInterval is the wall-clock spacing for operator status during deploy gates.
var deployStatusReportInterval = 10 * time.Second

// reportDeployJobStatusFn runs make status for the operator during deploy health waits.
var reportDeployJobStatusFn = reportDeployJobStatus

// deployStatusNow is time.Now; tests may replace it.
var deployStatusNow = time.Now

func deployStatusDue(waitStarted, lastStatus, now time.Time) bool {
	if waitStarted.IsZero() {
		return false
	}
	if now.Sub(waitStarted) < deployStatusReportInterval {
		return false
	}
	if lastStatus.IsZero() {
		return true
	}
	return now.Sub(lastStatus) >= deployStatusReportInterval
}

func deployStatusWorkerIPs(tx store.Tx, job string, probeErr error, deployMode bool) []string {
	if probeErr == nil {
		return nil
	}
	ips := failedWorkerIPs(probeErr)
	if len(ips) > 0 {
		out := make([]string, 0, len(ips))
		for ip := range ips {
			out = append(out, ip)
		}
		sort.Strings(out)
		return out
	}
	if single := healthCheckFailureWorkerIP(probeErr); single != "" {
		return []string{single}
	}
	workers, err := resolveHealthWorkersFn(tx, job, deployMode)
	if err != nil {
		return nil
	}
	return append([]string(nil), workers...)
}

func runnerStatusCommand(bucketID, job string) string {
	return fmt.Sprintf(
		"python3 %s/bin/runner.py %s status --jobs %s",
		bucket.WorkerBucketPath(bucketID), bucketID, job,
	)
}

// reportDeployJobStatus streams make status on workers for the operator. Errors except
// context cancellation are ignored and do not affect the health gate.
func reportDeployJobStatus(ctx context.Context, tx store.Tx, rt *bucket.Runtime, job string, probeErr error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if rt == nil {
		return nil
	}
	bucketID, err := data.GetBucketID(tx)
	if err != nil {
		return nil
	}
	workers := deployStatusWorkerIPs(tx, job, probeErr, true)
	if len(workers) == 0 {
		return nil
	}
	command := runnerStatusCommand(bucketID, job)

	var wg sync.WaitGroup
	var cancelMu sync.Mutex
	var cancelErr error

	recordCancel := func(err error) {
		if err == nil {
			return
		}
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			return
		}
		cancelMu.Lock()
		if cancelErr == nil {
			cancelErr = err
		}
		cancelMu.Unlock()
	}

	for _, workerIP := range workers {
		if err := ctx.Err(); err != nil {
			return err
		}
		wg.Add(1)
		go func(ip string) {
			defer wg.Done()
			cmdCtx := bucket.CommandContext{
				Job:    job,
				Phase:  "health_check",
				Action: "status",
				Cmd:    command,
			}
			err := remoteShellLoggedForDeployStatus(ctx, rt, ip, command, cmdCtx, deployStatusSSHTimeout)
			if err != nil {
				if errors.Is(err, context.Canceled) {
					recordCancel(err)
					return
				}
				if ctx.Err() != nil {
					recordCancel(ctx.Err())
				}
			}
		}(workerIP)
	}
	wg.Wait()
	if cancelErr != nil {
		return cancelErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}

func maybeReportDeployJobStatus(
	ctx context.Context,
	tx store.Tx,
	rt *bucket.Runtime,
	job string,
	deployMode bool,
	probeErr error,
	waitStarted *time.Time,
	lastStatus *time.Time,
) error {
	if !deployMode || probeErr == nil {
		return nil
	}
	now := deployStatusNow()
	if (*waitStarted).IsZero() {
		*waitStarted = now
	}
	if !deployStatusDue(*waitStarted, *lastStatus, now) {
		return nil
	}
	if err := reportDeployJobStatusFn(ctx, tx, rt, job, probeErr); err != nil {
		return err
	}
	*lastStatus = now
	return nil
}