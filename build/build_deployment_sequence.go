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

func BuildDeploymentSequence(tx store.Tx) error {
	dependencies, err := loadHookDependencies(tx)
	if err != nil {
		return err
	}
	return detectCircularHookDependencies(dependencies)
}

func loadHookDependencies(tx store.Tx) (map[string][]string, error) {
	_ = tx
	names, err := workspace.Live().GetJobs()
	if err != nil {
		return nil, err
	}
	dependencies := make(map[string][]string)
	for _, jobName := range names {
		if _, ok := dependencies[jobName]; !ok {
			dependencies[jobName] = nil
		}
		manifest, err := workspace.Live().GetJobManifest(jobName)
		if err != nil {
			return nil, err
		}
		hooks, err := data.ActiveJobHooks(jobName, manifest.ListedHooks())
		if err != nil {
			return nil, err
		}
		for _, hook := range hooks {
			if hook.Demands.Job == "" {
				continue
			}
			dependencies[jobName] = append(dependencies[jobName], hook.Demands.Job)
			if _, ok := dependencies[hook.Demands.Job]; !ok {
				dependencies[hook.Demands.Job] = nil
			}
		}
	}
	return dependencies, nil
}

func detectCircularHookDependencies(dependencies map[string][]string) error {
	const (
		unseen = iota
		visiting
		complete
	)

	visitState := make(map[string]int, len(dependencies))

	var visitJob func(jobName string, path []string) error
	visitJob = func(jobName string, path []string) error {
		switch visitState[jobName] {
		case complete:
			return nil
		case visiting:
			if i := cyclePathIndex(path, jobName); i >= 0 {
				cycle := append(path[i:], jobName)
				return fmt.Errorf("%w: %s", bucket.ErrCircularHookDependency, strings.Join(cycle, " -> "))
			}
			return fmt.Errorf("%w: %s", bucket.ErrCircularHookDependency, jobName)
		}

		visitState[jobName] = visiting
		path = append(path, jobName)
		for _, demandedJobName := range dependencies[jobName] {
			if err := visitJob(demandedJobName, path); err != nil {
				return err
			}
		}
		visitState[jobName] = complete
		return nil
	}

	for jobName := range dependencies {
		if visitState[jobName] == unseen {
			if err := visitJob(jobName, nil); err != nil {
				return err
			}
		}
	}
	return nil
}
