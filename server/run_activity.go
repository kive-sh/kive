// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"kive/bucket"
)

func (a *runActivityArchive) storeManifest(ctx context.Context, bucketID string, manifest runManifest, files map[string]string) error {
	dsn := a.dsnFor(bucketID)
	if dsn == "" {
		return nil
	}
	bucketDir := a.server.store.path(bucketID)
	ended := time.Time{}
	if manifest.EndedAt != nil {
		ended = *manifest.EndedAt
	}
	if ended.IsZero() {
		ended = time.Now().UTC()
	}
	row := runActivityRow{
		BucketID:    manifest.BucketID,
		RunID:       manifest.ID,
		Op:          manifest.Op,
		Status:      string(manifest.Status),
		StartedAt:   formatRunActivityTime(manifest.StartedAt),
		EndedAt:     formatRunActivityTime(ended),
		Error:       manifest.Error,
		Result:      encodeRunActivityResult(manifest.Result),
		InitiatedBy: manifest.InitiatedBy,
		Audit:       append([]string(nil), manifest.Audit...),
	}
	return a.insert(ctx, bucketDir, dsn, row, files)
}

func collectRunLogFiles(dir string) (map[string]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".log") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		files[entry.Name()] = string(data)
	}
	return files, nil
}

func (reg *runRegistry) archiveFinishedRun(r *runRecord, manifest runManifest) (archived bool, activity []byte) {
	if reg == nil || reg.archive == nil || r == nil || r.store == nil {
		return false, nil
	}
	dsn := reg.archive.dsnFor(r.BucketID)
	if dsn == "" {
		return false, nil
	}
	dir, err := r.store.runDir(r.BucketID, r.ID)
	if err != nil {
		log.Printf("server runs: clickhouse store %s: %v", r.ID, err)
		return false, nil
	}
	files, err := collectRunLogFiles(dir)
	if err != nil {
		log.Printf("server runs: clickhouse store %s: %v", r.ID, err)
		return false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), runActivityInsertTimeout)
	defer cancel()
	if err := reg.archive.storeManifest(ctx, r.BucketID, manifest, files); err != nil {
		log.Printf("server runs: clickhouse store %s: %v", r.ID, err)
		if clickHouseSweepAbort(err) {
			reg.archive.markUnreachable(dsn)
		}
		return false, nil
	}
	if err := r.store.remove(r); err != nil {
		log.Printf("server runs: remove archived run dir %s: %v", r.ID, err)
	}
	return true, []byte(files[serverActivityLog])
}

func (reg *runRegistry) scheduleRunActivitySweep() {
	if reg == nil || reg.archive == nil {
		return
	}
	go func() {
		if !reg.sweepMu.TryLock() {
			return
		}
		defer reg.sweepMu.Unlock()
		reg.sweepRunActivity()
	}()
}

func (reg *runRegistry) sweepRunActivity() {
	ids, err := reg.store.bucketIDs()
	if err != nil {
		log.Printf("server runs: clickhouse sweep list buckets: %v", err)
		return
	}
	skippedDSN := map[string]struct{}{}
	for _, id := range ids {
		dsn := ""
		if reg.archive != nil {
			if reg.archive.server != nil {
				reg.archive.server.maybeEnsureAutoObserveConf(id)
			}
			dsn = reg.archive.dsnFor(id)
		}
		if dsn != "" {
			if _, ok := skippedDSN[dsn]; ok {
				continue
			}
			if reg.archive.skipSweep(dsn) {
				continue
			}
		}
		if aborted := reg.sweepBucketRunActivity(id); aborted && dsn != "" {
			skippedDSN[dsn] = struct{}{}
		}
	}
}

