// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import "sort"

// AllocPair is a live (host, job) placement from workers.conf labels.
type AllocPair struct {
	Host string
	Job  string
}

// JobSelectors is one job's name plus placement selectors.
type JobSelectors struct {
	Name      string
	Selectors []string
}

// WorkerMatchesSelectors reports whether every selector is present on the host.
// An empty selector list never matches.
func WorkerMatchesSelectors(labels, selectors []string) bool {
	if len(selectors) == 0 {
		return false
	}
	set := make(map[string]struct{}, len(labels))
	for _, label := range labels {
		set[label] = struct{}{}
	}
	for _, selector := range selectors {
		if _, ok := set[selector]; !ok {
			return false
		}
	}
	return true
}

// AllocationDisabled reports whether disabled.conf disables this live pair.
func AllocationDisabled(host, job string, disable DisabledAllocations) bool {
	for _, workerIP := range disable.Workers {
		if workerIP == host {
			return true
		}
	}
	spec, ok := disable.Jobs[job]
	if !ok {
		return false
	}
	if len(spec.Allocations) == 0 {
		return true
	}
	for _, workerIP := range spec.Allocations {
		if workerIP == host {
			return true
		}
	}
	return false
}

// MatchAllocations returns live (host, job) pairs. Workers are visited in
// slice order; jobs in the given slice order.
func MatchAllocations(workers []Worker, jobs []JobSelectors) []AllocPair {
	matches := make([]AllocPair, 0)
	for _, w := range workers {
		for _, job := range jobs {
			if WorkerMatchesSelectors(w.Labels, job.Selectors) {
				matches = append(matches, AllocPair{Host: w.Host, Job: job.Name})
			}
		}
	}
	return matches
}

// LiveAllocationPlan loads workers.conf / job.conf matches, versions, and disabled.conf.
func LiveAllocationPlan() (workers []Worker, matches []AllocPair, versions map[string]string, disable DisabledAllocations, err error) {
	ws := Live()
	workers, err = ws.GetWorkers()
	if err != nil {
		return nil, nil, nil, DisabledAllocations{}, err
	}
	jobNames, err := ws.GetJobs()
	if err != nil {
		return nil, nil, nil, DisabledAllocations{}, err
	}
	sort.Strings(jobNames)
	jobs := make([]JobSelectors, 0, len(jobNames))
	versions = make(map[string]string, len(jobNames))
	for _, jobName := range jobNames {
		manifest, err := ws.GetJobManifest(jobName)
		if err != nil {
			return nil, nil, nil, DisabledAllocations{}, err
		}
		versions[jobName] = manifest.JobVersion()
		jobs = append(jobs, JobSelectors{
			Name:      jobName,
			Selectors: PlacementSelectors(jobName, manifest),
		})
	}
	disable, err = ws.GetDisabled()
	if err != nil {
		return nil, nil, nil, DisabledAllocations{}, err
	}
	return workers, MatchAllocations(workers, jobs), versions, disable, nil
}
