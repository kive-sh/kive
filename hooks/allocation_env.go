// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package hooks

import (
	"errors"
	"fmt"
	"strconv"

	"kive/data"
	"kive/kv"
	"kive/store"
)

var hookGetAllocationVersions = func(tx store.Tx, allocID string) (data.AllocationVersions, error) {
	return data.GetAllocationVersions(tx, allocID)
}

var hookAllocationIndexKVGet = func(store *kv.Store, namespace, key string) (kv.Entry, error) {
	return store.Get(namespace, key, 0)
}

var hookGetNonRemovedAllocationsOrdered = data.GetNonRemovedAllocationsOrdered

func allocationVersionEnvForHook(tx store.Tx, jobName, workerIP string) ([]string, error) {
	allocID, err := data.GetAllocationID(tx, workerIP, jobName)
	if err != nil {
		return nil, err
	}
	versions, err := hookGetAllocationVersions(tx, allocID)
	if err != nil {
		return nil, err
	}
	return []string{
		fmt.Sprintf("CURRENT_VERSION=%s", versions.AppliedVersion),
		fmt.Sprintf("NEW_VERSION=%s", versions.Version),
	}, nil
}

func allocationIndexForHook(tx store.Tx, jobName, workerIP string) (string, error) {
	if store := kv.GetStore(); store != nil {
		namespace := fmt.Sprintf("kive/job/%s/worker/%s", jobName, workerIP)
		key := jobName + "_allocation_index"
		entry, err := hookAllocationIndexKVGet(store, namespace, key)
		if err == nil && entry.Value != "" {
			return entry.Value, nil
		}
		if err != nil && !errors.Is(err, kv.ErrNotFound) {
			return "", err
		}
	}

	workers, err := hookGetNonRemovedAllocationsOrdered(tx, jobName)
	if err != nil {
		return "", err
	}
	for idx, ip := range workers {
		if ip == workerIP {
			return strconv.Itoa(idx), nil
		}
	}
	return "", fmt.Errorf("allocation index not found for job %s on worker %s", jobName, workerIP)
}
