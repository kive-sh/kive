// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package hooks

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"time"

	"kive/bucket"
)

func runHookOnWorker(
	ctx context.Context,
	rt *bucket.Runtime,
	allocationID, jobName, workerIP, allocationIndex string,
	disabled int,
	hookName, event string,
	verbose bool,
	extraEnv []string,
	scriptArgs []string,
) error {
	workerDir := bucket.GetTempWorkerPath(workerIP)
	hooksDir := path.Join(workerDir, "jobs", jobName, "_hooks")

	_, scriptPath, err := ResolveHookScript(hooksDir, hookName)
	if err != nil {
		return err
	}

	env := buildHookEnv(allocationID, jobName, workerIP, allocationIndex, disabled, hookName, event, extraEnv)
	cmdCtx := bucket.CommandContext{
		Job:    jobName,
		Phase:  "hook",
		Action: hookName,
		Cmd:    scriptPath,
		Quiet:  isHealthProbeEvent(event) && !verbose,
	}
	logHookRunning(jobName, workerIP, hookName, verbose)
	start := time.Now()
	err = runWASMHook(ctx, rt, workerIP, cmdCtx, hooksDir, scriptPath, hookName, env, scriptArgs)
	logHookDone(jobName, workerIP, hookName, err, time.Since(start), verbose)
	return err
}

func buildHookEnv(
	allocationID, jobName, workerIP, allocationIndex string,
	disabled int,
	hookName, event string,
	extraEnv []string,
) []string {
	env := make([]string, 0, 16+len(extraEnv))
	env = append(env, filterWasmExtraEnv(extraEnv)...)
	env = append(env,
		fmt.Sprintf("ALLOCATION_ID=%s", allocationID),
		fmt.Sprintf("ALLOCATION_IP=%s", workerIP),
		fmt.Sprintf("ALLOCATION_INDEX=%s", allocationIndex),
		fmt.Sprintf("DISABLED=%d", disabled),
		fmt.Sprintf("JOB=%s", jobName),
		fmt.Sprintf("EVENT=%s", event),
		fmt.Sprintf("HOOK=%s", hookName),
	)
	if root, err := hookEnvBucketRoot(); err == nil {
		env = append(env, fmt.Sprintf("%s=%s", bucket.EnvBucketRoot, root))
	}
	return env
}

// hookEnvBucketRoot returns the bucket root for hook child env without re-running
// discovery when the host already has an open bucket (ResolveRoot would honor a
// stale BUCKET_ROOT in os.Environ and repoint the global bucket).
func hookEnvBucketRoot() (string, error) {
	if strings.TrimSpace(bucket.Location) != "" {
		return filepath.Abs(bucket.Location)
	}
	return bucket.Root()
}

func hookAllowed(allowed []string, hookName string) bool {
	for _, name := range allowed {
		if name == hookName {
			return true
		}
	}
	return false
}
