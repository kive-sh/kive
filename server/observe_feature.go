// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"errors"
	"net/http"
)

var errObserveFeatureDisabled = errors.New("observe feature is not enabled")

// requireObserveFeature writes 404 when kive.conf features.observe is off.
// Returns false when the handler should stop.
func (s *Server) requireObserveFeature(w http.ResponseWriter, bucketID string) bool {
	if s.store.observeFeatureEnabled(bucketID) {
		return true
	}
	writeError(w, http.StatusNotFound, errObserveFeatureDisabled.Error())
	return false
}
