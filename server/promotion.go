// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kive/bucket"
	"kive/data"
	"kive/schedule"
)

const (
	PromotionSoakUnitMinutes = "minutes"
	PromotionSoakUnitHours   = "hours"
	PromotionSoakUnitDays    = "days"

	PromotionSelectionLatest = "latest"
	PromotionSelectionFIFO   = "fifo"

	PromotionHistoryRetention = data.PromotionHistoryRetention

	PromotionStatusIdle      = data.PromotionStatusIdle
	PromotionStatusRunning   = data.PromotionStatusRunning
	PromotionStatusSucceeded = data.PromotionStatusSucceeded
	PromotionStatusFailed    = data.PromotionStatusFailed
)

type promotionHistoryEntry = data.PromotionHistoryEntry
type promotionState = data.PromotionState

// BucketPromotionConfig is stored in promotion.conf at the bucket root.
type BucketPromotionConfig struct {
	Enabled        bool                   `json:"enabled"`
	SourceBucketID string                 `json:"source_bucket_id,omitempty"`
	Soak           int                    `json:"soak"`
	SoakUnit       string                 `json:"soak_unit"`
	Selection      string                 `json:"selection"`
	StepDelay      int                    `json:"step_delay,omitempty"`
	StepDelayUnit  string                 `json:"step_delay_unit,omitempty"`
	Schedule       *PromotionSchedule     `json:"schedule,omitempty"`
	Freeze         *PromotionFreezeConfig `json:"freeze,omitempty"`
}

// PromotionFreezeConfig is an optional promote freeze layered on top of soak and
// allow-schedule. While active, auto and force promote are blocked.
type PromotionFreezeConfig struct {
	Enabled bool   `json:"enabled"`
	Reason  string `json:"reason,omitempty"`
	// Schedule holds timezone + windows. Nil/empty windows while Enabled means
	// always frozen.
	Schedule *PromotionSchedule `json:"schedule,omitempty"`
}

func upsertPromotionHistory(state *promotionState, entry promotionHistoryEntry) {
	if state == nil || strings.TrimSpace(entry.RunID) == "" {
		return
	}
	for i := range state.History {
		if state.History[i].RunID == entry.RunID {
			state.History[i] = entry
			return
		}
	}
	state.History = append([]promotionHistoryEntry{entry}, state.History...)
	// History length is reconciled during GC (revision-gated), not on upsert.
}

func promotionUnitDuration(n int, unit string) (time.Duration, error) {
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case PromotionSoakUnitMinutes:
		return time.Duration(n) * time.Minute, nil
	case PromotionSoakUnitHours, "":
		return time.Duration(n) * time.Hour, nil
	case PromotionSoakUnitDays:
		return time.Duration(n) * 24 * time.Hour, nil
	default:
		return 0, fmt.Errorf("must be %q, %q, or %q", PromotionSoakUnitMinutes, PromotionSoakUnitHours, PromotionSoakUnitDays)
	}
}

func (c BucketPromotionConfig) SoakDuration() (time.Duration, error) {
	if c.Soak <= 0 {
		return 0, fmt.Errorf("promotion.soak must be > 0")
	}
	d, err := promotionUnitDuration(c.Soak, c.SoakUnit)
	if err != nil {
		return 0, fmt.Errorf("promotion.soak_unit %w", err)
	}
	return d, nil
}

// StepDelayDuration returns the FIFO inter-promote cooldown, or 0 when unset.
func (c BucketPromotionConfig) StepDelayDuration() (time.Duration, error) {
	if c.StepDelay < 0 {
		return 0, fmt.Errorf("promotion.step_delay must be >= 0")
	}
	if c.StepDelay == 0 {
		return 0, nil
	}
	d, err := promotionUnitDuration(c.StepDelay, c.StepDelayUnit)
	if err != nil {
		return 0, fmt.Errorf("promotion.step_delay_unit %w", err)
	}
	return d, nil
}

