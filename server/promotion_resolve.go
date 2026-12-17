// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"kive/bucket"
	"kive/data"
	"kive/store"
)

var promotionSchedulerInterval = time.Minute

// timezoneAtFn reads the bucket timezone. Feature detection uses the same
// kive.conf read, so a timezone error is not reachable after the feature check.
var timezoneAtFn = bucket.TimezoneAt

// newestPromotableMark loads one deploy mark. The list query uses the same
// table, so a mark error after a successful list is not reachable.
var newestPromotableMark = data.NewestPromotableDeployMark

// normalizeResolvedPromotion checks a promotion config that readMeta already
// normalized, so this second call does not fail on a stored file.
var normalizeResolvedPromotion = normalizePromotionConfig

var (
	errNoPromotionCandidate     = errors.New("no eligible promotion candidate")
	errPromoteFrozen            = errors.New("promote freeze is active")
	errPromotionFeatureDisabled = errors.New("promotion feature is not enabled")
)

// requirePromotionFeature writes 404 when kive.conf features.promotion is off.
// Returns false when the handler should stop.
func (s *Server) requirePromotionFeature(w http.ResponseWriter, bucketID string) bool {
	if s.store.promotionFeatureEnabled(bucketID) {
		return true
	}
	writeError(w, http.StatusNotFound, errPromotionFeatureDisabled.Error())
	return false
}

type promotionCandidate struct {
	SourceBucketID string
	SourceRoot     string
	SourceRevision string
	SourceRunID    string
	Entry          data.DeployHistoryEntry
}

// resolvePromotionCandidate loads config/history and returns the next promote target.
// force skips soak, allow-schedule, FIFO step_delay, and the last-deploy pull gate, and
// does not require promotion.enabled. Freeze-policy schedules are never skipped.
func (s *Server) resolvePromotionCandidate(bucketID string, force bool) (promotionCandidate, *BucketPromotionConfig, error) {
	return s.resolvePromotionCandidateAt(bucketID, force, time.Now())
}

// resolvePromotionCandidateAt is resolvePromotionCandidate with an injectable clock
// for deterministic schedule-window tests.
func (s *Server) resolvePromotionCandidateAt(bucketID string, force bool, now time.Time) (promotionCandidate, *BucketPromotionConfig, error) {
	if !s.store.promotionFeatureEnabled(bucketID) {
		return promotionCandidate{}, nil, errPromotionFeatureDisabled
	}
	meta, err := s.store.readMeta(bucketID)
	if err != nil {
		return promotionCandidate{}, nil, err
	}
	cfg := meta.Promotion
	if cfg == nil || strings.TrimSpace(cfg.SourceBucketID) == "" {
		return promotionCandidate{}, cfg, fmt.Errorf("promotion.source_bucket_id is not configured")
	}
	tz, tzErr := timezoneAtFn(s.store.path(bucketID))
	if tzErr != nil {
		return promotionCandidate{}, cfg, tzErr
	}
	if err := normalizeResolvedPromotion(cfg, tz); err != nil {
		return promotionCandidate{}, cfg, err
	}
	if frozen, ferr := promoteFreezeActive(cfg, now); ferr != nil {
		return promotionCandidate{}, cfg, ferr
	} else if frozen {
		return promotionCandidate{}, cfg, errPromoteFrozen
	}
	if !force && !cfg.Enabled {
		return promotionCandidate{}, cfg, fmt.Errorf("promotion is disabled")
	}

	state, err := loadPromotionState(s.store.path(bucketID))
	if err != nil {
		return promotionCandidate{}, cfg, err
	}

	if !force {
		ok, derr := s.lastDeploySucceeded(bucketID)
		if derr != nil {
			return promotionCandidate{}, cfg, derr
		}
		if !ok {
			return promotionCandidate{}, cfg, errNoPromotionCandidate
		}
		if until := promotionStepDelayUntil(cfg, state, false); !until.IsZero() && now.Before(until) {
			return promotionCandidate{}, cfg, errNoPromotionCandidate
		}
	}

	var entries []data.DeployHistoryEntry
	var selectOpts promotionSelectOpts
	if force {
		selectOpts = promotionSelectOpts{
			SkipSoak:          true,
			SkipSchedule:      true,
			AllowAppliedRetry: true,
		}
	}
	err = s.store.withDB(cfg.SourceBucketID, func(tx store.Tx) error {
		list, listErr := data.ListPromotableDeployHistory(tx, data.DeployHistoryRetention)
		if listErr != nil {
			return listErr
		}
		entries = list
		applied := strings.TrimSpace(state.LastSourceRevision)
		if applied == "" {
			return nil
		}
		for _, e := range entries {
			if strings.TrimSpace(e.SourceRevision) == applied {
				return nil
			}
		}
		ended, seq, found, markErr := newestPromotableMark(tx, applied)
		if markErr != nil {
			return markErr
		}
		if found {
			selectOpts.HaveExternalMark = true
			selectOpts.MarkEnded = ended
			selectOpts.MarkSeq = seq
		}
		return nil
	})
	if err != nil {
		return promotionCandidate{}, cfg, fmt.Errorf("read source deploy history: %w", err)
	}

	entry, ok := selectPromotionCandidateOpts(entries, *cfg, state.LastSourceRevision, now, selectOpts)
	if !ok {
		return promotionCandidate{}, cfg, errNoPromotionCandidate
	}
	sourceRoot := s.store.path(cfg.SourceBucketID)
	if !revisionArtifactPresent(sourceRoot, entry.SourceRevision) {
		return promotionCandidate{}, cfg, fmt.Errorf("source revision %s is not retained on %s", entry.SourceRevision, cfg.SourceBucketID)
	}
	return promotionCandidate{
		SourceBucketID: cfg.SourceBucketID,
		SourceRoot:     sourceRoot,
		SourceRevision: entry.SourceRevision,
		SourceRunID:    entry.RunID,
		Entry:          entry,
	}, cfg, nil
}

