// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package build

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"kive/bucket"
	"kive/certs"
	"kive/conf"
	"kive/data"
	"kive/kv"
	"kive/store"
	"kive/utils"
	"kive/workspace"
)

func BuildVariables(tx store.Tx, jobWorkspace workspace.Workspace, removedWorkers, removedJobs []string, deleteSecretsKV bool) error {
	workerMeta, err := workerMetaByIP(jobWorkspace)
	if err != nil {
		return err
	}
	if err := buildWorkerVariables(tx, workerMeta, removedWorkers); err != nil {
		return err
	}
	if err := buildJobVariables(tx, removedJobs, deleteSecretsKV); err != nil {
		return err
	}
	if err := buildSharedWorkerVariables(tx); err != nil {
		return err
	}
	return buildBucketVariables(tx)
}

func workerMetaByIP(jobWorkspace workspace.Workspace) (map[string]workspace.Worker, error) {
	workers, err := jobWorkspace.ListWorkers()
	if err != nil {
		return nil, err
	}
	meta := make(map[string]workspace.Worker, len(workers))
	for _, worker := range workers {
		meta[worker.Host] = worker
	}
	return meta, nil
}

func buildWorkerVariables(tx store.Tx, workerMeta map[string]workspace.Worker, removedWorkers []string) error {
	workers, err := getWorkersFn(tx, nil)
	if err != nil {
		return err
	}

	for _, workerIP := range workers {
		variables := make(map[string]string)

		workerID, err := getWorkerIDFn(tx, workerIP)
		if err != nil {
			return err
		}

		variables["worker_ip"] = workerIP
		variables["worker_id"] = workerID

		workerLabels, err := getWorkerLabelsFn(tx, workerID)
		if err != nil {
			return err
		}
		variables["labels"] = strings.Join(workerLabels, ",")

		for _, label := range workerLabels {
			labelWorkers, err := getWorkersFn(tx, []string{label})
			if err != nil {
				return err
			}
			peerWorkerIPs := utils.Difference(labelWorkers, []string{workerIP})
			if len(peerWorkerIPs) > 0 {
				variables[fmt.Sprintf("%s_peers", label)] = strings.Join(peerWorkerIPs, ",")
			}
		}

		labels, err := getLabelsFn(tx)
		if err != nil {
			return err
		}

		for _, label := range labels {
			labelWorkers, err := getWorkersFn(tx, []string{label})
			if err != nil {
				return err
			}

			allocationIndex := -1
			for i, worker := range labelWorkers {
				if worker == workerIP {
					allocationIndex = i
					break
				}
			}
			if allocationIndex >= 0 {
				variables[fmt.Sprintf("%s_allocation_index", label)] = strconv.Itoa(allocationIndex)
			}
		}

		availableCPUMHz, err := getWorkerCPUFn(tx, workerIP)
		if err != nil {
			return err
		}
		variables["worker_cpu_mhz"] = availableCPUMHz

		availableMemoryMB, err := getWorkerMemoryFn(tx, workerIP)
		if err != nil {
			return err
		}
		variables["worker_memory_mb"] = availableMemoryMB

		allocatedJobNames, err := getActiveAllocatedJobsFn(tx, workerIP)
		if err != nil {
			return err
		}
		variables["jobs"] = strings.Join(allocatedJobNames, ",")

		position, err := getWorkerPositionFn(tx, workerIP)
		if err != nil {
			return err
		}
		variables["position"] = strconv.Itoa(position)
		if worker, ok := workerMeta[workerIP]; ok && worker.Hostname != "" {
			variables["hostname"] = worker.Hostname
		}

		workerNamespace := fmt.Sprintf("kive/worker/%s", workerIP)
		err = syncKeyValues(tx, workerNamespace, variables)
		if err != nil {
			return err
		}

		tags, err := getWorkerTagsFn(tx, workerID)
		if err != nil {
			return err
		}
		tagsNamespace := fmt.Sprintf("kive/worker/%s/tags", workerIP)
		err = syncKeyValues(tx, tagsNamespace, tags)
		if err != nil {
			return err
		}
	}

	for _, workerIP := range removedWorkers {
		namespaces := []string{fmt.Sprintf("kive/worker/%s", workerIP)}
		allocatedJobNames, err := getAllocatedJobsFn(tx, workerIP)
		if err != nil {
			return err
		}

		for _, jobName := range allocatedJobNames {
			namespaces = append(namespaces, fmt.Sprintf("kive/job/%s/worker/%s", jobName, workerIP))
		}

		for _, namespace := range namespaces {
			keys, err := kvGetKeys(namespace)
			if err != nil {
				return err
			}
			for _, key := range keys {
				err := kvDelete(namespace, key)
				if err != nil {
					return err
				}
			}
		}
	}

	return nil
}

