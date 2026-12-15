// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sort"
	"strings"

	"kive/workspace"

	"golang.org/x/sys/unix"
)

var (
	errFileUnavailable = errors.New("file is not available")
	errFileTooLarge    = errors.New("file exceeds maximum size")
	// newOSFile wraps os.NewFile. A successful Open never yields a nil *os.File.
	newOSFile = os.NewFile
	// readRegularBytes reads a capped file. Size is checked first, so a read
	// cannot exceed the cap for a regular file that stays the same size.
	readRegularBytes = func(r io.Reader) ([]byte, error) {
		return io.ReadAll(io.LimitReader(r, int64(maxServeFileBytes)+1))
	}
	// readSourceDir and statSourceChild cover directory reads that succeed
	// once the directory has been opened.
	readSourceDir = func(dir *os.File) ([]os.DirEntry, error) {
		return dir.ReadDir(-1)
	}
	statSourceChild = func(f *os.File) (os.FileInfo, error) {
		return f.Stat()
	}
)

// maxServeFileBytes caps authenticated source/job file reads returned to the UI.
var maxServeFileBytes = 8 << 20

var protectedBucketDirs = map[string]struct{}{
	".ssh":    {},
	"data":    {},
	"logs":    {},
	"secrets": {},
	"tmp":     {},
}

func splitRelativeFilePath(rel string) ([]string, error) {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.ContainsAny(rel, "\\\x00") {
		return nil, errFileUnavailable
	}
	parts := strings.Split(rel, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return nil, errFileUnavailable
		}
	}
	return parts, nil
}

func authorizeSourceFile(rel string) ([]string, error) {
	parts, err := splitRelativeFilePath(rel)
	if err != nil {
		return nil, err
	}
	if _, protected := protectedBucketDirs[parts[0]]; protected {
		return nil, errFileUnavailable
	}
	if len(parts) == 1 && parts[0] == "kive.conf" {
		return parts, nil
	}
	if len(parts) > 1 && (parts[0] == "workspace" || parts[0] == "templates") {
		return parts, nil
	}
	return nil, errFileUnavailable
}

func openDirectory(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errFileUnavailable
	}
	file := newOSFile(uintptr(fd), path)
	if file == nil {
		_ = unix.Close(fd)
		return nil, errFileUnavailable
	}
	return file, nil
}

func openDirectoryAt(parent *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errFileUnavailable
	}
	file := newOSFile(uintptr(fd), name)
	if file == nil {
		_ = unix.Close(fd)
		return nil, errFileUnavailable
	}
	return file, nil
}

func openDirectoryPathAt(parent *os.File, parts []string) (*os.File, error) {
	current := parent
	owned := false
	for _, part := range parts {
		next, err := openDirectoryAt(current, part)
		if owned {
			_ = current.Close()
		}
		if err != nil {
			return nil, err
		}
		current = next
		owned = true
	}
	if !owned {
		return nil, fmt.Errorf("directory path is empty")
	}
	return current, nil
}

func readRegularFileAt(parent *os.File, parts []string) ([]byte, error) {
	if len(parts) == 0 {
		return nil, errFileUnavailable
	}
	dir := parent
	owned := false
	if len(parts) > 1 {
		var err error
		dir, err = openDirectoryPathAt(parent, parts[:len(parts)-1])
		if err != nil {
			return nil, errFileUnavailable
		}
		owned = true
	}
	if owned {
		defer dir.Close()
	}

	fd, err := unix.Openat(
		int(dir.Fd()),
		parts[len(parts)-1],
		unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK,
		0,
	)
	if err != nil {
		return nil, errFileUnavailable
	}
	file := newOSFile(uintptr(fd), parts[len(parts)-1])
	if file == nil {
		_ = unix.Close(fd)
		return nil, errFileUnavailable
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errFileUnavailable
	}
	if info.Size() > int64(maxServeFileBytes) {
		return nil, errFileTooLarge
	}
	data, err := readRegularBytes(file)
	if err != nil {
		return nil, errFileUnavailable
	}
	if int64(len(data)) > int64(maxServeFileBytes) {
		return nil, errFileTooLarge
	}
	return data, nil
}

func (s bucketStore) openBucketDirectory(id string) (*os.File, error) {
	if err := validateBucketID(id); err != nil {
		return nil, err
	}
	root, err := openDirectory(s.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return openDirectoryAt(root, id)
}

func (s bucketStore) readBucketFile(id string, parts []string) ([]byte, error) {
	root, err := s.openBucketDirectory(id)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return readRegularFileAt(root, parts)
}

func (s bucketStore) listJobSourceFiles(id, job, prefix string) ([]map[string]any, error) {
	root, err := s.openBucketDirectory(id)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	jobDir, err := openDirectoryPathAt(root, []string{"workspace", "jobs", job})
	if err != nil {
		return nil, fmt.Errorf("job not found")
	}
	defer jobDir.Close()

	var out []map[string]any
	if err := walkSourceDirectory(jobDir, "", prefix, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func walkSourceDirectory(dir *os.File, parent, prefix string, out *[]map[string]any) error {
	entries, err := readSourceDir(dir)
	if err != nil {
		return errFileUnavailable
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	for _, entry := range entries {
		rel := entry.Name()
		if parent != "" {
			rel = parent + "/" + rel
		}

		child, err := openDirectoryAt(dir, entry.Name())
		if err == nil {
			info, statErr := statSourceChild(child)
			if statErr != nil {
				_ = child.Close()
				continue
			}
			dirEntry := fs.FileInfoToDirEntry(info)
			if workspace.ShouldSkipJobWalk(rel, dirEntry) {
				_ = child.Close()
				continue
			}
			if pathMatchesPrefix(rel, prefix, true) {
				*out = append(*out, map[string]any{"path": rel, "type": "dir", "size": int64(0)})
			}
			if err := walkSourceDirectory(child, rel, prefix, out); err != nil {
				_ = child.Close()
				return err
			}
			_ = child.Close()
			continue
		}

		fd, err := unix.Openat(
			int(dir.Fd()),
			entry.Name(),
			unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK,
			0,
		)
		if err != nil {
			continue
		}
		file := newOSFile(uintptr(fd), entry.Name())
		if file == nil {
			_ = unix.Close(fd)
			continue
		}
		info, statErr := file.Stat()
		_ = file.Close()
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		if workspace.ShouldSkipJobWalk(rel, fs.FileInfoToDirEntry(info)) || !pathMatchesPrefix(rel, prefix, false) {
			continue
		}
		*out = append(*out, map[string]any{"path": rel, "type": "file", "size": info.Size()})
	}
	return nil
}

func pathMatchesPrefix(rel, prefix string, directory bool) bool {
	if prefix == "" || strings.HasPrefix(rel, prefix) {
		return true
	}
	return directory && strings.HasPrefix(prefix, rel)
}
