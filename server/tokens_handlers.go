// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"encoding/json"
	"net/http"
	"strings"
)

type createAccessTokenRequest struct {
	Name    string   `json:"name"`
	Scopes  []string `json:"scopes"`
	Buckets []string `json:"buckets,omitempty"`
}

func (s *Server) handleCreateAccessToken(w http.ResponseWriter, r *http.Request) {
	var body createAccessTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	scopes, ok := parseScopeList(body.Scopes)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid scopes")
		return
	}
	if s.accessTokens == nil {
		writeError(w, http.StatusInternalServerError, "token store unavailable")
		return
	}
	meta, secret, err := s.accessTokens.create(body.Name, scopes, body.Buckets)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":      meta.ID,
		"name":    meta.Name,
		"scopes":  meta.Scopes,
		"buckets": meta.Buckets,
		"secret":  secret,
	})
}

func (s *Server) handleListAccessTokens(w http.ResponseWriter, r *http.Request) {
	if s.accessTokens == nil {
		writeJSON(w, http.StatusOK, map[string]any{"tokens": []any{}})
		return
	}
	list := s.accessTokens.listMetadata()
	out := make([]map[string]any, 0, len(list))
	for _, row := range list {
		out = append(out, map[string]any{
			"id":      row.ID,
			"name":    row.Name,
			"scopes":  row.Scopes,
			"buckets": row.Buckets,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": out})
}

func (s *Server) handleDeleteAccessToken(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("tokenId"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "token id required")
		return
	}
	if s.accessTokens == nil {
		writeError(w, http.StatusNotFound, "token not found")
		return
	}
	ok, err := s.accessTokens.delete(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to revoke token")
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "token not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}