// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"path/filepath"

	"kive/data"
)

// collectSourceRevisionPinsForBucket returns source_revision hashes from peer buckets'
// retained promotion history that reference sourceBucketID as their source.
func collectSourceRevisionPinsForBucket(store bucketStore, sourceBucketID string) ([]string, error) {
	buckets, err := store.list("")
	if err != nil {
		return nil, err
	}
	dirs := make([]string, 0, len(buckets))
	for _, info := range buckets {
		if info.ID == sourceBucketID {
			continue
		}
		dirs = append(dirs, filepath.Join(store.root, info.ID))
	}
	return data.SourceRevisionPinsFromPeerPromotion(dirs, sourceBucketID)
}
