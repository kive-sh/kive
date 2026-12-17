// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package kv

import "errors"

var (
	// ErrNotFound is returned when a key is missing or marked deleted.
	ErrNotFound = errors.New("key not found or deleted")
	// ErrNamespaceNotFound is returned when Delete targets an unknown namespace.
	ErrNamespaceNotFound = errors.New("namespace not found")
	// ErrStoreNotInitialized is returned when the session store is nil.
	ErrStoreNotInitialized = errors.New("kv store not initialized")
)