func (reg *runRegistry) sweepBucketRunActivity(bucketID string) (aborted bool) {
	if reg.archive == nil {
		return false
	}
	dsn := reg.archive.dsnFor(bucketID)
	if dsn == "" {
		return false
	}
	if reg.archive.skipSweep(dsn) {
		return true
	}
	root := filepath.Join(reg.store.path(bucketID), "logs", "runs")
	entries, err := os.ReadDir(root)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("server runs: clickhouse sweep read %s: %v", root, err)
		}
	} else {
		pending := 0
		for _, entry := range entries {
			if entry.IsDir() {
				pending++
			}
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			runID := entry.Name()
			if _, err := uuid.Parse(runID); err != nil {
				pending--
				continue
			}
			dir := filepath.Join(root, runID)
			if _, err := os.Stat(filepath.Join(dir, serverActiveMarker)); err == nil {
				pending--
				continue
			}
			manifest, ok := loadSweepManifest(bucketID, runID, dir)
			if !ok {
				pending--
				continue
			}
			files, err := collectRunLogFiles(dir)
			if err != nil {
				log.Printf("server runs: clickhouse sweep %s: %v", runID, err)
				pending--
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), runActivityInsertTimeout)
			err = reg.archive.storeManifest(ctx, bucketID, manifest, files)
			cancel()
			if err != nil {
				if clickHouseSweepAbort(err) {
					reg.archive.markUnreachable(dsn)
					if pending > 1 {
						log.Printf("server runs: clickhouse sweep %s: %v (skipping %d remaining run directories)", runID, err, pending-1)
					} else {
						log.Printf("server runs: clickhouse sweep %s: %v", runID, err)
					}
					return true
				}
				log.Printf("server runs: clickhouse sweep %s: %v", runID, err)
				pending--
				continue
			}
			pending--
			if err := os.RemoveAll(dir); err != nil {
				log.Printf("server runs: remove swept run dir %s: %v", runID, err)
			}
		}
	}
	reg.applyRunActivityRetention(bucketID)
	return false
}

func loadSweepManifest(bucketID, runID, dir string) (runManifest, bool) {
	data, err := os.ReadFile(filepath.Join(dir, serverRunManifest))
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("server runs: clickhouse sweep read manifest %s: %v", dir, err)
			return runManifest{}, false
		}
		info, statErr := os.Stat(dir)
		ended := time.Now().UTC()
		if statErr == nil {
			ended = info.ModTime().UTC()
		}
		return runManifest{
			ID:        runID,
			BucketID:  bucketID,
			StartedAt: ended,
			EndedAt:   &ended,
		}, true
	}
	var manifest runManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		log.Printf("server runs: clickhouse sweep decode manifest %s: %v", dir, err)
		return runManifest{}, false
	}
	if manifest.Status == runRunning {
		return runManifest{}, false
	}
	if manifest.ID == "" {
		manifest.ID = runID
	}
	if manifest.BucketID == "" {
		manifest.BucketID = bucketID
	}
	return manifest, true
}

func (reg *runRegistry) applyRunActivityRetention(bucketID string) {
	if reg.archive == nil {
		return
	}
	dsn := reg.archive.dsnFor(bucketID)
	if dsn == "" {
		return
	}
	count, days, disabled, err := bucket.LogRunRetentionAt(reg.store.path(bucketID))
	if err != nil {
		log.Printf("server runs: clickhouse retention %s: %v", bucketID, err)
		return
	}
	if disabled {
		return
	}
	bucketDir := reg.store.path(bucketID)
	ctx, cancel := context.WithTimeout(context.Background(), observeQueryTimeout)
	defer cancel()
	rows, err := reg.archive.listMeta(ctx, bucketDir, dsn, bucketID)
	if err != nil {
		log.Printf("server runs: clickhouse retention list %s: %v", bucketID, err)
		return
	}
	keep := map[string]struct{}{}
	type dated struct {
		id  string
		end time.Time
	}
	items := make([]dated, 0, len(rows))
	for _, row := range rows {
		end := parseRunActivityTime(row.EndedAt)
		items = append(items, dated{id: row.RunID, end: end})
	}
	if days > 0 {
		cutoff := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
		for _, item := range items {
			if !item.end.Before(cutoff) {
				keep[item.id] = struct{}{}
			}
		}
	} else {
		for _, item := range items {
			keep[item.id] = struct{}{}
		}
	}
	if count > 0 {
		sorted := append([]dated(nil), items...)
		sort.SliceStable(sorted, func(i, j int) bool {
			return sorted[i].end.After(sorted[j].end)
		})
		counted := map[string]struct{}{}
		n := 0
		for _, item := range sorted {
			if _, ok := keep[item.id]; !ok {
				continue
			}
			if n >= count {
				delete(keep, item.id)
				continue
			}
			counted[item.id] = struct{}{}
			n++
		}
		keep = counted
	}
	var drop []string
	for _, item := range items {
		if _, ok := keep[item.id]; !ok {
			drop = append(drop, item.id)
		}
	}
	if len(drop) == 0 {
		return
	}
	if err := reg.archive.deleteRunIDs(ctx, bucketDir, dsn, bucketID, drop); err != nil {
		log.Printf("server runs: clickhouse retention delete %s: %v", bucketID, err)
		return
	}
	reg.mu.Lock()
	for _, id := range drop {
		if r, ok := reg.runs[id]; ok && r.BucketID == bucketID && r.status() != runRunning {
			delete(reg.runs, id)
		}
	}
	reg.mu.Unlock()
	reg.bumpRuns()
}

