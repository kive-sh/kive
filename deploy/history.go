// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"strings"
	"time"

	"kive/bucket"
	"kive/data"
	"kive/store"
)

func recordJobOutcome(tx store.Tx, outcomes map[string]data.DeployHistoryJob, job, outcome, reason string) {
	version, order, err := data.JobDeployMeta(tx, job)
	if err = injected(err); err != nil {
		version, order = "", 0
	}
	outcomes[job] = data.DeployHistoryJob{
		Job:             job,
		Outcome:         outcome,
		Reason:          reason,
		Version:         version,
		DeploymentOrder: order,
	}
}

// allJobsDeployedOrSkipped reports whether every deployable job either skipped
// (already complete) or deployed successfully. Missing outcomes or failed/aborted
// jobs return false so worker.json is not refreshed and generation is not persisted
// on a partial run.
func allJobsDeployedOrSkipped(deployableJobs []string, outcomes map[string]data.DeployHistoryJob) bool {
	for _, job := range deployableJobs {
		entry, ok := outcomes[job]
		if !ok {
			return false
		}
		switch entry.Outcome {
		case data.DeployHistoryOutcomeDeployed, data.DeployHistoryOutcomeSkipped:
			continue
		default:
			return false
		}
	}
	return true
}

func writeDeployHistory(
	tx store.Tx,
	rt *bucket.Runtime,
	startedAt time.Time,
	jobsFilter []string,
	opts Options,
	deployableJobs []string,
	outcomes map[string]data.DeployHistoryJob,
	deployFailures []error,
) error {
	runID := ""
	generation := 0
	if rt != nil {
		run := rt.Run()
		runID = run.RunID
		generation = run.Generation
	}
	if runID == "" {
		return nil
	}

	jobs := make([]data.DeployHistoryJob, 0, len(deployableJobs))
	for _, job := range deployableJobs {
		if entry, ok := outcomes[job]; ok {
			jobs = append(jobs, entry)
			continue
		}
		version, order, err := data.JobDeployMeta(tx, job)
		if err = injected(err); err != nil {
			version, order = "", 0
		}
		jobs = append(jobs, data.DeployHistoryJob{
			Job:             job,
			Outcome:         data.DeployHistoryOutcomeAborted,
			Reason:          "deploy_aborted",
			Version:         version,
			DeploymentOrder: order,
		})
	}

	status := data.DeployHistoryStatusSucceeded
	errSummary := ""
	cancelled := false
	for _, err := range deployFailures {
		if isCancelled(err) {
			cancelled = true
			break
		}
	}
	if cancelled {
		status = data.DeployHistoryStatusCancelled
	} else if len(deployFailures) > 0 {
		status = data.DeployHistoryStatusFailed
	}
	if joined := joinErrors("", deployFailures); joined != nil {
		errSummary = joined.Error()
		if len(errSummary) > 2000 {
			errSummary = errSummary[:2000] + "..."
		}
	}

	meta, err := data.GetBundleMeta(tx)
	if err = injected(err); err != nil {
		meta = data.BundleMeta{}
	}

	return data.InsertDeployHistory(tx, data.DeployHistoryRecord{
		RunID:          runID,
		Generation:     generation,
		StartedAt:      startedAt,
		EndedAt:        time.Now(),
		Status:         status,
		SourceRevision: data.CurrentSourceRevision(),
		BuildGitHash:   meta.BuildGitHash,
		JobsFilter:     strings.Join(jobsFilter, ","),
		Force:          opts.Force,
		Error:          errSummary,
		Jobs:           jobs,
	})
}