func buildSharedWorkerVariables(tx store.Tx) error {
	labels, err := getLabelsFn(tx)
	if err != nil {
		return err
	}

	sharedVariables := make(map[string]string)
	for _, label := range labels {
		labelWorkers, err := getWorkersFn(tx, []string{label})
		if err != nil {
			return err
		}

		if len(labelWorkers) > 0 {
			sharedVariables[fmt.Sprintf("%s_label_id", label)] = workspace.StableJobID(label)
			sharedVariables[fmt.Sprintf("%s_workers", label)] = strings.Join(labelWorkers, ",")
			sharedVariables[fmt.Sprintf("%s_workers_length", label)] = strconv.Itoa(len(labelWorkers))
		}
		for idx, workerIP := range labelWorkers {
			sharedVariables[fmt.Sprintf("%s_%d", label, idx)] = workerIP
		}
	}

	caCertificate, err := os.ReadFile(path.Join(bucket.SecretLocation, "ca.crt"))
	if err != nil {
		return fmt.Errorf("%w: unable to read ca.crt", bucket.ErrUnexpectedError)
	}
	sharedVariables["certs/ca.crt"] = string(caCertificate)

	trustBundle, err := certs.ReadDedupedCATrustBundle()
	if err != nil {
		return fmt.Errorf("%w: unable to read ca-trust.crt", bucket.ErrUnexpectedError)
	}
	sharedVariables[certs.WorkerCATrustKVKey] = string(trustBundle)

	return syncKeyValues(tx, "kive/worker", sharedVariables)
}

func buildBucketVariables(tx store.Tx) error {
	bucketConfig, err := bucket.LoadBucketConfVars()
	if err != nil {
		return err
	}
	portRange, err := bucket.LoadPortRange()
	if err != nil {
		return err
	}
	bucketConfig["port_range"] = fmt.Sprintf("%d,%d", portRange.Min, portRange.Max)

	jobNames, err := getJobsFn(tx)
	if err != nil {
		return err
	}

	kiveVariables := make(map[string]string)
	activeJobNames := make([]string, 0, len(jobNames))
	for _, jobName := range jobNames {
		hasActive, err := jobHasActiveAllocationsFn(tx, jobName)
		if err != nil {
			return err
		}
		if hasActive {
			activeJobNames = append(activeJobNames, jobName)
		}
		hasNonRemoved, err := jobHasNonRemovedAllocationsFn(tx, jobName)
		if err != nil {
			return err
		}
		if !hasNonRemoved {
			continue
		}
		portMap, err := getPortMapFn(tx, jobName)
		if err != nil {
			return err
		}
		for name, port := range portMap {
			kiveVariables[name] = port
		}
	}
	kiveVariables["jobs"] = strings.Join(jobNames, ",")
	kiveVariables["active_jobs"] = strings.Join(activeJobNames, ",")
	bucketID, err := getBucketIDFn(tx)
	if err != nil {
		return err
	}
	kiveVariables["bucket_id"] = bucketID

	workerIPs, err := getWorkersFn(tx, nil)
	if err != nil {
		return err
	}
	sourceIPs, err := resolveProbeSourceIPsFn(workerIPs)
	if err != nil {
		return err
	}
	kiveVariables["probe_source_ips"] = strings.Join(sourceIPs, ",")

	kiveConf, err := bucket.GetKiveConf()
	if err != nil {
		return err
	}
	kiveVariables[bucketKVUseSudo] = strconv.FormatBool(kiveConf.UseSUDO)

	err = syncKeyValues(tx, "vars/bucket", bucketConfig)
	if err != nil {
		return err
	}
	err = syncKeyValues(tx, data.BucketKVNamespace, kiveVariables)
	if err != nil {
		return err
	}

	return nil
}

