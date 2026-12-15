// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"database/sql"
	"kive/store"
	"sort"

	"kive/bucket"
	"kive/workspace"
)

func pairKey(job, host string) string {
	return job + "|" + host
}

func missingRow(err error) error {
	if err == nil {
		return bucket.DatabaseError(sql.ErrNoRows)
	}
	return err
}

func workspaceJobSet() (map[string]struct{}, error) {
	names, err := workspace.Live().GetJobs()
	if err != nil {
		return nil, err
	}
	out := make(map[string]struct{}, len(names))
	for _, name := range names {
		out[name] = struct{}{}
	}
	return out, nil
}

func jobManifest(jobName string) (workspace.Manifest, error) {
	return workspace.Live().GetJobManifest(jobName)
}

// JobManifest loads the built job manifest from the live workspace.
func JobManifest(jobName string) (workspace.Manifest, error) {
	return jobManifest(jobName)
}

func loadLivePlan() (workers []workspace.Worker, matches []workspace.AllocPair, versions map[string]string, disable workspace.DisabledAllocations, err error) {
	return workspace.LiveAllocationPlan()
}

func liveMatchSet(matches []workspace.AllocPair) map[string]workspace.AllocPair {
	out := make(map[string]workspace.AllocPair, len(matches))
	for _, m := range matches {
		out[pairKey(m.Job, m.Host)] = m
	}
	return out
}

func workersByHost(workers []workspace.Worker) map[string]workspace.Worker {
	out := make(map[string]workspace.Worker, len(workers))
	for _, w := range workers {
		out[w.Host] = w
	}
	return out
}

type publicAlloc struct {
	AllocID  string
	Job      string
	WorkerIP string
}

func listPublicAllocations(tx store.Tx) ([]publicAlloc, error) {
	rows, err := ListPublicIDs(tx, PublicIDKindAllocation)
	if err != nil {
		return nil, err
	}
	out := make([]publicAlloc, 0, len(rows))
	for _, rec := range rows {
		job, host, ok := SplitAllocationKey(rec.NaturalKey)
		if !ok {
			continue
		}
		out = append(out, publicAlloc{AllocID: rec.PublicID, Job: job, WorkerIP: host})
	}
	return out, nil
}

func publicAllocIndex(tx store.Tx) (map[string]publicAlloc, error) {
	rows, err := listPublicAllocations(tx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]publicAlloc, len(rows))
	for _, row := range rows {
		out[pairKey(row.Job, row.WorkerIP)] = row
	}
	return out, nil
}

func lookupAllocID(tx store.Tx, job, workerIP string) (string, error) {
	return LookupPublicID(tx, PublicIDKindAllocation, AllocationPublicIDKey(job, workerIP))
}

// JobWorkerAllocation is one catalog allocation on a worker.
type JobWorkerAllocation struct {
	Job      string
	WorkerIP string
	AllocID  string
}

// ListJobWorkerAllocations returns every allocation in the catalog.
func ListJobWorkerAllocations(tx store.Tx) ([]JobWorkerAllocation, error) {
	rows, err := listPublicAllocations(tx)
	if err != nil {
		return nil, err
	}
	out := make([]JobWorkerAllocation, len(rows))
	for i, row := range rows {
		out[i] = JobWorkerAllocation{Job: row.Job, WorkerIP: row.WorkerIP, AllocID: row.AllocID}
	}
	return out, nil
}

func ensureAllocID(tx store.Tx, job, workerIP string) (string, error) {
	return EnsurePublicID(tx, PublicIDKindAllocation, AllocationPublicIDKey(job, workerIP), AllocationPublicIDSeed(job, workerIP))
}

func isLivePair(job, workerIP string, live map[string]workspace.AllocPair) bool {
	_, ok := live[pairKey(job, workerIP)]
	return ok
}

func pairDisabled(job, workerIP string, disable workspace.DisabledAllocations) bool {
	return workspace.AllocationDisabled(workerIP, job, disable)
}

