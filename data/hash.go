// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"kive/store"
)

// UpdateHash stages a pending digest in build_hashes (CA / job certs).
func UpdateHash(tx store.Tx, namespace, key, hash string) error {
	return tx.UpsertBuildPendingHash(namespace, key, hash)
}

func HashChanged(tx store.Tx, namespace, key string) (bool, error) {
	pending, applied, ok, err := tx.GetBuildHash(namespace, key)
	if err != nil {
		return false, err
	}
	if !ok {
		return true, nil
	}
	return pending != applied, nil
}

func PromoteHash(tx store.Tx, namespace, key string) error {
	return tx.PromoteBuildHash(namespace, key)
}

func RemoveHash(tx store.Tx, namespace, key string) error {
	return tx.DeleteBuildHash(namespace, key)
}

func GetAppliedHash(tx store.Tx, namespace, key string) (string, error) {
	_, applied, ok, err := tx.GetBuildHash(namespace, key)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", nil
	}
	return applied, nil
}
