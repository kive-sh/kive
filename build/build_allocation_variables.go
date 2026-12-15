// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package build

import (
	"fmt"
	"strconv"
	"strings"

	"kive/kv"
	"kive/store"
	"kive/utils"
)

// BuildJobAllocationVariables writes per-allocation KV after certs are synced.
// Call after BuildCerts so cert sync does not delete these keys.
func BuildJobAllocationVariables(tx store.Tx, removedJobs []string) error {
	jobNames, err := getJobsFn(tx)
	if err != nil {
		return err
	}

	for _, jobName := range jobNames {
		if err := syncJobAllocationVariables(tx, jobName); err != nil {
			return err
		}
	}

	for _, jobName := range removedJobs {
		allocatedWorkerIPs, err := getAllocatedWorkersFn(tx, jobName)
		if err != nil {
			return err
		}
		for _, workerIP := range allocatedWorkerIPs {
			namespace := fmt.Sprintf("kive/job/%s/worker/%s", jobName, workerIP)
			if err := syncKeyValues(tx, namespace, map[string]string{}); err != nil {
				return err
			}
		}
	}
	return nil
}

func syncJobAllocationVariables(tx store.Tx, jobName string) error {
	workers, err := getNonRemovedAllocationsOrderedFn(tx, jobName)
	if err != nil {
		return err
	}

	indexKey := jobName + "_allocation_index"
	indexes, err := stableAllocationIndexes(jobName, indexKey, workers)
	if err != nil {
		return err
	}
	if err := writeAllocationIndexMap(jobName, workers, indexes); err != nil {
		return err
	}
	for i, workerIP := range workers {
		peers := make([]string, 0, len(workers)-1)
		for _, peer := range workers {
			if peer != workerIP {
				peers = append(peers, peer)
			}
		}

		allocID, err := getAllocationIDFn(tx, workerIP, jobName)
		if err != nil {
			return err
		}

		vars := map[string]string{
			indexKey:        strconv.Itoa(indexes[i]),
			"peer_workers":  strings.Join(peers, ","),
			"allocation_id": allocID,
		}

		namespace := fmt.Sprintf("kive/job/%s/worker/%s", jobName, workerIP)
		if err := syncAllocationKeyValues(namespace, vars); err != nil {
			return err
		}
	}
	return purgeStaleJobAllocationVariables(tx, jobName)
}

// stableAllocationIndexes keeps an allocation's index once it has one.
// A host that joins later takes the next free index, so removing an earlier
// member does not renumber the survivors. Fresh clusters still start at 0.
func stableAllocationIndexes(jobName, indexKey string, workers []string) ([]int, error) {
	indexes := make([]int, len(workers))
	known := make([]bool, len(workers))
	used := map[int]struct{}{}
	for i, workerIP := range workers {
		namespace := fmt.Sprintf("kive/job/%s/worker/%s", jobName, workerIP)
		item, err := kv.GetStore().Get(namespace, indexKey, 0)
		if err != nil {
			continue
		}
		n, convErr := strconv.Atoi(strings.TrimSpace(item.Value))
		if convErr != nil || n < 0 {
			continue
		}
		if _, taken := used[n]; taken {
			return nil, fmt.Errorf("job %s allocation index %d is claimed twice", jobName, n)
		}
		used[n] = struct{}{}
		indexes[i] = n
		known[i] = true
	}
	next := 0
	for i := range workers {
		if known[i] {
			continue
		}
		for {
			if _, taken := used[next]; !taken {
				break
			}
			next++
		}
		indexes[i] = next
		used[next] = struct{}{}
		next++
	}
	return indexes, nil
}

// allocationIndexByHostKey is the job-namespace map of host to stable index.
const allocationIndexByHostKey = "allocation_index_by_host"

// writeAllocationIndexMap publishes host=index pairs on the job namespace.
// A hook can read that key. It cannot read another allocation's namespace.
// No non-removed allocations removes the key so a purged job namespace stays clear.
func writeAllocationIndexMap(jobName string, workers []string, indexes []int) error {
	namespace := "kive/job/" + jobName
	if len(workers) == 0 {
		keys, err := kvGetKeys(namespace)
		if err != nil {
			return err
		}
		for _, existing := range keys {
			if existing == allocationIndexByHostKey {
				return kvDelete(namespace, allocationIndexByHostKey)
			}
		}
		return nil
	}
	parts := make([]string, 0, len(workers))
	for i, workerIP := range workers {
		parts = append(parts, fmt.Sprintf("%s=%d", workerIP, indexes[i]))
	}
	kv.GetStore().Put(namespace, allocationIndexByHostKey, strings.Join(parts, ","), 0)
	return nil
}

func purgeStaleJobAllocationVariables(tx store.Tx, jobName string) error {
	nonRemovedWorkers, err := getNonRemovedAllocationsFn(tx, jobName)
	if err != nil {
		return err
	}
	retained := make(map[string]struct{}, len(nonRemovedWorkers))
	for _, workerIP := range nonRemovedWorkers {
		retained[workerIP] = struct{}{}
	}

	allocatedWorkers, err := getAllocatedWorkersFn(tx, jobName)
	if err != nil {
		return err
	}
	for _, workerIP := range allocatedWorkers {
		if _, ok := retained[workerIP]; ok {
			continue
		}
		namespace := fmt.Sprintf("kive/job/%s/worker/%s", jobName, workerIP)
		if err := syncKeyValues(tx, namespace, map[string]string{}); err != nil {
			return err
		}
	}
	return nil
}

// syncAllocationKeyValues updates allocation metadata without removing cert keys.
func syncAllocationKeyValues(namespace string, keyValues map[string]string) error {
	return syncNamespaceKeyValues(namespace, keyValues, syncKeyPolicyAllocation)
}

// syncCertKeyValues updates cert PEMs without removing allocation metadata keys.
func syncCertKeyValues(namespace string, keyValues map[string]string) error {
	return syncNamespaceKeyValues(namespace, keyValues, syncKeyPolicyCert)
}

type syncKeyPolicy int

const (
	syncKeyPolicyFull syncKeyPolicy = iota
	syncKeyPolicyAllocation
	syncKeyPolicyCert
)

func syncNamespaceKeyValues(namespace string, keyValues map[string]string, policy syncKeyPolicy) error {
	presentKeys := make([]string, 0, len(keyValues))
	for key, value := range keyValues {
		kv.GetStore().Put(namespace, key, value, 0)
		presentKeys = append(presentKeys, key)
	}

	existingKeys, err := kvGetKeys(namespace)
	if err != nil {
		return err
	}

	staleKeys := utils.Difference(existingKeys, presentKeys)
	for _, key := range staleKeys {
		switch policy {
		case syncKeyPolicyAllocation:
			if strings.HasPrefix(key, "certs/") {
				continue
			}
		case syncKeyPolicyCert:
			if !strings.HasPrefix(key, "certs/") {
				continue
			}
		}
		if err := kvDelete(namespace, key); err != nil {
			return err
		}
	}
	return nil
}
