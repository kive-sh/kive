// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"kive/store"
)

// WorkerCatalog is the set of worker IPs currently in workers.conf / the workers table.
type WorkerCatalog map[string]struct{}

// NewWorkerCatalog builds a catalog from worker IP addresses.
func NewWorkerCatalog(workerIPs []string) WorkerCatalog {
	catalog := make(WorkerCatalog, len(workerIPs))
	for _, workerIP := range workerIPs {
		catalog[workerIP] = struct{}{}
	}
	return catalog
}

// LoadWorkerCatalog reads current workers from the database.
func LoadWorkerCatalog(tx store.Tx) (WorkerCatalog, error) {
	workerIPs, err := GetWorkers(tx, nil)
	if err != nil {
		return nil, err
	}
	return NewWorkerCatalog(workerIPs), nil
}

// Contains reports whether workerIP is still in the catalog.
func (c WorkerCatalog) Contains(workerIP string) bool {
	if c == nil {
		return false
	}
	_, ok := c[workerIP]
	return ok
}
