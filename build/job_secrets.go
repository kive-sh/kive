// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package build

import (
	"errors"
	"fmt"
	"strings"

	"kive/bucket"
	"kive/kv"
	"kive/workspace"
)

func materializeSequenceSecrets(jobs []string) error {
	if len(jobs) == 0 {
		return nil
	}
	var waiting error
	for pass := 0; pass < len(jobs)+1; pass++ {
		waiting = nil
		progress := false
		for _, job := range jobs {
			manifest, err := workspace.Live().GetJobManifest(job)
			if err != nil {
				if errors.Is(err, bucket.ErrInvalidJob) && strings.Contains(err.Error(), "job.conf not found") {
					continue
				}
				return err
			}
			wrote, err := kv.MaterializeSecrets(job, manifest.Secrets)
			if wrote {
				progress = true
			}
			if err != nil {
				if errors.Is(err, workspace.ErrSecretWaiting) {
					waiting = errors.Join(waiting, err)
					continue
				}
				return err
			}
		}
		if waiting == nil {
			return nil
		}
		if !progress {
			break
		}
	}
	return fmt.Errorf("secrets: %w", waiting)
}
