// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package kv

// Entry is one logical key in a namespace. Value is the latest stored row.
// Prior holds older non-deleted values, oldest first, up to MaxVersionsToKeep.
type Entry struct {
	Value            string
	Version          int
	TTL              int
	Deleted          int
	Changed          bool
	LastModifiedTime int64
	Prior            []string
}