func (reg *runRegistry) mergeClickHouseHistory() {
	if reg == nil || reg.archive == nil {
		return
	}
	buckets, err := reg.store.list("")
	if err != nil {
		log.Printf("server runs: clickhouse history list buckets: %v", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), observeQueryTimeout)
	defer cancel()
	runStore := newRunStore(reg.store)
	for _, info := range buckets {
		dsn := reg.archive.dsnFor(info.ID)
		if dsn == "" {
			continue
		}
		rows, err := reg.archive.listMeta(ctx, reg.store.path(info.ID), dsn, info.ID)
		if err != nil {
			log.Printf("server runs: clickhouse history for %s unavailable: %v", info.ID, err)
			continue
		}
		for _, row := range rows {
			if strings.TrimSpace(row.Op) == "" {
				continue
			}
			if _, err := uuid.Parse(row.RunID); err != nil {
				continue
			}
			if !validRunStatus(runStatus(row.Status)) {
				continue
			}
			reg.mu.Lock()
			_, exists := reg.runs[row.RunID]
			reg.mu.Unlock()
			if exists {
				continue
			}
			started := parseRunActivityTime(row.StartedAt)
			ended := parseRunActivityTime(row.EndedAt)
			r := &runRecord{
				ID:          row.RunID,
				BucketID:    row.BucketID,
				Op:          row.Op,
				Status:      runStatus(row.Status),
				Error:       row.Error,
				Result:      decodeRunActivityResult(row.Result),
				StartedAt:   started,
				InitiatedBy: row.InitiatedBy,
				store:       runStore,
				reg:         reg,
				archived:    true,
			}
			if !ended.IsZero() {
				endCopy := ended
				r.EndedAt = &endCopy
			}
			for _, line := range row.Audit {
				_, _ = r.auditBuf.WriteString(line + "\n")
			}
			reg.mu.Lock()
			if _, exists := reg.runs[r.ID]; !exists {
				reg.runs[r.ID] = r
			}
			reg.mu.Unlock()
		}
	}
}

func (reg *runRegistry) loadArchivedActivity(r *runRecord) []byte {
	if reg == nil || reg.archive == nil || r == nil {
		return nil
	}
	dsn := reg.archive.dsnFor(r.BucketID)
	if dsn == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), observeQueryTimeout)
	defer cancel()
	files, err := reg.archive.loadFiles(ctx, reg.store.path(r.BucketID), dsn, r.BucketID, r.ID)
	if err != nil {
		log.Printf("server runs: clickhouse load activity %s: %v", r.ID, err)
		return nil
	}
	if files == nil {
		return nil
	}
	return []byte(files[serverActivityLog])
}

func (s *Server) deleteRunActivityBucket(bucketID string) {
	if s == nil || s.runs == nil || s.runs.archive == nil {
		return
	}
	bucketDir := s.store.path(bucketID)
	dsn, _, err := resolveBucketClickHouseDSN(bucketDir, s.opts.ClickHouseDSN)
	if err != nil || strings.TrimSpace(dsn) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), observeQueryTimeout)
	defer cancel()
	if err := s.runs.archive.deleteBucket(ctx, bucketDir, dsn, bucketID); err != nil {
		log.Printf("server runs: clickhouse delete bucket %s: %v", bucketID, err)
	}
}