func normalizePromotionConfig(cfg *BucketPromotionConfig, defaultTimezone string) error {
	if cfg == nil {
		return nil
	}
	cfg.SourceBucketID = strings.TrimSpace(cfg.SourceBucketID)
	cfg.SoakUnit = strings.ToLower(strings.TrimSpace(cfg.SoakUnit))
	if cfg.SoakUnit == "" {
		cfg.SoakUnit = PromotionSoakUnitHours
	}
	cfg.Selection = strings.ToLower(strings.TrimSpace(cfg.Selection))
	if cfg.Selection == "" {
		cfg.Selection = PromotionSelectionLatest
	}
	cfg.StepDelayUnit = strings.ToLower(strings.TrimSpace(cfg.StepDelayUnit))
	if cfg.StepDelay > 0 && cfg.StepDelayUnit == "" {
		cfg.StepDelayUnit = PromotionSoakUnitHours
	}
	if cfg.SoakUnit != PromotionSoakUnitMinutes && cfg.SoakUnit != PromotionSoakUnitHours && cfg.SoakUnit != PromotionSoakUnitDays {
		return fmt.Errorf("promotion.soak_unit must be %q, %q, or %q", PromotionSoakUnitMinutes, PromotionSoakUnitHours, PromotionSoakUnitDays)
	}
	if cfg.Selection != PromotionSelectionLatest && cfg.Selection != PromotionSelectionFIFO {
		return fmt.Errorf("promotion.selection must be %q or %q", PromotionSelectionLatest, PromotionSelectionFIFO)
	}
	if cfg.StepDelay < 0 {
		return fmt.Errorf("promotion.step_delay must be >= 0")
	}
	if cfg.StepDelayUnit != "" && cfg.StepDelayUnit != PromotionSoakUnitMinutes && cfg.StepDelayUnit != PromotionSoakUnitHours && cfg.StepDelayUnit != PromotionSoakUnitDays {
		return fmt.Errorf("promotion.step_delay_unit must be %q, %q, or %q", PromotionSoakUnitMinutes, PromotionSoakUnitHours, PromotionSoakUnitDays)
	}
	if cfg.Enabled {
		if cfg.SourceBucketID == "" {
			return fmt.Errorf("promotion.source_bucket_id is required when enabled")
		}
		if cfg.Soak <= 0 {
			return fmt.Errorf("promotion.soak must be > 0 when enabled")
		}
	}
	if cfg.SourceBucketID != "" {
		if err := validateBucketID(cfg.SourceBucketID); err != nil {
			return fmt.Errorf("promotion.source_bucket_id: %w", err)
		}
	}
	if cfg.Soak < 0 {
		return fmt.Errorf("promotion.soak must be >= 0")
	}
	if cfg.Schedule != nil {
		schedule.ApplyDefaultTimezone(cfg.Schedule, defaultTimezone)
		if err := normalizePromotionSchedule(cfg.Schedule); err != nil {
			return err
		}
	}
	if cfg.Freeze != nil {
		if err := normalizePromotionFreeze(cfg.Freeze, defaultTimezone); err != nil {
			return err
		}
	}
	return nil
}

// promotionNextSource returns the next bucket in a promotion chain.
// A blank source ends the walk.
var promotionNextSource = func(source string) (string, bool) {
	next := strings.TrimSpace(source)
	return next, next != ""
}

