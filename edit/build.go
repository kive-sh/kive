// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package edit

import (
	"fmt"
	"net/http"

	"kive/build"
)

// editBuildExecute runs a bucket build. Tests replace it to hold an in-flight
// build and to force success or failure; the default calls build.Execute.
var editBuildExecute = func(opts ...build.Options) error {
	return build.Execute(opts...)
}

func (s *Server) handleBuild(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if s.build.running {
		s.mu.Unlock()
		writeError(w, 409, "build already running")
		return
	}
	s.build = buildState{running: true}
	s.mu.Unlock()

	go func() {
		err := s.withLock(func() (err error) {
			defer func() {
				if r := recover(); r != nil {
					err = fmt.Errorf("build panicked: %v", r)
				}
			}()
			fmt.Fprintf(buildLogWriter{s}, "kive edit: starting build…\n")
			return editBuildExecute(build.Options{})
		})
		s.mu.Lock()
		defer s.mu.Unlock()
		s.build.running = false
		if err != nil {
			s.build.ok = false
			s.build.err = err.Error()
			fmt.Fprintf(&s.build.log, "\nbuild failed: %v\n", err)
		} else {
			s.build.ok = true
			s.build.err = ""
			fmt.Fprintf(&s.build.log, "\nbuild succeeded\n")
		}
	}()

	writeJSON(w, 202, map[string]string{"status": "started"})
}

func (s *Server) handleBuildStatus(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	writeJSON(w, 200, map[string]any{
		"running": s.build.running,
		"ok":      s.build.ok,
		"error":   s.build.err,
		"log":     s.build.log.String(),
	})
}

type buildLogWriter struct {
	s *Server
}

func (w buildLogWriter) Write(p []byte) (int, error) {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	return w.s.build.log.Write(p)
}
