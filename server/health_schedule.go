// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"

	"kive/bucket"
)

var healthSchedulerInterval = time.Minute

// healthPollInterval reads the poll interval. The feature check reads the same
// kive.conf, so a later read error is not reachable without replacing this.
var healthPollInterval = bucket.HealthPollIntervalSecondsAt

func (s *Server) startHealthScheduler() {
	s.healthSchedMu.Lock()
	if s.healthSchedStop != nil {
		s.healthSchedMu.Unlock()
		return
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	s.healthSchedStop = stop
	s.healthSchedDone = done
	s.healthSchedMu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(healthSchedulerInterval)
		defer ticker.Stop()
		s.tickHealthSchedules(time.Now())
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				s.tickHealthSchedules(time.Now())
			}
		}
	}()
}

func (s *Server) stopHealthScheduler() {
	s.healthSchedMu.Lock()
	stop := s.healthSchedStop
	done := s.healthSchedDone
	s.healthSchedStop = nil
	s.healthSchedDone = nil
	s.healthSchedMu.Unlock()
	if stop == nil {
		return
	}
	close(stop)
	<-done
}

func (s *Server) tickHealthSchedules(now time.Time) {
	buckets, err := s.store.list("")
	if err != nil {
		log.Printf("health scheduler: list buckets: %v", err)
		return
	}
	for _, info := range buckets {
		s.tickBucketHealthSchedule(info.ID, now)
	}
}

func (s *Server) tickBucketHealthSchedule(bucketID string, now time.Time) {
	if !s.store.observeFeatureEnabled(bucketID) {
		return
	}
	interval, err := healthPollInterval(s.store.path(bucketID))
	if err != nil {
		if !errors.Is(err, bucket.ErrNotInitialized) {
			log.Printf("health scheduler: bucket %s config: %v", bucketID, err)
		}
		return
	}
	if interval <= 0 {
		return
	}
	if interval < bucket.MinHealthPollIntervalSeconds {
		interval = bucket.MinHealthPollIntervalSeconds
	}

	s.healthLastFireMu.Lock()
	last := s.healthLastFire[bucketID]
	s.healthLastFireMu.Unlock()
	if !last.IsZero() && now.Sub(last) < time.Duration(interval)*time.Second {
		return
	}
	if s.runs.busy(bucketID) {
		return
	}
	if _, ok := s.runs.healthRun(bucketID); ok {
		return
	}

	_, err = s.runs.runHealth(withRunActor(context.Background(), "scheduler"), bucketID, false, "", false, "all", true)
	if err != nil {
		if errors.Is(err, ErrOpInProgress) || errors.Is(err, ErrHealthInProgress) || errors.Is(err, ErrTooManyOps) {
			return
		}
		log.Printf("health scheduler: bucket %s start: %v", bucketID, err)
		return
	}
	s.healthLastFireMu.Lock()
	if s.healthLastFire == nil {
		s.healthLastFire = map[string]time.Time{}
	}
	s.healthLastFire[bucketID] = now.UTC()
	s.healthLastFireMu.Unlock()
}

func (s *Server) forgetHealthLastFire(bucketID string) {
	s.healthLastFireMu.Lock()
	delete(s.healthLastFire, bucketID)
	s.healthLastFireMu.Unlock()
}

func (s *Server) healthSchedulerState(bucketID string) (lastScheduled time.Time, nextPoll time.Time, interval int) {
	interval, err := healthPollInterval(s.store.path(bucketID))
	if err != nil || interval <= 0 {
		return time.Time{}, time.Time{}, 0
	}
	if interval < bucket.MinHealthPollIntervalSeconds {
		interval = bucket.MinHealthPollIntervalSeconds
	}
	s.healthLastFireMu.Lock()
	lastScheduled = s.healthLastFire[bucketID]
	s.healthLastFireMu.Unlock()
	if !lastScheduled.IsZero() {
		nextPoll = lastScheduled.Add(time.Duration(interval) * time.Second)
	}
	return lastScheduled, nextPoll, interval
}

func (reg *runRegistry) activeRun(bucketID string) (*runRecord, bool) {
	reg.mu.Lock()
	defer reg.mu.Unlock()
	if id := reg.active[bucketID]; id != "" {
		if r := reg.runs[id]; r != nil && r.status() == runRunning {
			return r, true
		}
	}
	if id := reg.healthActive[bucketID]; id != "" {
		if r := reg.runs[id]; r != nil && r.status() == runRunning {
			return r, true
		}
	}
	return nil, false
}

func deployJobsFromRun(r *runRecord) []string {
	if r == nil || r.workerRequest == nil || r.workerRequest.Args.Deploy == nil {
		return nil
	}
	jobsCSV := strings.TrimSpace(r.workerRequest.Args.Deploy.Jobs)
	if jobsCSV == "" {
		return nil
	}
	parts := strings.Split(jobsCSV, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}
