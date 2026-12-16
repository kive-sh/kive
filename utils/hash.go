// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package utils

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"kive/bucket"
)

var (
	writeMD5Chunk = func(w io.Writer, b []byte) error {
		_, err := w.Write(b)
		return err
	}
	copyFileDigest = func(w io.Writer, r io.Reader) error {
		_, err := io.Copy(w, r)
		return err
	}
	walkDirectory  = filepath.Walk
	relativizePath = filepath.Rel
)

// HashFile returns the hex MD5 digest of a file.
func HashFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("%w: file %s: %w", bucket.ErrUnexpectedError, path, err)
	}
	defer func() {
		_ = file.Close()
	}()

	digest := md5.New()
	if err := copyFileDigest(digest, file); err != nil {
		return "", fmt.Errorf("%w: file %s: %w", bucket.ErrUnexpectedError, path, err)
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// HashBytes returns the hex MD5 digest of content.
func HashBytes(content []byte) (string, error) {
	sum := md5.Sum(content)
	return hex.EncodeToString(sum[:]), nil
}

// HashDirectory returns a stable MD5 over sorted file hashes under root (skips __pycache__).
func HashDirectory(root string) (string, error) {
	tree, err := HashDirectoryTree(root)
	if err != nil {
		return "", err
	}
	return tree.Aggregate, nil
}

// DirectoryTree is the aggregate hash and per-file digests under a job directory.
type DirectoryTree struct {
	Aggregate string
	Files     map[string]string
}

// HashDirectoryTree returns aggregate and job-relative file hashes under root.
func HashDirectoryTree(root string) (DirectoryTree, error) {
	var filePaths []string
	err := walkDirectory(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("%w: %w", bucket.ErrUnexpectedError, walkErr)
		}
		if strings.Contains(path, "__pycache__") {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !info.IsDir() {
			filePaths = append(filePaths, path)
		}
		return nil
	})
	if err != nil {
		return DirectoryTree{}, err
	}

	sort.Strings(filePaths)

	fileHashes := make(map[string]string, len(filePaths))
	relFiles := make(map[string]string, len(filePaths))
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
		sem      = make(chan struct{}, runtime.NumCPU())
	)

	for _, filePath := range filePaths {
		wg.Add(1)
		sem <- struct{}{}
		go func(path string) {
			defer func() {
				<-sem
				wg.Done()
			}()

			digest, err := HashFile(path)
			if err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				return
			}
			rel, err := relativizePath(root, path)
			if err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = fmt.Errorf("%w: %w", bucket.ErrUnexpectedError, err)
				}
				mu.Unlock()
				return
			}
			rel = filepath.ToSlash(rel)
			mu.Lock()
			fileHashes[path] = digest
			relFiles[rel] = digest
			mu.Unlock()
		}(filePath)
	}
	wg.Wait()
	if firstErr != nil {
		return DirectoryTree{}, firstErr
	}

	combined := md5.New()
	for _, filePath := range filePaths {
		if err := writeMD5Chunk(combined, []byte(fileHashes[filePath])); err != nil {
			return DirectoryTree{}, err
		}
	}
	return DirectoryTree{
		Aggregate: hex.EncodeToString(combined.Sum(nil)),
		Files:     relFiles,
	}, nil
}

// FilterDirectoryTree returns a copy of tree without paths where skip(rel) is true.
func FilterDirectoryTree(tree DirectoryTree, skip func(string) bool) DirectoryTree {
	filtered := make(map[string]string, len(tree.Files))
	rels := make([]string, 0, len(tree.Files))
	for rel, digest := range tree.Files {
		if skip(rel) {
			continue
		}
		filtered[rel] = digest
		rels = append(rels, rel)
	}
	sort.Strings(rels)

	combined := md5.New()
	for _, rel := range rels {
		if err := writeMD5Chunk(combined, []byte(filtered[rel])); err != nil {
			return DirectoryTree{Aggregate: tree.Aggregate, Files: filtered}
		}
	}
	return DirectoryTree{
		Aggregate: hex.EncodeToString(combined.Sum(nil)),
		Files:     filtered,
	}
}
