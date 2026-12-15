// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"kive/bucket"
)

// ValidateTemplateTree checks an optional templates/ tree. An absent root is
// valid. Only regular files and directories are accepted.
func ValidateTemplateTree(root string) error {
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return bucket.UnexpectedError(err)
	}
	return filepath.WalkDir(root, func(filePath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return bucket.UnexpectedError(walkErr)
		}
		if filePath == root {
			return nil
		}
		rel, err := pathRel(root, filePath)
		if err != nil {
			return bucket.UnexpectedError(err)
		}
		rel = filepath.ToSlash(rel)
		if err := ValidateBundlePath(rel); err != nil {
			return fmt.Errorf("template %q: %w", rel, err)
		}
		info, err := entryInfo(entry)
		if err != nil {
			return bucket.UnexpectedError(err)
		}
		if info.Mode()&os.ModeSymlink != 0 || (!info.Mode().IsRegular() && !info.IsDir()) {
			return fmt.Errorf("template %q: only regular files and directories are supported", rel)
		}
		return nil
	})
}

// ValidateBundlePath rejects absolute, ambiguous, or escaping source paths.
func ValidateBundlePath(rel string) error {
	if rel == "" || strings.ContainsRune(rel, '\x00') || strings.Contains(rel, `\`) {
		return fmt.Errorf("invalid relative path")
	}
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") {
		return fmt.Errorf("absolute paths are not allowed")
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel)))
	if clean != rel || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("path escapes bundle root")
	}
	return nil
}
