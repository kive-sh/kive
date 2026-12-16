// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package promconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"sort"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/kv"
	"kive/store"
	"kive/workspace"
)

var (
	catalogListJobNames = func(jobWorkspace workspace.Workspace) ([]string, error) {
		return jobWorkspace.ListJobNames()
	}
	catalogMarshalJSON          = json.Marshal
	catalogGetActiveAllocations = data.GetActiveAllocations
	catalogGetPrometheusKVKeys  = func(store *kv.Store) ([]string, error) {
		return store.GetKeys(KVNamespace)
	}
	catalogDeletePrometheusKVKey = func(store *kv.Store, key string) error {
		return store.Delete(KVNamespace, key)
	}
	catalogReadAlertFile  = os.ReadFile
	jobScrapeLoadManifest = func(jobWorkspace workspace.Workspace, jobName string) (workspace.Manifest, error) {
		return jobWorkspace.LoadManifest(jobName)
	}
	catalogListRunbookSlugs    = ListRunbookSlugs
	catalogListAlertFiles      = ListAlertFiles
	catalogNewJobTemplateVars  = data.NewJobTemplateVars
	catalogValidateAlertFile   = ValidateAlertFile
	catalogAlertNamesFromFile  = AlertNamesFromFile
	catalogValidateScrapeFiles = ValidateScrapeFiles
)

// BuildCatalog validates _prometheus/ content and aggregates scrape configs into KV.
func BuildCatalog(tx store.Tx, jobWorkspace workspace.Workspace) error {
	jobNames, err := catalogListJobNames(jobWorkspace)
	if err != nil {
		return err
	}
	sort.Strings(jobNames)

	for _, jobName := range jobNames {
		if err := ValidateDashboardPages(jobName); err != nil {
			return err
		}
	}

	if !hasPrometheusServerJob(jobNames) {
		return syncPrometheusKV(map[string]string{
			"scrape_configs":     "[]",
			"scrape_jobs":        "",
			"scrape_jobs_length": "0",
		})
	}

	allUnexpanded := make([]map[string]interface{}, 0)
	scrapeJobs := make([]string, 0)
	prometheusJobNames := make(map[string]string)
	alertNames := make(map[string]string)

	kvValues := make(map[string]string)

	for _, jobName := range jobNames {
		if err := workspace.ValidatePrometheusServerFiles(jobName); err != nil {
			return err
		}
		if err := catalogValidateScrapeFiles(jobName); err != nil {
			return err
		}

		runbookSlugs, err := catalogListRunbookSlugs(jobName)
		if err != nil {
			return err
		}

		alertPaths, err := catalogListAlertFiles(jobName)
		if err != nil {
			return err
		}
		vars, err := catalogNewJobTemplateVars(tx, jobName)
		if err != nil {
			return err
		}
		for _, rel := range alertPaths {
			filePath := path.Join(jobName, "_prometheus", rel)
			content, err := catalogReadAlertFile(workspace.LiveJobFilePath(filePath))
			if err != nil {
				return err
			}
			_, contentStr, _ := workspace.MaterializeJobTemplate(filePath, string(content), vars)
			content = []byte(contentStr)
			if err := catalogValidateAlertFile(jobName, rel, content, runbookSlugs); err != nil {
				return err
			}
			names, err := catalogAlertNamesFromFile(content)
			if err != nil {
				return fmt.Errorf("job %s: %w", jobName, err)
			}
			for _, alertName := range names {
				if owner, exists := alertNames[alertName]; exists {
					return fmt.Errorf("%w: duplicate alert name %q (jobs %s and %s)",
						bucket.ErrInvalidJob, alertName, owner, jobName)
				}
				alertNames[alertName] = jobName
			}
		}

		if err := catalogValidateScrapeFiles(jobName); err != nil {
			return err
		}

		configs, err := jobScrapeConfigs(tx, jobWorkspace, jobName)
		if err != nil {
			return err
		}
		if len(configs) == 0 {
			continue
		}

		for _, cfg := range configs {
			jobLabel, _ := cfg["job_name"].(string)
			resolved := ResolveScrapeJobName(jobName, jobLabel)
			if owner, exists := prometheusJobNames[resolved]; exists {
				return fmt.Errorf("%w: duplicate prometheus job_name %q (jobs %s and %s)",
					bucket.ErrInvalidJob, resolved, owner, jobName)
			}
			prometheusJobNames[resolved] = jobName
		}

		syncJobScrapeNameKV(jobName, configs)

		perJobJSON, err := catalogMarshalJSON(configs)
		if err != nil {
			return err
		}
		kvValues[fmt.Sprintf("scrape/%s", jobName)] = string(perJobJSON)

		activeWorkers, err := catalogGetActiveAllocations(tx, jobName)
		if err != nil {
			return err
		}
		if ScrapeConfigsRequireActiveAllocations(configs) && len(activeWorkers) == 0 {
			continue
		}

		scrapeJobs = append(scrapeJobs, jobName)
		allUnexpanded = append(allUnexpanded, configs...)
	}

	scrapeConfigsJSON, err := catalogMarshalJSON(allUnexpanded)
	if err != nil {
		return err
	}

	kvValues["scrape_configs"] = string(scrapeConfigsJSON)
	kvValues["scrape_jobs"] = strings.Join(scrapeJobs, ",")
	kvValues["scrape_jobs_length"] = fmt.Sprintf("%d", len(scrapeJobs))

	return syncPrometheusKV(kvValues)
}

