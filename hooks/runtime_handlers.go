// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package hooks

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"

	"kive/bucket"
	"kive/data"
	"kive/kv"
	"kive/store"
	"kive/workspace"
)

var (
	hookKVStoreGetKeys = func(store *kv.Store, namespace string) ([]string, error) {
		return store.GetKeys(namespace)
	}
	hookKVStorePutSecret = func(namespace, key, value string, ttl int) error {
		return kv.GetStore().PutSecret(namespace, key, value, ttl)
	}
	hookKVStoreDelete = func(namespace, key string) error {
		return kv.GetStore().Delete(namespace, key)
	}
)

func serveStoreKeys(gate *txGate) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			handleStoreKeyGet(w, r, gate)
		case http.MethodPut:
			handleStoreKeyPut(w, r, gate)
		case http.MethodDelete:
			handleStoreKeyDelete(w, r, gate)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}
}

func serveStoreKeysList(gate *txGate) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		handleStoreKeysList(w, r, gate)
	}
}

func serveStoreSecret(gate *txGate) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			handleStoreSecretGet(w, r, gate)
		case http.MethodPut:
			handleStoreSecretPut(w, r, gate)
		case http.MethodDelete:
			handleStoreSecretDelete(w, r, gate)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}
}

func serveCommandDemands(gate *txGate) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		handleCommandDemandsGet(w, r, gate)
	}
}

// resolveAllocationFromRequestWithID loads job and worker for the allocation
// named in X-ALLOCATION-ID, serializing Tx access through gate.
func resolveAllocationFromRequestWithID(
	w http.ResponseWriter,
	r *http.Request,
	gate *txGate,
) (jobName, workerIP, allocationID string, body io.ReadCloser, err error) {
	allocationID = r.Header.Get(HeaderAllocationID)
	if allocationID == "" {
		runtimeAPIErrors.missingAllocation.write(w)
		return "", "", "", nil, fmt.Errorf("missing header %s", HeaderAllocationID)
	}

	err = gate.Do(func(tx store.Tx) error {
		var lookupErr error
		jobName, workerIP, lookupErr = data.AllocationPairByID(tx, allocationID)
		return lookupErr
	})
	if errors.Is(err, sql.ErrNoRows) {
		runtimeAPIErrors.unknownAllocation.write(w)
		return "", "", "", nil, fmt.Errorf("unknown allocation %s", allocationID)
	}
	if err != nil {
		log.Printf("runtime api allocation lookup: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return "", "", "", nil, bucket.DatabaseError(err)
	}

	return jobName, workerIP, allocationID, r.Body, nil
}

// withGateTx runs fn while holding the gate lock so multi-statement Tx use
// (e.g. Query + Scan rows) stays single-threaded.
func withGateTx(gate *txGate, fn func(tx store.Tx)) {
	if gate == nil {
		fn(nil)
		return
	}
	gate.mu.Lock()
	defer gate.mu.Unlock()
	fn(gate.tx)
}

// decodeStorePayload reads the JSON body outside the transaction gate.
func decodeStorePayload(w http.ResponseWriter, r *http.Request) (storeKeyPayload, bool) {
	defer func() { _ = r.Body.Close() }()
	var payload storeKeyPayload
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		writeJSONDecodeError(w, err)
		return storeKeyPayload{}, false
	}
	return payload, true
}

// allocationForRequest resolves the caller while holding the gate only for the lookup.
func allocationForRequest(w http.ResponseWriter, r *http.Request, gate *txGate) (jobName, workerIP string, ok bool) {
	err := gate.Do(func(tx store.Tx) error {
		var resolveErr error
		jobName, workerIP, _, _, resolveErr = resolveAllocationUnlocked(w, r, tx)
		return resolveErr
	})
	return jobName, workerIP, err == nil
}

