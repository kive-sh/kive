// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"kive/store"
)

// StoppedAllocation is an allocation marked removed (tombstone) or disabled in disabled.conf.
type StoppedAllocation struct {
	WorkerIP string
	Job      string
	Removed  bool
	Disabled bool
}

// ListStoppedAllocations returns live disabled pairs plus tombstone public_id rows.
func ListStoppedAllocations(tx store.Tx) ([]StoppedAllocation, error) {
	_, matches, _, disable, err := loadLivePlan()
	if err != nil {
		return nil, err
	}
	live := liveMatchSet(matches)
	out := make([]StoppedAllocation, 0)
	for _, m := range matches {
		if pairDisabled(m.Job, m.Host, disable) {
			out = append(out, StoppedAllocation{
				WorkerIP: m.Host,
				Job:      m.Job,
				Disabled: true,
			})
		}
	}
	pubs, err := listPublicAllocations(tx)
	if err != nil {
		return nil, err
	}
	for _, p := range pubs {
		if _, ok := live[pairKey(p.Job, p.WorkerIP)]; ok {
			continue
		}
		out = append(out, StoppedAllocation{
			WorkerIP: p.WorkerIP,
			Job:      p.Job,
			Removed:  true,
		})
	}
	return out, nil
}
