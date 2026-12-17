// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package utils

import (
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"kive/bucket"
)

// Row is one table header or body row. Cells are printed with fmt.Sprint.
type Row []any

// Table renders a rounded Unicode box table. Header cells are uppercased.
type Table struct {
	out    io.Writer
	header []string
	rows   [][]string
}

func tableOutput() io.Writer {
	if bucket.QuietCLIOutput() {
		return io.Discard
	}
	return os.Stdout
}

// NewTable writes a rounded table to w.
func NewTable(w io.Writer, header Row) *Table {
	if w == nil {
		w = io.Discard
	}
	return &Table{out: w, header: rowStrings(header)}
}

// NewStdoutTable writes a rounded table to stdout, or discards it when the CLI is quiet.
func NewStdoutTable(header Row) *Table {
	return NewTable(tableOutput(), header)
}

// GetTable writes a rounded table to stdout, or discards it when the CLI is quiet.
func GetTable(header Row) *Table {
	return NewStdoutTable(header)
}

// AppendRow adds one body row.
func (t *Table) AppendRow(row Row) {
	t.rows = append(t.rows, rowStrings(row))
}

// AppendRows adds body rows.
func (t *Table) AppendRows(rows []Row) {
	for _, row := range rows {
		t.AppendRow(row)
	}
}

// Render writes the table, including a trailing newline.
func (t *Table) Render() {
	cols := len(t.header)
	if cols == 0 {
		return
	}
	header := make([]string, cols)
	widths := make([]int, cols)
	for i := 0; i < cols; i++ {
		header[i] = strings.ToUpper(t.header[i])
		widths[i] = utf8.RuneCountInString(header[i])
	}
	body := make([][]string, len(t.rows))
	for r, row := range t.rows {
		cells := make([]string, cols)
		for c := 0; c < cols && c < len(row); c++ {
			cells[c] = row[c]
			if n := utf8.RuneCountInString(cells[c]); n > widths[c] {
				widths[c] = n
			}
		}
		body[r] = cells
	}

	var b strings.Builder
	writeBorder(&b, widths, "╭", "┬", "╮")
	writeCells(&b, widths, header)
	writeBorder(&b, widths, "├", "┼", "┤")
	for _, cells := range body {
		writeCells(&b, widths, cells)
	}
	writeBorder(&b, widths, "╰", "┴", "╯")
	_, _ = io.WriteString(t.out, b.String())
}

func rowStrings(row Row) []string {
	out := make([]string, len(row))
	for i, cell := range row {
		out[i] = fmt.Sprint(cell)
	}
	return out
}

func writeBorder(b *strings.Builder, widths []int, left, sep, right string) {
	b.WriteString(left)
	for i, width := range widths {
		if i > 0 {
			b.WriteString(sep)
		}
		b.WriteString(strings.Repeat("─", width+2))
	}
	b.WriteString(right)
	b.WriteByte('\n')
}

func writeCells(b *strings.Builder, widths []int, cells []string) {
	b.WriteString("│")
	for i, width := range widths {
		cell := ""
		if i < len(cells) {
			cell = cells[i]
		}
		pad := width - utf8.RuneCountInString(cell)
		if pad < 0 {
			pad = 0
		}
		b.WriteByte(' ')
		b.WriteString(cell)
		b.WriteString(strings.Repeat(" ", pad))
		b.WriteString(" │")
	}
	b.WriteByte('\n')
}
