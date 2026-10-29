// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package hooks

import (
	"errors"
	"fmt"
	"os"
	"path"
	"syscall"

	"kive/bucket"
)

// Runtime identifies how a hook module is executed on the host.
type Runtime string

const (
	// RuntimeWASM is a wasip1 module (_hooks/<name>/hook.wasm or _hooks/hook.wasm) run in-process.
	RuntimeWASM Runtime = "wasm"
)

// HookModuleFile is the wasm file name inside a hook directory.
const HookModuleFile = "hook.wasm"

// HookModulePath is _hooks/<hookName>/hook.wasm relative to hooksDir.
func HookModulePath(hooksDir, hookName string) string {
	return path.Join(hooksDir, hookName, HookModuleFile)
}

// SharedHookModulePath is _hooks/hook.wasm, one module that serves every hook
// of the job. The module reads the hook name from HOOK.
func SharedHookModulePath(hooksDir string) string {
	return path.Join(hooksDir, HookModuleFile)
}

// ResolveHookScript picks the hook implementation under hooksDir.
// <hookName>/hook.wasm wins over the shared hook.wasm. A flat <hookName>.wasm is not a hook.
func ResolveHookScript(hooksDir, hookName string) (Runtime, string, error) {
	for _, scriptPath := range []string{HookModulePath(hooksDir, hookName), SharedHookModulePath(hooksDir)} {
		ok, err := isHookModule(scriptPath)
		if err != nil {
			return "", "", err
		}
		if ok {
			return RuntimeWASM, scriptPath, nil
		}
	}
	return "", "", missingHookModule(hooksDir, hookName)
}

func isHookModule(scriptPath string) (bool, error) {
	info, err := os.Stat(scriptPath)
	if err != nil {
		if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) {
			return false, nil
		}
		return false, err
	}
	return info.Mode().IsRegular(), nil
}

func missingHookModule(hooksDir, hookName string) error {
	return fmt.Errorf(
		"%w: expected %s/%s or %s under %s",
		bucket.ErrHookFileNotFound,
		hookName,
		HookModuleFile,
		HookModuleFile,
		hooksDir,
	)
}
