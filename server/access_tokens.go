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

	"github.com/google/uuid"
)

const accessTokensFileName = "access-tokens.json"

type storedAccessToken struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Hash    string   `json:"hash"`
	Scopes  []string `json:"scopes"`
	Buckets []string `json:"buckets,omitempty"`
}

type accessTokenFile struct {
	Tokens []storedAccessToken `json:"tokens"`
}

type accessTokenRecord struct {
	ID      string
	Name    string
	Hash    []byte
	Scopes  []Scope
	Buckets []string
}

type accessTokenStore struct {
	mu   sync.RWMutex
	path string
	file accessTokenFile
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
			scopes, ok := parseScopeList(row.Scopes)
			if !ok {
				return accessTokenRecord{}, false
			}
			return accessTokenRecord{
				ID:      row.ID,
				Name:    row.Name,
				Hash:    got,
				Scopes:  scopes,
				Buckets: append([]string(nil), row.Buckets...),
			}, true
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
		got, err := hex.DecodeString(row.Hash)
		if err != nil {
			return accessTokenRecord{}, false
		}
		scopes, ok := parseScopeList(row.Scopes)
		if !ok {
			return accessTokenRecord{}, false
		}
		return accessTokenRecord{
			ID:      row.ID,
			Name:    row.Name,
			Hash:    got,
			Scopes:  scopes,
			Buckets: append([]string(nil), row.Buckets...),
		}, true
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

func (st *accessTokenStore) create(name string, scopes []Scope, buckets []string) (storedAccessToken, string, error) {
	name = trimTokenName(name)
	if name == "" {
		return storedAccessToken{}, "", fmt.Errorf("token name required")
	}
	scopeNames := make([]string, len(scopes))
	for i, s := range scopes {
		scopeNames[i] = string(s)
	}
	if _, ok := parseScopeList(scopeNames); !ok {
		return storedAccessToken{}, "", fmt.Errorf("invalid scopes")
	}
	for _, id := range buckets {
		if err := validateBucketID(id); err != nil {
			return storedAccessToken{}, "", err
		}
	}
	var secretBytes [32]byte
	if _, err := rand.Read(secretBytes[:]); err != nil {
		return storedAccessToken{}, "", err
	}
	secret := "kive_at_" + hex.EncodeToString(secretBytes[:])
	row := storedAccessToken{
		ID:      uuid.NewString(),
		Name:    name,
		Hash:    hex.EncodeToString(hashAccessTokenSecret(secret)),
		Scopes:  scopeNames,
		Buckets: append([]string(nil), buckets...),
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	st.file.Tokens = append(st.file.Tokens, row)
	if err := st.saveLocked(); err != nil {
		return storedAccessToken{}, "", err
	}
	return row, secret, nil
}

func (st *accessTokenStore) delete(id string) (bool, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	next := st.file.Tokens[:0]
	found := false
	for _, row := range st.file.Tokens {
		if row.ID == id {
			found = true
			continue
		}
		next = append(next, row)
	}
	if !found {
		return false, nil
	}
	st.file.Tokens = next
	return true, st.saveLocked()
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
		TokenID: rec.ID,
		Scopes:  append([]Scope(nil), rec.Scopes...),
		Buckets: append([]string(nil), rec.Buckets...),
	}
}