// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package hooks

import "kive/workspace"

func validateHostRuntime(jobName, hookName string) error {
	_, _, err := ResolveHookScript(workspace.JobHooksDir(jobName), hookName)
	return err
}
