// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"errors"
	"fmt"
	"io/fs"
	"kive/store"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"kive/bucket"
	"kive/workspace"
)

const (
	// PrometheusServerJobName is the dedicated Prometheus server job used by
	// observe auto-config and cert alert rule listing.
	PrometheusServerJobName = "kive_prometheus"
	prometheusAlertsMarker  = "/_prometheus/alerts/"
)

// PrometheusJobSummary describes _prometheus/ participation for one job.
type PrometheusJobSummary struct {
	Job        string
	Scrape     bool
	Alerts     int
	Runbooks   int
	Dashboards int
}

// PrometheusFileEntry is one file stored under job/_prometheus/.
type PrometheusFileEntry struct {
	Job  string
	Path string
	Rel  string
}

// ListPrometheusJobSummaries returns scrape/alerts/runbooks counts per job from
// workspace/jobs/*/_prometheus/.
func ListPrometheusJobSummaries(tx store.Tx, jobsFilter []string) ([]PrometheusJobSummary, error) {
	entries, err := listPrometheusFiles(tx, jobsFilter)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, nil
	}

	byJob := make(map[string]*PrometheusJobSummary)
	for _, entry := range entries {
		summary, ok := byJob[entry.Job]
		if !ok {
			summary = &PrometheusJobSummary{Job: entry.Job}
			byJob[entry.Job] = summary
		}
		switch {
		case isPrometheusScrapeRel(entry.Rel):
			summary.Scrape = true
		case strings.HasPrefix(entry.Rel, "alerts/"):
			summary.Alerts++
		case strings.HasPrefix(entry.Rel, "runbooks/"):
			summary.Runbooks++
		case strings.HasPrefix(entry.Rel, "dashboards/"):
			summary.Dashboards++
		}
	}

	out := make([]PrometheusJobSummary, 0, len(byJob))
	for _, summary := range byJob {
		out = append(out, *summary)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Job < out[j].Job })
	return out, nil
}

// ListPrometheusFiles returns _prometheus/ files from disk, optionally filtered by job.
func ListPrometheusFiles(tx store.Tx, jobsFilter []string) ([]PrometheusFileEntry, error) {
	return listPrometheusFiles(tx, jobsFilter)
}

func listPrometheusFiles(tx store.Tx, jobsFilter []string) ([]PrometheusFileEntry, error) {
	jobs, err := prometheusJobs(tx, jobsFilter)
	if err != nil {
		return nil, err
	}
	entries := make([]PrometheusFileEntry, 0)
	for _, jobName := range jobs {
		promDir := workspace.LiveJobFilePath(path.Join(jobName, "_prometheus"))
		walkErr := filepath.WalkDir(promDir, func(filePath string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				if os.IsNotExist(walkErr) {
					return nil
				}
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			info, infoErr := entryInfo(d)
			if infoErr != nil {
				return infoErr
			}
			if !info.Mode().IsRegular() {
				return nil
			}
			rel, relErr := pathRel(promDir, filePath)
			if relErr != nil {
				return relErr
			}
			rel = filepath.ToSlash(rel)
			if err := ValidateBundlePath(rel); err != nil {
				return fmt.Errorf("prometheus %s/%s: %w", jobName, rel, err)
			}
			entries = append(entries, PrometheusFileEntry{
				Job:  jobName,
				Path: path.Join(jobName, "_prometheus", rel),
				Rel:  rel,
			})
			return nil
		})
		if walkErr != nil && !os.IsNotExist(walkErr) {
			return nil, bucket.UnexpectedError(walkErr)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Job != entries[j].Job {
			return entries[i].Job < entries[j].Job
		}
		return entries[i].Path < entries[j].Path
	})
	return entries, nil
}

func prometheusJobs(tx store.Tx, jobsFilter []string) ([]string, error) {
	catalog, err := GetJobs(tx)
	if err != nil {
		return nil, err
	}
	allowed := make(map[string]struct{}, len(catalog))
	for _, job := range catalog {
		allowed[job] = struct{}{}
	}
	if len(jobsFilter) == 0 {
		sort.Strings(catalog)
		return catalog, nil
	}
	out := make([]string, 0, len(jobsFilter))
	seen := make(map[string]struct{}, len(jobsFilter))
	for _, job := range jobsFilter {
		if _, ok := allowed[job]; !ok {
			continue
		}
		if _, dup := seen[job]; dup {
			continue
		}
		seen[job] = struct{}{}
		out = append(out, job)
	}
	sort.Strings(out)
	return out, nil
}

// GetPrometheusFileContent returns one file under job/_prometheus/ by relative path.
func GetPrometheusFileContent(tx store.Tx, job, relPath string) (string, error) {
	candidates := prometheusCandidates(relPath)
	if len(candidates) == 0 {
		return "", bucket.NotFoundError("prometheus file")
	}
	var lastErr error
	for _, rel := range candidates {
		content, err := GetJobFileContent(tx, job+"/_prometheus/"+rel)
		if err == nil {
			return content, nil
		}
		if !errors.Is(err, bucket.ErrNotFound) {
			return "", err
		}
		lastErr = err
	}
	return "", lastErr
}

