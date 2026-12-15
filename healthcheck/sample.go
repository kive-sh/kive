// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package healthcheck

import (
	"sync"

	"kive/data"
)

// Sample is one health_check run's job and worker rows. The server product
// inserts these into ClickHouse; the CLI discards them.
type Sample struct {
	Jobs    []data.HealthStatusRow       `json:"jobs"`
	Workers []data.WorkerHealthStatusRow `json:"workers"`
}

type sampleCollector struct {
	mu      sync.Mutex
	jobs    []data.HealthStatusRow
	workers []data.WorkerHealthStatusRow
}

func (c *sampleCollector) addJobs(rows ...data.HealthStatusRow) {
	if c == nil || len(rows) == 0 {
		return
	}
	c.mu.Lock()
	c.jobs = append(c.jobs, rows...)
	c.mu.Unlock()
}

func (c *sampleCollector) addWorkers(rows ...data.WorkerHealthStatusRow) {
	if c == nil || len(rows) == 0 {
		return
	}
	c.mu.Lock()
	c.workers = append(c.workers, rows...)
	c.mu.Unlock()
}

func (c *sampleCollector) sample() Sample {
	if c == nil {
		return Sample{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := Sample{
		Jobs:    append([]data.HealthStatusRow(nil), c.jobs...),
		Workers: append([]data.WorkerHealthStatusRow(nil), c.workers...),
	}
	if out.Jobs == nil {
		out.Jobs = []data.HealthStatusRow{}
	}
	if out.Workers == nil {
		out.Workers = []data.WorkerHealthStatusRow{}
	}
	return out
}