func loadJobBucketConfig(jobName string) (configFileName string, settings map[string]string, err error) {
	allJobSettings := make(map[string]map[string]string)

	bucketSettings, err := bucket.LoadBucketSettings()
	if err != nil {
		return "", nil, err
	}

	configFileName = "bucket.jobs.conf"
	profile := strings.TrimSpace(bucketSettings.JobsProfile)
	if profile != "" {
		profile, err = sanitizeJobsProfile(profile)
		if err != nil {
			return "", nil, err
		}
		configFileName = bucket.JobsProfileFileName(profile)
	}
	configFilePath := path.Join(bucket.LiveLocation(), configFileName)
	// Defense in depth: never follow a path that escapes the live snapshot.
	wsAbs, err := pathAbs(bucket.LiveLocation())
	if err != nil {
		return "", nil, fmt.Errorf("%w: %w", bucket.ErrUnexpectedError, err)
	}
	cfgAbs, err := pathAbs(configFilePath)
	if err != nil {
		return "", nil, fmt.Errorf("%w: %w", bucket.ErrUnexpectedError, err)
	}
	rel, err := pathRel(wsAbs, cfgAbs)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", nil, fmt.Errorf("%w: job config path escapes data/kive", bucket.ErrInvalidBucketConf)
	}

	if _, err := os.Stat(configFilePath); err == nil {
		configFileData, err := conf.ReadBytes(configFilePath)
		if err != nil {
			return "", nil, fmt.Errorf("%w: %w", bucket.ErrUnexpectedError, err)
		}

		parsed, err := bucket.ParseBucketJobsConf(configFilePath, configFileData)
		if err != nil {
			return "", nil, fmt.Errorf("%w: %v", bucket.ErrInvalidBucketConf, err)
		}
		allJobSettings = parsed
	}

	if _, ok := allJobSettings[jobName]; !ok {
		allJobSettings[jobName] = make(map[string]string)
	}

	return configFileName, allJobSettings[jobName], nil
}

// jobShouldPurgeBuildKV reports whether build-owned job KV should be cleared.
// Jobs with no allocation rows, or with disabled-only rows, keep KV; jobs whose
// allocations are all removed are purged.
func jobShouldPurgeBuildKV(tx store.Tx, jobName string) (bool, error) {
	live, err := countJobAllocationsFn(tx, jobName, false)
	if err != nil {
		return false, err
	}
	if live > 0 {
		return false, nil
	}
	removed, err := listRemovedAllocationsFn(tx)
	if err != nil {
		return false, err
	}
	for _, row := range removed {
		if row.Job == jobName {
			return true, nil
		}
	}
	return false, nil
}

func buildJobVariables(tx store.Tx, removedJobs []string, deleteSecretsKV bool) error {
	jobNames, err := getJobsFn(tx)
	if err != nil {
		return err
	}

	for _, jobName := range jobNames {
		if deleteSecretsKV {
			hasActive, err := jobHasActiveAllocationsFn(tx, jobName)
			if err != nil {
				return err
			}
			if !hasActive {
				if err := purgeHookKVNamespaces(tx, jobName); err != nil {
					return err
				}
			}
		}

		shouldPurge, err := jobShouldPurgeBuildKV(tx, jobName)
		if err != nil {
			return err
		}
		if shouldPurge {
			if err := purgeBuildJobKVNamespaces(tx, jobName); err != nil {
				return err
			}
			continue
		}

		workersForVars, err := getActiveAllocationsOrderedFn(tx, jobName)
		if err != nil {
			return err
		}

		variables := make(map[string]string)

		jobID, err := getJobIDFn(tx, jobName)
		if err != nil {
			return err
		}
		variables["job_id"] = jobID
		variables["job_name"] = jobName

		version, err := getJobVersionFn(tx, jobName)
		if err != nil {
			return err
		}
		variables["version"] = data.NormalizeDeployVersion(version)

		jobSelectors, err := getJobSelectorsFn(tx, jobName)
		if err != nil {
			return err
		}
		variables["selectors"] = strings.Join(jobSelectors, ",")

		minMemory, maxMemory, err := getJobMemoryLimitsFn(tx, jobName)
		if err != nil {
			return err
		}
		variables["min_memory_mb"] = minMemory
		variables["max_memory_mb"] = maxMemory

		minCPU, maxCPU, err := getJobCPULimitsFn(tx, jobName)
		if err != nil {
			return err
		}
		variables["min_cpu_mhz"] = minCPU
		variables["max_cpu_mhz"] = maxCPU

		_, bucketJobSettings, err := loadJobBucketConfig(jobName)
		if err != nil {
			return err
		}

		variables["memory"], err = getJobMemoryFn(tx, jobName)
		if err != nil {
			return err
		}
		if minMemory == "0" && maxMemory == "0" {
			variables["min_memory_mb"] = variables["memory"]
			variables["max_memory_mb"] = variables["memory"]
		}

		variables["cpu"], err = getJobCPU(tx, jobName)
		if err != nil {
			return err
		}
		if minCPU == "0" && maxCPU == "0" {
			variables["min_cpu_mhz"] = variables["cpu"]
			variables["max_cpu_mhz"] = variables["cpu"]
		}

		variables["workers"] = strings.Join(workersForVars, ",")
		variables["workers_length"] = strconv.Itoa(len(workersForVars))
		for idx, workerIP := range workersForVars {
			variables[fmt.Sprintf("worker_%d", idx)] = workerIP
		}
		variables["rollout_order"] = strings.Join(workersForVars, ",")

		jobNamespace := fmt.Sprintf("kive/job/%s", jobName)
		// allocation_index_by_host is written later, after cert sync. Leaving
		// it out of this map would delete and recreate it on every rebuild.
		err = syncKeyValuesExcept(tx, jobNamespace, variables, []string{allocationIndexByHostKey})
		if err != nil {
			return err
		}

		bucketJobNamespace := fmt.Sprintf("vars/bucket/job/%s", jobName)
		jobVarsSettings, err := loadWorkspaceJobVarsFn(jobName)
		if err != nil {
			return err
		}
		err = syncKeyValues(tx, bucketJobNamespace, data.MergeJobBucketSettings(jobVarsSettings, bucketJobSettings))
		if err != nil {
			return err
		}
	}

	for _, jobName := range removedJobs {
		if err := purgeBuildJobKVNamespaces(tx, jobName); err != nil {
			return err
		}
		if err := purgeHookKVNamespaces(tx, jobName); err != nil {
			return err
		}
	}

	return nil
}