// GetAllocationID returns the public allocation id for a job on a worker.
func GetAllocationID(tx store.Tx, workerIP, job string) (string, error) {
	_, matches, _, _, err := loadLivePlan()
	if err != nil {
		return "", err
	}
	live := liveMatchSet(matches)
	id, err := lookupAllocID(tx, job, workerIP)
	if err != nil {
		return "", err
	}
	if isLivePair(job, workerIP, live) {
		if id != "" {
			return id, nil
		}
		id, err = ensureAllocID(tx, job, workerIP)
		if err != nil {
			return "", err
		}
		return id, nil
	}
	if id == "" {
		return "", missingRow(nil)
	}
	return id, nil
}

func GetAllocatedWorkerIPs(tx store.Tx) ([]string, error) {
	_, matches, _, _, err := loadLivePlan()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{})
	for _, m := range matches {
		seen[m.Host] = struct{}{}
	}
	pubs, err := listPublicAllocations(tx)
	if err != nil {
		return nil, err
	}
	for _, p := range pubs {
		seen[p.WorkerIP] = struct{}{}
	}
	out := make([]string, 0, len(seen))
	for host := range seen {
		out = append(out, host)
	}
	sort.Strings(out)
	return out, nil
}

func GetAllocatedJobs(tx store.Tx, workerIP string) ([]string, error) {
	_, matches, _, _, err := loadLivePlan()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{})
	for _, m := range matches {
		if m.Host == workerIP {
			seen[m.Job] = struct{}{}
		}
	}
	pubs, err := listPublicAllocations(tx)
	if err != nil {
		return nil, err
	}
	for _, p := range pubs {
		if p.WorkerIP == workerIP {
			seen[p.Job] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for job := range seen {
		out = append(out, job)
	}
	sort.Strings(out)
	return out, nil
}

func GetActiveAllocatedJobs(tx store.Tx, workerIP string) ([]string, error) {
	_, matches, _, disable, err := loadLivePlan()
	if err != nil {
		return nil, err
	}
	out := make([]string, 0)
	for _, m := range matches {
		if m.Host != workerIP {
			continue
		}
		if pairDisabled(m.Job, m.Host, disable) {
			continue
		}
		out = append(out, m.Job)
	}
	sort.Strings(out)
	return out, nil
}

func GetAllocatedWorkers(tx store.Tx, job string) ([]string, error) {
	_, matches, _, _, err := loadLivePlan()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{})
	for _, m := range matches {
		if m.Job == job {
			seen[m.Host] = struct{}{}
		}
	}
	pubs, err := listPublicAllocations(tx)
	if err != nil {
		return nil, err
	}
	for _, p := range pubs {
		if p.Job == job {
			seen[p.WorkerIP] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for host := range seen {
		out = append(out, host)
	}
	sort.Strings(out)
	return out, nil
}

func IsAllocationDisabled(tx store.Tx, workerIP, job string) (int, error) {
	_, matches, _, disable, err := loadLivePlan()
	if err != nil {
		return -1, err
	}
	live := liveMatchSet(matches)
	if isLivePair(job, workerIP, live) {
		if pairDisabled(job, workerIP, disable) {
			return 1, nil
		}
		return 0, nil
	}
	id, err := lookupAllocID(tx, job, workerIP)
	if err != nil {
		return -1, err
	}
	if id == "" {
		return -1, missingRow(nil)
	}
	return 0, nil
}

func IsAllocationRemoved(tx store.Tx, workerIP, job string) (int, error) {
	_, matches, _, _, err := loadLivePlan()
	if err != nil {
		return -1, err
	}
	if isLivePair(job, workerIP, liveMatchSet(matches)) {
		return 0, nil
	}
	id, err := lookupAllocID(tx, job, workerIP)
	if err != nil {
		return -1, err
	}
	if id == "" {
		return -1, missingRow(nil)
	}
	return 1, nil
}

func GetActiveAllocations(tx store.Tx, job string) ([]string, error) {
	workers, matches, _, disable, err := loadLivePlan()
	if err != nil {
		return nil, err
	}
	_ = workers
	out := make([]string, 0)
	for _, m := range matches {
		if m.Job != job {
			continue
		}
		if pairDisabled(m.Job, m.Host, disable) {
			continue
		}
		out = append(out, m.Host)
	}
	return out, nil
}

func GetActiveAllocationsOrdered(tx store.Tx, job string) ([]string, error) {
	workers, matches, _, disable, err := loadLivePlan()
	if err != nil {
		return nil, err
	}
	byHost := workersByHost(workers)
	type row struct {
		host     string
		position int
	}
	rows := make([]row, 0)
	for _, m := range matches {
		if m.Job != job || pairDisabled(m.Job, m.Host, disable) {
			continue
		}
		pos := 0
		if w, ok := byHost[m.Host]; ok {
			pos = w.Position
		}
		rows = append(rows, row{host: m.Host, position: pos})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].position != rows[j].position {
			return rows[i].position < rows[j].position
		}
		return rows[i].host < rows[j].host
	})
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.host)
	}
	return out, nil
}

