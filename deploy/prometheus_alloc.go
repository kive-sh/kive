// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"kive/data"
	"kive/store"
)

// jobHasPrometheusAssembleAllocations reports whether job has ≥1 non-removed
// allocation (active or disabled). Results are cached in eligible for the call.
func jobHasPrometheusAssembleAllocations(tx store.Tx, job string, eligible map[string]bool) (bool, error) {
	if v, ok := eligible[job]; ok {
		return v, nil
	}
	ok, err := data.JobHasNonRemovedAllocations(tx, job)
	if err = injected(err); err != nil {
		return false, err
	}
	eligible[job] = ok
	return ok, nil
}
