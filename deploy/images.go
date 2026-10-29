// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"context"
	"fmt"

	"kive/bucket"
)

// pullQuadletImages runs before start and restart. Each image in kube.yml (or
// the scaffold's kube.yaml) is pulled in this command, separate from make
// start, so a remote timeout leaves finished layers for the next deploy.
// localhost images are built by the job.
func pullQuadletImages(ctx context.Context, rt *bucket.Runtime, bucketID, workerIP, job string) error {
	cmd := pullQuadletImagesCommand(bucketID, job)
	return runWorkerCommand(ctx, rt, workerIP, bucket.CommandContext{
		Job:    job,
		Phase:  "rollout",
		Action: "pull-images",
		Cmd:    cmd,
	}, []string{cmd}, nil)
}

func pullQuadletImagesCommand(bucketID, job string) string {
	return pullQuadletImagesScript(bucket.WorkerJobPath(bucketID, job))
}

func pullQuadletImagesScript(jobDir string) string {
	return fmt.Sprintf(`set -eu
dir=%s
kube="$dir/kube.yml"
[ -f "$kube" ] || kube="$dir/kube.yaml"
[ -f "$kube" ] || exit 0
command -v podman >/dev/null 2>&1 || exit 0
images=$(awk '/^[[:space:]]*image:/ {
  v=$2
  gsub(/^["'\'']|["'\'']$/, "", v)
  if (v != "") print v
}' "$kube" | sort -u)
[ -n "$images" ] || exit 0
for image in $images; do
  case "$image" in
    localhost/*|127.0.0.1/*)
      echo "pull-images: $image local"
      continue
      ;;
  esac
  if podman image exists "$image"; then
    echo "pull-images: $image present"
  else
    podman pull "$image"
  fi
done
`, shellQuote(jobDir))
}

func runRolloutCommand(ctx context.Context, rt *bucket.Runtime, bucketID, workerIP, job, action string, env []string) error {
	if action == rolloutActionStart || action == rolloutActionRestart {
		if err := pullQuadletImages(ctx, rt, bucketID, workerIP, job); err != nil {
			return err
		}
	}
	cmd := runnerCommand(bucketID, action, job)
	return runWorkerCommand(ctx, rt, workerIP, runnerCmdCtx(job, "rollout", action, bucketID), []string{cmd}, env)
}

func rolloutPullsImages(action string) bool {
	return action == rolloutActionStart || action == rolloutActionRestart
}
