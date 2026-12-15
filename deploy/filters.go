// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"strings"

	"kive/utils"
)

func normalizeJobFilter(jobsFilter []string) []string {
	if len(jobsFilter) == 0 {
		return nil
	}
	return utils.Unique(jobsFilter)
}

func selectJobsForDeploy(availableJobs, jobsFilter []string) []string {
	jobsFilter = normalizeJobFilter(jobsFilter)
	if len(jobsFilter) == 0 {
		out := make([]string, len(availableJobs))
		copy(out, availableJobs)
		return out
	}

	selected := make([]string, 0)
	filterSet := make(map[string]struct{}, len(jobsFilter))
	for _, job := range jobsFilter {
		filterSet[job] = struct{}{}
	}
	for _, job := range availableJobs {
		if _, ok := filterSet[job]; ok {
			selected = append(selected, job)
		}
	}
	return selected
}

// includeUpgradeUpstreams adds upstream jobs that a selected job names in
// upgrade_after when that upstream still needs a rollout. The result stays in
// catalog order. added is the upstreams that were not already selected.
func includeUpgradeUpstreams(available, selected []string, after map[string]string, needs map[string]bool) (out []string, added []string) {
	want := make(map[string]struct{}, len(selected))
	for _, job := range selected {
		want[job] = struct{}{}
	}
	availableSet := make(map[string]struct{}, len(available))
	for _, job := range available {
		availableSet[job] = struct{}{}
	}
	for grew := true; grew; {
		grew = false
		for _, job := range available {
			if _, ok := want[job]; !ok {
				continue
			}
			upstream := strings.TrimSpace(after[job])
			if upstream == "" {
				continue
			}
			if _, ok := availableSet[upstream]; !ok {
				continue
			}
			if _, ok := want[upstream]; ok {
				continue
			}
			if !needs[upstream] {
				continue
			}
			want[upstream] = struct{}{}
			added = append(added, upstream)
			grew = true
		}
	}
	out = make([]string, 0, len(want))
	for _, job := range available {
		if _, ok := want[job]; ok {
			out = append(out, job)
		}
	}
	return out, added
}

func jobInFilter(job string, jobsFilter []string) bool {
	if len(jobsFilter) == 0 {
		return true
	}
	for _, filtered := range jobsFilter {
		if filtered == job {
			return true
		}
	}
	return false
}

func parseJobsCSV(jobsCSV string) []string {
	jobsCSV = strings.TrimSpace(jobsCSV)
	if jobsCSV == "" {
		return nil
	}
	parts := strings.Split(jobsCSV, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return utils.Unique(out)
}
