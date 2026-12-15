// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package conf

// Pos is a 1-based line/column location in a source file.
type Pos struct {
	Line   int
	Column int
}

// File is a parsed conf document.
type File struct {
	Path    string
	Version int // 0 if @version omitted
	Stmts   []Stmt
}

// Stmt is a top-level statement: a block or a bare call.
type Stmt interface {
	stmtNode()
	Pos() Pos
}

// Block is `name [id] { stmts }` or `name(args) { stmts }`.
type Block struct {
	Name    string
	ID      string // optional identifier after name
	Args    []Arg  // set for name(args) { ... }
	Body    []Stmt
	NamePos Pos
}

func (b *Block) stmtNode() { _ = b }
func (b *Block) Pos() Pos  { return b.NamePos }

// Call is `name(args...)` / `name(args...);` as a statement, or nested `name(args)` as a value.
type Call struct {
	Name    string
	Args    []Arg
	NamePos Pos
	// TrailingSem true when this call was a statement that included an optional `;`.
	TrailingSem bool
}

func (c *Call) stmtNode() { _ = c }
func (c *Call) Pos() Pos  { return c.NamePos }

// StrayStmt is a statement the parser never emits. Tests use it so walkers
// can reject a body entry that is neither a block nor a call. Do not put one
// in a config file; emit ignores statement types it does not know.
type StrayStmt struct{ At Pos }

func (s *StrayStmt) stmtNode() { _ = s }
func (s *StrayStmt) Pos() Pos  { return s.At }

// NewStrayStmt returns a statement that is neither a block nor a call.
func NewStrayStmt(line, col int) Stmt {
	return &StrayStmt{At: Pos{Line: line, Column: col}}
}

// Arg is a positional value or a keyword argument `name(value)` / nested call.
type Arg struct {
	// Name is set for keyword-style nested calls used as args when Ambiguous —
	// in this dialect, args are Values. Keyword form is Call with nested structure.
	Value Value
}

// Value is a literal or nested call.
type Value interface {
	valueNode()
	Pos() Pos
}

// StringLit is a quoted string.
type StringLit struct {
	Value string
	At    Pos
}

func (s *StringLit) valueNode() { _ = s }
func (s *StringLit) Pos() Pos   { return s.At }

// NumberLit is an integer or float token preserved as text plus parsed forms.
type NumberLit struct {
	Text    string
	Int     int64
	Float   float64
	IsFloat bool
	At      Pos
}

func (n *NumberLit) valueNode() { _ = n }
func (n *NumberLit) Pos() Pos   { return n.At }

// BoolLit is true or false.
type BoolLit struct {
	Value bool
	At    Pos
}

func (b *BoolLit) valueNode() { _ = b }
func (b *BoolLit) Pos() Pos   { return b.At }

// IdentLit is a bare identifier used as a value (rare; usually calls).
type IdentLit struct {
	Name string
	At   Pos
}

func (i *IdentLit) valueNode() { _ = i }
func (i *IdentLit) Pos() Pos   { return i.At }

// CallValue wraps a nested call used as a value (no trailing semicolon).
type CallValue struct {
	*Call
}

func (c *CallValue) valueNode() { _ = c }

// ListLit is a bracketed list of values, e.g. [1, 3, 5].
type ListLit struct {
	Elems []Value
	At    Pos
}

func (l *ListLit) valueNode() { _ = l }
func (l *ListLit) Pos() Pos   { return l.At }