func JobHasActiveAllocations(tx store.Tx, job string) (bool, error) {
	active, err := GetActiveAllocations(tx, job)
	if err != nil {
		return false, err
	}
	return len(active) > 0, nil
}

func GetNonRemovedAllocations(tx store.Tx, job string) ([]string, error) {
	_, matches, _, _, err := loadLivePlan()
	if err != nil {
		return nil, err
	}
	out := make([]string, 0)
	for _, m := range matches {
		if m.Job == job {
			out = append(out, m.Host)
		}
	}
	sort.Strings(out)
	return out, nil
}

func GetNonRemovedAllocationsOrdered(tx store.Tx, job string) ([]string, error) {
	workers, matches, _, _, err := loadLivePlan()
	if err != nil {
		return nil, err
	}
	byHost := workersByHost(workers)
	type row struct {
		host     string
		position int
	}
	rows := make([]row, 0)
	for _, m := range matches {
		if m.Job != job {
			continue
		}
		pos := 0
		if w, ok := byHost[m.Host]; ok {
			pos = w.Position
		}
		rows = append(rows, row{host: m.Host, position: pos})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].position != rows[j].position {
			return rows[i].position < rows[j].position
		}
		return rows[i].host < rows[j].host
	})
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.host)
	}
	return out, nil
}

func JobHasNonRemovedAllocations(tx store.Tx, job string) (bool, error) {
	workers, err := GetNonRemovedAllocations(tx, job)
	if err != nil {
		return false, err
	}
	return len(workers) > 0, nil
}

// CountJobAllocations returns live pairs for jobName.
// When activeOnly is true, disabled.conf pairs are excluded.
func CountJobAllocations(tx store.Tx, jobName string, activeOnly bool) (int, error) {
	_, matches, _, disable, err := loadLivePlan()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, m := range matches {
		if m.Job != jobName {
			continue
		}
		if activeOnly && pairDisabled(m.Job, m.Host, disable) {
			continue
		}
		n++
	}
	return n, nil
}

// CountAllocations returns live + tombstone pairs. When activeOnly, only live pairs.
func CountAllocations(tx store.Tx, activeOnly bool) (int, error) {
	_, matches, _, _, err := loadLivePlan()
	if err != nil {
		return 0, err
	}
	if activeOnly {
		return len(matches), nil
	}
	live := liveMatchSet(matches)
	pubs, err := listPublicAllocations(tx)
	if err != nil {
		return 0, err
	}
	n := len(matches)
	for _, p := range pubs {
		if _, ok := live[pairKey(p.Job, p.WorkerIP)]; !ok {
			n++
		}
	}
	return n, nil
}

