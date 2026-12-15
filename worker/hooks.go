// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package worker

import (
	"context"

	"kive/bucket"
)

// TestHooks overrides worker side effects during tests. Clear with ClearTestHooks when done.
type TestHooks struct {
	ExecuteCommand     func(ctx context.Context, rt *bucket.Runtime, workerIP string, cmdCtx bucket.CommandContext, commands []string, env []string) error
	ExecuteFileCommand func(ctx context.Context, rt *bucket.Runtime, workerIP string, cmdCtx bucket.CommandContext, hostScriptPath string, env []string) error
}

var testHooks *TestHooks

// SetTestHooks installs worker test doubles. Not for production use.
func SetTestHooks(h *TestHooks) {
	testHooks = h
}

// ClearTestHooks removes worker test doubles.
func ClearTestHooks() {
	testHooks = nil
}
