// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"kive/data"
	"kive/store"
	"kive/utils/pathmatch"
	"kive/workspace"
)

const aclEnvGlobPattern = "*-acl.env"

func effectiveUpdateAction(policy string) string {
	action, _ := resolveUpdateAction(policy, nil, nil, nil, nil, true, false)
	return action
}

func resolveUpdateAction(
	policy string,
	restartGlobs, reloadGlobs []string,
	previousFiles, currentFiles data.FileManifest,
	hashChanged, versionOnly bool,
) (string, []string) {
	changed := data.DiffFileManifests(previousFiles, currentFiles)
	if onlyJobHooksChanged(changed) || onlyACLEnvChanged(changed) {
		return rolloutActionSync, nil
	}

	switch policy {
	case workspace.RestartPolicyNever:
		return rolloutActionSync, nil
	case workspace.RestartPolicyAlways:
		if len(reloadGlobs) == 0 {
			return rolloutActionRestart, nil
		}
		if versionOnly && !hashChanged {
			return rolloutActionReload, nil
		}
		if len(changed) == 0 {
			return rolloutActionReload, nil
		}
		outside := pathmatch.MatchNotAny(reloadGlobs, changed)
		if len(outside) > 0 {
			return rolloutActionRestart, outside
		}
		return rolloutActionReload, pathmatch.MatchAny(reloadGlobs, changed)
	case workspace.RestartPolicyReload:
		if versionOnly && !hashChanged {
			return rolloutActionReload, nil
		}
		if len(restartGlobs) == 0 {
			return rolloutActionReload, nil
		}
		matched := pathmatch.MatchAny(restartGlobs, changed)
		if len(matched) > 0 {
			return rolloutActionRestart, matched
		}
		return rolloutActionReload, nil
	default:
		return rolloutActionRestart, nil
	}
}

func resolveAllocationLifecycle(
	tx store.Tx,
	job, workerIP string,
	opts Options,
	policy string,
	restartGlobs, reloadGlobs []string,
	hashChanged, versionOnly bool,
) (string, []string, bool, error) {
	allocID, err := data.GetAllocationID(tx, workerIP, job)
	if err != nil {
		return "", nil, false, err
	}
	manifests, err := data.GetAllocationFileManifests(tx, allocID)
	if err != nil {
		return "", nil, false, err
	}
	changed := data.DiffFileManifests(manifests.Applied, manifests.Pending)
	hooksOnly := onlyJobHooksChanged(changed)
	action, matched := resolveUpdateAction(
		policy, restartGlobs, reloadGlobs,
		manifests.Applied, manifests.Pending,
		hashChanged, versionOnly,
	)
	return action, matched, hooksOnly, nil
}

func onlyJobHooksChanged(changed []string) bool {
	if len(changed) == 0 {
		return false
	}
	matched := pathmatch.MatchAny([]string{workspace.JobHooksGlobPattern}, changed)
	return len(matched) == len(changed)
}

func onlyACLEnvChanged(changed []string) bool {
	if len(changed) == 0 {
		return false
	}
	matched := pathmatch.MatchAny([]string{aclEnvGlobPattern}, changed)
	return len(matched) == len(changed)
}
