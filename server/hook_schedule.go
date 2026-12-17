// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"

	"kive/bucket"
	"kive/livecat"
	"kive/schedule"
	"kive/store"
)

var hookSchedulerInterval = time.Minute

// projectScheduledHooks lists hooks. Tests replace it to return duplicates,
// invalid JSON, and schedules that fail to normalize.
var projectScheduledHooks = livecat.ProjectHooks

// unmarshalHookSchedule decodes a hook schedule. Projected hooks are valid
// JSON, so tests replace this to cover the invalid-JSON log.
var unmarshalHookSchedule = json.Unmarshal

type scheduledHook struct {
	Job      string
	Name     string
	Schedule *schedule.Schedule
}

func (s *Server) startHookScheduler() {
	s.hookSchedMu.Lock()
	if s.hookSchedStop != nil {
		s.hookSchedMu.Unlock()
		return
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	s.hookSchedStop = stop
	s.hookSchedDone = done
	s.hookSchedMu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(hookSchedulerInterval)
		defer ticker.Stop()
		s.tickHookSchedules(time.Now())
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				s.tickHookSchedules(time.Now())
			}
		}
	}()
}

func (s *Server) stopHookScheduler() {
	s.hookSchedMu.Lock()
	stop := s.hookSchedStop
	done := s.hookSchedDone
	s.hookSchedStop = nil
	s.hookSchedDone = nil
	s.hookSchedMu.Unlock()
	if stop == nil {
		return
	}
	close(stop)
	<-done
}

func (s *Server) tickHookSchedules(now time.Time) {
	buckets, err := s.store.list("")
	if err != nil {
		log.Printf("hook scheduler: list buckets: %v", err)
		return
	}
	for _, info := range buckets {
		s.tickBucketHookSchedules(info.ID, now)
	}
}

func (s *Server) tickBucketHookSchedules(bucketID string, now time.Time) {
	hooks, err := s.loadScheduledHooks(bucketID)
	if err != nil {
		if errors.Is(err, bucket.ErrNotInitialized) {
			return
		}
		log.Printf("hook scheduler: bucket %s load: %v", bucketID, err)
		return
	}
	for _, h := range hooks {
		key := bucketID + "/" + h.Job + "/" + h.Name
		s.hookLastFireMu.Lock()
		last := s.hookLastFire[key]
		s.hookLastFireMu.Unlock()

		due, err := scheduleDueOnce(h.Schedule, now, last)
		if err != nil {
			log.Printf("hook scheduler: bucket %s %s/%s: %v", bucketID, h.Job, h.Name, err)
			continue
		}
		if !due {
			continue
		}
		if s.runs.busy(bucketID) {
			continue
		}
		s.hookLastFireMu.Lock()
		if !s.hookLastFire[key].Equal(last) {
			s.hookLastFireMu.Unlock()
			continue
		}
		if s.hookLastFire == nil {
			s.hookLastFire = map[string]time.Time{}
		}
		s.hookLastFire[key] = now
		s.hookLastFireMu.Unlock()
		_, err = s.runs.runHooks(withRunActor(context.Background(), "scheduler"), bucketID, hooksOpts{
			Hook:    h.Name,
			Job:     h.Job,
			Verbose: false,
		})
		if err != nil {
			s.hookLastFireMu.Lock()
			if s.hookLastFire[key].Equal(now) {
				if last.IsZero() {
					delete(s.hookLastFire, key)
				} else {
					s.hookLastFire[key] = last
				}
			}
			s.hookLastFireMu.Unlock()
			if errors.Is(err, ErrOpInProgress) || errors.Is(err, ErrTooManyOps) {
				continue
			}
			log.Printf("hook scheduler: bucket %s start %s/%s: %v", bucketID, h.Job, h.Name, err)
			continue
		}
		// One scheduled start per bucket per tick (exclusive flock).
		return
	}
}

func (s *Server) loadScheduledHooks(bucketID string) ([]scheduledHook, error) {
	var out []scheduledHook
	tz, _ := bucket.TimezoneAt(s.store.path(bucketID))
	err := s.store.withLiveDB(bucketID, func(tx store.Tx) error {
		hooks, err := projectScheduledHooks(tx)
		if err != nil {
			return err
		}
		seen := make(map[string]struct{})
		for _, h := range hooks {
			schedJSON := strings.TrimSpace(h.Schedule)
			if schedJSON == "" {
				continue
			}
			key := h.Job + "/" + h.HookName
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			var sched schedule.Schedule
			if err := unmarshalHookSchedule([]byte(schedJSON), &sched); err != nil {
				log.Printf("hook scheduler: bucket %s invalid schedule JSON for %s/%s: %v", bucketID, h.Job, h.HookName, err)
				continue
			}
			schedule.ApplyDefaultTimezone(&sched, tz)
			if err := schedule.Normalize(&sched, "schedule"); err != nil {
				log.Printf("hook scheduler: bucket %s invalid schedule for %s/%s: %v", bucketID, h.Job, h.HookName, err)
				continue
			}
			cp := sched
			out = append(out, scheduledHook{Job: h.Job, Name: h.HookName, Schedule: &cp})
		}
		return nil
	})
	return out, err
}

func (s *Server) forgetHookLastFire(bucketID string) {
	prefix := bucketID + "/"
	s.hookLastFireMu.Lock()
	defer s.hookLastFireMu.Unlock()
	for k := range s.hookLastFire {
		if strings.HasPrefix(k, prefix) {
			delete(s.hookLastFire, k)
		}
	}
}

func (s *Server) hookLastFireForTest(key string) (time.Time, bool) {
	s.hookLastFireMu.Lock()
	defer s.hookLastFireMu.Unlock()
	t, ok := s.hookLastFire[key]
	return t, ok
}

func (s *Server) setHookLastFireForTest(key string, t time.Time) {
	s.hookLastFireMu.Lock()
	defer s.hookLastFireMu.Unlock()
	if s.hookLastFire == nil {
		s.hookLastFire = map[string]time.Time{}
	}
	s.hookLastFire[key] = t
}
