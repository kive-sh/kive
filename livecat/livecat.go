// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

// Package livecat projects catalog list rows from workspace files and public_id.
package livecat

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"kive/bucket"
	"kive/conf"
	"kive/data"
	"kive/jobsign"
	"kive/schedule"
	"kive/store"
	"kive/utils"
	"kive/workspace"
)

func liveGetWorkersDefault() ([]workspace.Worker, error) {
	return workspaceReader().GetWorkers()
}

func liveGetJobsDefault() ([]string, error) {
	return workspaceReader().GetJobs()
}

func liveGetJobManifestDefault(job string) (workspace.Manifest, error) {
	return workspaceReader().GetJobManifest(job)
}

func liveCaptureJobDefault(jobName, jobPath string) (jobsign.Snapshot, error) {
	return jobsign.CaptureAt(jobName, jobPath)
}

func liveJobListEnabledDefault(tx store.Tx, job string) (bool, error) {
	return data.JobListEnabled(tx, job)
}

var (
	loadBucketSettingsForJobsFn = bucket.LoadBucketSettings
	livecatFilepathAbs          = filepath.Abs
	livecatFilepathRel          = filepath.Rel
	liveGetWorkersFn            = liveGetWorkersDefault
	liveGetJobsFn               = liveGetJobsDefault
	liveGetJobManifestFn        = liveGetJobManifestDefault
	liveCaptureJobFn            = liveCaptureJobDefault
	liveGetBucketIDFn           = data.GetBucketID
	liveTimezoneFn              = bucket.TimezoneFromConfig
	liveLoadTrustBundleFn       = loadTrustBundle
	liveJobListEnabledFn        = liveJobListEnabledDefault
	liveAllocationPlanFn        = workspace.LiveAllocationPlan
	liveEnsurePublicIDFn        = data.EnsurePublicID
	liveListPublicIDsFn         = data.ListPublicIDs
	liveActiveJobHooksFn        = data.ActiveJobHooks
	jobsignVerifyFn             = jobsign.Verify
	liveGetKiveConfFn           = bucket.GetKiveConf
	hookScheduleMarshalJSON     = json.Marshal
	hookDemandConfigMarshal     = json.Marshal
	jobsConfReadBytesFn         = conf.ReadBytes
)

// Worker is one projected workers.conf host.
type Worker struct {
	WorkerID string
	WorkerIP string
	Memory   string
	CPU      string
	Position int
	Labels   []string
	Tags     map[string]string
}

// Job is one projected workspace job.
type Job struct {
	Name               string
	JobID              string
	Version            string
	DeploymentPriority int
	DeploymentOrder    int
	DeploymentSeq      int
	Disabled           int
	Selectors          []string
	MemoryMB           string
	MemorySource       string
	CPUMHz             string
	CPUSource          string
	SignatureStatus    string
	SignatureSigner    string
	SignatureDigest    string
}

// Hook is one projected hook row (one executed_on value).
type Hook struct {
	Job          string
	HookName     string
	ExecutedOn   string
	DemandJob    string
	DemandHook   string
	DemandConfig string
	Description  string
	Schedule     string
}

// Allocation is one placement row after reconcile.
type Allocation struct {
	AllocID  string
	WorkerIP string
	Job      string
	Zone     string
	Disabled int
	Removed  int
}

// AllocMatch is a live (host, job) pair from workers.conf labels.
type AllocMatch struct {
	Host string
	Job  string
}

func workspaceReader() *workspace.DefaultWorkspace {
	return workspace.Live()
}

func formatResourceQuantity(v float64) string {
	return strconv.FormatInt(int64(math.Round(v)), 10)
}

