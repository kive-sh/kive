// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const accessTokensFileName = "access-tokens.json"

type storedAccessToken struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Hash      string   `json:"hash"`
	Scopes    []string `json:"scopes"`
	Buckets   []string `json:"buckets,omitempty"`
	ExpiresAt string   `json:"expires_at,omitempty"`
}

type accessTokenFile struct {
	Tokens []storedAccessToken `json:"tokens"`
}

type accessTokenRecord struct {
	ID        string
	Name      string
	Hash      []byte
	Scopes    []Scope
	Buckets   []string
	ExpiresAt time.Time // zero = no expiry
}

type accessTokenLogMeta struct {
	ID        string
	Name      string
	ExpiresAt string
}

type accessTokenStore struct {
	mu   sync.RWMutex
	path string
	file accessTokenFile
}

func tokenRowExpired(row storedAccessToken, now time.Time) bool {
	expiresAt, err := parseTokenExpiresAt(row.ExpiresAt)
	if err != nil || expiresAt.IsZero() {
		return false
	}
	return tokenRecordExpired(expiresAt, now)
}

func (st *accessTokenStore) purgeExpiredLocked(now time.Time) []accessTokenLogMeta {
	var kept []storedAccessToken
	var purged []accessTokenLogMeta
	for _, row := range st.file.Tokens {
		if tokenRowExpired(row, now) {
			purged = append(purged, accessTokenLogMeta{
				ID:        row.ID,
				Name:      row.Name,
				ExpiresAt: row.ExpiresAt,
			})
			continue
		}
		kept = append(kept, row)
	}
	st.file.Tokens = kept
	return purged
}

func accessTokensPath(root string) string {
	return path.Join(root, accessTokensFileName)
}

func loadAccessTokenStore(root string) (*accessTokenStore, error) {
	p := accessTokensPath(root)
	st := &accessTokenStore{path: p}
	raw, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &st.file); err != nil {
		return nil, fmt.Errorf("parse %s: %w", accessTokensFileName, err)
	}
	return st, nil
}

func (st *accessTokenStore) save() error {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.saveLocked()
}

func (st *accessTokenStore) saveLocked() error {
	raw, err := json.MarshalIndent(st.file, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp := st.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, st.path)
}

func hashAccessTokenSecret(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

func parseTokenExpiresAt(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid expires_at")
	}
	return t.UTC(), nil
}

func tokenRecordExpired(expiresAt time.Time, now time.Time) bool {
	if expiresAt.IsZero() {
		return false
	}
	return !now.Before(expiresAt)
}

func accessTokenRecordFromRow(row storedAccessToken) (accessTokenRecord, bool) {
	scopes, ok := parseScopeList(row.Scopes)
	if !ok {
		return accessTokenRecord{}, false
	}
	expiresAt, err := parseTokenExpiresAt(row.ExpiresAt)
	if err != nil {
		return accessTokenRecord{}, false
	}
	got, err := hex.DecodeString(row.Hash)
	if err != nil {
		return accessTokenRecord{}, false
	}
	return accessTokenRecord{
		ID:        row.ID,
		Name:      row.Name,
		Hash:      got,
		Scopes:    scopes,
		Buckets:   append([]string(nil), row.Buckets...),
		ExpiresAt: expiresAt,
	}, true
}

func (st *accessTokenStore) lookupBySecret(secret string) (accessTokenRecord, bool) {
	want := hashAccessTokenSecret(secret)
	st.mu.RLock()
	defer st.mu.RUnlock()
	for _, row := range st.file.Tokens {
		got, err := hex.DecodeString(row.Hash)
		if err != nil || len(got) != len(want) {
			continue
		}
		if subtle.ConstantTimeCompare(got, want) == 1 {
			rec, ok := accessTokenRecordFromRow(row)
			if !ok || tokenRecordExpired(rec.ExpiresAt, time.Now()) {
				return accessTokenRecord{}, false
			}
			return rec, true
		}
	}
	return accessTokenRecord{}, false
}

func (st *accessTokenStore) lookupByID(id string) (accessTokenRecord, bool) {
	if id == "" {
		return accessTokenRecord{}, false
	}
	st.mu.RLock()
	defer st.mu.RUnlock()
	for _, row := range st.file.Tokens {
		if row.ID != id {
			continue
		}
		rec, ok := accessTokenRecordFromRow(row)
		if !ok || tokenRecordExpired(rec.ExpiresAt, time.Now()) {
			return accessTokenRecord{}, false
		}
		return rec, true
	}
	return accessTokenRecord{}, false
}

func (st *accessTokenStore) listMetadata() []storedAccessToken {
	st.mu.RLock()
	defer st.mu.RUnlock()
	out := make([]storedAccessToken, len(st.file.Tokens))
	copy(out, st.file.Tokens)
	return out
}

func (st *accessTokenStore) create(name string, scopes []Scope, buckets []string, expiresAt time.Time) (storedAccessToken, string, []accessTokenLogMeta, error) {
	name = trimTokenName(name)
	if name == "" {
		return storedAccessToken{}, "", nil, fmt.Errorf("token name required")
	}
	scopeNames := make([]string, len(scopes))
	for i, s := range scopes {
		scopeNames[i] = string(s)
	}
	if _, ok := parseScopeList(scopeNames); !ok {
		return storedAccessToken{}, "", nil, fmt.Errorf("invalid scopes")
	}
	for _, id := range buckets {
		if err := validateBucketID(id); err != nil {
			return storedAccessToken{}, "", nil, err
		}
	}
	var secretBytes [32]byte
	if _, err := rand.Read(secretBytes[:]); err != nil {
		return storedAccessToken{}, "", nil, err
	}
	secret := "kive_at_" + hex.EncodeToString(secretBytes[:])
	row := storedAccessToken{
		ID:      uuid.NewString(),
		Name:    name,
		Hash:    hex.EncodeToString(hashAccessTokenSecret(secret)),
		Scopes:  scopeNames,
		Buckets: append([]string(nil), buckets...),
	}
	if !expiresAt.IsZero() {
		row.ExpiresAt = expiresAt.UTC().Format(time.RFC3339)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	snapshot := append([]storedAccessToken(nil), st.file.Tokens...)
	purged := st.purgeExpiredLocked(time.Now())
	st.file.Tokens = append(st.file.Tokens, row)
	if err := st.saveLocked(); err != nil {
		st.file.Tokens = snapshot
		return storedAccessToken{}, "", nil, err
	}
	return row, secret, purged, nil
}

func (st *accessTokenStore) delete(id string) (accessTokenLogMeta, bool, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	snapshot := append([]storedAccessToken(nil), st.file.Tokens...)
	var removed accessTokenLogMeta
	found := false
	next := st.file.Tokens[:0]
	for _, row := range st.file.Tokens {
		if row.ID == id {
			found = true
			removed = accessTokenLogMeta{ID: row.ID, Name: row.Name, ExpiresAt: row.ExpiresAt}
			continue
		}
		next = append(next, row)
	}
	if !found {
		return accessTokenLogMeta{}, false, nil
	}
	st.file.Tokens = next
	if err := st.saveLocked(); err != nil {
		st.file.Tokens = snapshot
		return accessTokenLogMeta{}, false, err
	}
	return removed, true, nil
}

func trimTokenName(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 120 {
		return s[:120]
	}
	return s
}

func principalFromAccessRecord(rec accessTokenRecord) Principal {
	return Principal{
		TokenID:   rec.ID,
		TokenName: rec.Name,
		Scopes:    append([]Scope(nil), rec.Scopes...),
		Buckets:   append([]string(nil), rec.Buckets...),
	}
}