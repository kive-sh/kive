// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"strings"

	"kive/bucket"
	"kive/dashmd"
	"kive/data"
	"kive/promconfig"
	"kive/store"
)

type dashboardPluginEntry struct {
	Job   string `json:"job"`
	Slug  string `json:"slug"`
	Title string `json:"title"`
	Kind  string `json:"kind,omitempty"`
}

var (
	dashboardMetaTitle = regexp.MustCompile(`(?m)title\s*:\s*["']([^"']+)["']`)
	dashboardMetaKind  = regexp.MustCompile(`(?m)kind\s*:\s*["']([^"']+)["']`)
)

func (s *Server) handleListDashboardPlugins(w http.ResponseWriter, r *http.Request) {
	entries, err := s.store.listDashboardPlugins(r.PathValue("bucketId"))
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, entries)
}

func (s *Server) handleGetDashboardPlugin(w http.ResponseWriter, r *http.Request) {
	src, err := s.store.getDashboardPluginSource(r.PathValue("bucketId"), r.PathValue("job"), r.PathValue("slug"))
	if err != nil {
		if errors.Is(err, bucket.ErrNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, 400, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(src))
}

// compileDashboard turns a dashboard source into a plugin. Tests replace it
// because dashmd accepts the sources a bucket can store.
var compileDashboard = dashmd.Compile

func (s bucketStore) listDashboardPlugins(id string) ([]dashboardPluginEntry, error) {
	entries := make([]dashboardPluginEntry, 0)
	err := bucket.WithLocation(s.path(id), func() error {
		return s.withDB(id, func(tx store.Tx) error {
			paths, err := data.ListDashboardPluginFiles(tx)
			if err != nil {
				return err
			}
			found, err := dashboardEntriesFromPaths(paths)
			if err != nil {
				return err
			}
			entries = append(entries, found...)
			return nil
		})
	})
	return entries, err
}

// dashboardEntriesFromPaths loads plugin metadata. The catalog walk only
// returns regular files, so tests pass a missing path to take the not-found skip.
func dashboardEntriesFromPaths(paths []string) ([]dashboardPluginEntry, error) {
	entries := make([]dashboardPluginEntry, 0)
	for _, filePath := range paths {
		job, slug, ok := promconfig.DashboardPluginSlugFromPath(filePath)
		if !ok {
			continue
		}
		content, err := data.GetJobFileContent(nil, filePath)
		if err != nil {
			if errors.Is(err, bucket.ErrNotFound) {
				continue
			}
			return nil, err
		}
		title, kind := parseDashboardPluginMeta(content, slug)
		entries = append(entries, dashboardPluginEntry{
			Job:   job,
			Slug:  slug,
			Title: title,
			Kind:  kind,
		})
	}
	return entries, nil
}

func (s bucketStore) getDashboardPluginSource(id, job, slug string) (string, error) {
	job = strings.TrimSpace(job)
	rawSlug := strings.TrimSpace(slug)
	preferJS := strings.HasSuffix(strings.ToLower(rawSlug), ".js")
	slug = strings.TrimSuffix(rawSlug, ".js")
	slug = strings.TrimSuffix(slug, ".md")
	if job == "" || slug == "" || strings.ContainsAny(job, "/\\") || strings.ContainsAny(slug, "/\\") ||
		strings.Contains(job, "..") || strings.Contains(slug, "..") {
		return "", fmt.Errorf("invalid dashboard plugin path")
	}

	var content string
	var fromMD bool
	err := bucket.WithLocation(s.path(id), func() error {
		return s.withDB(id, func(tx store.Tx) error {
			candidates := dashboardPluginCandidates(job, slug, preferJS)
			var lastErr error
			for _, filePath := range candidates {
				raw, err := data.GetJobFileContent(tx, filePath)
				if err != nil {
					if errors.Is(err, bucket.ErrNotFound) {
						lastErr = err
						continue
					}
					return err
				}
				content = raw
				fromMD = strings.HasSuffix(filePath, ".md")
				return nil
			}
			return missingDashboardPlugin(lastErr, job, slug)
		})
	})
	if err != nil {
		return "", err
	}
	if !fromMD {
		return content, nil
	}
	compiled, err := compileDashboard(content)
	if err != nil {
		return "", fmt.Errorf("compile dashboard %s/%s: %w", job, slug, err)
	}
	return compiled.JavaScript, nil
}

// missingDashboardPlugin reports a plugin that is not on disk. A candidate
// list always records a not-found error, so tests call this with a nil error.
func missingDashboardPlugin(lastErr error, job, slug string) error {
	if lastErr != nil {
		return lastErr
	}
	return bucket.NotFoundError(path.Join(job, "_prometheus", promconfig.DashboardsDir, slug))
}

func dashboardPluginCandidates(job, slug string, preferJS bool) []string {
	md := path.Join(job, "_prometheus", promconfig.DashboardsDir, slug+".md")
	js := path.Join(job, "_prometheus", promconfig.DashboardsDir, slug+".js")
	if preferJS {
		return []string{js, md}
	}
	return []string{md, js}
}

func parseDashboardPluginMeta(source, fallbackSlug string) (title, kind string) {
	trim := strings.TrimSpace(source)
	if strings.HasPrefix(trim, "---") {
		return dashmd.ParseMeta(source, fallbackSlug)
	}
	title = fallbackSlug
	if m := dashboardMetaTitle.FindStringSubmatch(source); len(m) == 2 && strings.TrimSpace(m[1]) != "" {
		title = strings.TrimSpace(m[1])
	}
	if m := dashboardMetaKind.FindStringSubmatch(source); len(m) == 2 {
		kind = strings.TrimSpace(m[1])
	}
	return title, kind
}
