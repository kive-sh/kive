// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package build

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"

	"kive/bucket"
	"kive/data"
	"kive/jobsign"
	"kive/kv"
	"kive/workspace"
)

// Function seams for statements that cannot be executed against real
// collaborators: encodings that never fail, a logger that cannot be aimed at
// one later call, and defensive branches that an earlier check already
// rejects. Defaults are the production implementations. Tests restore them.
var (
	parseFloat  = strconv.ParseFloat
	jsonMarshal = json.Marshal
	pathAbs     = filepath.Abs
	pathRel     = filepath.Rel
	lstatFn     = os.Lstat

	dirEntryInfo = func(d fs.DirEntry) (fs.FileInfo, error) {
		return d.Info()
	}
	kvGetKeys = func(namespace string) ([]string, error) {
		return kv.GetStore().GetKeys(namespace)
	}
	kvDelete = func(namespace, key string) error {
		return kv.GetStore().Delete(namespace, key)
	}
	kvGet = func(namespace, key string) (kv.Entry, error) {
		return kv.GetStore().Get(namespace, key, 0)
	}

	setupRuntime = bucket.SetupRuntime
	logRunBegin  = func(rt *bucket.Runtime, extra map[string]string) error {
		return rt.LogRunBegin(extra)
	}
	logStepComplete = func(rt *bucket.Runtime, phase, action string, extra map[string]string) error {
		return rt.LogStepComplete(phase, action, extra)
	}

	claimPortFn = func(a *portAllocator, jobName, portName string, port int) error {
		return a.claimPort(jobName, portName, port)
	}
	addCertVars             = addCertVariables
	getAllocationVersions   = data.GetAllocationVersions
	runBuildDeploymentOrder = BuildDeploymentOrder
	kvRetainDaysFromConfig  = bucket.KVRetainDaysFromConfig
	vacuumStore             = data.VacuumStore
	publishRelease          = workspace.PublishStagedReleaseKeepingPrevious

	demandTargetRequiresVersion = func(c *jobCatalog, jobName string, manifest workspace.Manifest) bool {
		return manifest.RequiresExplicitVersion() || c.isDemandTarget(jobName)
	}
	cyclePathIndex = func(path []string, jobName string) int {
		for i, name := range path {
			if name == jobName {
				return i
			}
		}
		return -1
	}

	buildJobAllocationVariablesFn = BuildJobAllocationVariables
	runPostBuildHooksFn           = runPostBuildHooks
	getJobCPU                     = data.GetJobCPU
	workspaceWorkersOf            = func(ws *workspace.DefaultWorkspace) ([]workspace.Worker, error) {
		return ws.GetWorkers()
	}

	getWorkersFn                      = data.GetWorkers
	resolveProbeSourceIPsFn           = bucket.ResolveProbeSourceIPs
	getWorkerIDFn                     = data.GetWorkerID
	getWorkerLabelsFn                 = data.GetWorkerLabels
	getLabelsFn                       = data.GetLabels
	getWorkerCPUFn                    = data.GetWorkerCPU
	getWorkerMemoryFn                 = data.GetWorkerMemory
	getActiveAllocatedJobsFn          = data.GetActiveAllocatedJobs
	getWorkerPositionFn               = data.GetWorkerPosition
	getWorkerTagsFn                   = data.GetWorkerTags
	getAllocatedJobsFn                = data.GetAllocatedJobs
	getJobsFn                         = data.GetJobs
	jobHasActiveAllocationsFn         = data.JobHasActiveAllocations
	jobHasNonRemovedAllocationsFn     = data.JobHasNonRemovedAllocations
	getPortMapFn                      = data.GetPortMap
	getBucketIDFn                     = data.GetBucketID
	countJobAllocationsFn             = data.CountJobAllocations
	listRemovedAllocationsFn          = data.ListRemovedAllocations
	getActiveAllocationsOrderedFn     = data.GetActiveAllocationsOrdered
	getJobIDFn                        = data.GetJobID
	getJobVersionFn                   = data.GetJobVersion
	getJobSelectorsFn                 = data.GetJobSelectors
	getJobMemoryLimitsFn              = data.GetJobMemoryLimits
	getJobCPULimitsFn                 = data.GetJobCPULimits
	getJobMemoryFn                    = data.GetJobMemory
	loadWorkspaceJobVarsFn            = data.LoadWorkspaceJobVars
	getAllocatedWorkersFn             = data.GetAllocatedWorkers
	getNonRemovedAllocationsFn        = data.GetNonRemovedAllocations
	getNonRemovedAllocationsOrderedFn = data.GetNonRemovedAllocationsOrdered
	getAllocationIDFn                 = data.GetAllocationID

	rejectReservedPath    = rejectReservedJobPath
	snapshotManifestBytes = func(snapshot jobsign.Snapshot) ([]byte, error) {
		return snapshot.ManifestBytes()
	}
	sanitizeJobsProfile = bucket.SanitizeJobsProfile

	// LoadPortRange already rejects an invalid pool, and ValidateRestartPolicy
	// already rejects the same restart/glob values these later calls check.
	// json.Marshal of a string slice cannot fail. readCertFiles cannot fail
	// after GenerateCert has just written the same paths.
	loadPortRange          = bucket.LoadPortRange
	validateRestartGlobs   = workspace.ValidateRestartGlobs
	normalizeRestartPolicy = workspace.NormalizeRestartPolicy
	encodeRestartGlobs     = workspace.EncodeRestartGlobs
	encodeReloadGlobs      = workspace.EncodeReloadGlobs
	readCertFilesFn        = readCertFiles
)
