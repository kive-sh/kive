// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"context"

	"kive/bucket"
	"kive/prereq"
	"kive/worker"
)

// setupDeployWorkers verifies deploy tool prerequisites on each worker before
// the generation bump. A dry-run does not call this.
func setupDeployWorkers(ctx context.Context, rt *bucket.Runtime, workers []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if testHooks != nil {
		if testHooks.CheckWorkerPrerequisites != nil {
			return testHooks.CheckWorkerPrerequisites(rt, workers)
		}
		return nil
	}

	if err := prereq.CheckLocalDeploy(); err != nil {
		return err
	}

	conf, err := bucket.GetKiveConf()
	if err != nil {
		return err
	}
	return worker.CheckPrerequisitesWithRuntime(ctx, rt, workers, conf.UseSUDO)
}