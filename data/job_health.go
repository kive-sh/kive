// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"kive/store"

	"kive/workspace"
)

// GetJobHealthCheck loads the built-in health_check spec for a job (nil when unset).
func GetJobHealthCheck(tx store.Tx, jobName string) (*workspace.ManifestHealthCheck, error) {
	_ = tx
	jobs, err := workspaceJobSet()
	if err != nil {
		return nil, err
	}
	if _, ok := jobs[jobName]; !ok {
		return nil, nil
	}
	manifest, err := jobManifest(jobName)
	if err != nil {
		return nil, err
	}
	if manifest.HealthCheck == nil {
		return nil, nil
	}
	spec := *manifest.HealthCheck
	spec.Normalize()
	if !spec.HasAnyProbes() {
		return nil, nil
	}
	vars, err := NewJobTemplateVars(tx, jobName)
	if err != nil {
		return nil, err
	}
	applyHealthCheckTemplate(&spec, vars)
	return &spec, nil
}

// applyHealthCheckTemplate fills catalog placeholders that job.conf.bt
// cannot know while the workspace loader only has the job folder name.
func applyHealthCheckTemplate(spec *workspace.ManifestHealthCheck, vars workspace.JobTemplateVars) {
	if spec == nil {
		return
	}
	apply := func(checks []workspace.HealthCheckProbe) {
		for i := range checks {
			checks[i].Command = workspace.Transpile(checks[i].Command, vars)
			checks[i].Path = workspace.Transpile(checks[i].Path, vars)
			checks[i].Port = workspace.Transpile(checks[i].Port, vars)
		}
	}
	if spec.Liveness != nil {
		apply(spec.Liveness.Checks)
	}
	if spec.Readiness != nil {
		apply(spec.Readiness.Checks)
	}
}
