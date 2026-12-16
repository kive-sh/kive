// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package healthcheck

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"kive/bucket"
	"kive/data"
	"kive/store"
	"kive/workspace"
)

type workerDialResult struct {
	row  data.WorkerHealthStatusRow
	fail error
}

var (
	getWorkersCatalog           = data.GetWorkers
	sshPortCatalog              = bucket.SSHPort
	healthWaitSecondsFromConfig = bucket.HealthWaitSecondsFromConfig
)

// CheckWorkers verifies SSH port reachability on every worker in the catalog.
// Every worker is dialed in parallel even when some fail. Results are collected
// when collect and runID are set. Catalog reads stay on tx; dials do not hold it.
func CheckWorkers(ctx context.Context, tx store.Tx, runID string, collect *sampleCollector) error {
	if ctx == nil {
		ctx = context.Background()
	}

	workers, sshPort, err := catalogWorkers(tx)
	if err != nil {
		return err
	}
	if len(workers) == 0 {
		fmt.Println("worker health check skipped: no workers")
		return nil
	}

	rows, workerErr := dialWorkers(ctx, workers, sshPort, runID)
	collect.addWorkers(rows...)
	if err := ctx.Err(); err != nil {
		return err
	}
	return workerErr
}

func catalogWorkers(tx store.Tx) ([]string, int, error) {
	workers, err := getWorkersCatalog(tx, nil)
	if err != nil {
		return nil, 0, err
	}
	if len(workers) == 0 {
		return nil, 0, nil
	}
	sshPort, err := sshPortCatalog()
	if err != nil {
		return nil, 0, err
	}
	return workers, sshPort, nil
}

func holdWorkerDials() {
	if testHooks != nil && testHooks.HoldWorkerDials != nil {
		testHooks.HoldWorkerDials()
	}
}

func workerWaitAttempts() (int, error) {
	seconds, err := healthWaitSecondsFromConfig()
	if err != nil {
		return 0, err
	}
	if seconds < 1 {
		return 1, nil
	}
	return seconds, nil
}

// dialWorkers probes every worker once. HoldWorkerDials runs before the pass.
func dialWorkers(ctx context.Context, workers []string, sshPort int, runID string) ([]data.WorkerHealthStatusRow, error) {
	if len(workers) == 0 {
		return nil, nil
	}
	holdWorkerDials()
	return summarizeWorkerDials(probeWorkers(ctx, workers, sshPort, runID, func(err error) {
		logWorkerDialFailure(err, 0, 0)
	}), true)
}

// waitDialWorkers probes every worker, then retries only the ones that failed
// until they pass or health.wait_seconds is exhausted (one attempt per second).
func waitDialWorkers(ctx context.Context, workers []string, sshPort int, runID string) ([]data.WorkerHealthStatusRow, error) {
	return waitDialWorkersAttempts(ctx, workers, sshPort, runID, 0)
}

// waitDialWorkersAttempts is waitDialWorkers with an explicit attempt budget.
// attempts < 1 uses health.wait_seconds.
func waitDialWorkersAttempts(ctx context.Context, workers []string, sshPort int, runID string, attempts int) ([]data.WorkerHealthStatusRow, error) {
	if len(workers) == 0 {
		return nil, nil
	}
	if attempts < 1 {
		var err error
		if attempts, err = workerWaitAttempts(); err != nil {
			return nil, err
		}
	}

	holdWorkerDials()
	latest := make(map[string]data.WorkerHealthStatusRow, len(workers))
	pending := append([]string(nil), workers...)
	var lastErr error

	for attempt := 1; attempt <= attempts; attempt++ {
		results := probeWorkers(ctx, pending, sshPort, runID, func(err error) {
			logWorkerDialFailure(err, attempt, attempts)
		})
		rows, err := summarizeWorkerDials(results, false)
		for _, row := range rows {
			latest[row.WorkerIP] = row
		}
		if cerr := ctx.Err(); cerr != nil {
			return orderedWorkerRows(workers, latest), cerr
		}
		if err == nil {
			fmt.Println("worker health check passed")
			return orderedWorkerRows(workers, latest), nil
		}
		lastErr = err
		if attempt == attempts {
			break
		}
		pending = unhealthyWorkerIPs(rows)
		select {
		case <-ctx.Done():
			return orderedWorkerRows(workers, latest), ctx.Err()
		case <-time.After(waitRetryInterval):
		}
	}
	return orderedWorkerRows(workers, latest), lastErr
}

// WaitSSH retries SSH dials for the given workers until they pass or
// health.wait_seconds is exhausted. It does not run job health checks.
func WaitSSH(ctx context.Context, tx store.Tx, workers []string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	_ = tx
	pending := make([]string, 0, len(workers))
	seen := make(map[string]struct{}, len(workers))
	for _, workerIP := range workers {
		workerIP = strings.TrimSpace(workerIP)
		if workerIP == "" {
			continue
		}
		if _, ok := seen[workerIP]; ok {
			continue
		}
		seen[workerIP] = struct{}{}
		pending = append(pending, workerIP)
	}
	if len(pending) == 0 {
		return nil
	}
	sshPort, err := sshPortCatalog()
	if err != nil {
		return err
	}
	_, err = waitDialWorkers(ctx, pending, sshPort, "")
	return err
}

