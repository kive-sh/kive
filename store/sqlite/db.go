// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package sqlite

import (
	"context"
	"database/sql"
	"fmt"

	"kive/bucket"
	"kive/store"
)

// DB is a SQLite-backed store.DB. It embeds *sql.DB so tests can QueryRow
// on the connection, and Begin returns a Tx that embeds *sql.Tx.
type DB struct {
	*sql.DB
}

// New wraps an open SQLite connection.
func New(db *sql.DB) *DB {
	if db == nil {
		return nil
	}
	return &DB{DB: db}
}

// Begin starts a transaction (context.Background).
func (d *DB) Begin() (*Tx, error) {
	return d.BeginTx(context.Background(), nil)
}

// BeginTx starts a transaction with ctx and options.
func (d *DB) BeginTx(ctx context.Context, opts *sql.TxOptions) (*Tx, error) {
	if d == nil || d.DB == nil {
		return nil, bucket.DatabaseError(sql.ErrConnDone)
	}
	tx, err := d.DB.BeginTx(ctx, opts)
	if err != nil {
		return nil, bucket.DatabaseError(err)
	}
	return Wrap(tx), nil
}

// Store returns a store.DB view of this SQLite database.
func (d *DB) Store() store.DB {
	return storeDB{DB: d}
}

type storeDB struct {
	*DB
}

func (s storeDB) Begin(ctx context.Context) (store.Tx, error) {
	return s.BeginTx(ctx, nil)
}

func (s storeDB) Close() error {
	if s.DB == nil || s.DB.DB == nil {
		return nil
	}
	return s.DB.Close()
}

// Tx is a SQLite transaction implementing store.Tx. Embedding *sql.Tx keeps
// Exec/Query available for tests and leftover SQL on the SQLite path.
type Tx struct {
	*sql.Tx
}

// Wrap adapts a *sql.Tx. Commit/Rollback still go through the embedded Tx.
func Wrap(tx *sql.Tx) *Tx {
	if tx == nil {
		return nil
	}
	return &Tx{Tx: tx}
}

// SQLTx returns the underlying *sql.Tx when tx is a SQLite transaction.
func SQLTx(tx store.Tx) (*sql.Tx, bool) {
	if t, ok := tx.(*Tx); ok && t != nil {
		return t.Tx, true
	}
	return nil, false
}

// SQLDB returns the underlying *sql.DB when db is a SQLite store.
func SQLDB(db store.DB) (*sql.DB, bool) {
	if d, ok := db.(storeDB); ok && d.DB != nil {
		return d.DB.DB, true
	}
	return nil, false
}

// SQL is Exec/Query shared by *sql.Tx and *Tx (tests).
type SQL interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// WrapSQLTx wraps database/sql.Begin or sqlite.DB.Begin.
func WrapSQLTx(tx any, err error) (*Tx, error) {
	if err != nil {
		return nil, err
	}
	switch t := tx.(type) {
	case *Tx:
		return t, nil
	case *sql.Tx:
		return Wrap(t), nil
	default:
		return nil, fmt.Errorf("sqlite.WrapSQLTx: unsupported %T", tx)
	}
}

// AsTx returns a store.Tx from a SQLite transaction or an existing store.Tx.
func AsTx(v any) store.Tx {
	switch t := v.(type) {
	case store.Tx:
		return t
	case *sql.Tx:
		return Wrap(t)
	default:
		return nil
	}
}

var _ store.Tx = (*Tx)(nil)
var _ store.DB = storeDB{}

// testRowsErr, when non-nil, stands in for rows.Err() (unreachable I/O otherwise).
var testRowsErr func(*sql.Rows) error

func rowsErr(rows *sql.Rows) error {
	if testRowsErr != nil {
		return testRowsErr(rows)
	}
	return rows.Err()
}

// testScanErr, when non-nil, simulates rows.Scan failures (unreachable with sqlite3 otherwise).
var testScanErr error

func scanErr(err error) error {
	if err != nil {
		return err
	}
	return testScanErr
}
