// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import "kive/store"

// WorkerHealthStatusRow is one worker SSH health sample.
type WorkerHealthStatusRow = store.WorkerHealthStatusRow

// WorkerHealthHistoryRow is one append-only worker SSH check result.
type WorkerHealthHistoryRow = store.WorkerHealthHistoryRow

// WorkerHealthDayBucket is one worker-day aggregate of SSH check outcomes.
type WorkerHealthDayBucket = store.WorkerHealthDayBucket

// WorkerHealthHourBucket is one worker-hour aggregate of SSH check outcomes.
type WorkerHealthHourBucket = store.WorkerHealthHourBucket