func (s bucketStore) validatePromotionGraph(bucketID string, cfg *BucketPromotionConfig) error {
	tz, err := bucket.TimezoneAt(s.path(bucketID))
	if err != nil {
		return err
	}
	if err := normalizePromotionConfig(cfg, tz); err != nil {
		return err
	}
	if cfg == nil || cfg.SourceBucketID == "" {
		return nil
	}
	if strings.EqualFold(cfg.SourceBucketID, bucketID) {
		return fmt.Errorf("promotion.source_bucket_id cannot be this bucket")
	}
	if _, err := s.readMeta(cfg.SourceBucketID); err != nil {
		return fmt.Errorf("promotion.source_bucket_id: %w", err)
	}
	seen := map[string]bool{strings.ToLower(bucketID): true}
	cur := cfg.SourceBucketID
	for cur != "" {
		key := strings.ToLower(cur)
		if seen[key] {
			return fmt.Errorf("promotion cycle detected involving %s", cur)
		}
		seen[key] = true
		meta, err := s.readMeta(cur)
		if err != nil {
			return nil // broken link already reported for direct source; stop walk
		}
		if meta.Promotion == nil {
			return nil
		}
		next, ok := promotionNextSource(meta.Promotion.SourceBucketID)
		if !ok {
			return nil
		}
		cur = next
	}
	return nil
}

func loadPromotionState(bucketDir string) (promotionState, error) {
	return data.LoadPromotionState(bucketDir)
}

func savePromotionState(bucketDir string, state promotionState) error {
	return data.SavePromotionState(bucketDir, state)
}

// selectPromotionCandidate picks a deploy-history entry from the source bucket.
// When force is true, the soak and allow-schedule gates are skipped.
// Freeze-policy schedules are enforced separately and are not skipped by force.
//
// Selection is monotonic: appliedRevision establishes a high-water mark (the
// deploy-history position of the already-promoted revision) and only revisions
// strictly newer than that mark are eligible. This prevents the target from
// oscillating between, or regressing to, older revisions — `latest` converges at
// the newest revision and `fifo` walks forward one revision at a time after the
// first (fresh) pull, which starts at the tip like `latest`. Ordering
// uses (EndedAt, Generation); entries are newest-first.
func selectPromotionCandidate(
	entries []data.DeployHistoryEntry,
	cfg BucketPromotionConfig,
	appliedRevision string,
	now time.Time,
	force bool,
) (data.DeployHistoryEntry, bool) {
	return selectPromotionCandidateOpts(entries, cfg, appliedRevision, now, promotionSelectOpts{
		SkipSoak:          force,
		SkipSchedule:      force,
		AllowAppliedRetry: force,
	})
}

type promotionSelectOpts struct {
	SkipSoak          bool
	SkipSchedule      bool
	AllowAppliedRetry bool // force: allow re-selecting appliedRevision (failed promote retry)
	// HaveExternalMark / MarkEnded / MarkSeq override scanning entries for the
	// applied-revision high-water mark (when the cursor aged out of the window).
	HaveExternalMark bool
	MarkEnded        time.Time
	MarkSeq          int
}