func purgeHookKVNamespaces(tx store.Tx, jobName string) error {
	for _, namespace := range data.HookKVNamespaces(jobName) {
		if err := syncKeyValues(tx, namespace, map[string]string{}); err != nil {
			return err
		}
	}
	return nil
}

func purgeBuildJobKVNamespaces(tx store.Tx, jobName string) error {
	namespaces := data.BuildJobKVNamespaces(jobName)
	allocatedWorkerIPs, err := getAllocatedWorkersFn(tx, jobName)
	if err != nil {
		return err
	}
	for _, workerIP := range allocatedWorkerIPs {
		namespaces = append(namespaces, fmt.Sprintf("kive/job/%s/worker/%s", jobName, workerIP))
	}
	for _, namespace := range namespaces {
		if err := syncKeyValues(tx, namespace, map[string]string{}); err != nil {
			return err
		}
	}
	return nil
}

// syncKeyValues updates the in-memory KV session store only. Rows land in
// kive.db later via PersistToTransaction on the catalog buildTx — do not call
// PersistSession here (that would commit outside the open catalog TX).
func syncKeyValues(tx store.Tx, namespace string, keyValues map[string]string) error {
	return syncKeyValuesExcept(tx, namespace, keyValues, nil)
}

// syncKeyValuesExcept is syncKeyValues that leaves keep keys in place. Those
// keys are owned by a later build step in the same transaction.
func syncKeyValuesExcept(_ store.Tx, namespace string, keyValues map[string]string, keep []string) error {
	var presentKeys []string
	for key, value := range keyValues {
		kv.GetStore().Put(namespace, key, value, 0)
		presentKeys = append(presentKeys, key)
	}

	existingKeys, err := kvGetKeys(namespace)
	if err != nil {
		return err
	}

	kept := make(map[string]struct{}, len(keep))
	for _, key := range keep {
		kept[key] = struct{}{}
	}
	staleKeys := utils.Difference(existingKeys, presentKeys)
	for _, staleKey := range staleKeys {
		if _, ok := kept[staleKey]; ok {
			continue
		}
		err := kvDelete(namespace, staleKey)
		if err != nil {
			return err
		}
	}

	return nil
}

// bucket.conf => vars/bucket
// workers meta => kive/worker, kive/worker/10.0.0.1
// worker tags => kive/worker/10.0.0.1/tags
// custom job variables (hooks) = vars/job/a
// vars.conf + bucket.jobs.conf => vars/bucket/job/a
// bucket.jobs.conf (memory, cpu) => kive/job/a
// job resources (memory and cpu) => kive/job/a
// ports (non-removed allocations, includes disabled) => kive/bucket
// active_jobs => kive/bucket
// job meta (workers, version, resources) => kive/job/a
// job certs => kive/job/a/worker/10.0.0.1
