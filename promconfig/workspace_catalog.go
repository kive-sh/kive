// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package promconfig

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/workspace"
)

var (
	prometheusFilepathAbs            = filepath.Abs
	workspacePrometheusStat          = os.Stat
	readPrometheusWorkspaceFile      = os.ReadFile
	workspaceCatalogListJobNames     = ListWorkspaceJobNames
	workspacePrometheusRelCandidates = scrapeRelCandidates
	workspaceCatalogReadDir          = os.ReadDir
	workspaceCatalogValidateJobName  = workspace.ValidateJobName
)

// JobHasWorkspacePrometheus reports whether workspace/jobs/<job>/_prometheus exists.
func JobHasWorkspacePrometheus(jobName string) bool {
	_, err := workspacePrometheusStat(JobPrometheusDir(jobName))
	return err == nil
}

// ListWorkspacePrometheusSummaries scans workspace/jobs/*/_prometheus on disk.
func ListWorkspacePrometheusSummaries(jobsFilter []string) ([]data.PrometheusJobSummary, error) {
	jobNames, err := workspaceCatalogListJobNames()
	if err != nil {
		return nil, err
	}
	filter := make(map[string]struct{}, len(jobsFilter))
	for _, job := range jobsFilter {
		filter[job] = struct{}{}
	}

	out := make([]data.PrometheusJobSummary, 0)
	for _, jobName := range jobNames {
		if len(filter) > 0 {
			if _, ok := filter[jobName]; !ok {
				continue
			}
		}
		summary, ok, err := workspacePrometheusSummary(jobName)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, summary)
		}
	}
	return out, nil
}

func workspacePrometheusSummary(jobName string) (data.PrometheusJobSummary, bool, error) {
	promDir := JobPrometheusDir(jobName)
	if _, err := workspacePrometheusStat(promDir); err != nil {
		if os.IsNotExist(err) {
			return data.PrometheusJobSummary{}, false, nil
		}
		return data.PrometheusJobSummary{}, false, err
	}

	summary := data.PrometheusJobSummary{Job: jobName}
	if HasScrapeWorkspaceFile(jobName) {
		summary.Scrape = true
	}

	alertPaths, err := ListAlertFiles(jobName)
	if err != nil {
		return data.PrometheusJobSummary{}, false, err
	}
	summary.Alerts = len(alertPaths)

	runbookSlugs, err := ListRunbookSlugs(jobName)
	if err != nil {
		return data.PrometheusJobSummary{}, false, err
	}
	summary.Runbooks = len(runbookSlugs)

	dashboardFiles, err := ListDashboardFiles(jobName)
	if err != nil {
		return data.PrometheusJobSummary{}, false, err
	}
	summary.Dashboards = len(dashboardFiles)

	if !summary.Scrape && summary.Alerts == 0 && summary.Runbooks == 0 && summary.Dashboards == 0 {
		return data.PrometheusJobSummary{}, false, nil
	}
	return summary, true, nil
}

// ReadWorkspacePrometheusFile reads job/_prometheus/<relPath> from the workspace.
func ReadWorkspacePrometheusFile(job, relPath string) (string, error) {
	relPath = NormalizePrometheusRelPath(relPath)
	candidates := workspacePrometheusRelCandidates(relPath)
	if len(candidates) == 0 {
		return "", bucket.NotFoundError("prometheus file")
	}

	promDir := JobPrometheusDir(job)
	absPromDir, err := prometheusFilepathAbs(promDir)
	if err != nil {
		return "", bucket.UnexpectedError(err)
	}

	var lastNotFound error
	for _, candidate := range candidates {
		target := filepath.Join(absPromDir, candidate)
		absTarget, err := prometheusFilepathAbs(target)
		if err != nil {
			return "", bucket.UnexpectedError(err)
		}
		if absTarget != absPromDir && !strings.HasPrefix(absTarget, absPromDir+string(os.PathSeparator)) {
			return "", fmt.Errorf("%w: invalid prometheus path %q", bucket.ErrInvalidJob, candidate)
		}

		content, err := readPrometheusWorkspaceFile(absTarget)
		if err == nil {
			return string(content), nil
		}
		if os.IsNotExist(err) {
			lastNotFound = fmt.Errorf("%w: %s/_prometheus/%s (expected %s)", bucket.ErrNotFound, job, candidate, absTarget)
			continue
		}
		return "", err
	}
	return "", lastNotFound
}

