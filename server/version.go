// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"net/http"

	"kive/buildinfo"
)

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"version":  buildinfo.VersionLabel(),
		"git_hash": buildinfo.Hash(),
	})
}