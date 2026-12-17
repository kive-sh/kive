// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"kive/store"
)

// GetAllocationHash returns staged and promoted plan hashes for an allocation.
// ok is false when no hash row exists yet.
func GetAllocationHash(tx store.Tx, allocID string) (current, previous string, ok bool, err error) {
	pending, applied, _, ok, err := tx.GetAllocationHash(allocID)
	return pending, applied, ok, err
}

// GetAllocationAppliedHash returns the promoted plan digest for an allocation.
func GetAllocationAppliedHash(tx store.Tx, allocID string) (string, error) {
	_, applied, _, ok, err := tx.GetAllocationHash(allocID)
	if err != nil || !ok {
		return "", err
	}
	return applied, nil
}
