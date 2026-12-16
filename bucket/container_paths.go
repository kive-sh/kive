// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package bucket

import (
	"path/filepath"

	"github.com/google/uuid"
)

// HostTmpDir is the host path to bucket/tmp.
func HostTmpDir() string {
	root, err := absPathFn(Location)
	if err != nil {
		root = Location
	}
	return filepath.Join(root, "tmp")
}

func newUniqueName() string {
	return uuid.NewString()
}