func resolveAllocationUnlocked(
	w http.ResponseWriter,
	r *http.Request,
	tx store.Tx,
) (jobName, workerIP, allocationID string, body io.ReadCloser, err error) {
	allocationID = r.Header.Get(HeaderAllocationID)
	if allocationID == "" {
		runtimeAPIErrors.missingAllocation.write(w)
		return "", "", "", nil, fmt.Errorf("missing header %s", HeaderAllocationID)
	}

	jobName, workerIP, err = data.AllocationPairByID(tx, allocationID)
	if errors.Is(err, sql.ErrNoRows) {
		runtimeAPIErrors.unknownAllocation.write(w)
		return "", "", "", nil, fmt.Errorf("unknown allocation %s", allocationID)
	}
	if err != nil {
		log.Printf("runtime api allocation lookup: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return "", "", "", nil, bucket.DatabaseError(err)
	}

	return jobName, workerIP, allocationID, r.Body, nil
}

func handleStoreKeyGet(w http.ResponseWriter, r *http.Request, gate *txGate) {
	jobName, workerIP, ok := allocationForRequest(w, r, gate)
	if !ok {
		return
	}
	payload, ok := decodeStorePayload(w, r)
	if !ok {
		return
	}
	event := r.Header.Get(HeaderHookEvent)
	var apiErr *apiResponseError
	if err := gate.Do(func(tx store.Tx) error {
		apiErr = hookValidateStoreKeyPayload(tx, payload, jobName, workerIP, event, false)
		return nil
	}); err != nil {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	if apiErr != nil {
		apiErr.write(w)
		return
	}
	if payload.Version == nil {
		runtimeAPIErrors.missingVersion.write(w)
		return
	}

	value, err := hookReadStoreValue(payload.Namespace, payload.Key, *payload.Version)
	if err != nil {
		if errors.Is(err, kv.ErrNotFound) {
			// A missing key is the normal GET result. Hooks read optional
			// flags such as rotate_password on every health probe; those
			// keys exist only while an operation is in flight.
			runtimeAPIErrors.storeKeyNotFound.write(w)
			return
		}
		log.Printf("runtime api store get: %v", err)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	writeJSONResponse(w, http.StatusOK, storeKeyPayload{
		Namespace: payload.Namespace,
		Key:       payload.Key,
		Value:     value,
	})
}

func readStoreValue(namespace, key string, version int) (string, error) {
	if kv.IsSecretNamespace(namespace) {
		return kv.GetStore().GetSecret(namespace, key, version)
	}
	item, err := kv.GetStore().Get(namespace, key, version)
	if err != nil {
		return "", err
	}
	return item.Value, nil
}

var hookReadStoreValue = readStoreValue

func handleStoreSecretGet(w http.ResponseWriter, r *http.Request, gate *txGate) {
	jobName, workerIP, ok := allocationForRequest(w, r, gate)
	if !ok {
		return
	}
	payload, ok := decodeStorePayload(w, r)
	if !ok {
		return
	}
	if !kv.IsSecretNamespace(payload.Namespace) {
		runtimeAPIErrors.namespaceDenied.write(w)
		return
	}
	event := r.Header.Get(HeaderHookEvent)
	var apiErr *apiResponseError
	if err := gate.Do(func(tx store.Tx) error {
		apiErr = hookValidateStoreKeyPayload(tx, payload, jobName, workerIP, event, false)
		return nil
	}); err != nil {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	if apiErr != nil {
		apiErr.write(w)
		return
	}
	if payload.Version == nil {
		runtimeAPIErrors.missingVersion.write(w)
		return
	}
	value, err := hookReadStoreValue(payload.Namespace, payload.Key, *payload.Version)
	if err != nil {
		if errors.Is(err, kv.ErrNotFound) {
			runtimeAPIErrors.storeKeyNotFound.write(w)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSONResponse(w, http.StatusOK, storeKeyPayload{
		Namespace: payload.Namespace,
		Key:       payload.Key,
		Value:     value,
	})
}

func handleStoreKeyPut(w http.ResponseWriter, r *http.Request, gate *txGate) {
	jobName, workerIP, ok := allocationForRequest(w, r, gate)
	if !ok {
		return
	}
	payload, ok := decodeStorePayload(w, r)
	if !ok {
		return
	}
	event := r.Header.Get(HeaderHookEvent)
	var apiErr *apiResponseError
	if err := gate.Do(func(tx store.Tx) error {
		apiErr = hookValidateStoreKeyPayload(tx, payload, jobName, workerIP, event, true)
		return nil
	}); err != nil {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	if apiErr != nil {
		apiErr.write(w)
		return
	}
	if kv.IsSecretNamespace(payload.Namespace) {
		runtimeAPIErrors.namespaceDenied.write(w)
		return
	}
	if isHealthProbeEvent(event) {
		log.Printf("runtime api: blocked store put during health_check for job %s", jobName)
		runtimeAPIErrors.writeDuringHealth.write(w)
		return
	}
	kv.GetStore().Put(payload.Namespace, payload.Key, payload.Value, payload.TTL)
	w.WriteHeader(http.StatusOK)
}

func handleStoreKeyDelete(w http.ResponseWriter, r *http.Request, gate *txGate) {
	jobName, workerIP, ok := allocationForRequest(w, r, gate)
	if !ok {
		return
	}
	payload, ok := decodeStorePayload(w, r)
	if !ok {
		return
	}
	if payload.Namespace == "" || payload.Key == "" {
		runtimeAPIErrors.missingKeyFields.write(w)
		return
	}
	if kv.IsSecretNamespace(payload.Namespace) {
		runtimeAPIErrors.namespaceDenied.write(w)
		return
	}
	expectedNamespace := fmt.Sprintf("vars/job/%s", jobName)
	if payload.Namespace != expectedNamespace {
		runtimeAPIErrors.namespaceDenied.write(w)
		return
	}
	var apiErr *apiResponseError
	if err := gate.Do(func(tx store.Tx) error {
		apiErr = hookValidateReadNamespace(tx, payload.Namespace, jobName, workerIP)
		return nil
	}); err != nil {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	if apiErr != nil {
		apiErr.write(w)
		return
	}
	if blockedWriteDuringHealthCheck(w, r, jobName) {
		return
	}
	if err := hookKVStoreDelete(payload.Namespace, payload.Key); err != nil {
		if errors.Is(err, kv.ErrNotFound) {
			runtimeAPIErrors.storeKeyNotFound.write(w)
			return
		}
		log.Printf("runtime api store delete: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func handleStoreKeysList(w http.ResponseWriter, r *http.Request, gate *txGate) {
	jobName, workerIP, ok := allocationForRequest(w, r, gate)
	if !ok {
		return
	}
	payload, ok := decodeStorePayload(w, r)
	if !ok {
		return
	}
	namespaces := jobLevelKVNamespaces(jobName)
	if payload.Namespace != "" {
		if !isJobLevelListNamespace(payload.Namespace, jobName) {
			runtimeAPIErrors.namespaceDenied.write(w)
			return
		}
		var apiErr *apiResponseError
		if err := gate.Do(func(tx store.Tx) error {
			apiErr = hookValidateReadNamespace(tx, payload.Namespace, jobName, workerIP)
			return nil
		}); err != nil {
			http.Error(w, "Internal server error", http.StatusInternalServerError)
			return
		}
		if apiErr != nil {
			apiErr.write(w)
			return
		}
		namespaces = []string{payload.Namespace}
	}

	store := kv.GetStore()
	result := make(map[string][]string, len(namespaces))
	for _, namespace := range namespaces {
		keys, err := hookKVStoreGetKeys(store, namespace)
		if err != nil {
			log.Printf("runtime api store list keys: %v", err)
			http.Error(w, "Internal server error", http.StatusInternalServerError)
			return
		}
		result[namespace] = keys
	}
	writeJSONResponse(w, http.StatusOK, listKeysResponse{Namespaces: result})
}

func handleStoreSecretPut(w http.ResponseWriter, r *http.Request, gate *txGate) {
	jobName, workerIP, ok := allocationForRequest(w, r, gate)
	if !ok {
		return
	}
	payload, ok := decodeStorePayload(w, r)
	if !ok {
		return
	}
	if apiErr := hookValidateStoreSecretPayload(payload, jobName, workerIP); apiErr != nil {
		apiErr.write(w)
		return
	}
	if isHealthProbeEvent(r.Header.Get(HeaderHookEvent)) {
		log.Printf("runtime api: blocked secret put during health_check for job %s", jobName)
		runtimeAPIErrors.writeDuringHealth.write(w)
		return
	}
	if err := hookKVStorePutSecret(payload.Namespace, payload.Key, payload.Value, payload.TTL); err != nil {
		log.Printf("runtime api store secret put: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func handleStoreSecretDelete(w http.ResponseWriter, r *http.Request, gate *txGate) {
	jobName, workerIP, ok := allocationForRequest(w, r, gate)
	if !ok {
		return
	}
	payload, ok := decodeStorePayload(w, r)
	if !ok {
		return
	}
	if apiErr := hookValidateStoreSecretKeyPayload(payload, jobName, workerIP); apiErr != nil {
		apiErr.write(w)
		return
	}
	if blockedWriteDuringHealthCheck(w, r, jobName) {
		return
	}
	if err := hookKVStoreDelete(payload.Namespace, payload.Key); err != nil {
		if errors.Is(err, kv.ErrNotFound) {
			runtimeAPIErrors.storeKeyNotFound.write(w)
			return
		}
		log.Printf("runtime api store secret delete: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func blockedWriteDuringHealthCheck(w http.ResponseWriter, r *http.Request, jobName string) bool {
	if !isHealthProbeEvent(r.Header.Get(HeaderHookEvent)) {
		return false
	}
	log.Printf("runtime api: blocked kv write during health_check for job %s", jobName)
	runtimeAPIErrors.writeDuringHealth.write(w)
	return true
}

func demandConfigOrEmpty(cfg map[string]interface{}) map[string]interface{} {
	if cfg == nil {
		return map[string]interface{}{}
	}
	return cfg
}

func jobLevelKVNamespaces(jobName string) []string {
	return []string{
		fmt.Sprintf("vars/job/%s", jobName),
		kv.SecretJobNamespace(jobName),
	}
}

func handleCommandDemandsGet(w http.ResponseWriter, r *http.Request, gate *txGate) {
	jobName, _, ok := allocationForRequest(w, r, gate)
	if !ok {
		return
	}
	_ = r.Body.Close()

	hookName := r.Header.Get(HeaderHookName)
	names, err := workspace.Live().GetJobs()
	if err != nil {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	demands := make([]hookDemandPayload, 0)
	for _, name := range names {
		manifest, err := workspace.Live().GetJobManifest(name)
		if err != nil {
			http.Error(w, "Internal server error", http.StatusInternalServerError)
			return
		}
		jobHooks, err := data.ActiveJobHooks(name, manifest.ListedHooks())
		if err != nil {
			http.Error(w, "Internal server error", http.StatusInternalServerError)
			return
		}
		for _, hook := range jobHooks {
			if hook.Demands.Job != jobName || hook.Demands.Hook != hookName {
				continue
			}
			cfg := demandConfigOrEmpty(hook.Demands.Config)
			demands = append(demands, hookDemandPayload{
				Job:          name,
				Hook:         hook.Name,
				DemandConfig: cfg,
			})
		}
	}
	writeJSONResponse(w, http.StatusOK, demands)
}
