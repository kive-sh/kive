// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"syscall"

	"kive/bucket"
	"kive/buildinfo"
	"kive/store"
	"kive/workspace"
)

// NewJobTemplateVars returns .bt substitution vars for jobName from the catalog.
func NewJobTemplateVars(tx store.Tx, jobName string) (workspace.JobTemplateVars, error) {
	bucketID, err := GetBucketID(tx)
	if err != nil {
		return workspace.JobTemplateVars{}, err
	}
	jobID, err := GetJobID(tx, jobName)
	if err != nil {
		return workspace.JobTemplateVars{}, err
	}
	return workspace.JobTemplateVars{
		JobName:     jobName,
		BucketID:    bucketID,
		JobID:       jobID,
		KiveGitHash: buildinfo.Hash(),
	}, nil
}

func GetJobs(tx store.Tx) ([]string, error) {
	_ = tx
	names, err := workspace.Live().GetJobs()
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	return names, nil
}

// GetJobID returns the public job id, minting it when the job still exists in the workspace.
func GetJobID(tx store.Tx, jobName string) (string, error) {
	jobs, err := workspaceJobSet()
	if err != nil {
		return "", err
	}
	if _, ok := jobs[jobName]; ok {
		bucketID, err := GetBucketID(tx)
		if err != nil {
			return "", err
		}
		return EnsurePublicID(tx, PublicIDKindJob, jobName, JobPublicIDSeed(bucketID, jobName))
	}
	id, err := LookupPublicID(tx, PublicIDKindJob, jobName)
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", missingRow(nil)
	}
	return id, nil
}

func GetJobMemoryLimits(tx store.Tx, job string) (string, string, error) {
	res, err := loadJobResources(tx, job)
	if err != nil {
		return "", "", err
	}
	return res.minMemory, res.maxMemory, nil
}

func GetJobMemory(tx store.Tx, job string) (string, error) {
	res, err := loadJobResources(tx, job)
	if err != nil {
		return "", err
	}
	return res.currentMemory, nil
}

func GetJobCPULimits(tx store.Tx, job string) (string, string, error) {
	res, err := loadJobResources(tx, job)
	if err != nil {
		return "", "", err
	}
	return res.minCPU, res.maxCPU, nil
}

func GetJobCPU(tx store.Tx, job string) (string, error) {
	res, err := loadJobResources(tx, job)
	if err != nil {
		return "", err
	}
	return res.currentCPU, nil
}

func GetJobVersion(tx store.Tx, job string) (string, error) {
	_ = tx
	jobs, err := workspaceJobSet()
	if err != nil {
		return "", err
	}
	if _, ok := jobs[job]; !ok {
		return DefaultAllocationVersion, nil
	}
	manifest, err := jobManifest(job)
	if err != nil {
		return "", err
	}
	return NormalizeDeployVersion(manifest.JobVersion()), nil
}

func GetJobSelectors(tx store.Tx, jobName string) ([]string, error) {
	_ = tx
	manifest, err := jobManifest(jobName)
	if err != nil {
		return nil, err
	}
	return workspace.PlacementSelectors(jobName, manifest), nil
}

// CopyHookModule copies _hooks/<name>/ (hook.wasm and source) for health-fast staging.
// Without <name>/hook.wasm it copies the shared _hooks/hook.wasm alone.
func CopyHookModule(tx store.Tx, jobName, commandName, outputPath string) error {
	vars, err := NewJobTemplateVars(tx, jobName)
	if err != nil {
		return err
	}
	moduleDir := path.Join(workspace.JobHooksDir(jobName), commandName)
	ok, err := isRegularHookModule(path.Join(moduleDir, "hook.wasm"))
	if err != nil {
		return err
	}
	if !ok {
		shared, err := isRegularHookModule(path.Join(workspace.JobHooksDir(jobName), "hook.wasm"))
		if err != nil {
			return err
		}
		if !shared {
			return fmt.Errorf("%w: job %s command %s module not found", bucket.ErrHookFileNotFound, jobName, commandName)
		}
		return writeMaterializedJobFile(path.Join(jobName, workspace.JobHooksDirName, "hook.wasm"), vars, outputPath, 0o644)
	}
	relRoot := path.Join(jobName, workspace.JobHooksDirName, commandName)
	copied, err := copyHookModuleDir(moduleDir, relRoot, vars, outputPath)
	if err != nil {
		return err
	}
	if copied == 0 {
		return fmt.Errorf("%w: job %s command %s module not found", bucket.ErrHookFileNotFound, jobName, commandName)
	}
	return nil
}

