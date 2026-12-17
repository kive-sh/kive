// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package healthcheck

import (
	"errors"
	"strings"
	"time"

	"kive/data"
	"kive/store"
)

func persistJobHealthResults(
	tx store.Tx,
	collect *sampleCollector,
	job, runID string,
	rec *statusRecorder,
	jobErr error,
) ([]data.HealthStatusRow, error) {
	if runID == "" {
		return nil, nil
	}
	rows, err := buildJobHealthResults(tx, job, runID, rec, jobErr)
	if err != nil {
		return nil, err
	}
	collect.addJobs(rows...)
	return rows, nil
}

func persistSkippedJob(collect *sampleCollector, job, runID, reason string) []data.HealthStatusRow {
	if runID == "" {
		return nil
	}
	row := skippedJobRow(job, runID, reason)
	collect.addJobs(row)
	return []data.HealthStatusRow{row}
}

func skippedJobRow(job, runID, reason string) data.HealthStatusRow {
	return data.HealthStatusRow{
		Job:          job,
		AllocationID: "",
		WorkerIP:     "",
		Status:       data.HealthStatusSkipped,
		Liveness:     data.HealthKindSkip,
		Readiness:    data.HealthKindSkip,
		Detail:       reason,
		CheckedAt:    time.Now().UTC(),
		RunID:        runID,
	}
}

var (
	getAllocationIDForPersist      = data.GetAllocationID
	jobHasHealthConfigForPersist   = data.JobHasHealthConfig
	resolveHealthWorkersForPersist = resolveHealthCheckWorkers
)

func buildJobHealthResults(
	tx store.Tx,
	job, runID string,
	rec *statusRecorder,
	jobErr error,
) ([]data.HealthStatusRow, error) {
	workers, err := resolveHealthWorkersForPersist(tx, job, false)
	if err != nil {
		return nil, err
	}
	if len(workers) == 0 {
		return []data.HealthStatusRow{skippedJobRow(job, runID, "no allocations")}, nil
	}

	hasConfig, err := jobHasHealthConfigForPersist(tx, job)
	if err != nil {
		return nil, err
	}
	if !hasConfig {
		return []data.HealthStatusRow{skippedJobRow(job, runID, "no health_check config or commands")}, nil
	}

	now := time.Now().UTC()
	rows := make([]data.HealthStatusRow, 0, len(workers))
	failedIPs := failedWorkerIPSet(jobErr)
	failSafeAll := jobErr != nil && len(failedIPs) == 0

	if jobErr == nil {
		if rec != nil {
			rec.finalizeSuccess(workers)
		}
	}

	for _, workerIP := range workers {
		allocID, err := getAllocationIDForPersist(tx, workerIP, job)
		if err != nil {
			return nil, err
		}

		if jobErr == nil {
			liveness, readiness := data.HealthKindPass, data.HealthKindPass
			if rec != nil {
				if st, ok := rec.workerState(workerIP); ok {
					if st.liveness != "" {
						liveness = st.liveness
					}
					if st.readiness != "" {
						readiness = st.readiness
					}
				}
			}
			rows = append(rows, data.HealthStatusRow{
				Job:          job,
				AllocationID: allocID,
				WorkerIP:     workerIP,
				Status:       data.HealthStatusHealthy,
				Liveness:     liveness,
				Readiness:    readiness,
				CheckedAt:    now,
				RunID:        runID,
			})
			continue
		}

		var status string
		liveness := data.HealthKindPass
		readiness := data.HealthKindPass
		detail := ""
		_, failed := failedIPs[workerIP]
		if failed || failSafeAll {
			status = data.HealthStatusUnhealthy
			liveness = data.HealthKindFail
			readiness = data.HealthKindSkip
			detail = allocationFailureDetail(jobErr, workerIP)
		} else if rec != nil {
			if st, ok := rec.workerState(workerIP); ok {
				if st.status == data.HealthStatusUnhealthy {
					status = data.HealthStatusUnhealthy
					liveness = st.liveness
					readiness = st.readiness
					detail = st.detail
				} else if st.liveness == data.HealthKindPass || st.readiness == data.HealthKindPass {
					status = data.HealthStatusHealthy
					if st.liveness != "" {
						liveness = st.liveness
					}
					if st.readiness != "" {
						readiness = st.readiness
					}
				} else {
					continue
				}
			} else {
				continue
			}
		} else {
			continue
		}

		if rec != nil && (failed || failSafeAll) {
			if st, ok := rec.workerState(workerIP); ok {
				if st.liveness != "" {
					liveness = st.liveness
				}
				if st.readiness != "" {
					readiness = st.readiness
				}
				if st.detail != "" {
					detail = st.detail
				}
			}
		}

		rows = append(rows, data.HealthStatusRow{
			Job:          job,
			AllocationID: allocID,
			WorkerIP:     workerIP,
			Status:       status,
			Liveness:     liveness,
			Readiness:    readiness,
			Detail:       detail,
			CheckedAt:    now,
			RunID:        runID,
		})
	}

	if len(rows) == 0 && jobErr != nil {
		rows = append(rows, data.HealthStatusRow{
			Job:          job,
			AllocationID: "",
			WorkerIP:     "",
			Status:       data.HealthStatusUnhealthy,
			Liveness:     data.HealthKindFail,
			Readiness:    data.HealthKindSkip,
			Detail:       strings.TrimSpace(jobErr.Error()),
			CheckedAt:    now,
			RunID:        runID,
		})
	}
	return rows, nil
}

func failedWorkerIPSet(err error) map[string]struct{} {
	out := map[string]struct{}{}
	for _, allocErr := range collectAllocationHealthErrors(err) {
		if allocErr != nil && allocErr.WorkerIP != "" {
			out[allocErr.WorkerIP] = struct{}{}
		}
	}
	return out
}

// failedWorkerIPs is kept for execute.go recorder updates.
func failedWorkerIPs(err error) map[string]struct{} {
	return failedWorkerIPSet(err)
}

func allocationFailureDetail(err error, workerIP string) string {
	if err == nil {
		return ""
	}
	for _, allocErr := range collectAllocationHealthErrors(err) {
		if allocErr != nil && allocErr.WorkerIP == workerIP {
			if allocErr.Err != nil {
				return allocErr.Err.Error()
			}
			return allocErr.Error()
		}
	}
	var hcErr *HealthCheckError
	if errors.As(err, &hcErr) {
		return allocationFailureDetail(hcErr.Err, workerIP)
	}
	msg := strings.TrimSpace(err.Error())
	if workerIP != "" && strings.Contains(msg, workerIP) {
		if idx := strings.LastIndex(msg, ": "); idx >= 0 {
			return msg[idx+2:]
		}
	}
	return msg
}
