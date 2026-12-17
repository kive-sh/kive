// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"fmt"

	"kive/store"
	"kive/utils"
)

// BucketKVNamespace holds build-synced global bucket metadata (ports, jobs, bucket_id).
const BucketKVNamespace = "kive/bucket"

// BucketInitialized reports whether the bucket table has a bucket_id row.
func BucketInitialized(tx store.Tx) (bool, error) {
	return tx.BucketInitialized()
}

// InsertBucketRecord creates the singleton bucket row for a new installation.
func InsertBucketRecord(tx store.Tx, bucketID string) error {
	if err := tx.InsertBucketRecord(bucketID); err != nil {
		return err
	}
	if err := insertPublicID(tx, PublicIDKindBucket, PublicIDBucketKey, bucketID); err != nil {
		return err
	}
	return nil
}

// BundleMeta identifies the binary and source bundle stored in a bucket DB.
type BundleMeta = store.BundleMeta

// BucketTimestamps holds wall-clock create and last-init times from the bucket row.
type BucketTimestamps = store.BucketTimestamps

// SetInitGitHash records the binary used by the latest kive init and refreshes initialized_at.
func SetInitGitHash(tx store.Tx, hash string) error {
	return tx.SetInitGitHash(hash)
}

// GetBucketTimestamps returns created_at and initialized_at from the singleton bucket row.
func GetBucketTimestamps(tx store.Tx) (BucketTimestamps, error) {
	return tx.GetBucketTimestamps()
}

// SetBundleMeta marks the catalog as a pushable source bundle produced by build.
func SetBundleMeta(tx store.Tx, version int, hash string) error {
	return tx.SetBundleMeta(version, hash)
}

// GetBundleMeta returns build identity stored on the singleton bucket row.
func GetBundleMeta(tx store.Tx) (BundleMeta, error) {
	return tx.GetBundleMeta()
}

func GetBucketID(tx store.Tx) (string, error) {
	return tx.GetBucketID()
}

func GetBucketGeneration(tx store.Tx) (int, error) {
	return tx.GetBucketGeneration()
}

func SetBucketGeneration(tx store.Tx, generation int) error {
	return tx.SetBucketGeneration(generation)
}

// WorkerCATrustKVKey is the key for the CA trust bundle under namespace kive/worker.
// Kept here (not via CatalogKVSQL) because the catalog KV projection truncates values.
const WorkerCATrustKVKey = "certs/ca-trust.crt"

// GetWorkerCATrust returns the latest non-deleted kive/worker certs/ca-trust.crt value.
// Empty string means the key is missing; callers may fall back to ca.crt.
func GetWorkerCATrust(tx store.Tx) (string, error) {
	value, ok, err := tx.GetLatestKVValue("kive/worker", WorkerCATrustKVKey)
	if err != nil || !ok {
		return "", err
	}
	return value, nil
}

// BuildJobKVNamespaces returns job KV namespaces owned by kive build (catalog sync).
func BuildJobKVNamespaces(job string) []string {
	return []string{
		fmt.Sprintf("kive/job/%s", job),
		fmt.Sprintf("vars/bucket/job/%s", job),
	}
}

// HookKVNamespaces returns job KV namespaces written by deploy/hooks.
func HookKVNamespaces(job string) []string {
	return []string{
		fmt.Sprintf("vars/job/%s", job),
		fmt.Sprintf("secrets/job/%s", job),
	}
}

// JobKVNamespaces returns all job-scoped KV namespaces purged by GC when a job has no non-removed allocations.
func JobKVNamespaces(job string) []string {
	namespaces := BuildJobKVNamespaces(job)
	return append(namespaces, HookKVNamespaces(job)...)
}

func AllowedKVNamespaces(job, workerIP string) []string {
	return []string{
		BucketKVNamespace,
		"vars/bucket",
		"kive/worker",
		fmt.Sprintf("kive/worker/%s", workerIP),
		fmt.Sprintf("kive/worker/%s/tags", workerIP),
		fmt.Sprintf("kive/job/%s", job),
		fmt.Sprintf("vars/bucket/job/%s", job),
		fmt.Sprintf("vars/job/%s", job),
		fmt.Sprintf("secrets/job/%s", job),
		fmt.Sprintf("kive/job/%s/worker/%s", job, workerIP),
		"kive/prometheus",
	}
}

// UpstreamDemandKVNamespaces returns KV namespaces for jobs this job depends on via command demands.
// vars/bucket/job/<upstream> is the operator config (vars.conf and the bucket job block).
func UpstreamDemandKVNamespaces(tx store.Tx, job string) ([]string, error) {
	_ = tx
	upstreams, err := hookDemandJobs(job)
	if err != nil {
		return nil, err
	}
	namespaces := make([]string, 0, len(upstreams)*4)
	for _, upstreamJob := range upstreams {
		namespaces = append(namespaces,
			fmt.Sprintf("kive/job/%s", upstreamJob),
			fmt.Sprintf("vars/bucket/job/%s", upstreamJob),
			fmt.Sprintf("vars/job/%s", upstreamJob),
			fmt.Sprintf("secrets/job/%s", upstreamJob),
		)
	}
	return namespaces, nil
}

// BuildScrapeTemplateNamespaces returns KV namespaces available when rendering scrape.yaml.tpl at build.
func BuildScrapeTemplateNamespaces(tx store.Tx, job string) ([]string, error) {
	namespaces := []string{
		BucketKVNamespace,
		"vars/bucket",
		fmt.Sprintf("kive/job/%s", job),
		fmt.Sprintf("vars/bucket/job/%s", job),
		fmt.Sprintf("vars/job/%s", job),
		fmt.Sprintf("secrets/job/%s", job),
	}
	if tx == nil {
		return namespaces, nil
	}
	upstream, err := UpstreamDemandKVNamespaces(tx, job)
	if err != nil {
		return nil, err
	}
	return utils.Unique(append(namespaces, upstream...)), nil
}

// AllowedKVNamespacesWithUpstream includes read namespaces for upstream jobs referenced in demands.
func AllowedKVNamespacesWithUpstream(tx store.Tx, job, workerIP string) ([]string, error) {
	namespaces := AllowedKVNamespaces(job, workerIP)
	if tx == nil {
		return namespaces, nil
	}
	upstream, err := UpstreamDemandKVNamespaces(tx, job)
	if err != nil {
		return nil, err
	}
	return append(namespaces, upstream...), nil
}

// AccessibleKVNamespacesForJob returns the union of KV namespaces readable by hooks
// or templates on any allocation row for the job (including upstream demand jobs).
func AccessibleKVNamespacesForJob(tx store.Tx, job string) ([]string, error) {
	workerIPs, err := GetNonRemovedAllocations(tx, job)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]struct{})
	namespaces := make([]string, 0)
	add := func(items ...string) {
		for _, ns := range items {
			if _, ok := seen[ns]; ok {
				continue
			}
			seen[ns] = struct{}{}
			namespaces = append(namespaces, ns)
		}
	}

	for _, workerIP := range workerIPs {
		allowed, err := AllowedKVNamespacesWithUpstream(tx, job, workerIP)
		if err != nil {
			return nil, err
		}
		add(allowed...)
	}
	return namespaces, nil
}
