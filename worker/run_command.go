// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package worker

import (
	"context"
	"fmt"
	"strings"

	"kive/bucket"
)

// ExecuteCommand runs commands on a worker over SSH.
func ExecuteCommand(ctx context.Context, rt *bucket.Runtime, workerIP string, cmdCtx bucket.CommandContext, commands []string, env []string) error {
	workerIP = strings.TrimSpace(workerIP)
	if workerIP == "" {
		return remoteError("", fmt.Errorf("worker IP is required"))
	}

	if testHooks != nil && testHooks.ExecuteCommand != nil {
		return testHooks.ExecuteCommand(ctx, rt, workerIP, cmdCtx, commands, env)
	}

	script := bucket.BuildCommandScript(commands, env)
	if cmdCtx.Cmd == "" {
		cmdCtx.Cmd = bucket.SummarizeCommands(commands)
	}
	if cmdCtx.Action == "" {
		cmdCtx.Action = "ssh"
	}
	if err := RunRemoteScript(ctx, rt, workerIP, cmdCtx, strings.NewReader(script), false); err != nil {
		return remoteError(workerIP, err)
	}
	return nil
}

// ExecuteFileCommand runs an existing bash script (host path under the bucket) on a worker.
// Environment variables must be embedded in the script file.
func ExecuteFileCommand(ctx context.Context, rt *bucket.Runtime, workerIP string, cmdCtx bucket.CommandContext, hostScriptPath string, _ []string) error {
	workerIP = strings.TrimSpace(workerIP)
	if workerIP == "" {
		return remoteError("", fmt.Errorf("worker IP is required"))
	}

	if cmdCtx.Cmd == "" {
		cmdCtx.Cmd = hostScriptPath
	}
	if cmdCtx.Action == "" {
		cmdCtx.Action = "ssh"
	}

	if testHooks != nil && testHooks.ExecuteFileCommand != nil {
		return testHooks.ExecuteFileCommand(ctx, rt, workerIP, cmdCtx, hostScriptPath, nil)
	}

	if err := RunRemoteScriptFile(ctx, rt, workerIP, cmdCtx, hostScriptPath, false); err != nil {
		return remoteError(workerIP, err)
	}
	return nil
}
