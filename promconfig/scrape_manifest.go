// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package promconfig

import (
	"errors"
	"fmt"
	"strings"

	"kive/kv"
	"kive/workspace"
)

var manifestScrapeSettingGet = func(jobName, key string) (string, error) {
	store, err := kv.RequireStore()
	if err != nil {
		return "", err
	}
	entry, err := manifestScrapeKVGet(store, "vars/bucket/job/"+jobName, key)
	if err != nil {
		if errors.Is(err, kv.ErrNotFound) {
			return "", nil
		}
		return "", err
	}
	return entry.Value, nil
}

var manifestScrapeKVGet = func(store *kv.Store, ns, key string) (kv.Entry, error) {
	return store.Get(ns, key, 0)
}

// ManifestScrapeConfigs builds unexpanded scrape items from a scrape block.
// A setting that does not match drops that target. A required setting that
// does not match fails.
func ManifestScrapeConfigs(jobName string, scrape *workspace.Scrape, ports workspace.ManifestPorts) ([]map[string]interface{}, error) {
	if scrape == nil {
		return nil, nil
	}
	return manifestScrapeConfigs(jobName, scrape, ports, func(key string) (string, error) {
		return manifestScrapeSettingGet(jobName, key)
	})
}

func manifestScrapeConfigs(jobName string, scrape *workspace.Scrape, ports workspace.ManifestPorts, get func(string) (string, error)) ([]map[string]interface{}, error) {
	if scrape.Require != nil {
		value, err := get(scrape.Require.Setting)
		if err != nil {
			return nil, err
		}
		if !scrape.Require.Matches(value) {
			return nil, fmt.Errorf("scrape: %s=%q is not one of %s", scrape.Require.Setting, value, strings.Join(scrape.Require.Values, ", "))
		}
	}
	var configs []map[string]interface{}
	for _, target := range scrape.Targets {
		if target.When != nil {
			value, err := get(target.When.Setting)
			if err != nil {
				return nil, err
			}
			if !target.When.Matches(value) {
				continue
			}
		}
		port := workspace.Transpile(target.Port, workspace.JobTemplateVars{JobName: jobName})
		if _, ok := ports[port]; !ok {
			return nil, fmt.Errorf("scrape %s port %q is not in resources.ports", target.Name, port)
		}
		jobLabel := JobPlaceholder
		if target.JobSuffix != "" {
			jobLabel = jobName + "_" + target.JobSuffix
		} else if target.Job != "" {
			jobLabel = target.Job
		}
		labels := map[string]interface{}{"kive_job": JobPlaceholder}
		for _, label := range target.Labels {
			labels[label.Key] = label.Value
		}
		cfg := map[string]interface{}{
			"job_name":     jobLabel,
			"metrics_path": target.Path,
			"scheme":       target.Scheme,
			"static_configs": []interface{}{
				map[string]interface{}{
					"targets": []interface{}{PortPlaceholderPrefix + port},
					"labels":  labels,
				},
			},
		}
		if target.Timeout != "" {
			cfg["scrape_timeout"] = target.Timeout
		}
		if target.SampleLimit != 0 {
			cfg["sample_limit"] = target.SampleLimit
		}
		if target.BodySizeLimit != "" {
			cfg["body_size_limit"] = target.BodySizeLimit
		}
		if target.CAFile != "" {
			cfg["tls_config"] = map[string]interface{}{"ca_file": target.CAFile}
		}
		if relabel := metricRelabel(target); len(relabel) > 0 {
			cfg["metric_relabel_configs"] = relabel
		}
		configs = append(configs, cfg)
	}
	return configs, nil
}

func metricRelabel(target workspace.ScrapeTarget) []interface{} {
	if target.RenameFrom != "" {
		return []interface{}{map[string]interface{}{
			"source_labels": []interface{}{"__name__"},
			"regex":         target.RenameFrom + "(.+)",
			"target_label":  "__name__",
			"replacement":   target.RenameTo + "${1}",
		}}
	}
	if target.Prefix == "" && len(target.Keep) == 0 {
		return nil
	}
	var rules []interface{}
	rules = append(rules, skipName("up"))
	seen := map[string]bool{"up": true}
	for _, keep := range target.Keep {
		if seen[keep] {
			continue
		}
		seen[keep] = true
		rules = append(rules, skipName(keep+".+"))
	}
	if target.Prefix != "" && !seen[target.Prefix] {
		rules = append(rules, skipName(target.Prefix+".+"))
	}
	prefix := target.Prefix
	if prefix == "" {
		prefix = target.Keep[0]
	}
	rules = append(rules, map[string]interface{}{
		"source_labels": []interface{}{"__name__", "__tmp_skip_prefix"},
		"regex":         "(.+);",
		"target_label":  "__name__",
		"replacement":   prefix + "${1}",
	})
	rules = append(rules, map[string]interface{}{
		"regex":  "__tmp_skip_prefix",
		"action": "labeldrop",
	})
	return rules
}

func skipName(regex string) map[string]interface{} {
	return map[string]interface{}{
		"source_labels": []interface{}{"__name__"},
		"regex":         regex,
		"target_label":  "__tmp_skip_prefix",
		"replacement":   "1",
	}
}