func prometheusRelPathCandidates(relPath string) []string {
	relPath = strings.TrimPrefix(strings.TrimSpace(relPath), "/")
	switch relPath {
	case "", "scrape", "scrape.yaml", "scrape.yml":
		return []string{"scrape.yaml", "scrape.yml"}
	case "scrape.yaml.tpl", "scrape.yml.tpl", "scrape.tpl":
		return []string{"scrape.yaml.tpl", "scrape.yml.tpl"}
	default:
		return []string{relPath}
	}
}

func isPrometheusScrapeRel(rel string) bool {
	switch rel {
	case "scrape.yaml", "scrape.yml", "scrape.yaml.tpl", "scrape.yml.tpl":
		return true
	default:
		return false
	}
}

// PrometheusAlertFileEntry indexes one alert YAML stored under _prometheus/alerts/.
type PrometheusAlertFileEntry struct {
	Job  string
	Path string
	Rel  string
}

// prometheusServerConfigPaths returns workspace paths for prometheus.yml in every template form.
func prometheusServerConfigPaths(jobName string) []string {
	return []string{
		jobName + "/prometheus.yml",
		jobName + "/prometheus.yml.bt",
		jobName + "/prometheus.yml.tpl",
		jobName + "/prometheus.yml.tpl.bt",
	}
}

// JobHasPrometheusServerConfig reports whether the job ships prometheus.yml in any template form
// (plain, .bt, .tpl, or .tpl.bt).
func JobHasPrometheusServerConfig(tx store.Tx, jobName string) (bool, error) {
	jobs, err := prometheusJobs(tx, []string{jobName})
	if err != nil {
		return false, err
	}
	if len(jobs) == 0 {
		return false, nil
	}
	for _, p := range prometheusServerConfigPaths(jobName) {
		info, err := os.Stat(workspace.LiveJobFilePath(p))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return false, bucket.UnexpectedError(err)
		}
		if info.Mode().IsRegular() {
			return true, nil
		}
	}
	return false, nil
}

// ListPrometheusAlertFiles returns alert files from workspace/jobs/*/_prometheus/alerts/.
func ListPrometheusAlertFiles(tx store.Tx) ([]PrometheusAlertFileEntry, error) {
	files, err := listPrometheusFiles(tx, nil)
	if err != nil {
		return nil, err
	}
	entries := make([]PrometheusAlertFileEntry, 0)
	for _, file := range files {
		if !strings.Contains(file.Path, prometheusAlertsMarker) {
			continue
		}
		switch {
		case strings.HasSuffix(file.Path, ".yaml"),
			strings.HasSuffix(file.Path, ".yml"),
			strings.HasSuffix(file.Path, ".yaml.bt"),
			strings.HasSuffix(file.Path, ".yml.bt"):
		default:
			continue
		}
		entries = append(entries, PrometheusAlertFileEntry(file))
	}
	return entries, nil
}

// GetJobFileContent returns one workspace/jobs file by exact path.
func GetJobFileContent(_ store.Tx, filePath string) (string, error) {
	filePath = filepath.ToSlash(filePath)
	if err := ValidateBundlePath(filePath); err != nil {
		return "", bucket.NotFoundError(filePath)
	}
	full := workspace.LiveJobFilePath(filePath)
	info, err := os.Stat(full)
	if err != nil {
		if os.IsNotExist(err) {
			return "", bucket.NotFoundError(filePath)
		}
		return "", bucket.UnexpectedError(err)
	}
	if !info.Mode().IsRegular() {
		return "", bucket.NotFoundError(filePath)
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return "", bucket.UnexpectedError(err)
	}
	return string(raw), nil
}

// ListRunbookFiles returns all runbook markdown paths on disk.
func ListRunbookFiles(tx store.Tx) ([]string, error) {
	files, err := listPrometheusFiles(tx, nil)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0)
	for _, file := range files {
		if strings.Contains(file.Path, "/_prometheus/runbooks/") && strings.HasSuffix(file.Path, ".md") {
			paths = append(paths, file.Path)
		}
	}
	return paths, nil
}

// ListDashboardPluginFiles returns in-app dashboard plugin paths (*.md, *.js) on disk.
func ListDashboardPluginFiles(tx store.Tx) ([]string, error) {
	files, err := listPrometheusFiles(tx, nil)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0)
	for _, file := range files {
		if !strings.Contains(file.Path, "/_prometheus/dashboards/") {
			continue
		}
		if strings.HasSuffix(file.Path, ".md") || strings.HasSuffix(file.Path, ".js") {
			paths = append(paths, file.Path)
		}
	}
	return paths, nil
}
