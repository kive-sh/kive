// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
)

const (
	serverRunManifest  = "server-run.json"
	serverActivityLog  = "activity.log"
	serverActiveMarker = ".server-active"

	// maxActivityChunkBytes caps a single activity.log read for log polling.
	maxActivityChunkBytes = 1 << 20
)

// closeActivityFile closes a run log. A successful Open does not fail Close.
var closeActivityFile = func(f *os.File) error { return f.Close() }

// chmodActivityFile chmods a run log. Tests replace it to fail the write path.
var chmodActivityFile = func(f *os.File, mode os.FileMode) error { return f.Chmod(mode) }

// writeActivityFile writes a run manifest. Tests replace it because a normal
// temp file accepts the write.
var writeActivityFile = func(f *os.File, data []byte) (int, error) { return f.Write(data) }

// syncActivityFile syncs a run log. Tests replace it to fail the write path.
var syncActivityFile = func(f *os.File) error { return f.Sync() }

// statActivityFile stats an open activity log. Tests replace it to fail Stat.
var statActivityFile = func(f *os.File) (os.FileInfo, error) { return f.Stat() }

// seekActivityFile seeks an open activity log. Tests replace it to fail Seek.
var seekActivityFile = func(f *os.File, offset int64, whence int) (int64, error) {
	return f.Seek(offset, whence)
}

type runManifest struct {
	ID           string     `json:"id"`
	BucketID     string     `json:"bucket_id"`
	Op           string     `json:"op"`
	Status       runStatus  `json:"status"`
	Error        string     `json:"error,omitempty"`
	Result       any        `json:"result,omitempty"`
	StartedAt    time.Time  `json:"started_at"`
	EndedAt      *time.Time `json:"ended_at,omitempty"`
	InitiatedBy  string     `json:"initiated_by,omitempty"`
	Audit        []string   `json:"audit,omitempty"`
}

type runStore struct {
	buckets bucketStore
}

func newRunStore(buckets bucketStore) *runStore {
	return &runStore{buckets: buckets}
}

func (s *runStore) runDir(bucketID, runID string) (string, error) {
	if err := validateBucketID(bucketID); err != nil {
		return "", err
	}
	if _, err := uuid.Parse(runID); err != nil {
		return "", fmt.Errorf("run id must be a UUID")
	}
	return filepath.Join(s.buckets.path(bucketID), "logs", "runs", runID), nil
}

func (s *runStore) create(r *runRecord) error {
	dir, err := s.runDir(r.BucketID, r.ID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	activity, err := os.OpenFile(filepath.Join(dir, serverActivityLog), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if err := closeActivityFile(activity); err != nil {
		return err
	}
	r.mu.Lock()
	manifest := r.manifestLocked()
	r.mu.Unlock()
	return s.writeManifest(manifest)
}

func (s *runStore) remove(r *runRecord) error {
	dir, err := s.runDir(r.BucketID, r.ID)
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// writeManifest persists a runManifest snapshot. Callers must not hold r.mu;
// build the snapshot under the lock, then call this outside it.
func (s *runStore) writeManifest(manifest runManifest) error {
	dir, err := s.runDir(manifest.BucketID, manifest.ID)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".server-run-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := chmodActivityFile(tmp, 0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := writeActivityFile(tmp, data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := syncActivityFile(tmp); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := closeActivityFile(tmp); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, filepath.Join(dir, serverRunManifest)); err != nil {
		return err
	}
	activePath := filepath.Join(dir, serverActiveMarker)
	if manifest.Status == runRunning {
		if err := os.WriteFile(activePath, nil, 0o644); err != nil {
			return err
		}
		return nil
	}
	if err := os.Remove(activePath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (s *runStore) appendActivity(r *runRecord, p []byte) error {
	if len(p) == 0 {
		return nil
	}
	dir, err := s.runDir(r.BucketID, r.ID)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(dir, serverActivityLog), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(p)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func (s *runStore) exists(r *runRecord) bool {
	dir, err := s.runDir(r.BucketID, r.ID)
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(dir, serverRunManifest))
	return err == nil
}

func (s *runStore) readActivity(r *runRecord, after int) (chunk []byte, cursor int, err error) {
	dir, err := s.runDir(r.BucketID, r.ID)
	if err != nil {
		return nil, after, err
	}
	file, err := os.Open(filepath.Join(dir, serverActivityLog))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, 0, nil
		}
		return nil, after, err
	}
	defer func() { _ = file.Close() }()
	info, err := statActivityFile(file)
	if err != nil {
		return nil, after, err
	}
	size := info.Size()
	if after < 0 {
		after = 0
	}
	if int64(after) > size {
		after = int(size)
	}
	if _, err := seekActivityFile(file, int64(after), io.SeekStart); err != nil {
		return nil, after, err
	}
	data, err := io.ReadAll(io.LimitReader(file, maxActivityChunkBytes))
	if err != nil {
		return nil, after, err
	}
	return data, after + len(data), nil
}

func (s *runStore) load() []*runRecord {
	buckets, err := s.buckets.list("")
	if err != nil {
		log.Printf("server runs: list buckets: %v", err)
		return nil
	}
	var out []*runRecord
	for _, bucket := range buckets {
		root := filepath.Join(s.buckets.path(bucket.ID), "logs", "runs")
		entries, err := os.ReadDir(root)
		if err != nil {
			if !os.IsNotExist(err) {
				log.Printf("server runs: read %s: %v", root, err)
			}
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			runID := entry.Name()
			if _, err := uuid.Parse(runID); err != nil {
				continue
			}
			path := filepath.Join(root, runID, serverRunManifest)
			data, err := os.ReadFile(path)
			if err != nil {
				if !os.IsNotExist(err) {
					log.Printf("server runs: read manifest %s: %v", path, err)
				}
				continue
			}
			var manifest runManifest
			if err := json.Unmarshal(data, &manifest); err != nil {
				log.Printf("server runs: decode manifest %s: %v", path, err)
				continue
			}
			if manifest.ID != runID || manifest.BucketID != bucket.ID || manifest.Op == "" ||
				manifest.StartedAt.IsZero() || !validRunStatus(manifest.Status) {
				log.Printf("server runs: invalid manifest %s", path)
				continue
			}
			r := &runRecord{
				ID:          manifest.ID,
				BucketID:    manifest.BucketID,
				Op:          manifest.Op,
				Status:      manifest.Status,
				Error:       manifest.Error,
				Result:      manifest.Result,
				StartedAt:   manifest.StartedAt,
				EndedAt:     manifest.EndedAt,
				InitiatedBy: manifest.InitiatedBy,
				store:     s,
			}
			for _, line := range manifest.Audit {
				_, _ = r.auditBuf.WriteString(line + "\n")
			}
			if r.Status == runRunning {
				now := time.Now().UTC()
				r.Status = runFailed
				r.Error = "server restarted before run completed"
				r.EndedAt = &now
				msg := "error: " + r.Error
				r.appendAuditLocked(msg)
				activity := []byte(msg + "\n--\n")
				r.appendActivityLocked(activity)
				manifest := r.manifestLocked()
				if err := s.appendActivity(r, activity); err != nil {
					r.persistErr = err
				}
				if err := s.writeManifest(manifest); err != nil && r.persistErr == nil {
					r.persistErr = err
				}
			}
			out = append(out, r)
		}
	}
	return out
}

func validRunStatus(status runStatus) bool {
	switch status {
	case runRunning, runSucceeded, runFailed, runCancelled:
		return true
	default:
		return false
	}
}