func jobScrapeConfigs(tx store.Tx, jobWorkspace workspace.Workspace, jobName string) ([]map[string]interface{}, error) {
	scrapeData, err := ReadScrapeFileContent(tx, jobName)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		manifest, loadErr := jobScrapeLoadManifest(jobWorkspace, jobName)
		if loadErr != nil {
			if errors.Is(loadErr, bucket.ErrInvalidManifest) && strings.Contains(loadErr.Error(), "not found") {
				return nil, nil
			}
			return nil, loadErr
		}
		if manifest.Scrape != nil {
			return ManifestScrapeConfigs(jobName, manifest.Scrape, manifest.Resources.Ports)
		}
		return DefaultScrapeConfigs(manifest.Resources.Ports), nil
	}

	manifest, err := jobScrapeLoadManifest(jobWorkspace, jobName)
	if err != nil {
		return nil, err
	}
	configs, err := ParseScrapeFile(scrapeData)
	if err != nil {
		return nil, fmt.Errorf("job %s: %w", jobName, err)
	}
	if err := ValidateScrapeConfigs(jobName, configs); err != nil {
		return nil, err
	}
	if err := ValidateScrapePortReferences(jobName, configs, manifest.Resources.Ports); err != nil {
		return nil, err
	}
	return configs, nil
}

func syncJobScrapeNameKV(jobName string, configs []map[string]interface{}) {
	if len(configs) == 0 {
		return
	}
	raw, _ := configs[0]["job_name"].(string)
	kv.GetStore().Put(
		fmt.Sprintf("kive/job/%s", jobName),
		"job_name",
		ResolveScrapeJobName(jobName, raw),
		0,
	)
}

func syncPrometheusKV(keyValues map[string]string) error {
	store := kv.GetStore()
	presentKeys := make([]string, 0, len(keyValues))
	for key, value := range keyValues {
		store.Put(KVNamespace, key, value, 0)
		presentKeys = append(presentKeys, key)
	}

	existingKeys, err := catalogGetPrometheusKVKeys(store)
	if err != nil {
		return err
	}

	stale := difference(existingKeys, presentKeys)
	for _, key := range stale {
		if err := catalogDeletePrometheusKVKey(store, key); err != nil {
			return err
		}
	}
	return nil
}

func difference(existing, present []string) []string {
	keep := make(map[string]struct{}, len(present))
	for _, key := range present {
		keep[key] = struct{}{}
	}
	out := make([]string, 0)
	for _, key := range existing {
		if _, ok := keep[key]; !ok {
			out = append(out, key)
		}
	}
	return out
}

func hasPrometheusServerJob(jobNames []string) bool {
	for _, jobName := range jobNames {
		if workspace.JobHasPrometheusServerConfigFile(jobName) {
			return true
		}
	}
	return false
}