func loadJobBucketConfig(jobName string) (configFileName string, settings map[string]string, err error) {
	allJobSettings := make(map[string]map[string]string)

	bucketSettings, err := loadBucketSettingsForJobsFn()
	if err != nil {
		return "", nil, err
	}

	configFileName = "bucket.jobs.conf"
	profile := strings.TrimSpace(bucketSettings.JobsProfile)
	if profile != "" {
		profile, err = bucket.SanitizeJobsProfile(profile)
		if err != nil {
			return "", nil, err
		}
		configFileName = bucket.JobsProfileFileName(profile)
	}
	configFilePath := path.Join(bucket.LiveLocation(), configFileName)
	wsAbs, err := livecatFilepathAbs(bucket.LiveLocation())
	if err != nil {
		return "", nil, fmt.Errorf("%w: %w", bucket.ErrUnexpectedError, err)
	}
	cfgAbs, err := livecatFilepathAbs(configFilePath)
	if err != nil {
		return "", nil, fmt.Errorf("%w: %w", bucket.ErrUnexpectedError, err)
	}
	rel, err := livecatFilepathRel(wsAbs, cfgAbs)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", nil, fmt.Errorf("%w: job config path escapes data/kive", bucket.ErrInvalidBucketConf)
	}

	if _, err := os.Stat(configFilePath); err == nil {
		configFileData, err := jobsConfReadBytesFn(configFilePath)
		if err != nil {
			return "", nil, fmt.Errorf("%w: %w", bucket.ErrUnexpectedError, err)
		}
		parsed, err := bucket.ParseBucketJobsConf(configFilePath, configFileData)
		if err != nil {
			return "", nil, fmt.Errorf("%w: %v", bucket.ErrInvalidBucketConf, err)
		}
		allJobSettings = parsed
	}

	if _, ok := allJobSettings[jobName]; !ok {
		allJobSettings[jobName] = make(map[string]string)
	}
	return configFileName, allJobSettings[jobName], nil
}

func workerLabelSet(labels []string) map[string]struct{} {
	out := make(map[string]struct{}, len(labels))
	for _, label := range labels {
		out[label] = struct{}{}
	}
	return out
}

func workerMatchesSelectors(labels []string, selectors []string) bool {
	return workspace.WorkerMatchesSelectors(labels, selectors)
}

func allocationDisabled(host, job string, disable workspace.DisabledAllocations) bool {
	return workspace.AllocationDisabled(host, job, disable)
}

func verifyJobSignature(jobName string, snapshot jobsign.Snapshot, trustBundle []byte, trustErr error) jobsign.Verification {
	_, signaturePresent := snapshot.Signature()
	if !signaturePresent {
		return jobsign.Verification{Status: "unsigned"}
	}
	if trustErr != nil {
		return jobsign.Verification{Status: "invalid"}
	}
	verification, err := jobsignVerifyFn(snapshot, trustBundle)
	if err != nil {
		return jobsign.Verification{Status: "invalid"}
	}
	return verification
}

func loadTrustBundle() ([]byte, error) {
	conf, err := liveGetKiveConfFn()
	if err != nil {
		return nil, err
	}
	return bucket.LoadJobSignerTrustBundle(conf)
}

func deploymentSequence(jobNames []string, demandByJob map[string][]string) map[string]int {
	memo := make(map[string]int, len(jobNames))
	visiting := make(map[string]bool, len(jobNames))
	var walk func(string) int
	walk = func(job string) int {
		if seq, ok := memo[job]; ok {
			return seq
		}
		if visiting[job] {
			return 0
		}
		visiting[job] = true
		maxSeq := 0
		for _, demand := range demandByJob[job] {
			n := walk(demand) + 1
			if n > maxSeq {
				maxSeq = n
			}
		}
		visiting[job] = false
		memo[job] = maxSeq
		return maxSeq
	}
	out := make(map[string]int, len(jobNames))
	for _, name := range jobNames {
		out[name] = walk(name)
	}
	return out
}

func assignDeploymentOrder(jobs []Job) {
	sort.SliceStable(jobs, func(i, j int) bool {
		if jobs[i].DeploymentPriority != jobs[j].DeploymentPriority {
			return jobs[i].DeploymentPriority > jobs[j].DeploymentPriority
		}
		if jobs[i].DeploymentSeq != jobs[j].DeploymentSeq {
			return jobs[i].DeploymentSeq < jobs[j].DeploymentSeq
		}
		return jobs[i].Name < jobs[j].Name
	})
	for i := range jobs {
		jobs[i].DeploymentOrder = i
	}
}

