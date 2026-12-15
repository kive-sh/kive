// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package build

import (
	"fmt"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/store"
	"kive/workspace"
)

func ValidateWorkerResources(tx store.Tx) error {
	workers, matches, _, disable, err := workspace.LiveAllocationPlan()
	if err != nil {
		return err
	}
	requiredMem := make(map[string]float64)
	requiredCPU := make(map[string]float64)
	for _, m := range matches {
		if workspace.AllocationDisabled(m.Host, m.Job, disable) {
			continue
		}
		memStr, err := data.GetJobMemory(tx, m.Job)
		if err != nil {
			return err
		}
		cpuStr, err := getJobCPU(tx, m.Job)
		if err != nil {
			return err
		}
		mem, err := parseFloat(memStr, 64)
		if err != nil {
			return bucket.DatabaseError(err)
		}
		cpu, err := parseFloat(cpuStr, 64)
		if err != nil {
			return bucket.DatabaseError(err)
		}
		requiredMem[m.Host] += mem
		requiredCPU[m.Host] += cpu
	}

	var resourceErrors []string
	for _, w := range workers {
		requiredMemoryMB := requiredMem[w.Host]
		requiredCPUMHz := requiredCPU[w.Host]
		if requiredMemoryMB == 0 && requiredCPUMHz == 0 {
			continue
		}
		availableMemoryMB, err := data.GetWorkerMemory(tx, w.Host)
		if err != nil {
			return err
		}
		availableCPUMHz, err := data.GetWorkerCPU(tx, w.Host)
		if err != nil {
			return err
		}
		availMem, err := parseFloat(availableMemoryMB, 64)
		if err != nil {
			return bucket.DatabaseError(err)
		}
		availCPU, err := parseFloat(availableCPUMHz, 64)
		if err != nil {
			return bucket.DatabaseError(err)
		}

		if requiredMemoryMB > 0 && availMem <= 0 {
			resourceErrors = append(resourceErrors, fmt.Sprintf(
				"worker_ip %s must specify memory in workers.conf (allocated jobs require %.2f MB)",
				w.Host, requiredMemoryMB,
			))
		} else if requiredMemoryMB > 0 && availMem < requiredMemoryMB {
			resourceErrors = append(resourceErrors, fmt.Sprintf(
				"worker_ip %s, available memory is %.2f MB, required memory is %.2f MB",
				w.Host, availMem, requiredMemoryMB,
			))
		}

		if requiredCPUMHz > 0 && availCPU <= 0 {
			resourceErrors = append(resourceErrors, fmt.Sprintf(
				"worker_ip %s must specify cpu in workers.conf (allocated jobs require %.2f MHz)",
				w.Host, requiredCPUMHz,
			))
		} else if requiredCPUMHz > 0 && availCPU < requiredCPUMHz {
			resourceErrors = append(resourceErrors, fmt.Sprintf(
				"worker_ip %s, available cpu is %.2f MHz, required cpu is %.2f MHz",
				w.Host, availCPU, requiredCPUMHz,
			))
		}
	}

	if len(resourceErrors) != 0 {
		return fmt.Errorf("%w\n%s", bucket.ErrInsufficientResource, strings.Join(resourceErrors, "\n"))
	}

	return nil
}

func ValidateMinAllocationsCount(tx store.Tx, jobWorkspace *workspace.DefaultWorkspace) error {
	jobNames, err := jobWorkspace.GetJobs()
	if err != nil {
		return err
	}

	var validationErrors []string
	for _, jobName := range jobNames {
		manifest, err := jobWorkspace.GetJobManifest(jobName)
		if err != nil {
			return err
		}

		count, err := data.CountJobAllocations(tx, jobName, false)
		if err != nil {
			return err
		}
		// Skip until placement produces at least one allocation (e.g. clone before workers match).
		if count == 0 {
			continue
		}

		minCount := manifest.MinRequiredAllocations()
		if minCount == 0 || count >= minCount {
			continue
		}
		validationErrors = append(validationErrors, fmt.Sprintf(
			"job %s has %d allocation(s), min_allocations_count is %d",
			jobName, count, minCount,
		))
	}

	if len(validationErrors) != 0 {
		return fmt.Errorf("%w\n%s", bucket.ErrInsufficientAllocations, strings.Join(validationErrors, "\n"))
	}

	return nil
}
