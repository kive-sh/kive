// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package kv

import (
	"errors"
	"fmt"

	"kive/workspace"
)

var (
	jobLookupStoreGet = func(store *Store, namespace, key string) (Entry, error) { return store.Get(namespace, key, 0) }
	jobSecretStoreGet = func(store *Store, namespace, key string, version int) (string, error) {
		return store.GetSecret(namespace, key, version)
	}
	secretKVDelete = func(store *Store, namespace, key string) error { return store.Delete(namespace, key) }
)

// MaterializeSecrets writes a job's secrets block into the KV store.
// The bool reports whether any secret was written.
func MaterializeSecrets(job string, specs []workspace.SecretSpec) (bool, error) {
	if len(specs) == 0 {
		return false, nil
	}
	store, err := RequireStore()
	if err != nil {
		return false, err
	}
	wrote, err := workspace.ApplySecretSpecs(job, specs, jobSettingLookup(store, job), jobSecretGet(store), jobSecretPut(store))
	return wrote, err
}

// RequestSecretRotation marks rotate(...) flags requested for the next deploy.
func RequestSecretRotation(job string, specs []workspace.SecretSpec) (bool, error) {
	if len(specs) == 0 {
		return false, fmt.Errorf("secrets: job %s has no secrets block", job)
	}
	store, err := RequireStore()
	if err != nil {
		return false, err
	}
	return workspace.RequestSecretRotation(job, specs, jobSecretGet(store), jobSecretPut(store))
}

// FinishSecretRotations commits staged rotate(...) flags after deploy verifies
// the new secrets (applied digests, clear the flag).
func FinishSecretRotations(job string, specs []workspace.SecretSpec) (bool, error) {
	if len(specs) == 0 {
		return false, nil
	}
	store, err := RequireStore()
	if err != nil {
		return false, err
	}
	return workspace.FinishSecretRotations(job, specs, jobSettingLookup(store, job), jobSecretGet(store), jobSecretPut(store), jobSecretDelete(store))
}

func jobSettingLookup(store *Store, job string) func(key string) (string, error) {
	return func(key string) (string, error) {
		entry, err := jobLookupStoreGet(store, "vars/bucket/job/"+job, key)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return "", nil
			}
			return "", err
		}
		return entry.Value, nil
	}
}

func jobSecretGet(store *Store) func(job, key string) (string, error) {
	return func(owner, key string) (string, error) {
		value, err := jobSecretStoreGet(store, SecretJobNamespace(owner), key, 0)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return "", nil
			}
			return "", err
		}
		return value, nil
	}
}

func jobSecretPut(store *Store) func(job, key, value string) error {
	return func(owner, key, value string) error {
		if err := store.PutSecret(SecretJobNamespace(owner), key, value, 0); err != nil {
			return fmt.Errorf("secrets: %s/%s: %w", owner, key, err)
		}
		return nil
	}
}

func jobSecretDelete(store *Store) func(job, key string) error {
	return func(owner, key string) error {
		err := secretKVDelete(store, SecretJobNamespace(owner), key)
		if err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrNamespaceNotFound) {
			return fmt.Errorf("secrets: delete %s/%s: %w", owner, key, err)
		}
		return nil
	}
}