func marshalHookSchedule(hook workspace.Hook, defaultTimezone string) (string, error) {
	if hook.Schedule == nil {
		return "", nil
	}
	schedule.ApplyDefaultTimezone(hook.Schedule, defaultTimezone)
	if err := schedule.Normalize(hook.Schedule, "schedule"); err != nil {
		return "", err
	}
	b, err := hookScheduleMarshalJSON(hook.Schedule)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func sortedLabels(labels []string) []string {
	out := append([]string(nil), labels...)
	sort.Strings(out)
	return out
}

func labelsCSV(labels []string) string {
	return strings.Join(sortedLabels(labels), ",")
}

func jobHasEnabledAllocation(tx store.Tx, jobName string) (bool, error) {
	return liveJobListEnabledFn(tx, jobName)
}

// ProjectWorkers lists workers.conf hosts and stores missing public ids.
func ProjectWorkers(tx store.Tx) ([]Worker, error) {
	wsWorkers, err := liveGetWorkersFn()
	if err != nil {
		return nil, err
	}
	bucketID, err := liveGetBucketIDFn(tx)
	if err != nil {
		return nil, err
	}
	out := make([]Worker, 0, len(wsWorkers))
	for _, w := range wsWorkers {
		mem, err := utils.ParseMemoryMB(w.Memory)
		if err != nil {
			return nil, fmt.Errorf("%w: worker %s %w", bucket.ErrInvalidWorkersConf, w.Host, err)
		}
		cpu, err := utils.ParseCPUMHz(w.CPU)
		if err != nil {
			return nil, fmt.Errorf("%w: worker %s %w", bucket.ErrInvalidWorkersConf, w.Host, err)
		}
		id, err := liveEnsurePublicIDFn(tx, data.PublicIDKindWorker, w.Host, data.WorkerPublicIDSeed(bucketID, w.Host))
		if err != nil {
			return nil, err
		}
		tags := w.Tags
		if tags == nil {
			tags = map[string]string{}
		}
		out = append(out, Worker{
			WorkerID: id,
			WorkerIP: w.Host,
			Memory:   fmt.Sprintf("%v", mem),
			CPU:      fmt.Sprintf("%v", cpu),
			Position: w.Position,
			Labels:   sortedLabels(w.Labels),
			Tags:     tags,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Position != out[j].Position {
			return out[i].Position < out[j].Position
		}
		return out[i].WorkerIP < out[j].WorkerIP
	})
	return out, nil
}

// FilterWorkers applies q / required labels / zone the same way the catalog API did.
func FilterWorkers(workers []Worker, q string, labels []string, zone string) []Worker {
	q = strings.ToLower(strings.TrimSpace(q))
	labelSet := workerLabelSet(labels)
	out := make([]Worker, 0, len(workers))
	for _, w := range workers {
		if zone != "" && w.Tags["zone"] != zone {
			continue
		}
		if len(labelSet) > 0 {
			ok := false
			for _, label := range w.Labels {
				if _, hit := labelSet[label]; hit {
					ok = true
					break
				}
			}
			if !ok {
				continue
			}
		}
		if q != "" {
			hay := strings.ToLower(w.WorkerIP + " " + w.WorkerID)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, w)
	}
	return out
}

type projectedJob struct {
	Job
	demandJobs []string
	hooks      []Hook
}

func projectJobFiles(tx store.Tx) ([]projectedJob, []Hook, error) {
	jobNames, err := liveGetJobsFn()
	if err != nil {
		return nil, nil, err
	}
	sort.Strings(jobNames)
	bucketID, err := liveGetBucketIDFn(tx)
	if err != nil {
		return nil, nil, err
	}
	defaultTimezone, err := liveTimezoneFn()
	if err != nil {
		return nil, nil, err
	}
	var trustBundle []byte
	var trustErr error
	trustLoaded := false

	projected := make([]projectedJob, 0, len(jobNames))
	allHooks := make([]Hook, 0)
	for _, jobName := range jobNames {
		manifest, err := liveGetJobManifestFn(jobName)
		if err != nil {
			return nil, nil, err
		}
		snapshot, err := liveCaptureJobFn(jobName, workspace.LiveJobFilePath(jobName))
		if err != nil {
			return nil, nil, err
		}
		_, signaturePresent := snapshot.Signature()
		if signaturePresent && !trustLoaded {
			trustLoaded = true
			trustBundle, trustErr = liveLoadTrustBundleFn()
		}
		signature := verifyJobSignature(jobName, snapshot, trustBundle, trustErr)

		minCPU, err := utils.ParseCPUMHz(manifest.MinCPU())
		if err != nil {
			return nil, nil, fmt.Errorf("%w: job %s %w", bucket.ErrInvalidManifest, jobName, err)
		}
		maxCPU, err := utils.ParseCPUMHz(manifest.MaxCPU())
		if err != nil {
			return nil, nil, fmt.Errorf("%w: job %s %w", bucket.ErrInvalidManifest, jobName, err)
		}
		if minCPU != 0 && maxCPU == 0 {
			maxCPU = minCPU
		}
		_ = maxCPU
		minMem, err := utils.ParseMemoryMB(manifest.MinMemory())
		if err != nil {
			return nil, nil, fmt.Errorf("%w: job %s %w", bucket.ErrInvalidManifest, jobName, err)
		}
		maxMem, err := utils.ParseMemoryMB(manifest.MaxMemory())
		if err != nil {
			return nil, nil, fmt.Errorf("%w: job %s %w", bucket.ErrInvalidManifest, jobName, err)
		}
		if minMem != 0 && maxMem == 0 {
			maxMem = minMem
		}
		_ = maxMem

		configFileName, jobConfig, err := loadJobBucketConfig(jobName)
		if err != nil {
			return nil, nil, err
		}
		requestedMem := minMem
		memorySource := "manifest"
		if _, ok := jobConfig["memory"]; ok {
			requestedMem, err = utils.ParseMemoryMB(jobConfig["memory"])
			if err != nil {
				return nil, nil, err
			}
			memorySource = configFileName
		}
		requestedCPU := minCPU
		cpuSource := "manifest"
		if _, ok := jobConfig["cpu"]; ok {
			requestedCPU, err = utils.ParseCPUMHz(jobConfig["cpu"])
			if err != nil {
				return nil, nil, err
			}
			cpuSource = configFileName
		}

		jobID, err := liveEnsurePublicIDFn(tx, data.PublicIDKindJob, jobName, data.JobPublicIDSeed(bucketID, jobName))
		if err != nil {
			return nil, nil, err
		}
		selectors := workspace.PlacementSelectors(jobName, manifest)
		hooks := make([]Hook, 0)
		demandJobs := make([]string, 0)
		activeHooks, err := liveActiveJobHooksFn(jobName, manifest.ListedHooks())
		if err != nil {
			return nil, nil, err
		}
		for _, hook := range activeHooks {
			scheduleJSON, err := marshalHookSchedule(hook, defaultTimezone)
			if err != nil {
				return nil, nil, fmt.Errorf("%w: job %s, hook %s: %v", bucket.ErrInvalidHookConfiguration, jobName, hook.Name, err)
			}
			demandConfigJSON, err := hookDemandConfigMarshal(hook.Demands.Config)
			if err != nil {
				return nil, nil, err
			}
			if hook.Demands.Job != "" {
				demandJobs = append(demandJobs, hook.Demands.Job)
			}
			for _, executedOn := range hook.ExecutedOn {
				row := Hook{
					Job:          jobName,
					HookName:     hook.Name,
					ExecutedOn:   executedOn,
					DemandJob:    hook.Demands.Job,
					DemandHook:   hook.Demands.Hook,
					DemandConfig: string(demandConfigJSON),
					Description:  hook.Description,
					Schedule:     scheduleJSON,
				}
				hooks = append(hooks, row)
				allHooks = append(allHooks, row)
			}
		}
		projected = append(projected, projectedJob{
			Job: Job{
				Name:               jobName,
				JobID:              jobID,
				Version:            manifest.JobVersion(),
				DeploymentPriority: manifest.DeploymentPriority,
				Selectors:          selectors,
				MemoryMB:           formatResourceQuantity(requestedMem),
				MemorySource:       memorySource,
				CPUMHz:             formatResourceQuantity(requestedCPU),
				CPUSource:          cpuSource,
				SignatureStatus:    signature.Status,
				SignatureSigner:    signature.Signer,
				SignatureDigest:    signature.Digest,
			},
			demandJobs: demandJobs,
			hooks:      hooks,
		})
	}

	demandByJob := make(map[string][]string, len(projected))
	names := make([]string, 0, len(projected))
	for _, p := range projected {
		names = append(names, p.Name)
		demandByJob[p.Name] = p.demandJobs
	}
	seqs := deploymentSequence(names, demandByJob)
	jobs := make([]Job, len(projected))
	for i, p := range projected {
		p.DeploymentSeq = seqs[p.Name]
		jobs[i] = p.Job
	}
	assignDeploymentOrder(jobs)

	for i := range jobs {
		enabled, err := liveJobListEnabledFn(tx, jobs[i].Name)
		if err != nil {
			return nil, nil, err
		}
		if enabled {
			jobs[i].Disabled = 0
		} else {
			jobs[i].Disabled = 1
		}
	}

	sort.SliceStable(allHooks, func(i, j int) bool {
		if allHooks[i].Job != allHooks[j].Job {
			return allHooks[i].Job < allHooks[j].Job
		}
		if allHooks[i].HookName != allHooks[j].HookName {
			return allHooks[i].HookName < allHooks[j].HookName
		}
		return allHooks[i].ExecutedOn < allHooks[j].ExecutedOn
	})
	outJobs := make([]projectedJob, len(jobs))
	jobIndex := make(map[string]Job, len(jobs))
	for _, j := range jobs {
		jobIndex[j.Name] = j
	}
	for i, p := range projected {
		j := jobIndex[p.Name]
		outJobs[i] = projectedJob{Job: j, demandJobs: p.demandJobs, hooks: p.hooks}
	}
	return outJobs, allHooks, nil
}

func sortProjectJobsForList(jobs []Job) {
	sort.SliceStable(jobs, func(i, j int) bool {
		if jobs[i].DeploymentOrder != jobs[j].DeploymentOrder {
			return jobs[i].DeploymentOrder < jobs[j].DeploymentOrder
		}
		return jobs[i].Name < jobs[j].Name
	})
}

// ProjectJobs lists workspace jobs and stores missing public ids.
func ProjectJobs(tx store.Tx) ([]Job, error) {
	projected, _, err := projectJobFiles(tx)
	if err != nil {
		return nil, err
	}
	jobs := make([]Job, 0, len(projected))
	for _, p := range projected {
		jobs = append(jobs, p.Job)
	}
	sortProjectJobsForList(jobs)
	return jobs, nil
}

// ProjectHooks lists manifest hooks with the same schedule timezone default as build.
func ProjectHooks(tx store.Tx) ([]Hook, error) {
	_, hooks, err := projectJobFiles(tx)
	if err != nil {
		return nil, err
	}
	return hooks, nil
}

func selectorsCSV(selectors []string) string {
	return strings.Join(selectors, ",")
}

// MatchAllocations returns live (host, job) pairs from workers.conf labels.
func MatchAllocations(workers []workspace.Worker, jobs []Job) []AllocMatch {
	specs := make([]workspace.JobSelectors, 0, len(jobs))
	for _, job := range jobs {
		specs = append(specs, workspace.JobSelectors{Name: job.Name, Selectors: job.Selectors})
	}
	pairs := workspace.MatchAllocations(workers, specs)
	matches := make([]AllocMatch, 0, len(pairs))
	for _, p := range pairs {
		matches = append(matches, AllocMatch{Host: p.Host, Job: p.Job})
	}
	return matches
}

// LiveAllocationPlan loads workers.conf / job.conf matches, versions, and disabled.conf.
func LiveAllocationPlan() (matches []AllocMatch, versions map[string]string, disable workspace.DisabledAllocations, err error) {
	_, pairs, versions, disable, err := liveAllocationPlanFn()
	if err != nil {
		return nil, nil, workspace.DisabledAllocations{}, err
	}
	for job, version := range versions {
		versions[job] = data.NormalizeDeployVersion(version)
	}
	matches = make([]AllocMatch, 0, len(pairs))
	for _, p := range pairs {
		matches = append(matches, AllocMatch{Host: p.Host, Job: p.Job})
	}
	return matches, versions, disable, nil
}

// ReconcileAllocations stores public ids for live matches.
func ReconcileAllocations(tx store.Tx, matches []AllocMatch, versions map[string]string, disable workspace.DisabledAllocations) error {
	_ = versions
	_ = disable
	for _, m := range matches {
		key := data.AllocationPublicIDKey(m.Job, m.Host)
		if _, err := liveEnsurePublicIDFn(tx, data.PublicIDKindAllocation, key, data.AllocationPublicIDSeed(m.Job, m.Host)); err != nil {
			return err
		}
	}
	return nil
}

// ListAllocations returns live rows plus tombstone ids from public_id.
func ListAllocations(tx store.Tx) ([]Allocation, error) {
	matches, _, disable, err := LiveAllocationPlan()
	if err != nil {
		return nil, err
	}
	if err := ReconcileAllocations(tx, matches, nil, disable); err != nil {
		return nil, err
	}

	wsWorkers, err := liveGetWorkersFn()
	if err != nil {
		return nil, err
	}
	zoneByHost := make(map[string]string, len(wsWorkers))
	for _, w := range wsWorkers {
		if z := w.Tags["zone"]; z != "" {
			zoneByHost[w.Host] = z
		}
	}

	out := make([]Allocation, 0, len(matches))
	seen := make(map[string]struct{}, len(matches))
	for _, m := range matches {
		key := data.AllocationPublicIDKey(m.Job, m.Host)
		id, err := liveEnsurePublicIDFn(tx, data.PublicIDKindAllocation, key, data.AllocationPublicIDSeed(m.Job, m.Host))
		if err != nil {
			return nil, err
		}
		disabled := 0
		if allocationDisabled(m.Host, m.Job, disable) {
			disabled = 1
		}
		a := Allocation{
			AllocID:  id,
			WorkerIP: m.Host,
			Job:      m.Job,
			Disabled: disabled,
			Zone:     zoneByHost[m.Host],
		}
		out = append(out, a)
		seen[m.Host+"|"+m.Job] = struct{}{}
	}

	pubs, err := liveListPublicIDsFn(tx, data.PublicIDKindAllocation)
	if err != nil {
		return nil, err
	}
	for _, rec := range pubs {
		job, host, ok := data.SplitAllocationKey(rec.NaturalKey)
		if !ok {
			continue
		}
		pair := host + "|" + job
		if _, ok := seen[pair]; ok {
			continue
		}
		a := Allocation{
			AllocID:  rec.PublicID,
			WorkerIP: host,
			Job:      job,
			Removed:  1,
			Zone:     zoneByHost[host],
		}
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Job != out[j].Job {
			return out[i].Job < out[j].Job
		}
		return out[i].WorkerIP < out[j].WorkerIP
	})
	return out, nil
}

// Counts returns live worker, job, and live-allocation counts for cat info.
func Counts(tx store.Tx) (workers, jobs, allocations int, err error) {
	wsWorkers, err := liveGetWorkersFn()
	if err != nil {
		return 0, 0, 0, err
	}
	jobNames, err := liveGetJobsFn()
	if err != nil {
		return 0, 0, 0, err
	}
	jobsList := make([]Job, 0, len(jobNames))
	for _, jobName := range jobNames {
		manifest, err := liveGetJobManifestFn(jobName)
		if err != nil {
			return 0, 0, 0, err
		}
		jobsList = append(jobsList, Job{
			Name:      jobName,
			Selectors: workspace.PlacementSelectors(jobName, manifest),
		})
	}
	return len(wsWorkers), len(jobNames), len(MatchAllocations(wsWorkers, jobsList)), nil
}

// WorkerAPIMaps converts workers to the catalog JSON shape.
func WorkerAPIMaps(workers []Worker) []map[string]any {
	rows := make([]map[string]any, 0, len(workers))
	for _, w := range workers {
		rows = append(rows, map[string]any{
			"worker_id": w.WorkerID,
			"worker_ip": w.WorkerIP,
			"memory":    w.Memory,
			"cpu":       w.CPU,
			"position":  w.Position,
			"labels":    w.Labels,
			"tags":      w.Tags,
		})
	}
	return rows
}

// JobAPIMaps converts jobs to the catalog JSON shape.
func JobAPIMaps(jobs []Job) []map[string]any {
	rows := make([]map[string]any, 0, len(jobs))
	for _, j := range jobs {
		rows = append(rows, map[string]any{
			"name":                j.Name,
			"job_id":              j.JobID,
			"version":             data.NormalizeDeployVersion(j.Version),
			"deployment_priority": j.DeploymentPriority,
			"deployment_order":    j.DeploymentOrder,
			"disabled":            j.Disabled,
			"deployment_seq":      j.DeploymentSeq,
			"cpu":                 formatJobCPU(j.CPUMHz, j.CPUSource),
			"memory":              formatJobMemory(j.MemoryMB, j.MemorySource),
			"selectors":           selectorsCSV(j.Selectors),
			"signature":           j.SignatureStatus,
			"signer":              j.SignatureSigner,
		})
	}
	return rows
}

func formatJobCPU(mhz, source string) string {
	return formatJobResource(mhz, "mhz", source)
}

func formatJobMemory(mb, source string) string {
	return formatJobResource(mb, "mb", source)
}

func formatJobResource(value, unit, source string) string {
	source = strings.TrimSpace(source)
	if source == "" {
		source = "manifest"
	}
	value = strings.TrimSpace(value)
	if value == "" {
		value = "0"
	}
	return fmt.Sprintf("%s %s (%s)", value, unit, source)
}

// HookAPIMaps converts hooks to the catalog JSON shape.
func HookAPIMaps(hooks []Hook) []map[string]any {
	rows := make([]map[string]any, 0, len(hooks))
	for _, h := range hooks {
		rows = append(rows, map[string]any{
			"job":           h.Job,
			"hook_name":     h.HookName,
			"executed_on":   h.ExecutedOn,
			"demand_job":    h.DemandJob,
			"demand_hook":   h.DemandHook,
			"demand_config": h.DemandConfig,
			"description":   h.Description,
			"schedule":      h.Schedule,
		})
	}
	return rows
}

// AllocationAPIMaps converts allocations to the catalog JSON shape.
func AllocationAPIMaps(allocs []Allocation) []map[string]any {
	rows := make([]map[string]any, 0, len(allocs))
	for _, a := range allocs {
		rows = append(rows, map[string]any{
			"allocation_id": a.AllocID,
			"job":           a.Job,
			"worker_ip":     a.WorkerIP,
			"zone":          a.Zone,
			"disabled":      a.Disabled != 0,
			"removed":       a.Removed != 0,
		})
	}
	return rows
}

// LabelsCSV is exported for the workers CLI table.
func LabelsCSV(labels []string) string {
	return labelsCSV(labels)
}
