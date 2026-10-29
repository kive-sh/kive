// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import "fmt"

// DefaultMaxAPIConcurrency caps parallel SSH sessions for run_command and
// worker collect/trust API and worker-child paths.
const DefaultMaxAPIConcurrency = 64

// normalizeAPIConcurrency floors at 1 and rejects values above DefaultMaxAPIConcurrency.
func normalizeAPIConcurrency(n int) (int, error) {
	if n < 1 {
		n = 1
	}
	if n > DefaultMaxAPIConcurrency {
		return 0, fmt.Errorf("concurrency must be between 1 and %d", DefaultMaxAPIConcurrency)
	}
	return n, nil
}

// clampAPIConcurrency floors at 1 and caps at DefaultMaxAPIConcurrency.
func clampAPIConcurrency(n int) int {
	if n < 1 {
		return 1
	}
	if n > DefaultMaxAPIConcurrency {
		return DefaultMaxAPIConcurrency
	}
	return n
}
