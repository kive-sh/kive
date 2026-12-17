// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"kive/bucket"
	"kive/schedule"
	"kive/sourcerevision"
)

var deploySchedulerInterval = time.Minute

const deployScheduleStateFile = "deploy-schedule-state.json"

// deployScheduleNow is the clock for schedule decisions. Tests replace it.
var deployScheduleNow = func() time.Time { return time.Now() }

// scheduleDueOnce reports whether a window is newly open. Tests replace it
// because a schedule that parses does not fail DueOncePerOpening.
var scheduleDueOnce = schedule.DueOncePerOpening

// scheduleAllows reports whether a window is open. Tests replace it because a
// parsed schedule does not fail Allows.
var scheduleAllows = schedule.Allows

// scheduleNextWindow reports the next opening. Tests replace it because a
// parsed schedule does not fail NextWindowStart.
var scheduleNextWindow = schedule.NextWindowStart

type deployScheduleState struct {
	LastStartedAt time.Time `json:"last_started_at,omitempty"`
	RunID         string    `json:"run_id,omitempty"`
}

type deployScheduleStatus struct {
	Configured      bool   `json:"configured"`
	OpenNow         bool   `json:"open_now"`
	Timezone        string `json:"timezone,omitempty"`
	NextWindowStart string `json:"next_window_start,omitempty"`
	LastStartedAt   string `json:"last_started_at,omitempty"`
	LastRunID       string `json:"last_run_id,omitempty"`
	OpeningStarted  bool   `json:"opening_started"`
}

func deployScheduleStatePath(bucketDir string) string {
	return filepath.Join(bucketDir, sourcerevision.KiveDir, deployScheduleStateFile)
}

func loadDeployScheduleState(bucketDir string) (deployScheduleState, error) {
	encoded, err := os.ReadFile(deployScheduleStatePath(bucketDir))
	if err != nil {
		if os.IsNotExist(err) {
			return deployScheduleState{}, nil
		}
		return deployScheduleState{}, err
	}
	var state deployScheduleState
	if err := json.Unmarshal(encoded, &state); err != nil {
		return deployScheduleState{}, fmt.Errorf("parse deploy schedule state: %w", err)
	}
	return state, nil
}

// marshalDeployScheduleState encodes scheduler state. A plain struct cannot
// fail json.MarshalIndent, so tests replace this to cover the error return.
var marshalDeployScheduleState = json.MarshalIndent

// saveDeployScheduleStateFn is the restore and run-id save. The first save in
// a tick uses saveDeployScheduleState directly; these later saves share that
// directory, so a test cannot make only the second one fail.
var saveDeployScheduleStateFn = saveDeployScheduleState

// removeDeployScheduleState removes a state file created during a failed
// start when none existed before. Tests replace it when the new file cannot
// be made undeletable.
var removeDeployScheduleState = os.Remove

func saveDeployScheduleState(bucketDir string, state deployScheduleState) error {
	dir := filepath.Join(bucketDir, sourcerevision.KiveDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	encoded, err := marshalDeployScheduleState(state, "", "  ")
	if err != nil {
		return err
	}
	path := deployScheduleStatePath(bucketDir)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *Server) startDeployScheduler() {
	s.deploySchedMu.Lock()
	if s.deploySchedStop != nil {
		s.deploySchedMu.Unlock()
		return
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	s.deploySchedStop = stop
	s.deploySchedDone = done
	s.deploySchedMu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(deploySchedulerInterval)
		defer ticker.Stop()
		s.tickDeploySchedules(deployScheduleNow())
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				s.tickDeploySchedules(deployScheduleNow())
			}
		}
	}()
}

func (s *Server) stopDeployScheduler() {
	s.deploySchedMu.Lock()
	stop := s.deploySchedStop
	done := s.deploySchedDone
	s.deploySchedStop = nil
	s.deploySchedDone = nil
	s.deploySchedMu.Unlock()
	if stop == nil {
		return
	}
	close(stop)
	<-done
}

func (s *Server) tickDeploySchedules(now time.Time) {
	buckets, err := s.store.list("")
	if err != nil {
		log.Printf("deploy scheduler: list buckets: %v", err)
		return
	}
	for _, info := range buckets {
		s.tickBucketDeploySchedule(info.ID, now)
	}
}