func GetAllAllocatedJobs(tx store.Tx) ([]string, error) {
	_, matches, _, _, err := loadLivePlan()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{})
	for _, m := range matches {
		seen[m.Job] = struct{}{}
	}
	pubs, err := listPublicAllocations(tx)
	if err != nil {
		return nil, err
	}
	for _, p := range pubs {
		seen[p.Job] = struct{}{}
	}
	out := make([]string, 0, len(seen))
	for job := range seen {
		out = append(out, job)
	}
	sort.Strings(out)
	return out, nil
}

func GetDeployableJobs(tx store.Tx) ([]string, error) {
	_, matches, _, _, err := loadLivePlan()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{})
	for _, m := range matches {
		seen[m.Job] = struct{}{}
	}
	out := make([]string, 0, len(seen))
	for job := range seen {
		out = append(out, job)
	}
	sort.Strings(out)
	return out, nil
}

func allocHashFields(tx store.Tx, allocID string) (pending, applied, appliedVersion string, err error) {
	pending, applied, appliedVersion, _, err = tx.GetAllocationHash(allocID)
	return pending, applied, appliedVersion, err
}

func liveJobAllocIDs(tx store.Tx, job string, includeDisabled bool) ([]struct {
	WorkerIP string
	AllocID  string
}, error) {
	_, matches, _, disable, err := loadLivePlan()
	if err != nil {
		return nil, err
	}
	out := make([]struct {
		WorkerIP string
		AllocID  string
	}, 0)
	for _, m := range matches {
		if m.Job != job {
			continue
		}
		if !includeDisabled && pairDisabled(m.Job, m.Host, disable) {
			continue
		}
		id, err := lookupAllocID(tx, m.Job, m.Host)
		if err != nil {
			return nil, err
		}
		if id == "" {
			id, err = ensureAllocID(tx, m.Job, m.Host)
			if err != nil {
				return nil, err
			}
		}
		out = append(out, struct {
			WorkerIP string
			AllocID  string
		}{WorkerIP: m.Host, AllocID: id})
	}
	return out, nil
}

func GetNewAllocations(tx store.Tx, jobName string) ([]string, error) {
	rows, err := liveJobAllocIDs(tx, jobName, false)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0)
	for _, row := range rows {
		_, applied, _, err := allocHashFields(tx, row.AllocID)
		if err != nil {
			return nil, err
		}
		if applied == "" {
			out = append(out, row.WorkerIP)
		}
	}
	return out, nil
}

func GetUpdatedNonRemovedAllocations(tx store.Tx, jobName string) ([]string, error) {
	return updatedAllocations(tx, jobName, true)
}

func GetUpdatedAllocations(tx store.Tx, jobName string) ([]string, error) {
	return updatedAllocations(tx, jobName, false)
}

func updatedAllocations(tx store.Tx, jobName string, includeDisabled bool) ([]string, error) {
	rows, err := liveJobAllocIDs(tx, jobName, includeDisabled)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0)
	for _, row := range rows {
		pending, applied, _, err := allocHashFields(tx, row.AllocID)
		if err != nil {
			return nil, err
		}
		if applied != "" && applied != pending {
			out = append(out, row.WorkerIP)
		}
	}
	return out, nil
}

