// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

// Package edit provides the local loopback bucket configurator (kive edit).
package edit

import (
	"context"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"kive/bucket"
	"kive/server"
)

const defaultAddr = "127.0.0.1:9091"

// Options configures the edit HTTP server.
type Options struct {
	Addr string
}

// Server is the local edit HTTP server.
type Server struct {
	opts  Options
	http  *http.Server
	addr  string
	mu    sync.Mutex
	build buildState
}

type buildState struct {
	running bool
	ok      bool
	err     string
	log     strings.Builder
}

// New constructs an edit server for the current bucket.
func New(opts Options) (*Server, error) {
	if strings.TrimSpace(opts.Addr) == "" {
		opts.Addr = defaultAddr
	}
	if !isLoopbackListenAddr(opts.Addr) {
		return nil, fmt.Errorf("edit: --addr %q must be loopback (no auth)", opts.Addr)
	}
	if bucket.Location == "" {
		return nil, fmt.Errorf("edit: bucket root not resolved")
	}
	s := &Server{opts: opts}
	mux := http.NewServeMux()
	s.register(mux)
	s.http = &http.Server{
		Addr:              opts.Addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	return s, nil
}

// Addr returns the bound listen address, or the configured address before listen.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.addr != "" {
		return s.addr
	}
	return s.opts.Addr
}

// ListenAndServe starts the HTTP server.
func (s *Server) ListenAndServe() error {
	ln, err := net.Listen("tcp", s.opts.Addr)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.addr = ln.Addr().String()
	s.mu.Unlock()
	return s.http.Serve(ln)
}

// Shutdown stops the HTTP server.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.http.Shutdown(ctx)
}

func (s *Server) withLock(fn func() error) error {
	return bucket.WithExclusive(bucket.Location, fn)
}

func isLoopbackListenAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	host = strings.TrimSpace(host)
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func (s *Server) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/version", s.handleVersion)
	mux.HandleFunc("GET /api/guide", s.handleGuide)
	mux.HandleFunc("GET /api/workers", s.handleGetWorkers)
	mux.HandleFunc("PUT /api/workers", s.handlePutWorkers)
	mux.HandleFunc("GET /api/jobs", s.handleListJobs)
	mux.HandleFunc("GET /api/jobs/{name}", s.handleGetJob)
	mux.HandleFunc("PUT /api/jobs/{name}", s.handlePutJob)
	mux.HandleFunc("DELETE /api/jobs/{name}", s.handleDeleteJob)
	mux.HandleFunc("POST /api/jobs/import", s.handleImportJob)
	mux.HandleFunc("POST /api/jobs/clone", s.handleCloneJob)
	mux.HandleFunc("GET /api/templates", s.handleListTemplates)
	mux.HandleFunc("GET /api/bucket-conf", s.handleGetBucketConf)
	mux.HandleFunc("PUT /api/bucket-conf", s.handlePutBucketConf)
	mux.HandleFunc("GET /api/kive-conf", s.handleGetKiveConf)
	mux.HandleFunc("PUT /api/kive-conf", s.handlePutKiveConf)
	mux.HandleFunc("GET /api/push-conf", s.handleGetPushConf)
	mux.HandleFunc("PUT /api/push-conf", s.handlePutPushConf)
	mux.HandleFunc("GET /api/webhook-conf", s.handleGetWebhook)
	mux.HandleFunc("PUT /api/webhook-conf", s.handlePutWebhook)
	mux.HandleFunc("DELETE /api/webhook-conf", s.handleDeleteWebhook)
	mux.HandleFunc("GET /api/observe-conf", s.handleGetObserve)
	mux.HandleFunc("PUT /api/observe-conf", s.handlePutObserve)
	mux.HandleFunc("DELETE /api/observe-conf", s.handleDeleteObserve)
	mux.HandleFunc("GET /api/promotion-conf", s.handleGetPromotion)
	mux.HandleFunc("PUT /api/promotion-conf", s.handlePutPromotion)
	mux.HandleFunc("DELETE /api/promotion-conf", s.handleDeletePromotion)
	mux.HandleFunc("GET /api/disabled-conf", s.handleGetDisabled)
	mux.HandleFunc("PUT /api/disabled-conf", s.handlePutDisabled)
	mux.HandleFunc("POST /api/preview", s.handlePreview)
	mux.HandleFunc("GET /api/review", s.handleReview)
	mux.HandleFunc("PUT /api/secrets/ssh-key", s.handlePutSSHKey)
	mux.HandleFunc("POST /api/build", s.handleBuild)
	mux.HandleFunc("GET /api/build/status", s.handleBuildStatus)

	sharedFS, err := server.UIAssets()
	if err == nil {
		mux.Handle("GET /shared/", http.StripPrefix("/shared/", http.FileServer(http.FS(sharedFS))))
	}

	editFS, err := fs.Sub(uiContent, "ui")
	if err == nil {
		fileServer := http.FileServer(http.FS(editFS))
		mux.HandleFunc("GET /{path...}", func(w http.ResponseWriter, r *http.Request) {
			p := strings.TrimPrefix(r.URL.Path, "/")
			if p != "" && !strings.Contains(p, ".") && !strings.HasPrefix(p, "api/") && !strings.HasPrefix(p, "shared/") {
				r.URL.Path = "/"
			}
			fileServer.ServeHTTP(w, r)
		})
	}
}
