// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package promconfig

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"kive/bucket"
	"kive/dashmd"
	"kive/workspace"
)

var (
	dashboardReadFile    = os.ReadFile
	dashboardWalkDir     = filepath.WalkDir
	dashboardFilepathRel = filepath.Rel
)

// dashboardFileEntry indexes one dashboard file under _prometheus/dashboards/.
type dashboardFileEntry struct {
	Job  string `json:"job"`
	Rel  string `json:"rel"`
	File string `json:"file"`
}

// ListDashboardFiles returns relative paths under _prometheus/ for dashboard files.
func ListDashboardFiles(jobName string) ([]dashboardFileEntry, error) {
	root := path.Join(JobPrometheusDir(jobName), DashboardsDir)
	entries, err := walkDashboardFiles(jobName, root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	return entries, nil
}

func walkDashboardFiles(jobName, root string) ([]dashboardFileEntry, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, nil
	}

	entries := make([]dashboardFileEntry, 0)
	err = dashboardWalkDir(root, func(absPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := dashboardFilepathRel(root, absPath)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		filePath := path.Join(jobName, "_prometheus", DashboardsDir, rel)
		entries = append(entries, dashboardFileEntry{
			Job:  jobName,
			Rel:  path.Join(DashboardsDir, rel),
			File: filePath,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}

// ValidateDashboardPages compiles Markdown dashboards and rejects slug collisions.
func ValidateDashboardPages(jobName string) error {
	entries, err := ListDashboardFiles(jobName)
	if err != nil {
		return err
	}
	slugs := make(map[string]string)
	for _, entry := range entries {
		_, slug, ok := DashboardPluginSlugFromPath(entry.File)
		if !ok {
			continue
		}
		if prev, exists := slugs[slug]; exists {
			return fmt.Errorf("%w: duplicate dashboard slug %q (job %s: %s and %s)",
				bucket.ErrInvalidJob, slug, jobName, prev, entry.Rel)
		}
		slugs[slug] = entry.Rel
		if !strings.HasSuffix(entry.Rel, ".md") {
			continue
		}
		content, err := dashboardReadFile(workspace.LiveJobFilePath(entry.File))
		if err != nil {
			return err
		}
		if _, err := dashmd.Compile(string(content)); err != nil {
			return fmt.Errorf("%w: job %s dashboard %s: %w", bucket.ErrInvalidJob, jobName, entry.Rel, err)
		}
	}
	return nil
}
