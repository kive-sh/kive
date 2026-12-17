// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"net/url"
	"strings"
)

const alertObserveHealthSlug = "health"

func resolveAlertObserveJob(labels map[string]string) string {
	if labels == nil {
		return ""
	}
	for _, key := range []string{"source_job", "kive_job", "job"} {
		if v := strings.TrimSpace(labels[key]); v != "" {
			return v
		}
	}
	return ""
}

func dashboardHubEligible(kind string) bool {
	k := strings.ToLower(strings.TrimSpace(kind))
	return k != "detail" && k != "lib"
}

func jobHasHealthDashboard(entries []dashboardPluginEntry, job string) bool {
	for _, e := range entries {
		if e.Job != job {
			continue
		}
		if strings.TrimSpace(e.Slug) != alertObserveHealthSlug {
			continue
		}
		if dashboardHubEligible(e.Kind) {
			return true
		}
	}
	return false
}

func observeLogsHashPath(bucketID, job string) string {
	bucketID = strings.TrimSpace(bucketID)
	job = strings.TrimSpace(job)
	if bucketID == "" || job == "" {
		return ""
	}
	q := url.Values{}
	q.Set("job", job)
	q.Set("preset", "errors")
	q.Set("range", "1h")
	return "#/buckets/" + url.PathEscape(bucketID) + "/observe/logs?" + q.Encode()
}

func observeHealthDashboardHashPath(bucketID, job string) string {
	bucketID = strings.TrimSpace(bucketID)
	job = strings.TrimSpace(job)
	if bucketID == "" || job == "" {
		return ""
	}
	return "#/buckets/" + url.PathEscape(bucketID) +
		"/observe/dashboards/" + url.PathEscape(job) +
		"/" + url.PathEscape(alertObserveHealthSlug)
}

func alertObserveLinkSuffix(bucketID, job string, entries []dashboardPluginEntry) string {
	logsPath := observeLogsHashPath(bucketID, job)
	if logsPath == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("Logs: ")
	b.WriteString(logsPath)
	b.WriteByte('\n')
	b.WriteString("Dashboard: ")
	if jobHasHealthDashboard(entries, job) {
		b.WriteString(observeHealthDashboardHashPath(bucketID, job))
	} else {
		b.WriteString("health dashboard is missing")
	}
	return b.String()
}

func appendAlertObserveDescription(desc, suffix string) string {
	suffix = strings.TrimSpace(suffix)
	if suffix == "" {
		return desc
	}
	desc = strings.TrimRight(desc, "\n")
	if strings.TrimSpace(desc) == "" {
		return suffix
	}
	return desc + "\n\n" + suffix
}

// enrichAlertObserveAnnotations appends Observe logs/dashboard lines to description
// when a job can be resolved from labels. summary is left unchanged.
func enrichAlertObserveAnnotations(bucketID string, entries []dashboardPluginEntry, state *alertSampleState) {
	if state == nil {
		return
	}
	job := resolveAlertObserveJob(state.Labels)
	if job == "" {
		return
	}
	suffix := alertObserveLinkSuffix(bucketID, job, entries)
	if suffix == "" {
		return
	}
	if state.Annotations == nil {
		state.Annotations = map[string]string{}
	}
	state.Annotations["description"] = appendAlertObserveDescription(state.Annotations["description"], suffix)
}

func enrichAlertSampleForArchive(bucketID string, entries []dashboardPluginEntry, state alertSampleState) alertSampleState {
	enrichAlertObserveAnnotations(bucketID, entries, &state)
	return state
}