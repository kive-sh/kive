// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"kive/bucket"
)

// ReleaseStampFile is the release id written into a staged snapshot.
// The catalog stores the same id; runtime refuses a tree that does not match.
const ReleaseStampFile = ".kive-release"

// CopyEditTree copies src (workspace/) to dest as a regular-file snapshot.
// Dependency/cache trees (.venv, venv, node_modules, __pycache__) are skipped.
// Symlinks and other non-regular files are rejected. Job-root certs/ and _hooks
// are included.
func CopyEditTree(src, dest string) error {
	info, err := os.Lstat(src)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("workspace is missing")
		}
		return bucket.UnexpectedError(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("symlink not allowed: workspace")
	}
	if !info.IsDir() {
		return fmt.Errorf("workspace is not a directory")
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return bucket.UnexpectedError(err)
	}
	return filepath.WalkDir(src, func(absPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := relPath(src, absPath)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if ShouldSkipJobPath(rel) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink not allowed: workspace/%s", rel)
		}
		target := path.Join(dest, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		entryInfo, err := dirEntryInfo(d)
		if err != nil {
			return bucket.UnexpectedError(err)
		}
		if !entryInfo.Mode().IsRegular() {
			return fmt.Errorf("unsupported non-regular file: workspace/%s", rel)
		}
		return copyRegularFile(absPath, target, entryInfo.Mode())
	})
}

func copyRegularFile(src, dest string, mode os.FileMode) error {
	if err := os.MkdirAll(path.Dir(dest), 0o755); err != nil {
		return bucket.UnexpectedError(err)
	}
	in, err := os.Open(src)
	if err != nil {
		return bucket.UnexpectedError(err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm())
	if err != nil {
		return bucket.UnexpectedError(err)
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return bucket.UnexpectedError(copyErr)
	}
	if closeErr != nil {
		return bucket.UnexpectedError(closeErr)
	}
	return nil
}

// SnapshotEditToStaging copies workspace/ to the staging dir and stamps a release id.
// Build catalogs that tree, then publishes the same directory.
func SnapshotEditToStaging() (string, error) {
	if err := os.MkdirAll(path.Join(bucket.Location, "data"), 0o755); err != nil {
		return "", bucket.UnexpectedError(err)
	}
	staging := bucket.StagingLocation()
	_ = os.RemoveAll(staging)
	if err := CopyEditTree(bucket.EditLocation, staging); err != nil {
		_ = os.RemoveAll(staging)
		return "", err
	}
	id, err := newReleaseID()
	if err != nil {
		_ = os.RemoveAll(staging)
		return "", err
	}
	if err := os.WriteFile(path.Join(staging, ReleaseStampFile), []byte(id+"\n"), 0o644); err != nil {
		_ = os.RemoveAll(staging)
		return "", bucket.UnexpectedError(err)
	}
	return id, nil
}

// PublishedReleaseID reads the stamp in data/kive. ok is false when the file is absent.
func PublishedReleaseID() (string, bool, error) {
	raw, err := os.ReadFile(path.Join(bucket.ReleaseLocation, ReleaseStampFile))
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, err
	}
	return strings.TrimSpace(string(raw)), true, nil
}

func carryReleaseStamp(staging string) error {
	stampPath := path.Join(staging, ReleaseStampFile)
	if _, err := os.Stat(stampPath); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return bucket.UnexpectedError(err)
	}
	raw, err := os.ReadFile(path.Join(bucket.ReleaseLocation, ReleaseStampFile))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return bucket.UnexpectedError(err)
	}
	if err := os.WriteFile(stampPath, raw, 0o644); err != nil {
		return bucket.UnexpectedError(err)
	}
	return nil
}

func newReleaseID() (string, error) {
	var b [16]byte
	if _, err := readRandom(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// StageLiveFromEdit replaces data/kive with a regular-file copy of workspace/.
// It keeps the published release id when the edit tree has none, so a refresh
// does not make the catalog stamp look unpublished. kive build mints a new id.
func StageLiveFromEdit() error {
	if err := os.MkdirAll(path.Join(bucket.Location, "data"), 0o755); err != nil {
		return bucket.UnexpectedError(err)
	}
	staging := bucket.StagingLocation()
	_ = os.RemoveAll(staging)
	if err := CopyEditTree(bucket.EditLocation, staging); err != nil {
		_ = os.RemoveAll(staging)
		return err
	}
	if err := carryReleaseStamp(staging); err != nil {
		_ = os.RemoveAll(staging)
		return err
	}
	if err := PublishStagedRelease(staging, bucket.ReleaseLocation); err != nil {
		_ = os.RemoveAll(staging)
		return err
	}
	return nil
}

// PublishStagedRelease atomically replaces release with staging and drops the previous tree.
func PublishStagedRelease(staging, release string) error {
	if err := PublishStagedReleaseKeepingPrevious(staging, release); err != nil {
		return err
	}
	DiscardReplacedRelease(release)
	return nil
}

// DiscardReplacedRelease removes the previous release kept by PublishStagedReleaseKeepingPrevious.
func DiscardReplacedRelease(release string) {
	_ = os.RemoveAll(release + ".old")
}

// PublishStagedReleaseKeepingPrevious swaps staging into release and leaves release.old
// so a failed catalog commit can restore the previous tree.
func PublishStagedReleaseKeepingPrevious(staging, release string) error {
	if err := os.MkdirAll(path.Dir(release), 0o755); err != nil {
		return bucket.UnexpectedError(err)
	}
	return publishStagedRelease(staging, release)
}

func publishStagedRelease(staging, release string) error {
	old := release + ".old"
	_ = os.RemoveAll(old)
	if _, err := os.Lstat(release); err == nil {
		if err := os.Rename(release, old); err != nil {
			return bucket.UnexpectedError(err)
		}
	} else if !os.IsNotExist(err) {
		return bucket.UnexpectedError(err)
	}
	if err := os.Rename(staging, release); err != nil {
		_ = os.Rename(old, release)
		return bucket.UnexpectedError(err)
	}
	return nil
}

// RestorePreviousRelease puts release.old back when a publish must be undone.
// It does nothing when no previous tree was kept.
func RestorePreviousRelease(release string) error {
	old := release + ".old"
	if _, err := os.Lstat(old); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := os.RemoveAll(release); err != nil {
		return err
	}
	return os.Rename(old, release)
}
