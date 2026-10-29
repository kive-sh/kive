// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package build

import (
	"kive/data"
	"kive/store"
)

// BuildDeploymentOrder assigns contiguous zero-based deployment_order ranks from
// deployment_priority, dependency-derived deployment_seq, and job name.
func BuildDeploymentOrder(tx store.Tx) error {
	return data.AssignDeploymentOrders(tx)
}