func selectPromotionCandidateOpts(
	entries []data.DeployHistoryEntry,
	cfg BucketPromotionConfig,
	appliedRevision string,
	now time.Time,
	opts promotionSelectOpts,
) (data.DeployHistoryEntry, bool) {
	soak, err := cfg.SoakDuration()
	if err != nil && !opts.SkipSoak {
		return data.DeployHistoryEntry{}, false
	}
	if opts.SkipSoak {
		soak = 0
	}

	appliedRevision = strings.TrimSpace(appliedRevision)
	// High-water mark: newest deploy-history position of the already-promoted
	// revision. If the applied revision has aged out of retention (not found),
	// the mark stays unset so every retained candidate is treated as forward.
	var haveMark bool
	var markEnded time.Time
	var markSeq int
	if opts.HaveExternalMark {
		haveMark = true
		markEnded = opts.MarkEnded
		markSeq = opts.MarkSeq
	} else if appliedRevision != "" {
		for _, e := range entries {
			if strings.TrimSpace(e.SourceRevision) != appliedRevision {
				continue
			}
			if !haveMark || e.EndedAt.After(markEnded) ||
				(e.EndedAt.Equal(markEnded) && e.Generation > markSeq) {
				haveMark = true
				markEnded = e.EndedAt
				markSeq = e.Generation
			}
		}
	}
	afterMark := func(e data.DeployHistoryEntry) bool {
		if !haveMark {
			return true
		}
		if e.EndedAt.After(markEnded) {
			return true
		}
		return e.EndedAt.Equal(markEnded) && e.Generation > markSeq
	}

	var candidates []data.DeployHistoryEntry
	for _, e := range entries {
		if e.Status != data.DeployHistoryStatusSucceeded || !e.Changed {
			continue
		}
		if strings.TrimSpace(e.SourceRevision) == "" {
			continue
		}
		if strings.TrimSpace(e.SourceRevision) == appliedRevision {
			if !opts.AllowAppliedRetry {
				continue
			}
			// Force retry of the applied revision: include it even though it is
			// not strictly after the high-water mark.
		} else if !afterMark(e) {
			continue
		}
		if !opts.SkipSoak && now.Before(e.EndedAt.Add(soak)) {
			continue
		}
		candidates = append(candidates, e)
	}
	if len(candidates) == 0 {
		return data.DeployHistoryEntry{}, false
	}

	if !opts.SkipSchedule && cfg.Schedule != nil {
		ok, serr := promotionScheduleAllows(cfg.Schedule, now)
		if serr != nil || !ok {
			return data.DeployHistoryEntry{}, false
		}
	}

	selection := strings.ToLower(strings.TrimSpace(cfg.Selection))
	if selection == "" {
		selection = PromotionSelectionLatest
	}
	// Fresh pull (no applied revision): both latest and fifo start at the tip.
	// After the first successful promote, fifo walks forward via the high-water mark.
	if selection == PromotionSelectionFIFO && appliedRevision != "" {
		// entries are newest-first; pick last remaining candidate (oldest forward)
		return candidates[len(candidates)-1], true
	}
	return candidates[0], true
}

// lastPromoteEndedAt returns the EndedAt of the newest promotion-history entry
// that has finished, or zero when none.
func lastPromoteEndedAt(state promotionState) time.Time {
	for _, h := range state.History {
		ended := strings.TrimSpace(h.EndedAt)
		if ended == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, ended)
		if err != nil {
			t, err = time.Parse(time.RFC3339, ended)
		}
		if err != nil {
			continue
		}
		return t
	}
	return time.Time{}
}

// promotionStepDelayUntil returns when the FIFO step-delay cooldown ends for
// auto-promote, or zero when the gate does not apply (latest, unset delay, no
// prior promote EndedAt, or force).
func promotionStepDelayUntil(cfg *BucketPromotionConfig, state promotionState, force bool) time.Time {
	if force || cfg == nil {
		return time.Time{}
	}
	selection := strings.ToLower(strings.TrimSpace(cfg.Selection))
	if selection == "" {
		selection = PromotionSelectionLatest
	}
	if selection != PromotionSelectionFIFO {
		return time.Time{}
	}
	delay, err := cfg.StepDelayDuration()
	if err != nil || delay <= 0 {
		return time.Time{}
	}
	ended := lastPromoteEndedAt(state)
	if ended.IsZero() {
		return time.Time{}
	}
	return ended.Add(delay)
}

// computeNextEligibleAt returns max(soakEnd, nextWindowStart, stepDelayEnd) for
// a pending revision, or "" when already eligible / none pending.
func computeNextEligibleAt(cfg *BucketPromotionConfig, entry data.DeployHistoryEntry, now time.Time, haveCandidate bool, stepDelayUntil time.Time) string {
	if cfg == nil || !haveCandidate {
		return ""
	}
	eligibleAt := entry.EndedAt
	if d, err := cfg.SoakDuration(); err == nil {
		eligibleAt = entry.EndedAt.Add(d)
	}
	if cfg.Schedule != nil {
		// Evaluate allow schedule at the later of now and soak end so a window that is
		// open now but closed at soakEnd still defers correctly.
		probe := now
		if eligibleAt.After(probe) {
			probe = eligibleAt
		}
		allowed, err := promotionScheduleAllows(cfg.Schedule, probe)
		if err == nil && !allowed {
			if next, ok, nerr := nextPromotionWindowStart(cfg.Schedule, probe); nerr == nil && ok {
				if next.After(eligibleAt) {
					eligibleAt = next
				}
			}
		}
	}
	if stepDelayUntil.After(eligibleAt) {
		eligibleAt = stepDelayUntil
	}
	if !eligibleAt.After(now) {
		return ""
	}
	return eligibleAt.UTC().Format(time.RFC3339Nano)
}

