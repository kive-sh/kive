// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package kv

import "time"

// EntryExpired reports whether an active entry is past its TTL.
// TTL is in seconds; 0 means no expiry.
func EntryExpired(entry Entry, now time.Time) bool {
	if entry.Deleted == 1 || entry.TTL <= 0 {
		return false
	}
	return entry.LastModifiedTime+int64(entry.TTL) <= now.Unix()
}

// ExpireStaleEntries tombstones keys whose created_date + ttl has passed.
// Entries modified in the current session (Changed) are skipped; they receive a
// fresh created_date when persisted.
func (s *Store) ExpireStaleEntries(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()

	nowUnix := now.Unix()
	for _, keys := range s.namespaces {
		for _, entry := range keys {
			if entry.Deleted == 1 || entry.Changed || entry.TTL <= 0 {
				continue
			}
			if entry.LastModifiedTime+int64(entry.TTL) > nowUnix {
				continue
			}
			entry.Deleted = 1
			entry.Changed = true
			entry.Version++
		}
	}
}
