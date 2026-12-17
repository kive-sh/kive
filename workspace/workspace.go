// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

// Package workspace reads job manifests and worker definitions from disk.
package workspace

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"kive/bucket"
	"kive/conf"
)

// JobVarsFileName is the optional per-job vars file under workspace/jobs/<job>/.
const JobVarsFileName = "vars.conf"

// Workspace loads on-disk workspace configuration.
type Workspace interface {
	ListWorkers() ([]Worker, error)
	ListJobNames() ([]string, error)
	LoadManifest(jobName string) (Manifest, error)
	LoadDisabled() (DisabledAllocations, error)
}

// DefaultWorkspace reads job and worker files from a workspace root.
type DefaultWorkspace struct {
	root string
}

// Open returns a workspace reader rooted at root.
func Open(root string) *DefaultWorkspace {
	return &DefaultWorkspace{root: root}
}

// Default reads the edit tree (workspace/).
func Default() *DefaultWorkspace {
	return Open(bucket.WorkspaceLocation)
}

// Live reads the last-built snapshot (data/kive). During catalog, LiveLocation
// is overridden to the edit tree so the catalog matches files about to publish.
func Live() *DefaultWorkspace {
	return Open(bucket.LiveLocation())
}

func (ws *DefaultWorkspace) rootDir() string {
	if ws != nil && ws.root != "" {
		return ws.root
	}
	return bucket.WorkspaceLocation
}

// Root is the directory this reader loads (workspace/ or data/kive).
func (ws *DefaultWorkspace) Root() string {
	return ws.rootDir()
}

// JobDir is jobs/<jobName> under this reader.
func (ws *DefaultWorkspace) JobDir(jobName string) string {
	return path.Join(ws.rootDir(), "jobs", jobName)
}

func (ws *DefaultWorkspace) ListWorkers() ([]Worker, error) {
	return ws.GetWorkers()
}

func (ws *DefaultWorkspace) GetWorkers() ([]Worker, error) {
	rawWorkers, err := readWorkerRecords(path.Join(ws.rootDir(), WorkersConfName))
	if err != nil {
		return nil, err
	}

	workers := make([]Worker, 0, len(rawWorkers))
	seenHosts := make(map[string]struct{}, len(rawWorkers))
	for idx, raw := range rawWorkers {
		host := strings.TrimSpace(raw.Host)
		if host == "" {
			return nil, fmt.Errorf("%w: host attribute can't be empty", bucket.ErrInvalidWorkersConf)
		}
		if _, dup := seenHosts[host]; dup {
			return nil, fmt.Errorf("%w: duplicate host %q", bucket.ErrInvalidWorkersConf, host)
		}
		seenHosts[host] = struct{}{}
		position := idx
		if raw.Position != nil {
			position = *raw.Position
		}
		w := NewWorker(host, raw.Labels, raw.Memory, raw.CPU, raw.Tags, position)
		if hn := strings.TrimSpace(raw.Hostname); hn != "" {
			w.Hostname = hn
		}
		workers = append(workers, w)
	}
	return workers, nil
}

func (ws *DefaultWorkspace) ListJobNames() ([]string, error) {
	return ws.GetJobs()
}

func (ws *DefaultWorkspace) GetJobs() ([]string, error) {
	jobsRoot := path.Join(ws.rootDir(), "jobs")
	entries, err := os.ReadDir(jobsRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("%w: %w", bucket.ErrUnexpectedError, err)
	}

	jobs := make([]string, 0, len(entries))
	for _, entry := range entries {
		info, err := dirEntryInfo(entry)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", bucket.ErrUnexpectedError, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			display := path.Join("jobs", entry.Name())
			if filepath.Clean(ws.rootDir()) == filepath.Clean(bucket.WorkspaceLocation) {
				display = path.Join("workspace", display)
			}
			return nil, fmt.Errorf("symlink not allowed: %s", display)
		}
		if !info.IsDir() {
			continue
		}
		jobName := entry.Name()
		if err := ValidateJobName(jobName); err != nil {
			return nil, err
		}
		jobs = append(jobs, jobName)
	}
	return jobs, nil
}

func (ws *DefaultWorkspace) LoadManifest(jobName string) (Manifest, error) {
	return ws.GetJobManifest(jobName)
}

func (ws *DefaultWorkspace) GetJobManifest(jobName string) (Manifest, error) {
	jobDir := path.Join(ws.rootDir(), "jobs", jobName)
	data, err := LoadJobConfBytesAt(jobDir, jobName)
	if err != nil {
		return Manifest{}, err
	}
	manifest, err := ParseJobConf(path.Join(jobDir, JobConfName), data)
	if err != nil {
		return Manifest{}, fmt.Errorf("%w: job %s\n%w", bucket.ErrInvalidManifest, jobName, err)
	}
	if err := ws.resolveDemandJobs(&manifest, jobName); err != nil {
		return Manifest{}, err
	}
	if err := ws.resolveUpgradeAfter(&manifest, jobName); err != nil {
		return Manifest{}, err
	}
	if err := ValidateMemorySecretDelivery(jobDir, jobName, manifest); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

func (ws *DefaultWorkspace) LoadDisabled() (DisabledAllocations, error) {
	return ws.GetDisabled()
}

func (ws *DefaultWorkspace) GetDisabled() (DisabledAllocations, error) {
	confPath := path.Join(ws.rootDir(), DisabledConfName)
	data, err := conf.ReadBytes(confPath)
	if err != nil {
		if os.IsNotExist(err) {
			return DisabledAllocations{}, nil
		}
		return DisabledAllocations{}, err
	}
	return ParseDisabledConf(confPath, data)
}
