// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"fmt"
	"os"
	"path"
	"strings"

	"kive/bucket"
	"kive/conf"
)

// resolveDemandJobs fills Demands.Job from job_setting using this workspace's
// vars.conf and bucket.jobs file. The bucket job block wins on conflict.
// A missing or blank value uses JobDefault. With no default, a blank value
// leaves the hook with no upstream. The resolved name is what deploy
// order, version checks, and upstream KV reads use.
func (ws *DefaultWorkspace) resolveDemandJobs(manifest *Manifest, jobName string) error {
	if manifest == nil || len(manifest.Hooks) == 0 {
		return nil
	}
	needsSettings := false
	for _, hook := range manifest.Hooks {
		if hook.Demands.JobSetting != "" {
			needsSettings = true
			break
		}
	}
	if !needsSettings {
		return nil
	}
	settings, err := ws.mergedJobSettings(jobName)
	if err != nil {
		return err
	}
	for name, hook := range manifest.Hooks {
		key := strings.TrimSpace(hook.Demands.JobSetting)
		if key == "" {
			continue
		}
		value := strings.TrimSpace(settings[key])
		if value == "" {
			value = strings.TrimSpace(hook.Demands.JobDefault)
		}
		if value == "" {
			hook.Demands.Job = ""
			manifest.Hooks[name] = hook
			continue
		}
		if err := ValidateJobName(value); err != nil {
			return fmt.Errorf("%w: job %s hook %s demands.job_setting %q: %v",
				bucket.ErrInvalidHookDemand, jobName, name, key, err)
		}
		hook.Demands.Job = value
		manifest.Hooks[name] = hook
	}
	return nil
}

// MergedJobSettings returns the job's vars.conf settings overlaid by its
// bucket.jobs block, the same values build publishes to vars/bucket/job/<job>.
func (ws *DefaultWorkspace) MergedJobSettings(jobName string) (map[string]string, error) {
	return ws.mergedJobSettings(jobName)
}

func (ws *DefaultWorkspace) mergedJobSettings(jobName string) (map[string]string, error) {
	merged := map[string]string{}
	varsPath := path.Join(ws.rootDir(), "jobs", jobName, JobVarsFileName)
	raw, err := conf.ReadBytes(varsPath)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("%w: read %s: %w", bucket.ErrUnexpectedError, varsPath, err)
		}
	} else {
		vars, parseErr := bucket.ParseVarsConf(varsPath, raw)
		if parseErr != nil {
			return nil, fmt.Errorf("%w: %v", bucket.ErrInvalidJobVars, parseErr)
		}
		for key, value := range vars {
			merged[key] = value
		}
	}

	fileName, err := jobsConfigFileName()
	if err != nil {
		return nil, err
	}
	jobsPath := path.Join(ws.rootDir(), fileName)
	jobsRaw, err := conf.ReadBytes(jobsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return merged, nil
		}
		return nil, fmt.Errorf("%w: read %s: %w", bucket.ErrUnexpectedError, jobsPath, err)
	}
	parsed, err := bucket.ParseBucketJobsConf(jobsPath, jobsRaw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", bucket.ErrInvalidBucketConf, err)
	}
	for key, value := range parsed[jobName] {
		merged[key] = value
	}
	return merged, nil
}

// sanitizeJobsProfile is bucket.SanitizeJobsProfile. Tests replace it to cover
// the error return: LoadBucketSettings already rejects a bad jobs_profile, so
// this second check does not fail on values the loader returns.
var sanitizeJobsProfile = bucket.SanitizeJobsProfile

func jobsConfigFileName() (string, error) {
	settings, err := bucket.LoadBucketSettings()
	if err != nil {
		return "", err
	}
	profile := strings.TrimSpace(settings.JobsProfile)
	if profile == "" {
		return "bucket.jobs.conf", nil
	}
	profile, err = sanitizeJobsProfile(profile)
	if err != nil {
		return "", err
	}
	return bucket.JobsProfileFileName(profile), nil
}
