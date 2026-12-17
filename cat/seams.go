// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cat

import (
	"kive/certs"
	"kive/data"
	"kive/kv"
	"kive/livecat"
	"kive/promconfig"
	"kive/store/sqlite"
)

var (
	openCatDatabase = data.OpenDatabase
	beginCatTx      = func(db *sqlite.DB) (*sqlite.Tx, error) { return db.Begin() }
	commitCatTx     = func(tx *sqlite.Tx) error { return tx.Commit() }

	catGetBucketID                = data.GetBucketID
	catGetBucketGeneration        = data.GetBucketGeneration
	catGetBundleMeta              = data.GetBundleMeta
	catGetBucketTimestamps        = data.GetBucketTimestamps
	catLiveCounts                 = livecat.Counts
	catListCatalogDeployments     = data.ListCatalogDeployments
	catListDeployHistory          = data.ListDeployHistory
	catProjectJobs                = livecat.ProjectJobs
	catProjectHooks               = livecat.ProjectHooks
	catProjectWorkers             = livecat.ProjectWorkers
	catListAllocations            = livecat.ListAllocations
	catListPrometheusJobSummaries = data.ListPrometheusJobSummaries
	catListWorkspacePromSummaries = promconfig.ListWorkspacePrometheusSummaries
	catListWorkspaceJobNames      = promconfig.ListWorkspaceJobNames
	catGetPrometheusFileContent   = data.GetPrometheusFileContent
	catAccessibleKVNamespaces     = data.AccessibleKVNamespacesForJob
	catListCertMetrics            = certs.ListCertMetrics
	catGetJobs                    = data.GetJobs
	catLookupPublicID             = data.LookupPublicID
	catInitKV                     = kv.Initialize
	catGetAllAllocatedJobs        = data.GetAllAllocatedJobs
	catGetAllocatedWorkerIPs      = data.GetAllocatedWorkerIPs
)
