// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, and distribute this software.
// See the LICENSE file (The Unlicense).

package hooks

import (
	"context"
	"io"
)

type hookCommandLog struct {
	Stdout io.Writer
	Stderr io.Writer
}

type hookCommandLogKey struct{}

func withHookCommandLog(ctx context.Context, stdout, stderr io.Writer) context.Context {
	return context.WithValue(ctx, hookCommandLogKey{}, hookCommandLog{Stdout: stdout, Stderr: stderr})
}

func hookCommandLogFrom(ctx context.Context) hookCommandLog {
	logs, _ := ctx.Value(hookCommandLogKey{}).(hookCommandLog)
	return logs
}
