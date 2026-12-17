// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"strings"
	"time"

	"kive/schedule"
)

const (
	PromotionRecurrenceDaily   = schedule.RecurrenceDaily
	PromotionRecurrenceWeekly  = schedule.RecurrenceWeekly
	PromotionRecurrenceMonthly = schedule.RecurrenceMonthly
	PromotionRecurrenceYearly  = schedule.RecurrenceYearly

	PromotionMonthlyByDay     = schedule.MonthlyByDay
	PromotionMonthlyByWeekday = schedule.MonthlyByWeekday

	PromotionWeekFirst  = schedule.WeekFirst
	PromotionWeekSecond = schedule.WeekSecond
	PromotionWeekThird  = schedule.WeekThird
	PromotionWeekFourth = schedule.WeekFourth
	PromotionWeekLast   = schedule.WeekLast
)

// PromotionSchedule is the promotion allow-window schedule (shared schedule package).
type PromotionSchedule = schedule.Schedule

// PromotionScheduleWindow is one recurrence window.
type PromotionScheduleWindow = schedule.Window

// PromotionMonthday is a calendar day or "last".
type PromotionMonthday = schedule.Monthday

func normalizePromotionSchedule(sched *PromotionSchedule) error {
	return schedule.Normalize(sched, "promotion.schedule")
}

// promoteFreezeActive reports whether the dedicated freeze block blocks promote at now.
// Empty/nil freeze.schedule windows while Enabled means always frozen.
func promoteFreezeActive(cfg *BucketPromotionConfig, now time.Time) (bool, error) {
	if cfg == nil || cfg.Freeze == nil || !cfg.Freeze.Enabled {
		return false, nil
	}
	if cfg.Freeze.Schedule == nil || len(cfg.Freeze.Schedule.Windows) == 0 {
		return true, nil
	}
	return promotionScheduleAllows(cfg.Freeze.Schedule, now)
}

// normalizePromotionFreeze validates the dedicated freeze block.
func normalizePromotionFreeze(f *PromotionFreezeConfig, defaultTimezone string) error {
	if f == nil {
		return nil
	}
	f.Reason = strings.TrimSpace(f.Reason)
	if f.Schedule == nil {
		return nil
	}
	schedule.ApplyDefaultTimezone(f.Schedule, defaultTimezone)
	if err := schedule.NormalizeWindowsOnly(f.Schedule, "promotion.freeze.schedule"); err != nil {
		return err
	}
	return nil
}

func promotionScheduleAllows(sched *PromotionSchedule, now time.Time) (bool, error) {
	return scheduleAllows(sched, now)
}

func nextPromotionWindowStart(sched *PromotionSchedule, now time.Time) (time.Time, bool, error) {
	return schedule.NextWindowStart(sched, now)
}
