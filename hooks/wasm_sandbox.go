// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package hooks

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"kive/bucket"
)

var hookSandboxHooksDir = sandboxHooksDir

func validateHooksMountRoot(hooksDir string) error {
	resolved, err := filepath.EvalSymlinks(hooksDir)
	if err != nil {
		return fmt.Errorf("wasm hooks dir: %w", err)
	}
	absHooks, err := filepath.Abs(resolved)
	if err != nil {
		return fmt.Errorf("wasm hooks dir: %w", err)
	}
	absBucketTemp, err := filepath.Abs(bucket.TempLocation)
	if err != nil {
		return fmt.Errorf("wasm hooks dir: %w", err)
	}
	if pathWithinRoot(absHooks, absBucketTemp) {
		return nil
	}
	absOSTemp, err := filepath.Abs(os.TempDir())
	if err != nil {
		return fmt.Errorf("wasm hooks dir: %w", err)
	}
	if pathWithinRoot(absHooks, absOSTemp) {
		return nil
	}
	return fmt.Errorf("wasm hooks dir %q is outside bucket tmp %q", absHooks, absBucketTemp)
}

func pathWithinRoot(path, root string) bool {
	if path == root {
		return true
	}
	sep := string(filepath.Separator)
	return strings.HasPrefix(path, root+sep)
}

func sandboxHooksDir(src string) (dir string, cleanup func(), err error) {
	if err := validateHooksMountRoot(src); err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(bucket.TempLocation, 0o755); err != nil {
		return "", nil, bucket.UnexpectedError(err)
	}
	dir, err = os.MkdirTemp(bucket.TempLocation, "wasm-sandbox-*")
	if err != nil {
		return "", nil, bucket.UnexpectedError(err)
	}
	cleanup = func() { _ = os.RemoveAll(dir) }
	if err := copyHooksTree(src, dir); err != nil {
		cleanup()
		return "", nil, err
	}
	return dir, cleanup, nil
}

func copyHooksTree(srcRoot, destRoot string) error {
	srcRoot, err := filepath.Abs(srcRoot)
	if err != nil {
		return bucket.UnexpectedError(err)
	}
	info, err := os.Stat(srcRoot)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("wasm hooks dir %q is not a directory", srcRoot)
	}
	return filepath.WalkDir(srcRoot, func(filePath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcRoot, filePath)
		if err != nil {
			return bucket.UnexpectedError(err)
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if err := validateSandboxRelPath(rel); err != nil {
			return err
		}
		entryInfo, err := entry.Info()
		if err != nil {
			return bucket.UnexpectedError(err)
		}
		if entryInfo.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("wasm hooks %q: symlinks are not allowed", rel)
		}
		destPath := filepath.Join(destRoot, filepath.FromSlash(rel))
		if entry.IsDir() {
			return os.MkdirAll(destPath, 0o755)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("wasm hooks %q: only regular files and directories are supported", rel)
		}
		return copyRegularFile(filePath, destPath, entryInfo.Mode())
	})
}

func validateSandboxRelPath(rel string) error {
	if rel == "" || strings.ContainsRune(rel, '\x00') || strings.Contains(rel, `\`) {
		return fmt.Errorf("invalid relative path %q", rel)
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel)))
	if clean != rel || clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("path %q escapes hooks root", rel)
	}
	return nil
}

func copyRegularFile(src, dest string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return bucket.UnexpectedError(err)
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode.Perm())
	if err != nil {
		return bucket.UnexpectedError(err)
	}
	defer func() { _ = out.Close() }()
	if _, err := io.Copy(out, in); err != nil {
		return bucket.UnexpectedError(err)
	}
	return nil
}