func isRegularHookModule(p string) (bool, error) {
	info, err := os.Stat(p)
	if err != nil {
		if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) {
			return false, nil
		}
		return false, bucket.UnexpectedError(err)
	}
	return info.Mode().IsRegular(), nil
}

func copyHookModuleDir(dir, relPrefix string, vars workspace.JobTemplateVars, outputPath string) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, bucket.UnexpectedError(err)
	}
	copied := 0
	for _, entry := range entries {
		rel := path.Join(relPrefix, entry.Name())
		full := path.Join(dir, entry.Name())
		if entry.IsDir() {
			n, err := copyHookModuleDir(full, rel, vars, outputPath)
			if err != nil {
				return copied, err
			}
			copied += n
			continue
		}
		info, infoErr := entryInfo(entry)
		if infoErr != nil {
			return copied, bucket.UnexpectedError(infoErr)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := writeMaterializedJobFile(rel, vars, outputPath, 0o644); err != nil {
			return copied, err
		}
		copied++
	}
	return copied, nil
}

func writeMaterializedJobFile(rel string, vars workspace.JobTemplateVars, outputPath string, mode os.FileMode) error {
	raw, err := os.ReadFile(workspace.LiveJobFilePath(rel))
	if err != nil {
		return bucket.UnexpectedError(err)
	}
	filePath, content, _ := workspace.MaterializeJobTemplate(rel, string(raw), vars)
	dest := path.Join(outputPath, filePath)
	if err := os.MkdirAll(path.Dir(dest), 0o755); err != nil {
		return bucket.DatabaseError(err)
	}
	if err := os.WriteFile(dest, []byte(content), mode); err != nil {
		return bucket.DatabaseError(err)
	}
	return nil
}

func CopyJobFiles(tx store.Tx, jobName, outputPath string) error {
	if _, err := os.Stat(workspace.LiveJobFilePath(jobName)); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return bucket.UnexpectedError(err)
	}
	vars, err := NewJobTemplateVars(tx, jobName)
	if err != nil {
		return err
	}
	return workspace.WalkJobFiles(jobName, func(rel string, d fs.DirEntry, walkErr error) error {
		return materializeWalkedJobFile(jobName, rel, d, walkErr, vars, outputPath)
	})
}

func materializeWalkedJobFile(jobName, rel string, d fs.DirEntry, walkErr error, vars workspace.JobTemplateVars, outputPath string) error {
	if walkErr != nil {
		return walkErr
	}
	if d.IsDir() {
		if rel == jobName+"/_prometheus" || strings.HasSuffix(rel, "/_prometheus") || isPrometheusWorkspacePath(rel) {
			return fs.SkipDir
		}
		if err := os.MkdirAll(path.Join(outputPath, rel), os.ModePerm); err != nil {
			return bucket.DatabaseError(err)
		}
		return nil
	}
	if isPrometheusWorkspacePath(rel) {
		return nil
	}
	info, infoErr := entryInfo(d)
	if infoErr != nil {
		return bucket.UnexpectedError(infoErr)
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	return writeMaterializedJobFile(rel, vars, outputPath, os.ModePerm)
}

func GetHooks(tx store.Tx, job, event string) ([]string, error) {
	_ = tx
	jobs, err := workspaceJobSet()
	if err != nil {
		return nil, err
	}
	if _, ok := jobs[job]; !ok {
		// Job removed from workspace: reconcile still stops tombstones, but
		// there is no job.conf or _hooks/ left to run.
		return nil, nil
	}
	manifest, err := jobManifest(job)
	if err != nil {
		return nil, err
	}
	hooks, err := ActiveJobHooks(job, manifest.ListedHooks())
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, hook := range hooks {
		for _, executedOn := range hook.ExecutedOn {
			if executedOn != event {
				continue
			}
			if _, ok := seen[hook.Name]; ok {
				continue
			}
			seen[hook.Name] = struct{}{}
			out = append(out, hook.Name)
		}
	}
	sort.Strings(out)
	return out, nil
}

// jobHooks is GetHooks. Tests replace it so the second hook lookup in
// JobHasHealthConfig can fail after the first lookup succeeded.
var jobHooks = GetHooks

func JobHasPostDeployCommands(tx store.Tx, job string) (bool, error) {
	commands, err := GetHooks(tx, job, "post_deploy")
	if err != nil {
		return false, err
	}
	return len(commands) > 0, nil
}

func GetJobsWithHook(tx store.Tx, commandName, event string) ([]string, error) {
	names, err := GetJobs(tx)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0)
	for _, jobName := range names {
		hooks, err := GetHooks(tx, jobName, event)
		if err != nil {
			return nil, err
		}
		for _, name := range hooks {
			if name == commandName {
				out = append(out, jobName)
				break
			}
		}
	}
	return out, nil
}

