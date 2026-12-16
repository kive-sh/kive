// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"net/http"
	"strings"

	"kive/data"
	"kive/sourcerevision"
)

func (s *Server) handleListPromotionMarkers(w http.ResponseWriter, r *http.Request) {
	sourceID := r.PathValue("bucketId")
	if !s.requirePromotionFeature(w, sourceID) {
		return
	}
	if _, err := s.store.get(sourceID); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	consumerIDs, err := sourcerevision.ListMarkers(s.store.path(sourceID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	markers := make([]sourcerevision.MarkerFile, 0, len(consumerIDs))
	for _, id := range consumerIDs {
		file, err := sourcerevision.LoadMarker(s.store.path(sourceID), id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		markers = append(markers, file)
	}
	writeJSON(w, http.StatusOK, map[string]any{"markers": markers})
}

func (s *Server) handleGetPromotionMarker(w http.ResponseWriter, r *http.Request) {
	sourceID := r.PathValue("bucketId")
	consumerID := strings.TrimSpace(r.PathValue("consumerId"))
	if !data.IsPublicID(consumerID) {
		writeError(w, http.StatusBadRequest, "consumerId must be a 6-character [0-9a-z] bucket id")
		return
	}
	if !s.requirePromotionFeature(w, sourceID) {
		return
	}
	if _, err := s.store.get(sourceID); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	file, err := sourcerevision.LoadMarker(s.store.path(sourceID), consumerID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, file)
}

func (s *Server) handleDeletePromotionMarker(w http.ResponseWriter, r *http.Request) {
	sourceID := r.PathValue("bucketId")
	consumerID := strings.TrimSpace(r.PathValue("consumerId"))
	if !data.IsPublicID(consumerID) {
		writeError(w, http.StatusBadRequest, "consumerId must be a 6-character [0-9a-z] bucket id")
		return
	}
	if !s.requirePromotionFeature(w, sourceID) {
		return
	}
	if _, err := s.store.get(sourceID); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err := sourcerevision.DeleteMarker(s.store.path(sourceID), consumerID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}
