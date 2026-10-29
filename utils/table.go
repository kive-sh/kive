// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package utils

import (
	"io"
	"os"

	"kive/bucket"

	"github.com/jedib0t/go-pretty/v6/table"
)

func tableOutput() io.Writer {
	if bucket.QuietCLIOutput() {
		return io.Discard
	}
	return os.Stdout
}

// NewStdoutTable creates a rounded table writer printing to stdout.
func NewStdoutTable(header table.Row) table.Writer {
	writer := table.NewWriter()
	writer.SetOutputMirror(tableOutput())
	writer.AppendHeader(header)
	writer.SetStyle(table.StyleRounded)
	return writer
}

// GetTable creates a rounded table writer printing to stdout.
func GetTable(header table.Row) table.Writer {
	return NewStdoutTable(header)
}
