// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package kv

import (
	"errors"
	"fmt"
	"strings"

	"kive/utils"
)

// TemplateReader resolves KV values for Go text/template helpers with namespace ACL checks.
type TemplateReader struct {
	Store             *Store
	AllowedNamespaces []string
	Job               string
	WorkerIP          string
	ContextLabel      string
}

// Get reads a key from an allowed namespace and panics when missing or disallowed.
// version 0 is current; a negative offset reads an older value.
func (r *TemplateReader) Get(namespace, key string, version int) string {
	return r.get(namespace, key, version, false)
}

// GetOptional reads a key from an allowed namespace and returns "" when missing.
// version 0 is current; a negative offset reads an older value.
func (r *TemplateReader) GetOptional(namespace, key string, version int) string {
	return r.get(namespace, key, version, true)
}

// GetJob reads kive/job/<job>. One argument uses the rendering job; two arguments use an explicit job name.
func (r *TemplateReader) GetJob(args ...string) string {
	targetJob, key := r.resolveJobArgs(args, "getJob")
	return r.Get(JobCatalogNamespace(targetJob), key, 0)
}

// GetJobOptional is like GetJob but returns "" when the key is missing.
func (r *TemplateReader) GetJobOptional(args ...string) string {
	targetJob, key := r.resolveJobArgs(args, "getJobOptional")
	return r.GetOptional(JobCatalogNamespace(targetJob), key, 0)
}

// GetJobWorker reads kive/job/<render job>/worker/<render worker ip>.
func (r *TemplateReader) GetJobWorker(key string) string {
	return r.Get(JobWorkerNamespace(r.Job, r.WorkerIP), key, 0)
}

// GetJobWorkerOptional is like GetJobWorker but returns "" when the key is missing.
func (r *TemplateReader) GetJobWorkerOptional(key string) string {
	return r.GetOptional(JobWorkerNamespace(r.Job, r.WorkerIP), key, 0)
}

// GetWorker reads kive/worker/<render worker ip>.
func (r *TemplateReader) GetWorker(key string) string {
	return r.Get(WorkerCatalogNamespace(r.WorkerIP), key, 0)
}

// GetWorkerOptional is like GetWorker but returns "" when the key is missing.
func (r *TemplateReader) GetWorkerOptional(key string) string {
	return r.GetOptional(WorkerCatalogNamespace(r.WorkerIP), key, 0)
}

func (r *TemplateReader) resolveJobArgs(args []string, funcName string) (job, key string) {
	switch len(args) {
	case 1:
		return r.Job, args[0]
	case 2:
		return args[0], args[1]
	default:
		panic(fmt.Sprintf("%s: expected 1 or 2 arguments", funcName))
	}
}

func (r *TemplateReader) get(namespace, key string, version int, optional bool) string {
	if !CatalogWorkersRead(namespace, key) && len(utils.Difference([]string{namespace}, r.AllowedNamespaces)) > 0 {
		panic(fmt.Sprintf("%s namespace is not available for job %s", namespace, r.contextJob()))
	}
	if IsSecretNamespace(namespace) {
		value, err := r.Store.GetSecret(namespace, key, version)
		if err != nil {
			if optional && errors.Is(err, ErrNotFound) {
				return ""
			}
			panic(err)
		}
		return value
	}
	value, err := r.Store.Get(namespace, key, version)
	if err != nil {
		if optional && errors.Is(err, ErrNotFound) {
			return ""
		}
		panic(err)
	}
	return value.Value
}

// CatalogWorkersRead allows any job's worker list. Other catalog keys stay
// behind the demand ACL. Split jobs need each other's addresses without a
// demand cycle.
func CatalogWorkersRead(namespace, key string) bool {
	if key != "workers" {
		return false
	}
	const prefix = "kive/job/"
	if !strings.HasPrefix(namespace, prefix) {
		return false
	}
	name := strings.TrimPrefix(namespace, prefix)
	return name != "" && !strings.Contains(name, "/")
}

func (r *TemplateReader) contextJob() string {
	if r.ContextLabel != "" {
		return r.ContextLabel
	}
	return r.Job
}