// lastDeploySucceeded reports whether auto-promote may pull workspace/ onto the
// target: true when there is no deploy history, or the newest deploy entry
// succeeded. Failed or cancelled newest deploys block pulls. Force promote skips
// this gate.
func (s *Server) lastDeploySucceeded(bucketID string) (bool, error) {
	var ok bool
	err := s.store.withDB(bucketID, func(tx store.Tx) error {
		entries, e := data.ListDeployHistory(tx, 1, nil)
		if e != nil {
			return e
		}
		if len(entries) == 0 {
			ok = true
			return nil
		}
		ok = entries[0].Status == data.DeployHistoryStatusSucceeded
		return nil
	})
	return ok, err
}

// pullBlockedReason returns a stable reason when auto-promote must not pull, or "".
func (s *Server) pullBlockedReason(bucketID string) string {
	return s.pullBlockedReasonAt(bucketID, time.Now())
}

func (s *Server) pullBlockedReasonAt(bucketID string, now time.Time) string {
	meta, err := s.store.readMeta(bucketID)
	if err == nil && meta.Promotion != nil {
		if frozen, ferr := promoteFreezeActive(meta.Promotion, now); ferr == nil && frozen {
			return "promote_freeze"
		}
	}
	ok, err := s.lastDeploySucceeded(bucketID)
	if err != nil || ok {
		return ""
	}
	return "last_deploy_not_succeeded"
}

func (s *Server) startPromotion(ctx context.Context, bucketID string, force bool) (*runRecord, error) {
	cand, cfg, err := s.resolvePromotionCandidate(bucketID, force)
	if err != nil {
		return nil, err
	}
	if s.runs.busy(bucketID, cand.SourceBucketID) {
		return nil, ErrOpInProgress
	}
	selection := PromotionSelectionLatest
	if cfg != nil && strings.TrimSpace(cfg.Selection) != "" {
		selection = cfg.Selection
	}
	return s.runs.runPromote(ctx, bucketID, WorkerPromoteArgs{
		SourceBucketID: cand.SourceBucketID,
		SourceRoot:     cand.SourceRoot,
		SourceRevision: cand.SourceRevision,
		SourceRunID:    cand.SourceRunID,
		Selection:      selection,
		Force:          force,
	})
}

func (s *Server) startPromotionScheduler() {
	s.promoMu.Lock()
	if s.promoStop != nil {
		s.promoMu.Unlock()
		return
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	s.promoStop = stop
	s.promoDone = done
	s.promoMu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(promotionSchedulerInterval)
		defer ticker.Stop()
		s.tickPromotions()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				s.tickPromotions()
			}
		}
	}()
}

func (s *Server) stopPromotionScheduler() {
	s.promoMu.Lock()
	stop := s.promoStop
	done := s.promoDone
	s.promoStop = nil
	s.promoDone = nil
	s.promoMu.Unlock()
	if stop == nil {
		return
	}
	close(stop)
	<-done
}

func (s *Server) tickPromotions() {
	if !s.promoTicking.CompareAndSwap(false, true) {
		return
	}
	defer s.promoTicking.Store(false)
	buckets, err := s.store.list("")
	if err != nil {
		log.Printf("promotion scheduler: list buckets: %v", err)
		return
	}
	for _, info := range buckets {
		if !info.Features.Promotion {
			continue
		}
		meta, err := s.store.readMeta(info.ID)
		if err != nil || meta.Promotion == nil || !meta.Promotion.Enabled {
			continue
		}
		if s.runs.busy(info.ID) {
			continue
		}
		if _, err := s.startPromotion(withRunActor(context.Background(), "scheduler"), info.ID, false); err != nil {
			if errors.Is(err, errNoPromotionCandidate) || errors.Is(err, errPromoteFrozen) || errors.Is(err, ErrOpInProgress) || errors.Is(err, ErrTooManyOps) {
				s.clearPromotionSchedulerError(info.ID)
				continue
			}
			s.notePromotionSchedulerError(info.ID, err)
			continue
		}
		s.clearPromotionSchedulerError(info.ID)
	}
}

// notePromotionSchedulerError logs a scheduler-level promotion error and records
// it into promotion state, but only when it differs from the last error seen for
// the bucket. A permanent condition (e.g. a non-retained source revision) would
// otherwise recur every tick and flood the log every minute.
func (s *Server) notePromotionSchedulerError(bucketID string, err error) {
	msg := err.Error()
	s.promoErrMu.Lock()
	if s.promoLastErr == nil {
		s.promoLastErr = map[string]string{}
	}
	if s.promoLastErr[bucketID] == msg {
		s.promoErrMu.Unlock()
		return
	}
	s.promoLastErr[bucketID] = msg
	s.promoErrMu.Unlock()

	log.Printf("promotion scheduler: bucket %s: %v", bucketID, err)

	// Surface the condition in the UI. Safe to write here: the scheduler only
	// reaches this path when the bucket is idle and no promote run was started.
	dir := s.store.path(bucketID)
	state, loadErr := loadPromotionState(dir)
	if loadErr != nil {
		return
	}
	state.LastStatus = PromotionStatusFailed
	state.LastError = msg
	_ = savePromotionState(dir, state)
}

// clearPromotionSchedulerError forgets the last logged scheduler error for a
// bucket so a recurrence after recovery is logged again.
func (s *Server) clearPromotionSchedulerError(bucketID string) {
	s.promoErrMu.Lock()
	delete(s.promoLastErr, bucketID)
	s.promoErrMu.Unlock()
}
