// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"context"
	"fmt"

	"kive/bucket"
	"kive/store"
)

// LatestSchemaVersion is the schema stamp this binary expects.
// Fresh databases (version 0) are created at this version. Any other stamp is
// rejected; there is no in-place upgrade.
const LatestSchemaVersion = store.LatestSchemaVersion

// CurrentBundleVersion is the source-content format understood by push.
// It changes only when the extraction contract changes incompatibly.
const CurrentBundleVersion = 6

func incompatibleSchemaError(currentVersion int) error {
	return fmt.Errorf(
		"%w: incompatible schema; remove data/kive.db and run kive init (database schema version %d, this binary supports %d)",
		bucket.ErrSchemaIncompatible,
		currentVersion,
		LatestSchemaVersion,
	)
}

// CheckSchemaVersion verifies kive.conf and kive.db exist and the schema stamp
// equals LatestSchemaVersion.
func CheckSchemaVersion() error {
	if !BucketFilesPresent() {
		return bucket.ErrNotInitialized
	}

	db, err := OpenDatabase(false)
	if err != nil {
		return err
	}
	defer func() {
		_ = db.Close()
	}()

	tx, err := db.Begin()
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	currentVersion, err := tx.SchemaVersion()
	if err != nil {
		return err
	}

	if currentVersion != LatestSchemaVersion {
		return incompatibleSchemaError(currentVersion)
	}
	return nil
}

// InitSchema creates the current catalog when the database is empty.
func InitSchema(tx store.Tx) error {
	return tx.InitSchema()
}

// SchemaVersion returns the database schema version, or 0 if unset.
func SchemaVersion(tx store.Tx) (int, error) {
	return tx.SchemaVersion()
}

// EnsureServerTables creates control-plane tables that are not part of the
// CLI catalog (deploy history). Safe to call repeatedly.
func EnsureServerTables(tx store.Tx) error {
	return tx.EnsureServerTables()
}

// EnsureServerTablesAtLocation opens the current bucket database and applies
// EnsureServerTables. Call this only from the server product.
func EnsureServerTablesAtLocation() error {
	db, err := OpenBucketStore(false)
	if err != nil {
		return err
	}
	defer func() {
		_ = db.Close()
	}()
	tx, err := db.Begin(context.Background())
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if err := EnsureServerTables(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return bucket.DatabaseError(err)
	}
	return nil
}

func skipIfCatalogTableMissing(tx store.Tx, name string) (bool, error) {
	ok, err := tx.TableExists(name)
	if err != nil {
		return false, err
	}
	return !ok, nil
}