// WaitReboot waits until every worker's SSH port has closed, then until it
// accepts connections again. upSeconds is the budget for the host to return.
// A host that never closes its port ends the down wait and is probed as up,
// so a transient SSH reset on a live host still proceeds.
func WaitReboot(ctx context.Context, tx store.Tx, workers []string, upSeconds int) error {
	if ctx == nil {
		ctx = context.Background()
	}
	pending, sshPort, err := normalizeSSHWorkers(tx, workers)
	if err != nil || len(pending) == 0 {
		return err
	}
	if upSeconds < 1 {
		upSeconds = 1
	}
	if err := waitSSHDown(ctx, pending, sshPort, 45*time.Second); err != nil {
		return err
	}
	_, err = waitDialWorkersAttempts(ctx, pending, sshPort, "", upSeconds)
	return err
}

func normalizeSSHWorkers(tx store.Tx, workers []string) ([]string, int, error) {
	_ = tx
	pending := make([]string, 0, len(workers))
	seen := make(map[string]struct{}, len(workers))
	for _, workerIP := range workers {
		workerIP = strings.TrimSpace(workerIP)
		if workerIP == "" {
			continue
		}
		if _, ok := seen[workerIP]; ok {
			continue
		}
		seen[workerIP] = struct{}{}
		pending = append(pending, workerIP)
	}
	if len(pending) == 0 {
		return nil, 0, nil
	}
	sshPort, err := sshPortCatalog()
	if err != nil {
		return nil, 0, err
	}
	return pending, sshPort, nil
}

func waitSSHDown(ctx context.Context, workers []string, sshPort int, budget time.Duration) error {
	deadline := time.Now().Add(budget)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		results := probeWorkers(ctx, workers, sshPort, "", nil)
		if sshPortsDown(results) {
			return nil
		}
		if !time.Now().Before(deadline) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(waitRetryInterval):
		}
	}
}

func sshPortsDown(results []workerDialResult) bool {
	saw := false
	for _, item := range results {
		if item.row.WorkerIP == "" {
			continue
		}
		saw = true
		if item.fail == nil {
			return false
		}
	}
	return saw
}

func probeWorkers(ctx context.Context, workers []string, sshPort int, runID string, onFail func(error)) []workerDialResult {
	if len(workers) == 0 {
		return nil
	}
	now := time.Now().UTC()
	results := make([]workerDialResult, len(workers))
	var wg sync.WaitGroup
	for i, workerIP := range workers {
		wg.Add(1)
		go func(i int, workerIP string) {
			defer wg.Done()
			row := data.WorkerHealthStatusRow{
				WorkerIP:  workerIP,
				Status:    data.HealthStatusHealthy,
				CheckedAt: now,
				RunID:     runID,
			}
			if err := probeTCP(ctx, "", workerIP, sshPort, workspace.HealthCheckProbe{}, defaultProbeTimeout, nil); err != nil {
				probeErr := fmt.Errorf("worker %s ssh port %d: %w", workerIP, sshPort, err)
				if onFail != nil {
					onFail(probeErr)
				}
				row.Status = data.HealthStatusUnhealthy
				row.Detail = err.Error()
				results[i] = workerDialResult{row: row, fail: probeErr}
				return
			}
			results[i] = workerDialResult{row: row}
		}(i, workerIP)
	}
	wg.Wait()
	return results
}

func summarizeWorkerDials(results []workerDialResult, logPass bool) ([]data.WorkerHealthStatusRow, error) {
	rows := make([]data.WorkerHealthStatusRow, 0, len(results))
	var fails []error
	for _, item := range results {
		if item.row.WorkerIP == "" {
			continue
		}
		rows = append(rows, item.row)
		if item.fail != nil {
			fails = append(fails, item.fail)
		}
	}
	if len(fails) == 0 {
		if logPass {
			fmt.Println("worker health check passed")
		}
		return rows, nil
	}
	return rows, &WorkerHealthCheckError{Err: errors.Join(fails...)}
}

func logWorkerDialFailure(err error, attempt, attempts int) {
	if attempts > 0 && attempt < attempts {
		fmt.Printf("worker health check failed: %v (attempt %d/%d), retrying...\n", err, attempt, attempts)
		return
	}
	fmt.Printf("worker health check failed: %v\n", err)
}

func unhealthyWorkerIPs(rows []data.WorkerHealthStatusRow) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.Status != data.HealthStatusHealthy && row.WorkerIP != "" {
			out = append(out, row.WorkerIP)
		}
	}
	return out
}

func orderedWorkerRows(order []string, latest map[string]data.WorkerHealthStatusRow) []data.WorkerHealthStatusRow {
	rows := make([]data.WorkerHealthStatusRow, 0, len(order))
	for _, ip := range order {
		if row, ok := latest[ip]; ok {
			rows = append(rows, row)
		}
	}
	return rows
}
