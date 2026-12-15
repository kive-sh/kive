// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"context"
	"log"

	"kive/bucket"
	"kive/healthcheck"
	"kive/store"
)

// preBatchHealthCheck runs the deploy pre-batch health gate unless force is set.
// --force skips pre-batch health so an already-unhealthy cluster can be redeployed;
// post-batch health still applies after promote.
func preBatchHealthCheck(ctx context.Context, tx store.Tx, rt *bucket.Runtime, job string, force bool) error {
	if force {
		log.Printf("deploy: skipping pre-batch health for %s (--force)", job)
		return nil
	}
	return healthcheck.DeployHealthCheck(deployCancelCtx(ctx), tx, rt, true, job, true)
}