func GetDeployedJobs(tx store.Tx) ([]string, error) {
	_, matches, _, _, err := loadLivePlan()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{})
	for _, m := range matches {
		id, err := lookupAllocID(tx, m.Job, m.Host)
		if err != nil {
			return nil, err
		}
		if id == "" {
			continue
		}
		_, applied, _, err := allocHashFields(tx, id)
		if err != nil {
			return nil, err
		}
		if applied != "" {
			seen[m.Job] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for job := range seen {
		out = append(out, job)
	}
	sort.Strings(out)
	return out, nil
}

func GetDeployedJobsByDeploymentSeq(tx store.Tx, deploymentSeq int) ([]string, error) {
	jobs, err := GetJobsByDeploymentSeq(tx, deploymentSeq)
	if err != nil {
		return nil, err
	}
	deployed, err := GetDeployedJobs(tx)
	if err != nil {
		return nil, err
	}
	allow := make(map[string]struct{}, len(deployed))
	for _, job := range deployed {
		allow[job] = struct{}{}
	}
	out := make([]string, 0)
	for _, job := range jobs {
		if _, ok := allow[job]; ok {
			out = append(out, job)
		}
	}
	return out, nil
}

func GetDeployedActiveAllocations(tx store.Tx, job string) ([]string, error) {
	return filterLiveByHash(tx, job, false, true)
}

func GetHealthCheckActiveAllocations(tx store.Tx, job string) ([]string, error) {
	return filterLiveByHash(tx, job, false, false)
}

func filterLiveByHash(tx store.Tx, job string, includeDisabled, excludeHealthFailed bool) ([]string, error) {
	rows, err := liveJobAllocIDs(tx, job, includeDisabled)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0)
	for _, row := range rows {
		_, applied, _, err := allocHashFields(tx, row.AllocID)
		if err != nil {
			return nil, err
		}
		if applied == "" {
			continue
		}
		if excludeHealthFailed && applied == HealthFailedAppliedHash {
			continue
		}
		out = append(out, row.WorkerIP)
	}
	return out, nil
}

func GetVersionPendingNonRemovedAllocations(tx store.Tx, job string) ([]string, error) {
	return versionPending(tx, job, true)
}

func GetVersionPendingAllocations(tx store.Tx, job string) ([]string, error) {
	return versionPending(tx, job, false)
}

func versionPending(tx store.Tx, job string, includeDisabled bool) ([]string, error) {
	target, err := TargetJobVersion(tx, job)
	if err != nil {
		return nil, err
	}
	rows, err := liveJobAllocIDs(tx, job, includeDisabled)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0)
	for _, row := range rows {
		_, _, appliedVersion, err := allocHashFields(tx, row.AllocID)
		if err != nil {
			return nil, err
		}
		if NormalizeDeployVersion(appliedVersion) != target {
			out = append(out, row.WorkerIP)
		}
	}
	return out, nil
}

func SetAllocationVersion(tx store.Tx, allocID, version string) error {
	_ = tx
	_ = allocID
	_ = NormalizeDeployVersion(version)
	return nil
}

func GetAllocationVersion(tx store.Tx, allocID string) (string, error) {
	key, err := LookupNaturalKey(tx, PublicIDKindAllocation, allocID)
	if err != nil {
		return "", err
	}
	if key == "" {
		return DefaultAllocationVersion, nil
	}
	job, _, ok := SplitAllocationKey(key)
	if !ok {
		return DefaultAllocationVersion, nil
	}
	return GetJobVersion(tx, job)
}

// RemovedAllocation is a public_id allocation that is not in the live match.
type RemovedAllocation struct {
	Job      string
	WorkerIP string
	AllocID  string
}

func ListRemovedAllocations(tx store.Tx) ([]RemovedAllocation, error) {
	_, matches, _, _, err := loadLivePlan()
	if err != nil {
		return nil, err
	}
	live := liveMatchSet(matches)
	pubs, err := listPublicAllocations(tx)
	if err != nil {
		return nil, err
	}
	out := make([]RemovedAllocation, 0)
	for _, p := range pubs {
		if _, ok := live[pairKey(p.Job, p.WorkerIP)]; ok {
			continue
		}
		out = append(out, RemovedAllocation{Job: p.Job, WorkerIP: p.WorkerIP, AllocID: p.AllocID})
	}
	return out, nil
}

