// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package bucket

import (
	"sync"
)

var (
	locationMu   sync.Mutex
	locationCond = sync.NewCond(&locationMu)
	activeLoc    string
	holders      int
	savedPrev    string
)

// WithLocation runs fn with Location set to root (absolute).
//
// Callers that need the same absolute root may run concurrently (refcount).
// Callers that need a different root wait until the active root has no holders.
// That lets serve answer catalog/API reads for an env while a long run_command
// (or similar) is in progress on that same bucket, without racing Location.
func WithLocation(root string, fn func() error) error {
	abs, err := absPathFn(root)
	if err != nil {
		return UnexpectedError(err)
	}

	locationMu.Lock()
	for holders > 0 && activeLoc != abs {
		locationCond.Wait()
	}
	if holders == 0 {
		savedPrev = Location
		activeLoc = abs
		Location = abs
		UpdatePath()
	}
	holders++
	locationMu.Unlock()

	defer func() {
		locationMu.Lock()
		holders--
		if holders == 0 {
			Location = savedPrev
			UpdatePath()
			activeLoc = ""
			savedPrev = ""
		}
		locationCond.Broadcast()
		locationMu.Unlock()
	}()

	return fn()
}
