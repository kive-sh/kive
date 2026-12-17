// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"os"

	"kive/bucket"
	"kive/store"
	"kive/store/sqlite"
)

// OpenBucketStore opens the SQLite catalog for the process Location.
func OpenBucketStore(requireExists bool) (store.DB, error) {
	return OpenBucketStoreAt(bucket.Location, requireExists)
}

// OpenBucketStoreAt opens the SQLite catalog (data/kive.db) under root.
func OpenBucketStoreAt(root string, requireExists bool) (store.DB, error) {
	db, err := OpenDatabaseAt(root, requireExists)
	if err != nil {
		return nil, err
	}
	return db.Store(), nil
}

// deploySQLiteQuery is the DSN query for kive deploy: WAL, synchronous FULL, and
// BEGIN IMMEDIATE (via go-sqlite3 _txlock). Deploy holds short transactions only.
const deploySQLiteQuery = "_busy_timeout=5000&_journal_mode=WAL&_sync=2&_txlock=immediate"

// OpenBucketStoreForDeploy opens the catalog for kive deploy with durable writes
// and immediate transaction locks. Other callers should use OpenBucketStore.
func OpenBucketStoreForDeploy(requireExists bool) (store.DB, error) {
	return OpenBucketStoreForDeployAt(bucket.Location, requireExists)
}

// OpenBucketStoreForDeployAt is like OpenBucketStoreAt with deploy durability pragmas.
func OpenBucketStoreForDeployAt(root string, requireExists bool) (store.DB, error) {
	dbPath := DatabasePathAt(root)
	if requireExists {
		if _, err := os.Stat(dbPath); os.IsNotExist(err) {
			return nil, bucket.ErrNotInitialized
		}
	}
	sqlDB, err := OpenSQLite(dbPath, deploySQLiteQuery)
	if err != nil {
		return nil, err
	}
	return sqlite.New(sqlDB).Store(), nil
}

// CatalogReady reports whether this bucket has a durable catalog (kive.db).
func CatalogReady() bool {
	return DatabaseExists()
}
