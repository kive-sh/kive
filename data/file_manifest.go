// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import "sort"

// FileManifest maps job-relative paths to content MD5 hex digests.
type FileManifest map[string]string

// DiffFileManifests returns added, modified, and deleted paths between manifests.
func DiffFileManifests(previous, current FileManifest) []string {
	changed := make([]string, 0)
	seen := make(map[string]struct{})

	for path, hash := range current {
		prevHash, ok := previous[path]
		if !ok || prevHash != hash {
			changed = append(changed, path)
			seen[path] = struct{}{}
		}
	}
	for path := range previous {
		if _, ok := current[path]; !ok {
			if _, listed := seen[path]; !listed {
				changed = append(changed, path)
			}
		}
	}
	sort.Strings(changed)
	return changed
}
