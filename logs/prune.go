// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package logs

import (
	"log"
	"os"
	"path/filepath"
	"sort"
	"time"

	"kive/bucket"
)

var (
	removeRunLogDirFn    = os.RemoveAll
	runLogEntryInfo      = func(entry os.DirEntry) (os.FileInfo, error) { return entry.Info() }
	lstatRunActiveMarker = os.Lstat
)

// PruneOptions controls deletion of logs/runs/<run_id>/ directories.
type PruneOptions struct {
	RetentionCount int // 0 = no count limit
	RetentionDays  int // 0 = no age limit
}

type runLogDir struct {
	path string
	mod  time.Time
}

// PruneRunLogs deletes old run log directories under logs/runs/.
func PruneRunLogs(opts PruneOptions) (removed int, err error) {
	if opts.RetentionCount == 0 && opts.RetentionDays == 0 {
		return 0, nil
	}

	entries, err := os.ReadDir(bucket.RunLogLocation)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}

	dirs := make([]runLogDir, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(bucket.RunLogLocation, entry.Name())
		if _, err := lstatRunActiveMarker(filepath.Join(path, ".server-active")); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			// A marker we cannot stat might still mean the run is active.
			log.Printf("logs: skip run log directory %s: %v", path, err)
			continue
		}
		info, statErr := runLogEntryInfo(entry)
		if statErr != nil {
			return removed, statErr
		}
		dirs = append(dirs, runLogDir{path: path, mod: runDirActivityTime(path, info.ModTime())})
	}

	sort.SliceStable(dirs, func(i, j int) bool {
		if !dirs[i].mod.Equal(dirs[j].mod) {
			return dirs[i].mod.After(dirs[j].mod)
		}
		return dirs[i].path > dirs[j].path
	})

	toDelete := make(map[string]struct{})
	if opts.RetentionCount > 0 {
		for i := opts.RetentionCount; i < len(dirs); i++ {
			toDelete[dirs[i].path] = struct{}{}
		}
	}

	if opts.RetentionDays > 0 {
		cutoff := time.Now().Add(-time.Duration(opts.RetentionDays) * 24 * time.Hour)
		for _, dir := range dirs {
			if dir.mod.Before(cutoff) {
				toDelete[dir.path] = struct{}{}
			}
		}
	}

	for path := range toDelete {
		if rmErr := removeRunLogDirFn(path); rmErr != nil {
			log.Printf("logs: remove run log directory %s: %v", path, rmErr)
			continue
		}
		removed++
	}
	return removed, nil
}

// runDirActivityTime is the newest mtime in the run directory. Appending to an
// existing log does not update the directory mtime, so age and count retention
// follow the latest file write instead of when the directory was created.
func runDirActivityTime(path string, dirMod time.Time) time.Time {
	latest := dirMod
	entries, err := os.ReadDir(path)
	if err != nil {
		return latest
	}
	for _, entry := range entries {
		info, err := runLogEntryInfo(entry)
		if err != nil {
			continue
		}
		if mod := info.ModTime(); mod.After(latest) {
			latest = mod
		}
	}
	return latest
}

// PruneRunLogsFromConfig reads retention settings from kive.conf and prunes run logs.
func PruneRunLogsFromConfig() (removed int, err error) {
	count, days, disabled, err := bucket.LogRunRetentionFromConfig()
	if err != nil || disabled {
		return 0, err
	}
	return PruneRunLogs(PruneOptions{
		RetentionCount: count,
		RetentionDays:  days,
	})
}
