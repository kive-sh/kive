// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package hooks

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"

	"kive/data"
	"kive/kv"
	"kive/store"
	"kive/utils"
)

func writeJSONDecodeError(w http.ResponseWriter, err error) {
	if err == io.EOF {
		runtimeAPIErrors.emptyBody.write(w)
		return
	}
	runtimeAPIErrors.invalidJSON.write(w)
}

func writeJSONResponse(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		log.Printf("runtime api json encode: %v", err)
	}
}

func validateStoreKeyPayload(tx store.Tx, payload storeKeyPayload, jobName, workerIP, event string, isWrite bool) *apiResponseError {
	if payload.Namespace == "" || payload.Key == "" || (isWrite && payload.Value == "") {
		return runtimeAPIErrors.missingKeyFields
	}

	if isWrite {
		if apiErr := validateKVPayloadTTL(payload); apiErr != nil {
			return apiErr
		}
		if apiErr := validateStoreKeyWrite(payload, jobName, event); apiErr != nil {
			return apiErr
		}
		return nil
	}

	if kv.CatalogWorkersRead(payload.Namespace, payload.Key) {
		return nil
	}
	allowedNamespaces, err := data.AllowedKVNamespacesWithUpstream(tx, jobName, workerIP)
	if err != nil {
		return runtimeAPIErrors.internalError
	}
	if len(utils.Intersection(allowedNamespaces, []string{payload.Namespace})) == 0 {
		return runtimeAPIErrors.namespaceDenied
	}
	return nil
}

var deployOrderWriteEvents = map[string]struct{}{
	"pre_deploy": {},
	"cli":        {},
}

func validateStoreKeyWrite(payload storeKeyPayload, jobName, event string) *apiResponseError {
	varsNamespace := fmt.Sprintf("vars/job/%s", jobName)
	if payload.Namespace == varsNamespace {
		return nil
	}
	if payload.Namespace == kv.JobCatalogNamespace(jobName) && payload.Key == kv.RolloutOrderKey {
		if _, ok := deployOrderWriteEvents[event]; !ok {
			return runtimeAPIErrors.namespaceDenied
		}
		return nil
	}
	return runtimeAPIErrors.namespaceDenied
}

func validateKVPayloadTTL(payload storeKeyPayload) *apiResponseError {
	if payload.TTL < 0 {
		return runtimeAPIErrors.invalidTTL
	}
	return nil
}

func validateStoreSecretPayload(payload storeKeyPayload, jobName, workerIP string) *apiResponseError {
	if payload.Namespace == "" || payload.Key == "" || payload.Value == "" {
		return runtimeAPIErrors.missingKeyFields
	}
	if apiErr := validateKVPayloadTTL(payload); apiErr != nil {
		return apiErr
	}
	return validateSecretNamespace(payload.Namespace, jobName, workerIP)
}

func validateStoreSecretKeyPayload(payload storeKeyPayload, jobName, workerIP string) *apiResponseError {
	if payload.Namespace == "" || payload.Key == "" {
		return runtimeAPIErrors.missingKeyFields
	}
	return validateSecretNamespace(payload.Namespace, jobName, workerIP)
}

func validateSecretNamespace(namespace, jobName, workerIP string) *apiResponseError {
	expectedNamespace := kv.SecretJobNamespace(jobName)
	if namespace != expectedNamespace {
		return runtimeAPIErrors.namespaceDenied
	}

	allowedNamespaces := hookAllowedKVNamespaces(jobName, workerIP)
	if len(utils.Intersection(allowedNamespaces, []string{namespace})) == 0 {
		return runtimeAPIErrors.namespaceDenied
	}
	return nil
}

var hookAllowedKVNamespaces = data.AllowedKVNamespaces

func validateReadNamespace(tx store.Tx, namespace, jobName, workerIP string) *apiResponseError {
	allowedNamespaces, err := data.AllowedKVNamespacesWithUpstream(tx, jobName, workerIP)
	if err != nil {
		return runtimeAPIErrors.internalError
	}
	if len(utils.Intersection(allowedNamespaces, []string{namespace})) == 0 {
		return runtimeAPIErrors.namespaceDenied
	}
	return nil
}

var (
	hookValidateStoreKeyPayload       = validateStoreKeyPayload
	hookValidateStoreSecretPayload    = validateStoreSecretPayload
	hookValidateStoreSecretKeyPayload = validateStoreSecretKeyPayload
	hookValidateReadNamespace         = validateReadNamespace
)

func isJobLevelListNamespace(namespace, jobName string) bool {
	return namespace == fmt.Sprintf("vars/job/%s", jobName) || namespace == kv.SecretJobNamespace(jobName)
}
