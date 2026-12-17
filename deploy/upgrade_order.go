// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"errors"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/store"
	"kive/workspace"
)

// upgradeAfterJob is the resolved upgrade_after job, or "" when the job has
// no constraint or no manifest (deploy tests seed jobs that are not kits).
func upgradeAfterJob(job string) (string, error) {
	manifest, err := workspace.Live().GetJobManifest(job)
	if err != nil {
		if errors.Is(err, bucket.ErrInvalidJob) {
			return "", nil
		}
		return "", err
	}
	if manifest.UpgradeAfter == nil {
		return "", nil
	}
	return strings.TrimSpace(manifest.UpgradeAfter.Job), nil
}

func jobHasPromotedAllocation(tx store.Tx, job string) (bool, error) {
	workers, err := data.GetActiveAllocations(tx, job)
	if err != nil {
		return false, err
	}
	for _, workerIP := range workers {
		allocID, err := data.GetAllocationID(tx, workerIP, job)
		if err != nil {
			return false, err
		}
		_, applied, _, ok, err := tx.GetAllocationHash(allocID)
		if err != nil {
			return false, err
		}
		if ok && applied != "" {
			return true, nil
		}
	}
	return false, nil
}

// expandUpgradeAfter adds upstream jobs that still need a rollout when a
// filtered deploy selected a job that upgrades after them. A nil filter means
// every job is already selected. The result stays in catalog order.
func expandUpgradeAfter(tx store.Tx, jobsFilter, selected []string) ([]string, []string, error) {
	if len(jobsFilter) == 0 || len(selected) == 0 {
		return append([]string(nil), selected...), nil, nil
	}
	ordered, err := data.GetDeployableJobsInOrder(tx)
	if err != nil {
		return nil, nil, err
	}
	available := make([]string, 0, len(ordered))
	for _, job := range ordered {
		available = append(available, job.Name)
	}
	after := make(map[string]string, len(available))
	for _, job := range available {
		upstream, err := upgradeAfterJob(job)
		if err != nil {
			return nil, nil, err
		}
		after[job] = upstream
	}
	selectedSet := make(map[string]struct{}, len(selected))
	for _, job := range selected {
		selectedSet[job] = struct{}{}
	}
	needs := map[string]bool{}
	seen := map[string]struct{}{}
	for _, job := range selected {
		upstream := after[job]
		if upstream == "" {
			continue
		}
		if _, ok := selectedSet[upstream]; ok {
			continue
		}
		if _, ok := seen[upstream]; ok {
			continue
		}
		seen[upstream] = struct{}{}
		if err := refreshPlanHashesForJob(tx, upstream); err != nil {
			return nil, nil, err
		}
		need, err := JobNeedsRollout(tx, upstream)
		if err != nil {
			return nil, nil, err
		}
		needs[upstream] = need
	}
	out, added := includeUpgradeUpstreams(available, selected, after, needs)
	return out, added, nil
}

// orderForRollout moves a job to just after its upgrade_after job when this
// job is already installed and that job still needs a rollout. A first install
// has no promoted hash, so demand order is unchanged.
func orderForRollout(tx store.Tx, jobs []string) ([]string, error) {
	inList := make(map[string]struct{}, len(jobs))
	for _, job := range jobs {
		inList[job] = struct{}{}
	}
	after := make(map[string]string)
	for _, job := range jobs {
		upstream, err := upgradeAfterJob(job)
		if err != nil {
			return nil, err
		}
		if upstream == "" {
			continue
		}
		if _, ok := inList[upstream]; !ok {
			continue
		}
		promoted, err := jobHasPromotedAllocation(tx, job)
		if err != nil {
			return nil, err
		}
		if !promoted {
			continue
		}
		needs, err := JobNeedsRollout(tx, upstream)
		if err != nil {
			return nil, err
		}
		if !needs {
			continue
		}
		after[job] = upstream
	}
	return moveAfter(jobs, after), nil
}

func moveAfter(jobs []string, after map[string]string) []string {
	out := append([]string(nil), jobs...)
	for _, job := range jobs {
		upstream := after[job]
		if upstream == "" {
			continue
		}
		jobIndex := indexOfJob(out, job)
		upstreamIndex := indexOfJob(out, upstream)
		if jobIndex < 0 || upstreamIndex < 0 || jobIndex > upstreamIndex {
			continue
		}
		out = append(out[:jobIndex], out[jobIndex+1:]...)
		upstreamIndex = indexOfJob(out, upstream)
		next := make([]string, 0, len(out)+1)
		next = append(next, out[:upstreamIndex+1]...)
		next = append(next, job)
		next = append(next, out[upstreamIndex+1:]...)
		out = next
	}
	return out
}

func indexOfJob(jobs []string, name string) int {
	for i, job := range jobs {
		if job == name {
			return i
		}
	}
	return -1
}
