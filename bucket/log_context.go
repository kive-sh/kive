// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package bucket

import (
	"context"
	"os/exec"
	"strings"

	"github.com/google/uuid"
)

type logRunIDKey struct{}

// WithLogRunID stores a run id on ctx for structured logs. Empty ids are ignored.
func WithLogRunID(ctx context.Context, runID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return ctx
	}
	return context.WithValue(ctx, logRunIDKey{}, runID)
}

const maxCommandSummaryLen = 200

// RunContext identifies one kive CLI invocation in logs.
type RunContext struct {
	RunID      string
	KiveCmd    string
	Generation int
}

// CommandContext describes one subprocess executed during a run.
type CommandContext struct {
	Job    string
	Phase  string
	Action string
	Cmd    string
	// Quiet suppresses live terminal stream lines (stdout/stderr still go to run logs).
	Quiet bool
}

// NewRunContext returns a fresh run context for kiveCmd.
func NewRunContext(kiveCmd string, generation int) RunContext {
	return RunContext{
		RunID:      newRunID(),
		KiveCmd:    kiveCmd,
		Generation: generation,
	}
}

// RunContextFrom reuses a run id from ctx when WithLogRunID set one; otherwise
// it matches NewRunContext.
func RunContextFrom(ctx context.Context, kiveCmd string, generation int) RunContext {
	if ctx != nil {
		if id, ok := ctx.Value(logRunIDKey{}).(string); ok {
			id = strings.TrimSpace(id)
			if id != "" {
				return RunContext{RunID: id, KiveCmd: kiveCmd, Generation: generation}
			}
		}
	}
	return NewRunContext(kiveCmd, generation)
}

func newRunID() string {
	return uuid.NewString()
}

// SummarizeCommands returns a one-line summary of shell commands.
func SummarizeCommands(commands []string) string {
	if len(commands) == 0 {
		return ""
	}
	if len(commands) == 1 {
		return truncateCommandSummary(commands[0])
	}
	return truncateCommandSummary(strings.Join(commands, " && "))
}

// SummarizeExecCmd returns a one-line summary of an exec.Cmd.
func SummarizeExecCmd(cmd *exec.Cmd) string {
	if cmd == nil {
		return ""
	}
	parts := make([]string, 0, len(cmd.Args)+1)
	if cmd.Path != "" {
		parts = append(parts, cmd.Path)
	}
	if len(cmd.Args) > 0 {
		parts = append(parts, cmd.Args...)
	}
	summary := strings.Join(parts, " ")
	return truncateCommandSummary(summary)
}

func truncateCommandSummary(summary string) string {
	summary = strings.Join(strings.Fields(summary), " ")
	if len(summary) <= maxCommandSummaryLen {
		return summary
	}
	return summary[:maxCommandSummaryLen-3] + "..."
}

func (c CommandContext) withDefaults(workerIP string, cmd *exec.Cmd, commands []string) CommandContext {
	out := c
	if out.Cmd == "" {
		if cmd != nil {
			out.Cmd = SummarizeExecCmd(cmd)
		} else {
			out.Cmd = SummarizeCommands(commands)
		}
	}
	if out.Action == "" && cmd != nil && len(cmd.Args) > 0 {
		out.Action = cmd.Args[0]
	}
	_ = workerIP
	return out
}
