// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type createAccessTokenRequest struct {
	Name      string   `json:"name"`
	Scopes    []string `json:"scopes"`
	Buckets   []string `json:"buckets,omitempty"`
	ExpiresAt string   `json:"expires_at,omitempty"`
	ExpiresIn int64    `json:"expires_in,omitempty"`
}

func resolveAccessTokenExpiry(expiresAt string, expiresIn int64, now time.Time) (time.Time, error) {
	hasAt := strings.TrimSpace(expiresAt) != ""
	hasIn := expiresIn != 0
	if hasAt && hasIn {
		return time.Time{}, fmt.Errorf("expires_at and expires_in are mutually exclusive")
	}
	if hasAt {
		t, err := parseTokenExpiresAt(expiresAt)
		if err != nil {
			return time.Time{}, err
		}
		if !t.After(now) {
			return time.Time{}, fmt.Errorf("expires_at must be in the future")
		}
		return t, nil
	}
	if hasIn {
		if expiresIn < 1 {
			return time.Time{}, fmt.Errorf("expires_in must be positive")
		}
		return now.Add(time.Duration(expiresIn) * time.Second), nil
	}
	return time.Time{}, nil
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
	expiresAt, err := resolveAccessTokenExpiry(body.ExpiresAt, body.ExpiresIn, time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	by := runActorFromContext(r.Context())
	meta, secret, purged, err := s.accessTokens.create(body.Name, scopes, body.Buckets, expiresAt)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	for _, row := range purged {
		logAccessToken("expired_purged", by, row, nil)
	}
	logAccessToken("created", by, accessTokenLogMeta{
		ID: meta.ID, Name: meta.Name, ExpiresAt: meta.ExpiresAt,
	}, meta.Scopes)
	out := map[string]any{
		"id":      meta.ID,
		"name":    meta.Name,
		"scopes":  meta.Scopes,
		"buckets": meta.Buckets,
		"secret":  secret,
	}
	if meta.ExpiresAt != "" {
		out["expires_at"] = meta.ExpiresAt
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListAccessTokens(w http.ResponseWriter, r *http.Request) {
	if s.accessTokens == nil {
		writeJSON(w, http.StatusOK, map[string]any{"tokens": []any{}})
		return
	}
	list := s.accessTokens.listMetadata()
	out := make([]map[string]any, 0, len(list))
	for _, row := range list {
		item := map[string]any{
			"id":      row.ID,
			"name":    row.Name,
			"scopes":  row.Scopes,
			"buckets": row.Buckets,
		}
		if row.ExpiresAt != "" {
			item["expires_at"] = row.ExpiresAt
		}
		out = append(out, item)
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
	removed, ok, err := s.accessTokens.delete(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to revoke token")
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "token not found")
		return
	}
	logAccessToken("revoked", runActorFromContext(r.Context()), removed, nil)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}