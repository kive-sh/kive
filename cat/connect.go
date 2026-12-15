// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cat

import (
	"encoding/json"
	"os"

	"kive/bucket"
	"kive/connect"
)

// Connect prints resolved connect cards as JSON.
func Connect(jobsCSV, app string) error {
	if err := bucket.RequireRelease(); err != nil {
		return err
	}
	db, err := openCatDatabase(true)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() { _ = db.Close() }()
	tx, err := beginCatTx(db)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() { _ = tx.Rollback() }()
	jobs := parseCSVFilter(jobsCSV)
	catalog, err := connect.List(tx, jobs)
	if err != nil {
		return err
	}
	catalog = connect.FillAppSnippetVars(catalog, app)
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(catalog); err != nil {
		return err
	}
	return commitCatTx(tx)
}
