// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package kv

import "fmt"

// RolloutOrderKey is the KV key for rollout worker order under JobCatalogNamespace.
const RolloutOrderKey = "rollout_order"

// JobCatalogNamespace returns kive/job/<job> (build-synced catalog metadata).
func JobCatalogNamespace(job string) string {
	return fmt.Sprintf("kive/job/%s", job)
}

// JobWorkerNamespace returns kive/job/<job>/worker/<ip> (per-allocation metadata).
func JobWorkerNamespace(job, workerIP string) string {
	return fmt.Sprintf("kive/job/%s/worker/%s", job, workerIP)
}

// WorkerCatalogNamespace returns kive/worker/<ip> (build-synced worker metadata).
func WorkerCatalogNamespace(workerIP string) string {
	return fmt.Sprintf("kive/worker/%s", workerIP)
}
