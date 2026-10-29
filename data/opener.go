// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"kive/bucket"
	"kive/store"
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

// CatalogReady reports whether this bucket has a durable catalog (kive.db).
func CatalogReady() bool {
	return DatabaseExists()
}
