// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

// Package kv provides an in-memory key-value store synced to kive.db.
package kv

import (
	"fmt"
	"strings"
	"sync"
)

// MaxVersionsToKeep is how many historical versions PurgeStaleVersions retains per key.
const MaxVersionsToKeep = 7

// Store holds the working set of KV data for one kive command transaction.
type Store struct {
	mu         sync.RWMutex
	namespaces map[string]map[string]*Entry
}

// NewStore creates an empty in-memory store.
func NewStore() *Store {
	return &Store{
		namespaces: make(map[string]map[string]*Entry),
	}
}

func (s *Store) namespaceMap(namespace string) map[string]*Entry {
	ns, ok := s.namespaces[namespace]
	if !ok {
		ns = make(map[string]*Entry)
		s.namespaces[namespace] = ns
	}
	return ns
}

// Put sets or updates a key. Deleted keys are revived with a new higher version.
func (s *Store) Put(namespace, key, value string, ttl int) {
	s.putValue(namespace, key, value, ttl, true)
}

func (s *Store) putValue(namespace, key, value string, ttl int, trimValue bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if trimValue {
		value = strings.TrimSpace(value)
	}
	ns := s.namespaceMap(namespace)

	entry, exists := ns[key]
	if !exists {
		ns[key] = &Entry{
			Value:   value,
			Version: 1,
			TTL:     ttl,
			Deleted: 0,
			Changed: true,
		}
		return
	}
	if entry.Deleted == 1 {
		entry.Value = value
		entry.TTL = ttl
		entry.Deleted = 0
		entry.Version++
		entry.Changed = true
		return
	}

	changed := false
	if entry.TTL != ttl {
		entry.TTL = ttl
		changed = true
	}
	if entry.Value != value {
		entry.Prior = appendPrior(entry.Prior, entry.Value)
		entry.Value = value
		changed = true
	}
	if changed {
		entry.Version++
		entry.Changed = true
	}
}

func appendPrior(prior []string, value string) []string {
	next := make([]string, len(prior)+1)
	copy(next, prior)
	next[len(prior)] = value
	if extra := len(next) - MaxVersionsToKeep; extra > 0 {
		return next[extra:]
	}
	return next
}

// Delete marks a key deleted and bumps its version.
func (s *Store) Delete(namespace, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	ns, ok := s.namespaces[namespace]
	if !ok {
		return fmt.Errorf("%w: %s", ErrNamespaceNotFound, namespace)
	}

	entry, ok := ns[key]
	if !ok {
		return ErrNotFound
	}

	entry.Prior = appendPrior(entry.Prior, entry.Value)
	entry.Deleted = 1
	entry.Changed = true
	entry.Version++
	return nil
}

// Get returns a stored value. version 0 is the current row. A negative offset
// walks older non-deleted values from the end (-1 is the prior value). A
// positive offset is an error. Missing and deleted current rows return
// ErrNotFound, matching a version of 0.
func (s *Store) Get(namespace, key string, version int) (Entry, error) {
	if version > 0 {
		return Entry{}, fmt.Errorf("kv version %d must be 0 or negative", version)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	ns, ok := s.namespaces[namespace]
	if !ok {
		return Entry{}, ErrNotFound
	}

	entry, ok := ns[key]
	if !ok {
		return Entry{}, ErrNotFound
	}
	if version == 0 {
		if entry.Deleted == 1 {
			return Entry{}, ErrNotFound
		}
		out := *entry
		out.Prior = nil
		return out, nil
	}
	idx := len(entry.Prior) + version
	if idx < 0 || idx >= len(entry.Prior) {
		return Entry{}, ErrNotFound
	}
	return Entry{Value: entry.Prior[idx]}, nil
}

// GetKeys lists non-deleted keys in a namespace.
func (s *Store) GetKeys(namespace string) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	ns, ok := s.namespaces[namespace]
	if !ok {
		return []string{}, nil
	}

	keys := make([]string, 0, len(ns))
	for key, entry := range ns {
		if entry.Deleted != 1 {
			keys = append(keys, key)
		}
	}
	return keys, nil
}

// PurgeNamespace marks every key in namespace deleted.
func (s *Store) PurgeNamespace(namespace string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ns, ok := s.namespaces[namespace]
	if !ok {
		return
	}
	for _, entry := range ns {
		if entry.Deleted == 1 {
			continue
		}
		entry.Prior = appendPrior(entry.Prior, entry.Value)
		entry.Deleted = 1
		entry.Changed = true
		entry.Version++
	}
}

// HasPendingChanges reports whether any entry needs to be written to the database.
func (s *Store) HasPendingChanges() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, keys := range s.namespaces {
		for _, entry := range keys {
			if entry.Changed {
				return true
			}
		}
	}
	return false
}

// ListNamespaces returns all namespace names in the store.
func (s *Store) ListNamespaces() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	namespaces := make([]string, 0, len(s.namespaces))
	for name := range s.namespaces {
		namespaces = append(namespaces, name)
	}
	return namespaces
}
