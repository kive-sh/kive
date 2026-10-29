// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed openapi.yaml
var openapiSpec []byte

//go:embed docs/*
var docsContent embed.FS

// subDocsFS opens the embedded docs tree. Tests replace it; a present embed does not fail.
var subDocsFS = fs.Sub

func (s *Server) mountAPIDocs() {
	s.handleRoute(routeReadOnly, "GET /openapi.yaml", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(openapiSpec)
	})

	docsFS, err := subDocsFS(docsContent, "docs")
	if err != nil {
		return
	}
	fileServer := http.FileServer(http.FS(docsFS))
	s.handleRoute(routeReadOnly, "GET /docs", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/docs/", http.StatusFound)
	})
	s.handleRouteHandler(routeReadOnly, "GET /docs/", http.StripPrefix("/docs/", fileServer))
}
