// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package bucket

import (
	"fmt"
	"path/filepath"
	"strings"
)

// absPathFn resolves a path. It is filepath.Abs; tests replace it where an
// absolute path cannot make Abs fail on this OS.
var absPathFn = filepath.Abs

// pathRel is filepath.Rel. Tests replace it because two absolute paths on
// this OS can always be made relative.
var pathRel = filepath.Rel

// BucketPath returns the absolute host path for a file under the bucket root.
func BucketPath(hostPath string) (string, error) {
	absHost, err := absPathFn(hostPath)
	if err != nil {
		return "", UnexpectedError(err)
	}

	absBucket, err := absPathFn(Location)
	if err != nil {
		return "", UnexpectedError(err)
	}

	underBucket, err := isPathUnderBucketRoot(absHost, absBucket)
	if err != nil {
		return "", UnexpectedError(err)
	}
	if !underBucket {
		return "", UnexpectedError(fmt.Errorf("path %s is outside bucket root", hostPath))
	}

	return absHost, nil
}

func isPathUnderBucketRoot(absHostPath, absBucketPath string) (bool, error) {
	rel, err := pathRel(absBucketPath, absHostPath)
	if err != nil {
		return false, err
	}
	return !strings.HasPrefix(rel, ".."), nil
}
