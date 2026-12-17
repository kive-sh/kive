// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, and distribute this software.
// See the LICENSE file (The Unlicense).

package hooks

import (
	"net/http"
	"strings"

	"kive/workspace"
)

var hookListedHooksForDemands = func(m workspace.Manifest) []workspace.Hook {
	return m.ListedHooks()
}

type currentHookResponse struct {
	Job  string `json:"job"`
	Hook string `json:"hook"`
}

func serveCurrentHook(apiCtx *runtimeAPIContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		jobName, _, _, body, err := resolveAllocationFromRequestWithID(w, r, apiCtx.gate)
		if err != nil {
			return
		}
		if body != nil {
			defer func() { _ = body.Close() }()
		}

		hookName := strings.TrimSpace(r.Header.Get(HeaderHookName))
		if hookName == "" {
			http.Error(w, "HOOK is required", http.StatusBadRequest)
			return
		}
		job, hook, err := currentHookDemands(jobName, hookName)
		if err != nil {
			http.Error(w, "Internal server error", http.StatusInternalServerError)
			return
		}
		writeJSONResponse(w, http.StatusOK, currentHookResponse{Job: job, Hook: hook})
	}
}

func currentHookDemands(jobName, hookName string) (string, string, error) {
	manifest, err := workspace.Live().GetJobManifest(jobName)
	if err != nil {
		return "", "", err
	}
	if hook, ok := manifest.Hooks[hookName]; ok {
		return strings.TrimSpace(hook.Demands.Job), strings.TrimSpace(hook.Demands.Hook), nil
	}
	for _, hook := range hookListedHooksForDemands(manifest) {
		if hook.Name == hookName {
			return strings.TrimSpace(hook.Demands.Job), strings.TrimSpace(hook.Demands.Hook), nil
		}
	}
	return "", "", nil
}