// promotePreservedWorkspaceRootFiles are env-specific files under workspace/
// that must stay on the promote target (never installed from the source revision).
var promotePreservedWorkspaceRootFiles = []string{"workers.conf", "disabled.conf"}

var statPreservedFile = os.Stat

var renamePromotedWorkspace = os.Rename

// preserveWorkspaceRootFiles strips names from stage and restores any copies
// that existed under live. Missing live files stay absent on stage (source
// copies are never kept).
func preserveWorkspaceRootFiles(live, stage string, names []string) error {
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || strings.Contains(name, string(filepath.Separator)) || name == "." || name == ".." {
			continue
		}
		stagePath := filepath.Join(stage, name)
		_ = os.Remove(stagePath)

		livePath := filepath.Join(live, name)
		data, err := os.ReadFile(livePath)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("read target %s: %w", name, err)
		}
		info, err := statPreservedFile(livePath)
		if err != nil {
			return fmt.Errorf("stat target %s: %w", name, err)
		}
		mode := info.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		if err := os.WriteFile(stagePath, data, mode); err != nil {
			return fmt.Errorf("restore target %s: %w", name, err)
		}
	}
	return nil
}

// replaceWorkspaceAtomically replaces bucketDir/workspace with the contents of
// workspaceSrc (which should be a directory to copy from). Env-specific root
// files (workers.conf, disabled.conf) are preserved from the live target.
func replaceWorkspaceAtomically(bucketDir, workspaceSrc string) error {
	info, err := os.Stat(workspaceSrc)
	if err != nil {
		return fmt.Errorf("source workspace: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("source workspace is not a directory")
	}

	parent := filepath.Dir(bucketDir)
	stageParent, err := os.MkdirTemp(parent, "kive-promote-workspace-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stageParent) }()

	stage := filepath.Join(stageParent, "workspace")
	if err := copyDirRegular(workspaceSrc, stage); err != nil {
		return fmt.Errorf("stage workspace: %w", err)
	}

	live := filepath.Join(bucketDir, "workspace")
	if err := preserveWorkspaceRootFiles(live, stage, promotePreservedWorkspaceRootFiles); err != nil {
		return err
	}

	backup := filepath.Join(stageParent, "workspace.bak")
	hadLive := true
	if err := renamePromotedWorkspace(live, backup); err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("backup live workspace: %w", err)
		}
		hadLive = false
	}
	if err := renamePromotedWorkspace(stage, live); err != nil {
		if hadLive {
			_ = renamePromotedWorkspace(backup, live)
		}
		return fmt.Errorf("install workspace: %w", err)
	}
	return nil
}

// materializeSourceWorkspace stages workspace/ from a retained source revision
// artifact (deploy_history.source_revision). It must never read the source
// bucket's live workspace/ — that tree can diverge after later pushes/rollbacks.
func materializeSourceWorkspace(sourceBucketDir, revisionHash, stageParent string) (workspacePath string, err error) {
	stage := filepath.Join(stageParent, "source")
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return "", err
	}
	if err := materializeSourceRevision(sourceBucketDir, revisionHash, stage); err != nil {
		return "", err
	}
	ws := filepath.Join(stage, "workspace")
	if info, err := os.Stat(ws); err != nil || !info.IsDir() {
		return "", fmt.Errorf("source revision %s has no workspace/", revisionHash)
	}
	return ws, nil
}
