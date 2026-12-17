// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"fmt"
	"kive/store"

	"kive/bucket"
	"kive/utils"
)

type jobResources struct {
	minMemory     string
	maxMemory     string
	currentMemory string
	minCPU        string
	maxCPU        string
	currentCPU    string
}

func loadJobResources(tx store.Tx, job string) (jobResources, error) {
	_ = tx
	jobs, err := workspaceJobSet()
	if err != nil {
		return jobResources{}, err
	}
	if _, ok := jobs[job]; !ok {
		return jobResources{}, missingRow(nil)
	}
	manifest, err := jobManifest(job)
	if err != nil {
		return jobResources{}, err
	}

	minCPU, err := utils.ParseCPUMHz(manifest.MinCPU())
	if err != nil {
		return jobResources{}, fmt.Errorf("%w: job %s %w", bucket.ErrInvalidManifest, job, err)
	}
	maxCPU, err := utils.ParseCPUMHz(manifest.MaxCPU())
	if err != nil {
		return jobResources{}, fmt.Errorf("%w: job %s %w", bucket.ErrInvalidManifest, job, err)
	}
	if minCPU != 0 && maxCPU == 0 {
		maxCPU = minCPU
	}

	minMem, err := utils.ParseMemoryMB(manifest.MinMemory())
	if err != nil {
		return jobResources{}, fmt.Errorf("%w: job %s %w", bucket.ErrInvalidManifest, job, err)
	}
	maxMem, err := utils.ParseMemoryMB(manifest.MaxMemory())
	if err != nil {
		return jobResources{}, fmt.Errorf("%w: job %s %w", bucket.ErrInvalidManifest, job, err)
	}
	if minMem != 0 && maxMem == 0 {
		maxMem = minMem
	}

	_, jobConfig, err := loadJobBucketConfig(job)
	if err != nil {
		return jobResources{}, err
	}

	requestedMem := minMem
	if raw, ok := jobConfig["memory"]; ok {
		requestedMem, err = utils.ParseMemoryMB(raw)
		if err != nil {
			return jobResources{}, err
		}
	}
	requestedCPU := minCPU
	if raw, ok := jobConfig["cpu"]; ok {
		requestedCPU, err = utils.ParseCPUMHz(raw)
		if err != nil {
			return jobResources{}, err
		}
	}

	return jobResources{
		minMemory:     formatResourceQuantity(minMem),
		maxMemory:     formatResourceQuantity(maxMem),
		currentMemory: formatResourceQuantity(requestedMem),
		minCPU:        formatResourceQuantity(minCPU),
		maxCPU:        formatResourceQuantity(maxCPU),
		currentCPU:    formatResourceQuantity(requestedCPU),
	}, nil
}
