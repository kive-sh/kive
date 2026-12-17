// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, and distribute this software.
// See the LICENSE file (The Unlicense).

package hooks

import (
	"net"
	"strings"

	"kive/data"
	"kive/kv"
	"kive/store"
)

const jobWorkersNamespacePrefix = "kive/job/"

var hookWorkerOwnerWorkersGet = func(store *kv.Store, ns string) (kv.Entry, error) {
	return store.Get(ns, "workers", 0)
}

var hookListRemovedAllocations = data.ListRemovedAllocations

// workerOwner reports the job in this bucket whose workers list contains host.
// The calling allocation IP belongs to currentJob when no workers list names it.
// host must be a literal IP. DNS names are rejected.
func workerOwner(host, allocationIP, currentJob string) (string, bool) {
	host = strings.TrimSpace(host)
	if host == "" || net.ParseIP(host) == nil {
		return "", false
	}
	var owners []string
	if store := kv.GetStore(); store != nil {
		for _, ns := range store.ListNamespaces() {
			job, ok := jobNameFromWorkersNamespace(ns)
			if !ok {
				continue
			}
			item, err := hookWorkerOwnerWorkersGet(store, ns)
			if err != nil {
				continue
			}
			for _, part := range strings.Split(item.Value, ",") {
				if strings.TrimSpace(part) == host {
					owners = append(owners, job)
					break
				}
			}
		}
	}
	for _, job := range owners {
		if job == currentJob {
			return currentJob, true
		}
	}
	if len(owners) > 0 {
		return owners[0], true
	}
	if host == strings.TrimSpace(allocationIP) && currentJob != "" {
		return currentJob, true
	}
	return "", false
}

// hookHostOwner is workerOwner plus hosts whose allocation left the plan but
// is not garbage-collected yet. Build rewrites kive/job/<job>/workers before
// pre_deploy, so a replacement hook would otherwise be refused the member it
// is removing.
func hookHostOwner(tx store.Tx, host, allocationIP, currentJob string) (string, bool, error) {
	if owner, ok := workerOwner(host, allocationIP, currentJob); ok {
		return owner, true, nil
	}
	host = strings.TrimSpace(host)
	if tx == nil || net.ParseIP(host) == nil {
		return "", false, nil
	}
	removed, err := hookListRemovedAllocations(tx)
	if err != nil {
		return "", false, err
	}
	var owner string
	for _, row := range removed {
		if strings.TrimSpace(row.WorkerIP) != host {
			continue
		}
		if row.Job == currentJob {
			return currentJob, true, nil
		}
		if owner == "" {
			owner = row.Job
		}
	}
	return owner, owner != "", nil
}

var hookHostAllowed = func(gate *txGate, host, allocationIP, currentJob string) (bool, error) {
	var ok bool
	err := gate.Do(func(tx store.Tx) error {
		var lookupErr error
		_, ok, lookupErr = hookHostOwner(tx, host, allocationIP, currentJob)
		return lookupErr
	})
	return ok, err
}

func jobNameFromWorkersNamespace(ns string) (string, bool) {
	rest, ok := strings.CutPrefix(ns, jobWorkersNamespacePrefix)
	if !ok || rest == "" || strings.Contains(rest, "/") {
		return "", false
	}
	return rest, true
}
