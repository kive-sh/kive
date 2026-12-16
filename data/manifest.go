// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"fmt"
	"kive/store"

	"kive/bucket"
	"kive/workspace"
)

// GetJobManifestPorts loads resources.ports from a job's workspace manifest.
func GetJobManifestPorts(tx store.Tx, jobName string) (workspace.ManifestPorts, error) {
	content, err := GetJobFileContent(tx, jobName+"/"+workspace.JobConfName)
	if err != nil {
		btContent, btErr := GetJobFileContent(tx, jobName+"/"+workspace.JobConfBTName)
		if btErr != nil {
			return nil, err
		}
		vars, varsErr := NewJobTemplateVars(tx, jobName)
		if varsErr != nil {
			return nil, varsErr
		}
		content = workspace.Transpile(btContent, vars)
	}
	manifest, err := workspace.ParseJobConf(jobName+"/"+workspace.JobConfName, []byte(content))
	if err != nil {
		return nil, fmt.Errorf("%w: job %s job.conf: %w", bucket.ErrInvalidJob, jobName, err)
	}
	if manifest.Resources.Ports == nil {
		return workspace.ManifestPorts{}, nil
	}
	return manifest.Resources.Ports, nil
}