func JobInCatalog(tx store.Tx, job string) (bool, error) {
	_ = tx
	jobs, err := workspaceJobSet()
	if err != nil {
		return false, err
	}
	_, ok := jobs[job]
	return ok, nil
}

func GetMaxConcurrentRestarts(tx store.Tx, job string) (int, error) {
	_ = tx
	manifest, err := jobManifest(job)
	if err != nil {
		return 0, err
	}
	return workspace.GetMaxConcurrentRestarts(manifest), nil
}

func GetMaxConcurrentStarts(tx store.Tx, job string) (int, error) {
	_ = tx
	manifest, err := jobManifest(job)
	if err != nil {
		return 0, err
	}
	return workspace.GetMaxConcurrentStarts(manifest), nil
}

func GetMaxConcurrentStops(tx store.Tx, job string) (int, error) {
	_ = tx
	manifest, err := jobManifest(job)
	if err != nil {
		return 0, err
	}
	return workspace.GetMaxConcurrentStops(manifest), nil
}

func GetRestartPolicy(tx store.Tx, job string) (string, error) {
	_ = tx
	manifest, err := jobManifest(job)
	if err != nil {
		return "", err
	}
	return workspace.NormalizeRestartPolicy(manifest.RestartPolicy)
}

func GetRestartGlobs(tx store.Tx, job string) ([]string, error) {
	_ = tx
	manifest, err := jobManifest(job)
	if err != nil {
		return nil, err
	}
	return append([]string(nil), manifest.RestartGlobs...), nil
}

func GetReloadGlobs(tx store.Tx, job string) ([]string, error) {
	_ = tx
	manifest, err := jobManifest(job)
	if err != nil {
		return nil, err
	}
	return append([]string(nil), manifest.ReloadGlobs...), nil
}

func GetJobsByDeploymentSeq(tx store.Tx, deploymentSeq int) ([]string, error) {
	metas, err := loadJobDeployMeta(tx)
	if err != nil {
		return nil, err
	}
	deployable, err := GetDeployableJobs(tx)
	if err != nil {
		return nil, err
	}
	allow := make(map[string]struct{}, len(deployable))
	for _, name := range deployable {
		allow[name] = struct{}{}
	}
	out := make([]string, 0)
	for _, meta := range metas {
		if meta.Seq != deploymentSeq {
			continue
		}
		if _, ok := allow[meta.Name]; !ok {
			continue
		}
		out = append(out, meta.Name)
	}
	return out, nil
}

type DeployableJob struct {
	Name            string
	DeploymentOrder int
	DeploymentSeq   int
}

func AssignDeploymentOrders(tx store.Tx) error {
	_ = tx
	return nil
}

func GetDeployableJobsInOrder(tx store.Tx) ([]DeployableJob, error) {
	metas, err := loadJobDeployMeta(tx)
	if err != nil {
		return nil, err
	}
	deployable, err := GetDeployableJobs(tx)
	if err != nil {
		return nil, err
	}
	allow := make(map[string]struct{}, len(deployable))
	for _, name := range deployable {
		allow[name] = struct{}{}
	}
	out := make([]DeployableJob, 0)
	for _, meta := range metas {
		if _, ok := allow[meta.Name]; !ok {
			continue
		}
		out = append(out, DeployableJob{
			Name:            meta.Name,
			DeploymentOrder: meta.Order,
			DeploymentSeq:   meta.Seq,
		})
	}
	return out, nil
}

func isPrometheusWorkspacePath(filePath string) bool {
	return strings.Contains(filePath, "/_prometheus/")
}
