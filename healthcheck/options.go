// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package healthcheck

import (
	"kive/data"
	"kive/store"
)

// CheckOptions configures manifest probe targets for a health check run.
// ProbeWorkers, when non-empty, limits built-in probes (tcp/http/ssh) to that list.
// DeployMode marks a deploy-session health gate: worker scope is live promoted
// allocations (applied_hash set and not health_failed). Standalone health-check
// also probes health_failed allocations.
// Kind filters which channel to run: "" / "all", "liveness", or "readiness".
// Collect, when set with RunID, records per-allocation and worker rows in
// memory for the server product to insert into ClickHouse.
type CheckOptions struct {
	ProbeWorkers []string
	DeployMode   bool
	Kind         string
	RunID        string
	Collect      *sampleCollector
	// WaitWorkers retries failed catalog SSH dials until they pass or
	// health.wait_seconds is exhausted (one attempt per second). Used by
	// run_command --health_check. kive health_check stays a single pass.
	WaitWorkers bool
	recorder    *statusRecorder
}

// PreRollingProbeWorkers returns deployed active allocations expected to be serving
// traffic before a deploy lifecycle wave (excludes new and start-pending workers).
func PreRollingProbeWorkers(tx store.Tx, job string) ([]string, error) {
	return data.GetDeployedActiveAllocations(tx, job)
}

func resolveProbeWorkers(tx store.Tx, job string, opts CheckOptions) ([]string, error) {
	if len(opts.ProbeWorkers) > 0 {
		return opts.ProbeWorkers, nil
	}
	return resolveHealthCheckWorkers(tx, job, opts.DeployMode)
}
