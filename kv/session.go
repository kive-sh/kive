// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package kv

import "kive/store"

var sessionStore *Store

// Initialize loads the KV store from tx into the process-wide session.
func Initialize(tx store.Tx) error {
	loaded, err := LoadFromTransaction(tx)
	if err != nil {
		return err
	}
	sessionStore = loaded
	return nil
}

// GetStore returns the session store (nil if Initialize was not called).
func GetStore() *Store {
	return sessionStore
}

// RequireStore returns the session store or ErrStoreNotInitialized.
func RequireStore() (*Store, error) {
	if sessionStore == nil {
		return nil, ErrStoreNotInitialized
	}
	return sessionStore, nil
}

// ResetStoreForTest clears the process-wide session store (tests only).
func ResetStoreForTest() {
	sessionStore = nil
}
