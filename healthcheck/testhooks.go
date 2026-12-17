// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package healthcheck

import (
	"context"

	"kive/bucket"
	"kive/store"
)

// TestHooks overrides healthcheck side effects during tests. Clear with ClearTestHooks when done.
type TestHooks struct {
	// DeployHealthCheckInterceptor replaces DeployHealthCheck when set.
	DeployHealthCheckInterceptor func(
		ctx context.Context,
		tx store.Tx,
		rt *bucket.Runtime,
		wait bool,
		job string,
		verbose bool,
	) error
	// HoldWorkerDials, when set, runs before catalog SSH dials start.
	HoldWorkerDials func()
}

var testHooks *TestHooks

// SetTestHooks installs healthcheck test doubles. Not for production use.
func SetTestHooks(h *TestHooks) {
	testHooks = h
}

// ClearTestHooks removes healthcheck test doubles.
func ClearTestHooks() {
	testHooks = nil
}
