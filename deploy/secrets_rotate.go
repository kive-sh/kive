// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"errors"
	"log"
	"strings"

	"kive/bucket"
	"kive/kv"
	"kive/workspace"
)

// finishJobSecretRotations commits staged rotate(...) flags after post_deploy.
// Kits may still finish in a post_deploy hook; this is a no-op when the flag is
// already cleared. Prometheus-style jobs with readiness basic_auth need no hook.
func finishJobSecretRotations(job string) error {
	manifest, err := workspace.Default().GetJobManifest(job)
	if err != nil {
		if errors.Is(err, bucket.ErrInvalidJob) && strings.Contains(err.Error(), "job.conf not found") {
			return nil
		}
		return err
	}
	if len(manifest.Secrets) == 0 {
		return nil
	}
	wrote, err := kv.FinishSecretRotations(job, manifest.Secrets)
	if err != nil {
		return err
	}
	if wrote {
		// Kit integration looks for this phrase in the deploy log.
		log.Printf("password rotation applied for job %q", job)
	}
	return nil
}
