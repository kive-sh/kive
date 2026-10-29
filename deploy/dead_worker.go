// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"context"
	"log"

	"kive/bucket"
)

func runWorkerCommandOrAssumeDead(
	ctx context.Context,
	rt *bucket.Runtime,
	workerIP string,
	cmdCtx bucket.CommandContext,
	commands []string,
	env []string,
) {
	if err := runWorkerCommand(ctx, rt, workerIP, cmdCtx, commands, env); err != nil {
		log.Printf("deploy: removed worker %s unreachable, assuming dead: %v", workerIP, err)
	}
}

func finishRemovedWorkerCommand(workerIP string, err error, assumeDead bool) error {
	if err == nil {
		return nil
	}
	if assumeDead {
		log.Printf("deploy: removed worker %s unreachable, assuming dead: %v", workerIP, err)
		return nil
	}
	return err
}
