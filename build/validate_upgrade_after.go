// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package build

import (
	"fmt"
	"strings"

	"kive/bucket"
	"kive/workspace"
)

// ValidateUpgradeAfter checks upgrade_after names a job in this build.
// A blank setting is no constraint. The edge is not part of deployment_seq,
// so it may point at a job that demands this one.
func ValidateUpgradeAfter(jobWorkspace *workspace.DefaultWorkspace, jobNames []string) error {
	manifests := make(map[string]workspace.Manifest, len(jobNames))
	for _, jobName := range jobNames {
		manifest, err := jobWorkspace.GetJobManifest(jobName)
		if err != nil {
			return err
		}
		manifests[jobName] = manifest
	}
	for _, jobName := range jobNames {
		ref := manifests[jobName].UpgradeAfter
		if ref == nil {
			continue
		}
		upstream := strings.TrimSpace(ref.Job)
		if upstream == "" {
			continue
		}
		if upstream == jobName {
			return fmt.Errorf("%w: job %s upgrade_after cannot name itself",
				bucket.ErrInvalidUpgradeAfter, jobName)
		}
		if _, ok := manifests[upstream]; !ok {
			return fmt.Errorf("%w: job %s upgrade_after unknown job %q",
				bucket.ErrInvalidUpgradeAfter, jobName, upstream)
		}
	}
	return nil
}