// NormalizePrometheusRelPath maps common shorthand paths to files under _prometheus/.
func NormalizePrometheusRelPath(relPath string) string {
	relPath = strings.TrimPrefix(strings.TrimSpace(relPath), "/")
	switch relPath {
	case "", "scrape", ScrapeFileName, ScrapeFileYmlName:
		return ScrapeFileName
	case ScrapeFileTplName, ScrapeFileYmlTplName, "scrape.tpl":
		return ScrapeFileTplName
	default:
		return relPath
	}
}

// ListWorkspaceJobNames returns job folder names under workspace/jobs (manifest or not).
func ListWorkspaceJobNames() ([]string, error) {
	names := make(map[string]struct{})

	manifestJobs, err := workspace.Live().ListJobNames()
	if err != nil {
		return nil, err
	}
	for _, job := range manifestJobs {
		names[job] = struct{}{}
	}

	jobsDir := path.Join(bucket.LiveLocation(), "jobs")
	entries, err := workspaceCatalogReadDir(jobsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return sortedJobNames(names), nil
		}
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			names[entry.Name()] = struct{}{}
		}
	}
	jobNames := sortedJobNames(names)
	for _, jobName := range jobNames {
		if err := workspaceCatalogValidateJobName(jobName); err != nil {
			return nil, err
		}
	}
	return jobNames, nil
}

// ListJobsWithWorkspaceScrape returns jobs that have an accepted scrape source on disk.
func ListJobsWithWorkspaceScrape(jobsFilter []string) ([]string, error) {
	jobNames, err := workspaceCatalogListJobNames()
	if err != nil {
		return nil, err
	}

	filter := make(map[string]struct{}, len(jobsFilter))
	for _, job := range jobsFilter {
		filter[job] = struct{}{}
	}

	out := make([]string, 0)
	for _, jobName := range jobNames {
		if len(filter) > 0 {
			if _, ok := filter[jobName]; !ok {
				continue
			}
		}
		if !HasScrapeWorkspaceFile(jobName) {
			continue
		}
		out = append(out, jobName)
	}
	return out, nil
}

func sortedJobNames(names map[string]struct{}) []string {
	out := make([]string, 0, len(names))
	for job := range names {
		out = append(out, job)
	}
	sort.Strings(out)
	return out
}

// MergePrometheusSummaries combines DB and workspace summaries per job.
func MergePrometheusSummaries(dbList, wsList []data.PrometheusJobSummary) []data.PrometheusJobSummary {
	byJob := make(map[string]data.PrometheusJobSummary)
	for _, summary := range dbList {
		byJob[summary.Job] = summary
	}
	for _, summary := range wsList {
		existing, ok := byJob[summary.Job]
		if !ok {
			byJob[summary.Job] = summary
			continue
		}
		existing.Scrape = existing.Scrape || summary.Scrape
		if summary.Alerts > existing.Alerts {
			existing.Alerts = summary.Alerts
		}
		if summary.Runbooks > existing.Runbooks {
			existing.Runbooks = summary.Runbooks
		}
		if summary.Dashboards > existing.Dashboards {
			existing.Dashboards = summary.Dashboards
		}
		byJob[summary.Job] = existing
	}

	out := make([]data.PrometheusJobSummary, 0, len(byJob))
	for _, summary := range byJob {
		out = append(out, summary)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Job < out[j].Job })
	return out
}