func jobHasTombstoneAllocations(tx store.Tx, jobName string) (bool, error) {
	_, matches, _, _, err := loadLivePlan()
	if err != nil {
		return false, err
	}
	live := liveMatchSet(matches)
	pubs, err := listPublicAllocations(tx)
	if err != nil {
		return false, err
	}
	for _, p := range pubs {
		if p.Job != jobName {
			continue
		}
		if _, ok := live[pairKey(p.Job, p.WorkerIP)]; !ok {
			return true, nil
		}
	}
	return false, nil
}

// JobListEnabled reports the jobs-list disabled column: operator-disabled via
// disabled.conf, except teardown tombstones keep the job enabled.
func JobListEnabled(tx store.Tx, jobName string) (bool, error) {
	_, matches, _, disable, err := loadLivePlan()
	if err != nil {
		return false, err
	}
	return jobListEnabled(tx, jobName, matches, disable)
}

func jobListEnabled(tx store.Tx, jobName string, matches []workspace.AllocPair, disable workspace.DisabledAllocations) (bool, error) {
	var liveCount int
	for _, m := range matches {
		if m.Job != jobName {
			continue
		}
		liveCount++
		if !pairDisabled(m.Job, m.Host, disable) {
			return true, nil
		}
	}
	if liveCount == 0 {
		jobs, err := workspaceJobSet()
		if err != nil {
			return false, err
		}
		if _, ok := jobs[jobName]; !ok {
			return false, nil
		}
		return jobHasTombstoneAllocations(tx, jobName)
	}
	return false, nil
}

// DeploymentRow is one allocation hash row with live/tombstone flags.
type DeploymentRow struct {
	AllocID        string
	WorkerIP       string
	Job            string
	Disabled       int
	Removed        int
	PendingHash    string
	AppliedHash    string
	AppliedVersion string
	Version        string
}

func ListCatalogDeployments(tx store.Tx) ([]DeploymentRow, error) {
	_, matches, versions, disable, err := loadLivePlan()
	if err != nil {
		return nil, err
	}
	live := liveMatchSet(matches)
	recs, err := tx.ListPublicIDs(PublicIDKindAllocation)
	if err != nil {
		return nil, err
	}

	out := make([]DeploymentRow, 0)
	seen := make(map[string]struct{})
	for _, rec := range recs {
		job, host, ok := SplitAllocationKey(rec.NaturalKey)
		if !ok {
			continue
		}
		pending, applied, appliedVersion, err := allocHashFields(tx, rec.PublicID)
		if err != nil {
			return nil, err
		}
		row := DeploymentRow{
			AllocID:        rec.PublicID,
			Job:            job,
			WorkerIP:       host,
			PendingHash:    pending,
			AppliedHash:    applied,
			AppliedVersion: appliedVersion,
		}
		if isLivePair(job, host, live) {
			row.Removed = 0
			if pairDisabled(job, host, disable) {
				row.Disabled = 1
			}
		} else {
			row.Removed = 1
		}
		row.Version = NormalizeDeployVersion(versions[job])
		if row.Version == DefaultAllocationVersion && versions[job] == "" {
			if v, err := GetJobVersion(tx, job); err == nil {
				row.Version = NormalizeDeployVersion(v)
			}
		}
		out = append(out, row)
		seen[pairKey(job, host)] = struct{}{}
	}

	for _, m := range matches {
		key := pairKey(m.Job, m.Host)
		if _, ok := seen[key]; ok {
			continue
		}
		id, err := lookupAllocID(tx, m.Job, m.Host)
		if err != nil {
			return nil, err
		}
		rec := DeploymentRow{
			AllocID:  id,
			WorkerIP: m.Host,
			Job:      m.Job,
			Version:  NormalizeDeployVersion(versions[m.Job]),
		}
		if pairDisabled(m.Job, m.Host, disable) {
			rec.Disabled = 1
		}
		out = append(out, rec)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Job != out[j].Job {
			return out[i].Job < out[j].Job
		}
		return out[i].WorkerIP < out[j].WorkerIP
	})
	return out, nil
}
