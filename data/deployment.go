// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"kive/store"
	"sort"

	"kive/workspace"
)

type jobDeployMeta struct {
	Name     string
	Priority int
	Seq      int
	Order    int
}

func loadJobDeployMeta(tx store.Tx) ([]jobDeployMeta, error) {
	_ = tx
	names, err := workspace.Live().GetJobs()
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	demandByJob := make(map[string][]string, len(names))
	priority := make(map[string]int, len(names))
	for _, name := range names {
		manifest, err := jobManifest(name)
		if err != nil {
			return nil, err
		}
		priority[name] = manifest.DeploymentPriority
		hooks, err := ActiveJobHooks(name, manifest.ListedHooks())
		if err != nil {
			return nil, err
		}
		for _, hook := range hooks {
			if hook.Demands.Job == "" {
				continue
			}
			demandByJob[name] = append(demandByJob[name], hook.Demands.Job)
		}
	}
	seqs := deploymentSequence(names, demandByJob)
	metas := make([]jobDeployMeta, 0, len(names))
	for _, name := range names {
		metas = append(metas, jobDeployMeta{
			Name:     name,
			Priority: priority[name],
			Seq:      seqs[name],
		})
	}
	sort.SliceStable(metas, func(i, j int) bool {
		if metas[i].Priority != metas[j].Priority {
			return metas[i].Priority > metas[j].Priority
		}
		if metas[i].Seq != metas[j].Seq {
			return metas[i].Seq < metas[j].Seq
		}
		return metas[i].Name < metas[j].Name
	})
	for i := range metas {
		metas[i].Order = i
	}
	return metas, nil
}

func deploymentSequence(jobNames []string, demandByJob map[string][]string) map[string]int {
	memo := make(map[string]int, len(jobNames))
	visiting := make(map[string]bool, len(jobNames))
	var walk func(string) int
	walk = func(job string) int {
		if seq, ok := memo[job]; ok {
			return seq
		}
		if visiting[job] {
			return 0
		}
		visiting[job] = true
		maxSeq := 0
		for _, demand := range demandByJob[job] {
			n := walk(demand) + 1
			if n > maxSeq {
				maxSeq = n
			}
		}
		visiting[job] = false
		memo[job] = maxSeq
		return maxSeq
	}
	out := make(map[string]int, len(jobNames))
	for _, name := range jobNames {
		out[name] = walk(name)
	}
	return out
}

func GetMaxDeploymentSeq(tx store.Tx) (int, error) {
	metas, err := loadJobDeployMeta(tx)
	if err != nil {
		return -1, err
	}
	maxSeq := 0
	for _, meta := range metas {
		if meta.Seq > maxSeq {
			maxSeq = meta.Seq
		}
	}
	return maxSeq, nil
}

func JobDeployMeta(tx store.Tx, job string) (version string, order int, err error) {
	version, err = GetJobVersion(tx, job)
	if err != nil {
		return "", 0, err
	}
	metas, err := loadJobDeployMeta(tx)
	if err != nil {
		return "", 0, err
	}
	for _, meta := range metas {
		if meta.Name == job {
			return version, meta.Order, nil
		}
	}
	return version, 0, nil
}

func hookDemandJobs(job string) ([]string, error) {
	manifest, err := jobManifest(job)
	if err != nil {
		return nil, err
	}
	hooks, err := ActiveJobHooks(job, manifest.ListedHooks())
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, hook := range hooks {
		if hook.Demands.Job == "" {
			continue
		}
		if _, ok := seen[hook.Demands.Job]; ok {
			continue
		}
		seen[hook.Demands.Job] = struct{}{}
		out = append(out, hook.Demands.Job)
	}
	return out, nil
}
