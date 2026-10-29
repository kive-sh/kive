// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package kv

import "kive/store"

// PurgeStaleVersions removes old key_value rows beyond MaxVersionsToKeep and optional age.
// retainDays is how long deleted/stale rows are kept; values below 0 are treated as 0.
func (s *Store) PurgeStaleVersions(tx store.Tx, retainDays int) error {
	return tx.PurgeStaleKV(MaxVersionsToKeep, retainDays)
}
