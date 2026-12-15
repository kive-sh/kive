// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package bucket

import (
	"os"
	"path/filepath"
	"strings"
)

// ResolveRoot sets Location to the bucket root.
// When BUCKET_ROOT is set, that path is used (absolute). Otherwise Location is
// resolved from the current directory and its parents when it contains kive.conf
// or data/kive.db.
func ResolveRoot() error {
	if root := strings.TrimSpace(os.Getenv(EnvBucketRoot)); root != "" {
		abs, err := absPathFn(root)
		if err != nil {
			return UnexpectedError(err)
		}
		Location = abs
		UpdatePath()
		return nil
	}

	if isBucketRoot(Location) {
		abs, err := absPathFn(Location)
		if err != nil {
			return UnexpectedError(err)
		}
		Location = abs
		UpdatePath()
		return nil
	}

	start, err := os.Getwd()
	if err != nil {
		return UnexpectedError(err)
	}

	for dir := start; ; dir = filepath.Dir(dir) {
		if isBucketRoot(dir) {
			abs, err := absPathFn(dir)
			if err != nil {
				return UnexpectedError(err)
			}
			Location = abs
			UpdatePath()
			return nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
	}
	return nil
}

func isBucketRoot(dir string) bool {
	if dir == "" {
		return false
	}
	if _, err := os.Stat(filepath.Join(dir, "kive.conf")); err == nil {
		return true
	}
	if _, err := os.Stat(filepath.Join(dir, "data", "kive.db")); err == nil {
		return true
	}
	return false
}

// LooksLikeBucket reports whether dir is a kive bucket root (kive.conf or data/kive.db).
func LooksLikeBucket(dir string) bool {
	return isBucketRoot(dir)
}

// Root returns the absolute bucket root after ResolveRoot.
func Root() (string, error) {
	if err := ResolveRoot(); err != nil {
		return "", err
	}
	return absPathFn(Location)
}
