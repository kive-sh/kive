// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package hooks

import (
	"fmt"
	"os"
	"path"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/kv"
	"kive/store"
)

const (
	certsSubdir    = "certs"
	livenessEvent  = "liveness"
	readinessEvent = "readiness"
)

var hookWorkspaceMkdirAll = os.MkdirAll

var hookWorkerCertKVGet = func(store *kv.Store, namespace, key string) (kv.Entry, error) {
	return store.Get(namespace, key, 0)
}

var hookCopyJobFiles = data.CopyJobFiles

var hookWorkerCertKVGetKeys = func(store *kv.Store, namespace string) ([]string, error) {
	return store.GetKeys(namespace)
}

func isHealthProbeEvent(event string) bool {
	return event == livenessEvent || event == readinessEvent
}

func prepareWorkerWorkspaces(tx store.Tx, jobName string, workerIPs []string, event, hookName string) error {
	store := kv.GetStore()
	if store == nil {
		return bucket.UnexpectedError(fmt.Errorf("kv store not initialized"))
	}

	for _, workerIP := range workerIPs {
		var err error
		if isHealthProbeEvent(event) {
			err = prepareHealthWorkerWorkspace(tx, jobName, hookName, workerIP, store)
		} else {
			err = prepareOneWorkerWorkspace(tx, jobName, workerIP, store)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func prepareOneWorkerWorkspace(tx store.Tx, jobName, workerIP string, store *kv.Store) error {
	workerDir := bucket.GetTempWorkerPath(workerIP)
	if err := hookWorkspaceMkdirAll(workerDir, 0o755); err != nil {
		return err
	}

	jobRoot := path.Join(workerDir, "jobs")
	if err := hookCopyJobFiles(tx, jobName, jobRoot); err != nil {
		return err
	}

	hooksDir := path.Join(jobRoot, jobName, "_hooks")
	return writeCommandSupportFiles(jobName, workerIP, hooksDir, store)
}

func prepareHealthWorkerWorkspace(tx store.Tx, jobName, hookName, workerIP string, store *kv.Store) error {
	workerDir := bucket.GetTempWorkerPath(workerIP)
	if err := hookWorkspaceMkdirAll(workerDir, 0o755); err != nil {
		return err
	}

	jobRoot := path.Join(workerDir, "jobs")
	if err := data.CopyHookModule(tx, jobName, hookName, jobRoot); err != nil {
		return err
	}

	hooksDir := path.Join(jobRoot, jobName, "_hooks")
	return writeCommandSupportFiles(jobName, workerIP, hooksDir, store)
}

func writeCommandSupportFiles(jobName, workerIP, hooksDir string, store *kv.Store) error {
	if err := hookWorkspaceMkdirAll(hooksDir, 0o755); err != nil {
		return err
	}
	if err := hookWorkspaceMkdirAll(path.Join(hooksDir, certsSubdir), 0o755); err != nil {
		return err
	}
	return syncWorkerCertificates(jobName, workerIP, hooksDir, store)
}

func syncWorkerCertificates(jobName, workerIP, hooksDir string, store *kv.Store) error {
	workerKVNamespace := fmt.Sprintf("kive/job/%s/worker/%s", jobName, workerIP)

	keys, err := hookWorkerCertKVGetKeys(store, workerKVNamespace)
	if err != nil {
		return err
	}

	for _, key := range keys {
		if !strings.HasPrefix(key, certsSubdir+"/") {
			continue
		}

		item, err := hookWorkerCertKVGet(store, workerKVNamespace, key)
		if err != nil {
			return err
		}

		destPath := path.Join(hooksDir, key)
		perm := os.FileMode(0o644)
		if strings.HasSuffix(key, ".key") {
			perm = 0o600
		}
		if err := os.WriteFile(destPath, []byte(item.Value), perm); err != nil {
			return err
		}
	}

	caPath := path.Join(hooksDir, certsSubdir, "ca-trust.crt")
	if _, err := os.Stat(caPath); err == nil {
		return nil
	}

	caItem, err := store.Get("kive/worker", "certs/ca-trust.crt", 0)
	if err != nil {
		return err
	}

	if err := os.WriteFile(caPath, []byte(caItem.Value), 0o644); err != nil {
		return err
	}
	_ = os.Remove(path.Join(hooksDir, certsSubdir, "ca.crt"))
	return nil
}