func (s *Server) tickBucketDeploySchedule(bucketID string, now time.Time) {
	bucketDir := s.store.path(bucketID)
	conf, err := bucket.GetKiveConfAt(bucketDir)
	if err != nil {
		log.Printf("deploy scheduler: bucket %s load: %v", bucketID, err)
		return
	}
	if conf.DeploySchedule == nil {
		return
	}
	state, err := loadDeployScheduleState(bucketDir)
	if err != nil {
		log.Printf("deploy scheduler: bucket %s state: %v", bucketID, err)
		return
	}
	due, err := scheduleDueOnce(conf.DeploySchedule, now, state.LastStartedAt)
	if err != nil {
		log.Printf("deploy scheduler: bucket %s: %v", bucketID, err)
		return
	}
	if !due {
		return
	}
	s.deployFireMu.Lock()
	defer s.deployFireMu.Unlock()
	state, err = loadDeployScheduleState(bucketDir)
	if err != nil {
		log.Printf("deploy scheduler: bucket %s state: %v", bucketID, err)
		return
	}
	due, err = scheduleDueOnce(conf.DeploySchedule, now, state.LastStartedAt)
	if err != nil {
		log.Printf("deploy scheduler: bucket %s: %v", bucketID, err)
		return
	}
	if !due || s.runs.busy(bucketID) {
		return
	}
	prev := state
	_, statErr := os.Stat(deployScheduleStatePath(bucketDir))
	hadState := statErr == nil
	state.LastStartedAt = now.UTC()
	state.RunID = ""
	if err := saveDeployScheduleState(bucketDir, state); err != nil {
		log.Printf("deploy scheduler: bucket %s save state: %v", bucketID, err)
		return
	}
	run, err := s.runs.runScheduledDeploy(withRunActor(context.Background(), "scheduler"), bucketID)
	if err != nil {
		if !hadState {
			if rmErr := removeDeployScheduleState(deployScheduleStatePath(bucketDir)); rmErr != nil && !os.IsNotExist(rmErr) {
				log.Printf("deploy scheduler: bucket %s restore state: %v", bucketID, rmErr)
			}
		} else if saveErr := saveDeployScheduleStateFn(bucketDir, prev); saveErr != nil {
			log.Printf("deploy scheduler: bucket %s restore state: %v", bucketID, saveErr)
		}
		if errors.Is(err, ErrOpInProgress) || errors.Is(err, ErrTooManyOps) {
			return
		}
		log.Printf("deploy scheduler: bucket %s start: %v", bucketID, err)
		return
	}
	state.RunID = run.ID
	if err := saveDeployScheduleStateFn(bucketDir, state); err != nil {
		log.Printf("deploy scheduler: bucket %s save run id: %v", bucketID, err)
	}
}

func (s *Server) deployScheduleStatus(bucketID string, now time.Time) (deployScheduleStatus, error) {
	conf, err := bucket.GetKiveConfAt(s.store.path(bucketID))
	if err != nil {
		return deployScheduleStatus{}, err
	}
	if conf.DeploySchedule == nil {
		return deployScheduleStatus{}, nil
	}
	sched := conf.DeploySchedule
	out := deployScheduleStatus{Configured: true, Timezone: sched.Timezone}
	open, err := scheduleAllows(sched, now)
	if err != nil {
		return deployScheduleStatus{}, err
	}
	out.OpenNow = open
	if !open {
		next, ok, err := scheduleNextWindow(sched, now)
		if err != nil {
			return deployScheduleStatus{}, err
		}
		if ok {
			out.NextWindowStart = next.UTC().Format(time.RFC3339)
		}
	}
	state, err := loadDeployScheduleState(s.store.path(bucketID))
	if err != nil {
		return deployScheduleStatus{}, err
	}
	if !state.LastStartedAt.IsZero() {
		out.LastStartedAt = state.LastStartedAt.UTC().Format(time.RFC3339)
		out.LastRunID = state.RunID
	}
	if open && !state.LastStartedAt.IsZero() {
		due, err := scheduleDueOnce(sched, now, state.LastStartedAt)
		if err != nil {
			return deployScheduleStatus{}, err
		}
		out.OpeningStarted = !due
	}
	return out, nil
}

func (s *Server) handleGetDeploySchedule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("bucketId")
	if _, err := s.store.get(id); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	status, err := s.deployScheduleStatus(id, deployScheduleNow())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, status)
}
