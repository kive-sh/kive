// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package hooks

import "strings"

// wasmExtraEnvAllowlist keys kive may pass from deploy/batch/job_control into WASM guests.
var wasmExtraEnvAllowlist = map[string]struct{}{
	"BATCH_ALLOCATIONS":      {},
	"BATCH_COUNT":            {},
	"BATCH_INDEX":            {},
	"CURRENT_VERSION":        {},
	"DEPLOY_PHASE":           {},
	"JOB":                    {},
	"NEW_ALLOCATIONS":        {},
	"NEW_VERSION":            {},
	"ROLLOUT_ORDER":          {},
	"ROLLOUT_ORDER_SOURCE":   {},
	"TARGET":                 {},
	"UPDATED_ALLOCATIONS":    {},
}

func filterWasmExtraEnv(extraEnv []string) []string {
	if len(extraEnv) == 0 {
		return nil
	}
	out := make([]string, 0, len(extraEnv))
	for _, item := range extraEnv {
		key, _, ok := strings.Cut(item, "=")
		if !ok || key == "" {
			continue
		}
		if strings.ContainsRune(key, 0) {
			continue
		}
		if _, allowed := wasmExtraEnvAllowlist[key]; !allowed {
			continue
		}
		out = append(out, item)
	}
	return out
}

func wasmEnvHasKey(env []string, key string) bool {
	prefix := key + "="
	for _, item := range env {
		if item == prefix || strings.HasPrefix(item, prefix) {
			return true
		}
	}
	return false
}