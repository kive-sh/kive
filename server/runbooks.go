// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/promconfig"
	"kive/runbooks"
	"kive/store"
)

type runbookEntry struct {
	Job  string `json:"job"`
	Slug string `json:"slug"`
}

type runbookDetail struct {
	Job   string `json:"job"`
	Slug  string `json:"slug"`
	Title string `json:"title"`
	HTML  string `json:"html"`
}

func (s *Server) handleListRunbooks(w http.ResponseWriter, r *http.Request) {
	entries, err := s.store.listRunbooks(r.PathValue("bucketId"))
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, entries)
}

func (s *Server) handleGetRunbook(w http.ResponseWriter, r *http.Request) {
	detail, err := s.store.getRunbook(r.PathValue("bucketId"), r.PathValue("job"), r.PathValue("slug"))
	if err != nil {
		if errors.Is(err, bucket.ErrNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, detail)
}

// runbookMarkdown renders a runbook. goldmark accepts ordinary markdown, so
// tests replace this to cover the convert error.
var runbookMarkdown = runbooks.MarkdownToHTML

func (s bucketStore) listRunbooks(id string) ([]runbookEntry, error) {
	entries := make([]runbookEntry, 0)
	err := bucket.WithLocation(s.path(id), func() error {
		return s.withDB(id, func(tx store.Tx) error {
			paths, err := data.ListRunbookFiles(tx)
			if err != nil {
				return err
			}
			entries = append(entries, runbookEntriesFromPaths(paths)...)
			return nil
		})
	})
	return entries, err
}

// runbookEntriesFromPaths keeps paths that name a runbook. ListRunbookFiles
// already filters to markdown under runbooks/, so tests pass a stray path.
func runbookEntriesFromPaths(paths []string) []runbookEntry {
	entries := make([]runbookEntry, 0, len(paths))
	for _, filePath := range paths {
		job, slug, ok := promconfig.RunbookSlugFromPath(filePath)
		if !ok {
			continue
		}
		entries = append(entries, runbookEntry{Job: job, Slug: slug})
	}
	return entries
}

func (s bucketStore) getRunbook(id, job, slug string) (runbookDetail, error) {
	job = strings.TrimSpace(job)
	slug = strings.TrimSpace(slug)
	if job == "" || slug == "" || strings.ContainsAny(job, "/\\") || strings.ContainsAny(slug, "/\\") ||
		strings.Contains(job, "..") || strings.Contains(slug, "..") {
		return runbookDetail{}, fmt.Errorf("invalid runbook path")
	}

	var detail runbookDetail
	err := bucket.WithLocation(s.path(id), func() error {
		return s.withDB(id, func(tx store.Tx) error {
			filePath := path.Join(job, "_prometheus", "runbooks", slug+".md")
			content, err := data.GetJobFileContent(tx, filePath)
			if err != nil {
				return err
			}
			htmlFrag, err := runbookMarkdown(content)
			if err != nil {
				return err
			}
			detail = runbookDetail{
				Job:   job,
				Slug:  slug,
				Title: slug,
				HTML:  htmlFrag,
			}
			return nil
		})
	})
	return detail, err
}
