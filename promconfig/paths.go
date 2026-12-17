// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package promconfig

import (
	"os"
	"path"
	"strings"

	"kive/workspace"
)

const (
	KVNamespace = "kive/prometheus"

	ScrapeFileName       = "scrape.yaml"
	ScrapeFileYmlName    = "scrape.yml"
	ScrapeFileTplName    = "scrape.yaml.tpl"
	ScrapeFileYmlTplName = "scrape.yml.tpl"
	AlertsDir            = "alerts"
	RunbooksDir          = "runbooks"
	DashboardsDir        = "dashboards"

	PortPlaceholderPrefix = "kive:port/"
	JobPlaceholder        = "kive:job"
	ImplicitPortKey       = "_implicit"
)

// scrapeSourceFileNames returns accepted scrape basenames (plain and .tpl).
func scrapeSourceFileNames() []string {
	return []string{ScrapeFileName, ScrapeFileYmlName, ScrapeFileTplName, ScrapeFileYmlTplName}
}

// IsScrapeRel reports whether rel is an accepted scrape file under _prometheus/.
func IsScrapeRel(rel string) bool {
	switch rel {
	case ScrapeFileName, ScrapeFileYmlName, ScrapeFileTplName, ScrapeFileYmlTplName:
		return true
	default:
		return false
	}
}

// IsScrapeTplFileName reports whether name is a scrape Go-template source.
func IsScrapeTplFileName(name string) bool {
	return name == ScrapeFileTplName || name == ScrapeFileYmlTplName
}

// JobPrometheusDir returns workspace/jobs/<job>/_prometheus.
func JobPrometheusDir(jobName string) string {
	return path.Join(workspace.LiveJobFilePath(jobName), "_prometheus")
}

// JobScrapePath returns workspace/jobs/<job>/_prometheus/scrape.yaml.
func JobScrapePath(jobName string) string {
	return path.Join(JobPrometheusDir(jobName), ScrapeFileName)
}

// JobScrapeTplPath returns workspace/jobs/<job>/_prometheus/scrape.yaml.tpl.
func JobScrapeTplPath(jobName string) string {
	return path.Join(JobPrometheusDir(jobName), ScrapeFileTplName)
}

// FindScrapeWorkspaceFile returns the basename and path of the first scrape
// source on disk. Call ValidateScrapeFiles to reject multiple sources.
func FindScrapeWorkspaceFile(jobName string) (name, absPath string, ok bool) {
	promDir := JobPrometheusDir(jobName)
	for _, fileName := range scrapeSourceFileNames() {
		filePath := path.Join(promDir, fileName)
		if _, err := os.Stat(filePath); err == nil {
			return fileName, filePath, true
		}
	}
	return "", "", false
}

// presentScrapeRelPaths returns job-relative scrape sources that exist on disk.
func presentScrapeRelPaths(jobName string) []string {
	present := make([]string, 0)
	for _, name := range scrapeSourceFileNames() {
		rel := path.Join(jobName, "_prometheus", name)
		if _, err := os.Stat(workspace.LiveJobFilePath(rel)); err == nil {
			present = append(present, rel)
		}
	}
	return present
}

// scrapeRelCandidates returns _prometheus/ basenames to try for a requested path.
func scrapeRelCandidates(relPath string) []string {
	switch relPath {
	case ScrapeFileName, ScrapeFileYmlName:
		return []string{ScrapeFileName, ScrapeFileYmlName}
	case ScrapeFileTplName, ScrapeFileYmlTplName:
		return []string{ScrapeFileTplName, ScrapeFileYmlTplName}
	default:
		if relPath == "" {
			return nil
		}
		return []string{relPath}
	}
}

// HasScrapeWorkspaceFile reports whether any accepted scrape source exists.
func HasScrapeWorkspaceFile(jobName string) bool {
	_, _, ok := FindScrapeWorkspaceFile(jobName)
	return ok
}

// IsPrometheusWorkspacePath reports whether a job_files path is under _prometheus/.
func IsPrometheusWorkspacePath(filePath string) bool {
	return strings.Contains(filePath, "/_prometheus/")
}

// alertRelPath returns the path under _prometheus/ for an alert file job path.
func alertRelPath(jobFilePath string) (string, bool) {
	const marker = "/_prometheus/alerts/"
	idx := strings.Index(jobFilePath, marker)
	if idx < 0 {
		return "", false
	}
	return jobFilePath[idx+len("/_prometheus/"):], true
}

// RunbookSlugFromPath returns the runbook slug from a job_files path.
func RunbookSlugFromPath(jobFilePath string) (job, slug string, ok bool) {
	const marker = "/_prometheus/runbooks/"
	idx := strings.Index(jobFilePath, marker)
	if idx < 0 {
		return "", "", false
	}
	job = jobFilePath[:idx]
	base := jobFilePath[idx+len(marker):]
	if !strings.HasSuffix(base, ".md") {
		return "", "", false
	}
	return job, strings.TrimSuffix(base, ".md"), true
}

// DashboardRelFromPath returns the job name and path under dashboards/ from a job_files path.
func DashboardRelFromPath(jobFilePath string) (job, rel string, ok bool) {
	const marker = "/_prometheus/dashboards/"
	idx := strings.Index(jobFilePath, marker)
	if idx < 0 {
		return "", "", false
	}
	job = jobFilePath[:idx]
	rel = jobFilePath[idx+len(marker):]
	if rel == "" {
		return "", "", false
	}
	return job, rel, true
}

// DashboardPluginSlugFromPath returns job and slug for an in-app dashboard plugin
// (`<job>/_prometheus/dashboards/<slug>.md` or `.js`). Nested paths are ignored.
func DashboardPluginSlugFromPath(jobFilePath string) (job, slug string, ok bool) {
	job, rel, ok := DashboardRelFromPath(jobFilePath)
	if !ok {
		return "", "", false
	}
	if strings.Contains(rel, "/") {
		return "", "", false
	}
	ext := ""
	switch {
	case strings.HasSuffix(rel, ".md"):
		ext = ".md"
	case strings.HasSuffix(rel, ".js"):
		ext = ".js"
	default:
		return "", "", false
	}
	slug = strings.TrimSuffix(rel, ext)
	if slug == "" || strings.Contains(slug, "..") {
		return "", "", false
	}
	return job, slug, true
}
