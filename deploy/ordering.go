// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"kive/rollout"
	"kive/store"
)

const (
	orderSourceKV      = rollout.OrderSourceKV
	orderSourceDefault = rollout.OrderSourceDefault
)

// ResolvedRolloutOrder is the allocation order used for a rollout phase.
type ResolvedRolloutOrder = rollout.ResolvedOrder

// ResolveRolloutOrder picks rollout order for candidates using rollout_order KV when valid.
func ResolveRolloutOrder(tx store.Tx, job string, candidates []string) (ResolvedRolloutOrder, error) {
	return rollout.ResolveOrder(tx, job, candidates)
}
