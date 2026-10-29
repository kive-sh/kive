// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package promconfig

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/kv"
	"kive/store"
	"kive/utils"
	"kive/workspace"
)

var (
	scrapeDeployGetJobManifestPorts = data.GetJobManifestPorts
	scrapeDeployGetPortMapInt       = data.GetPortMapInt
	scrapeDeployGetActiveAllocs     = data.GetActiveAllocations
	scrapeDeployListWorkspaceJobs   = ListWorkspaceJobNames
	scrapeDeployRequireStore        = kv.RequireStore
	workspaceLiveLoadManifest       = func(jobName string) (workspace.Manifest, error) {
		return workspace.Live().LoadManifest(jobName)
	}
)

// RenderScrapeConfigsYAML expands kive:port placeholders using live allocations and ports,
// then returns an indented YAML fragment for prometheus job templates.
// jobsFilter limits output to named kive jobs; nil or empty means all scrape jobs.
// Uses the build KV catalog when loaded; otherwise reads scrape.yaml from the workspace.
func RenderScrapeConfigsYAML(tx store.Tx, jobsFilter []string) (string, error) {
	yamlFragment, err := renderScrapeConfigsFromKV(tx, jobsFilter)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(yamlFragment) != "" {
		return yamlFragment, nil
	}
	return renderScrapeConfigsFromWorkspace(tx, jobsFilter)
}

func renderScrapeConfigsFromKV(tx store.Tx, jobsFilter []string) (string, error) {
	store, err := scrapeDeployRequireStore()
	if err != nil {
		if errors.Is(err, kv.ErrStoreNotInitialized) {
			return "", nil
		}
		return "", err
	}

	jobsValue, err := store.Get(KVNamespace, "scrape_jobs", 0)
	if err != nil || strings.TrimSpace(jobsValue.Value) == "" {
		return "", nil
	}

	scrapeJobs := strings.Split(jobsValue.Value, ",")
	if len(jobsFilter) > 0 {
		scrapeJobs = utils.Intersection(scrapeJobs, jobsFilter)
	}

	allExpanded := make([]map[string]interface{}, 0)
	for _, jobName := range scrapeJobs {
		jobName = strings.TrimSpace(jobName)
		if jobName == "" {
			continue
		}

		perJobValue, err := store.Get(KVNamespace, "scrape/"+jobName, 0)
		if err != nil {
			return "", err
		}

		var configs []map[string]interface{}
		if err := json.Unmarshal([]byte(perJobValue.Value), &configs); err != nil {
			return "", err
		}

		expanded, err := expandScrapeConfigsForJob(tx, jobName, configs)
		if err != nil {
			if errors.Is(err, ErrNoActiveScrapeTargets) {
				continue
			}
			return "", err
		}
		allExpanded = append(allExpanded, expanded...)
	}

	return ScrapeConfigsYAML(allExpanded)
}

func renderScrapeConfigsFromWorkspace(tx store.Tx, jobsFilter []string) (string, error) {
	jobNames, err := scrapeDeployListWorkspaceJobs()
	if err != nil {
		return "", err
	}

	filter := make(map[string]struct{}, len(jobsFilter))
	for _, job := range jobsFilter {
		filter[job] = struct{}{}
	}

	allExpanded := make([]map[string]interface{}, 0)
	for _, jobName := range jobNames {
		if len(filter) > 0 {
			if _, ok := filter[jobName]; !ok {
				continue
			}
		}
		configs, err := workspaceJobScrapeConfigs(tx, jobName)
		if err != nil {
			return "", err
		}
		if len(configs) == 0 {
			continue
		}
		expanded, err := expandScrapeConfigsForJob(tx, jobName, configs)
		if err != nil {
			if errors.Is(err, ErrNoActiveScrapeTargets) {
				continue
			}
			return "", err
		}
		allExpanded = append(allExpanded, expanded...)
	}

	return ScrapeConfigsYAML(allExpanded)
}

func workspaceJobScrapeConfigs(tx store.Tx, jobName string) ([]map[string]interface{}, error) {
	if HasScrapeWorkspaceFile(jobName) {
		scrapeData, err := ReadScrapeFileContent(tx, jobName)
		if err != nil {
			return nil, err
		}
		configs, err := ParseScrapeFile(scrapeData)
		if err != nil {
			return nil, fmt.Errorf("job %s: %w", jobName, err)
		}
		return configs, nil
	}

	manifest, err := workspaceLiveLoadManifest(jobName)
	if err != nil {
		if isNotFoundErr(err) || errors.Is(err, bucket.ErrInvalidManifest) || errors.Is(err, bucket.ErrInvalidJob) {
			return nil, nil
		}
		return nil, err
	}
	if manifest.Scrape != nil {
		return ManifestScrapeConfigs(jobName, manifest.Scrape, manifest.Resources.Ports)
	}
	return DefaultScrapeConfigs(manifest.Resources.Ports), nil
}

func expandScrapeConfigsForJob(tx store.Tx, jobName string, configs []map[string]interface{}) ([]map[string]interface{}, error) {
	ports, err := jobManifestPorts(tx, jobName)
	if err != nil {
		return nil, err
	}
	portNumbers, err := scrapeDeployGetPortMapInt(tx, jobName)
	if err != nil {
		return nil, err
	}
	activeWorkers, err := scrapeDeployGetActiveAllocs(tx, jobName)
	if err != nil {
		return nil, err
	}
	return ExpandScrapeConfigs(jobName, configs, ports, portNumbers, activeWorkers)
}

func jobManifestPorts(tx store.Tx, jobName string) (workspace.ManifestPorts, error) {
	ports, err := scrapeDeployGetJobManifestPorts(tx, jobName)
	if err == nil {
		return ports, nil
	}
	if !isNotFoundErr(err) {
		return nil, err
	}
	manifest, err := workspaceLiveLoadManifest(jobName)
	if err != nil {
		return nil, err
	}
	if manifest.Resources.Ports == nil {
		return workspace.ManifestPorts{}, nil
	}
	return manifest.Resources.Ports, nil
}

func isNotFoundErr(err error) bool {
	return errors.Is(err, bucket.ErrNotFound) || errors.Is(err, sql.ErrNoRows)
}
