// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"fmt"

	"kive/bucket"
)

func runnerCommand(bucketID, action, job string) string {
	return fmt.Sprintf(
		"python3 %s/bin/runner.py %s %s --jobs %s",
		bucket.WorkerBucketPath(bucketID), bucketID, action, job,
	)
}
