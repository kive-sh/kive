// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package gc

import (
	"log"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/sourcerevision"
	"kive/store"
)

var (
	loadPromotionStateFn        = data.LoadPromotionState
	deployHistoryPinRevisionsFn = deployHistoryPinRevisions
	markerSourceRevisionsFn     = sourcerevision.MarkerSourceRevisions
	hasFifoMarkerFn             = sourcerevision.HasFifoMarker
	promotableSourceRevisionsFn = data.PromotableSourceRevisions
	pruneSourceRevisionsFn      = sourcerevision.Prune
	retainedHashesFn            = sourcerevision.RetainedHashes
	listDeployHistoryFn         = data.ListDeployHistory
	hasAnyMarkersFn             = sourcerevision.HasAnyMarkers
	pruneDeployHistoryKeepingFn = data.PruneDeployHistoryKeepingRevisions
	prunePromotionKeepingFn     = data.PrunePromotionStateKeepingRevisions
)

// HistoryOptions carries optional pins for source-revision GC.
type HistoryOptions struct {
	SourceRevisionPins []string
}

// CollectSourceRevisionHistoryPins returns merged pins used to retain source
// revision artifacts. It does not prune history or revisions; callers that need
// full GC should use pruneHistory / PruneSourceRevisionsAndHistory.
//
// Deploy and promotion history contribute at most the newest RetentionCount
// entries' source_revision values (plus last_source_revision). Marker pins and
// (when any fifo marker exists) all promotable deploy revisions are included in full.
func CollectSourceRevisionHistoryPins(tx store.Tx, bucketDir string, peerPins []string) ([]string, error) {
	state, err := loadPromotionStateFn(bucketDir)
	if err != nil {
		return nil, err
	}
	promotionPins := promotionHistoryPinRevisions(state, sourcerevision.RetentionCount)

	deployPins, err := deployHistoryPinRevisionsFn(tx, sourcerevision.RetentionCount)
	if err != nil {
		return nil, err
	}
	markerPins, err := markerSourceRevisionsFn(bucketDir)
	if err != nil {
		return nil, err
	}

	pins := MergeSourceRevisionPins(promotionPins, deployPins, peerPins, markerPins)

	hasFifo, err := hasFifoMarkerFn(bucketDir)
	if err != nil {
		return nil, err
	}
	if hasFifo {
		promotable, err := promotableSourceRevisionsFn(tx)
		if err != nil {
			return nil, err
		}
		pins = MergeSourceRevisionPins(pins, promotable)
	}
	return pins, nil
}

func promotionHistoryPinRevisions(state data.PromotionState, newest int) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0)
	add := func(hash string) {
		hash = strings.TrimSpace(hash)
		if hash == "" {
			return
		}
		if _, ok := seen[hash]; ok {
			return
		}
		seen[hash] = struct{}{}
		out = append(out, hash)
	}
	add(state.LastSourceRevision)
	limit := newest
	if limit < 1 {
		limit = data.PromotionHistoryRetention
	}
	for i, entry := range state.History {
		if i >= limit {
			break
		}
		add(entry.SourceRevision)
	}
	return out
}

func deployHistoryPinRevisions(tx store.Tx, newest int) ([]string, error) {
	if newest < 1 {
		newest = data.DeployHistoryRetention
	}
	entries, err := listDeployHistoryFn(tx, newest, nil)
	if err != nil {
		return nil, err
	}
	seen := map[string]struct{}{}
	out := make([]string, 0)
	for _, entry := range entries {
		hash := strings.TrimSpace(entry.SourceRevision)
		if hash == "" {
			continue
		}
		if _, ok := seen[hash]; ok {
			continue
		}
		seen[hash] = struct{}{}
		out = append(out, hash)
	}
	return out, nil
}

// pruneHistory reconciles source-revision artifacts then prunes deploy/promotion
// history for revisions that no longer exist.
func pruneHistory(tx store.Tx, bucketDir string, opts HistoryOptions) error {
	return PruneSourceRevisionsAndHistory(tx, bucketDir, opts.SourceRevisionPins)
}

// sourceRevisionGCNeeded reports whether this bucket participates in push/promote
// source-revision storage (.kive/). Pure CLI buckets without push history skip
// creating .kive during GC; deploy-history orphan pruning still runs separately.
func sourceRevisionGCNeeded(tx store.Tx, bucketDir string, peerPins []string) (bool, error) {
	if sourcerevision.DirPresent(bucketDir) {
		return true, nil
	}
	if len(peerPins) > 0 {
		return true, nil
	}
	deployPins, err := deployHistoryPinRevisionsFn(tx, 1)
	if err != nil {
		return false, err
	}
	return len(deployPins) > 0, nil
}

func pruneDeployHistoryOrphans(tx store.Tx) error {
	return pruneDeployHistoryKeepingFn(tx, nil, data.DeployHistoryRetention)
}

// PruneSourceRevisionsAndHistory computes pins, prunes revision dirs, then
// drops deploy/promotion history rows for gone revisions.
func PruneSourceRevisionsAndHistory(tx store.Tx, bucketDir string, peerPins []string) error {
	needed, err := sourceRevisionGCNeeded(tx, bucketDir, peerPins)
	if err != nil {
		return err
	}
	if !needed {
		log.Printf("gc: skipping source-revisions reconcile (no .kive on bucket)")
		return pruneDeployHistoryOrphans(tx)
	}

	pins, err := CollectSourceRevisionHistoryPins(tx, bucketDir, peerPins)
	if err != nil {
		return err
	}

	hasMarkers, err := hasAnyMarkersFn(bucketDir)
	if err != nil {
		return err
	}
	keepNewest := 0
	if !hasMarkers {
		keepNewest = sourcerevision.RetentionCount
	}
	log.Printf("gc: source-revisions pins merged=%d keep_newest=%d", len(pins), keepNewest)

	if err := pruneSourceRevisionsFn(bucketDir, sourcerevision.PruneOptions{
		ExtraPins:  pins,
		KeepNewest: keepNewest,
	}); err != nil {
		return err
	}

	kept, err := retainedHashesFn(bucketDir)
	if err != nil {
		return err
	}
	if err := pruneDeployHistoryKeepingFn(tx, kept, data.DeployHistoryRetention); err != nil {
		return err
	}
	if _, err := prunePromotionKeepingFn(bucketDir, kept); err != nil {
		return err
	}
	log.Printf("gc: source-revisions and history prune done kept=%d", len(kept))
	return nil
}

// MergeSourceRevisionPins deduplicates source-revision hashes from pin groups.
func MergeSourceRevisionPins(groups ...[]string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0)
	for _, group := range groups {
		for _, hash := range group {
			if hash == "" {
				continue
			}
			if _, ok := seen[hash]; ok {
				continue
			}
			seen[hash] = struct{}{}
			out = append(out, hash)
		}
	}
	return out
}

// pruneHistoryForBucket runs history GC using bucket.Location as the bucket root.
func pruneHistoryForBucket(tx store.Tx, opts HistoryOptions) error {
	bucketDir := bucket.Location
	if bucketDir == "" {
		return nil
	}
	return pruneHistory(tx, bucketDir, opts)
}
