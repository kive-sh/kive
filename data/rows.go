// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"database/sql"

	"kive/bucket"
)

func closeRows(rows *sql.Rows) error {
	if rows == nil {
		return nil
	}
	if err := closeSQLRows(rows); err != nil {
		return bucket.DatabaseError(err)
	}
	if err := rows.Err(); err != nil {
		return bucket.DatabaseError(err)
	}
	return nil
}

// RowsErr returns a database error if row iteration failed.
func RowsErr(rows *sql.Rows) error {
	return rowsErr(rows)
}

func rowsErr(rows *sql.Rows) error {
	if rows == nil {
		return nil
	}
	if err := rows.Err(); err != nil {
		return bucket.DatabaseError(err)
	}
	return nil
}
