// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"kive/bucket"
	"kive/store"
)

const (
	// DeployHistoryRetention is the maximum number of overall deploy history rows retained.
	DeployHistoryRetention = store.DeployHistoryRetention

	DeployHistoryStatusSucceeded = "succeeded"
	DeployHistoryStatusFailed    = "failed"
	DeployHistoryStatusCancelled = "cancelled"

	DeployHistoryOutcomeSkipped  = "skipped"
	DeployHistoryOutcomeDeployed = "deployed"
	DeployHistoryOutcomeFailed   = "failed"
	DeployHistoryOutcomeAborted  = "aborted"
)

type DeployHistoryJob = store.DeployHistoryJob
type DeployHistoryEntry = store.DeployHistoryEntry
type DeployHistoryRecord = store.DeployHistoryRecord

// InsertDeployHistory stores one overall deploy and its job outcomes.
func InsertDeployHistory(tx store.Tx, record DeployHistoryRecord) error {
	return tx.InsertDeployHistory(record)
}

// CountPromotableSourceRevisions returns the number of distinct source_revision
// values among succeeded+changed deploy history rows.
func CountPromotableSourceRevisions(tx store.Tx) (int, error) {
	hashes, err := PromotableSourceRevisions(tx)
	if err != nil {
		return 0, err
	}
	return len(hashes), nil
}

// PromotableSourceRevisions returns distinct source_revision hashes from
// succeeded+changed deploy history rows (promotion candidates).
func PromotableSourceRevisions(tx store.Tx) ([]string, error) {
	return tx.PromotableSourceRevisions()
}

// PruneDeployHistory deletes deploy history rows beyond keep newest entries.
func PruneDeployHistory(tx store.Tx, keep int) error {
	return tx.PruneDeployHistory(keep)
}

// PruneDeployHistoryKeepingRevisions drops history rows whose source_revision is
// non-empty and not in keep. Rows with empty source_revision are capped to keepNewestOrphan.
func PruneDeployHistoryKeepingRevisions(tx store.Tx, keep []string, keepNewestOrphan int) error {
	if skip, err := skipIfCatalogTableMissing(tx, "deploy_history"); err != nil || skip {
		return err
	}
	keepSet := make(map[string]struct{}, len(keep))
	for _, hash := range keep {
		hash = strings.TrimSpace(hash)
		if hash != "" {
			keepSet[hash] = struct{}{}
		}
	}
	metas, err := tx.ListDeployHistoryMeta()
	if err != nil {
		return err
	}
	drop := make([]string, 0)
	orphans := make([]store.DeployHistoryRunMeta, 0)
	for _, meta := range metas {
		sourceRevision := strings.TrimSpace(meta.SourceRevision)
		if sourceRevision == "" {
			orphans = append(orphans, meta)
			continue
		}
		if _, ok := keepSet[sourceRevision]; !ok {
			drop = append(drop, meta.RunID)
		}
	}
	if keepNewestOrphan < 1 {
		keepNewestOrphan = DeployHistoryRetention
	}
	if len(orphans) > keepNewestOrphan {
		sort.Slice(orphans, func(i, j int) bool {
			if orphans[i].EndedAt.Equal(orphans[j].EndedAt) {
				return orphans[i].Generation > orphans[j].Generation
			}
			return orphans[i].EndedAt.After(orphans[j].EndedAt)
		})
		for _, meta := range orphans[keepNewestOrphan:] {
			drop = append(drop, meta.RunID)
		}
	}
	return tx.DeleteDeployHistoryRuns(drop)
}

// DeployHistorySourceRevisions returns non-empty source_revision hashes from deploy_history.
func DeployHistorySourceRevisions(tx store.Tx) ([]string, error) {
	return tx.DeployHistorySourceRevisions()
}

// ListDeployHistory returns newest-first overall deploys with nested jobs.
func ListDeployHistory(tx store.Tx, limit int, jobsFilter []string) ([]DeployHistoryEntry, error) {
	return tx.ListDeployHistory(limit, jobsFilter)
}

// ListPromotableDeployHistory returns newest-first succeeded+changed deploys with
// a non-empty source_revision.
func ListPromotableDeployHistory(tx store.Tx, limit int) ([]DeployHistoryEntry, error) {
	return tx.ListPromotableDeployHistory(limit)
}

// NewestPromotableDeployMark returns the newest (ended_at, generation) among
// succeeded+changed rows for sourceRevision.
func NewestPromotableDeployMark(tx store.Tx, sourceRevision string) (endedAt time.Time, generation int, found bool, err error) {
	return tx.NewestPromotableDeployMark(sourceRevision)
}

type sourceRevisionStateFile struct {
	Current string `json:"current"`
}

// CurrentSourceRevision returns the server bucket's current source revision hash, or "".
func CurrentSourceRevision() string {
	path := filepath.Join(bucket.Location, ".kive", "source-revisions", "state.json")
	encoded, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var state sourceRevisionStateFile
	if err := json.Unmarshal(encoded, &state); err != nil {
		return ""
	}
	return strings.TrimSpace(state.Current)
}
