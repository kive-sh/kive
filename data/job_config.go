// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"kive/bucket"
	"kive/conf"
	"kive/workspace"
)

// sanitizeJobsProfile checks jobs_profile. LoadBucketSettings already rejects
// unsafe profiles, so this error return is only reachable when the seam fails.
var sanitizeJobsProfile = bucket.SanitizeJobsProfile

func loadJobBucketConfig(jobName string) (configFileName string, settings map[string]string, err error) {
	allJobSettings := make(map[string]map[string]string)

	bucketSettings, err := bucket.LoadBucketSettings()
	if err != nil {
		return "", nil, err
	}

	configFileName = "bucket.jobs.conf"
	profile := strings.TrimSpace(bucketSettings.JobsProfile)
	if profile != "" {
		profile, err = sanitizeJobsProfile(profile)
		if err != nil {
			return "", nil, err
		}
		configFileName = bucket.JobsProfileFileName(profile)
	}
	configFilePath := path.Join(bucket.LiveLocation(), configFileName)
	wsAbs, err := absPath(bucket.LiveLocation())
	if err != nil {
		return "", nil, fmt.Errorf("%w: %w", bucket.ErrUnexpectedError, err)
	}
	cfgAbs, err := absPath(configFilePath)
	if err != nil {
		return "", nil, fmt.Errorf("%w: %w", bucket.ErrUnexpectedError, err)
	}
	rel, err := filepath.Rel(wsAbs, cfgAbs)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", nil, fmt.Errorf("%w: job config path escapes data/kive", bucket.ErrInvalidBucketConf)
	}

	if _, err := os.Stat(configFilePath); err == nil {
		configFileData, err := conf.ReadBytes(configFilePath)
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

// JobSetting is a merged job setting. vars.conf is the base and the active
// bucket.jobs file wins on conflict. This matches build validation.
func JobSetting(jobName, key string) (string, error) {
	varsConf, err := LoadWorkspaceJobVars(jobName)
	if err != nil {
		return "", err
	}
	_, bucketJobs, err := loadJobBucketConfig(jobName)
	if err != nil {
		return "", err
	}
	return MergeJobBucketSettings(varsConf, bucketJobs)[key], nil
}

// JobRole returns the job's role. Empty means the job has no role.
func JobRole(jobName string) (string, error) {
	role, err := JobSetting(jobName, "role")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(role), nil
}

// ActiveJobHooks keeps hooks that apply to the job's current role.
// Role is read only when at least one hook declares roles.
func ActiveJobHooks(jobName string, hooks []workspace.Hook) ([]workspace.Hook, error) {
	role := ""
	for _, hook := range hooks {
		if len(hook.Roles) == 0 {
			continue
		}
		var err error
		role, err = JobRole(jobName)
		if err != nil {
			return nil, err
		}
		break
	}
	out := make([]workspace.Hook, 0, len(hooks))
	for _, hook := range hooks {
		if hook.ActiveFor(role) {
			out = append(out, hook)
		}
	}
	return out, nil
}

// LoadWorkspaceJobVars reads jobs/<job>/vars.conf when present.
func LoadWorkspaceJobVars(jobName string) (map[string]string, error) {
	varsPath := path.Join(bucket.LiveLocation(), "jobs", jobName, workspace.JobVarsFileName)
	raw, err := conf.ReadBytes(varsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: read %s: %w", bucket.ErrUnexpectedError, varsPath, err)
	}
	vars, err := bucket.ParseVarsConf(varsPath, raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", bucket.ErrInvalidJobVars, err)
	}
	return vars, nil
}

// MergeJobBucketSettings combines vars.conf with the active bucket.jobs file.
// The bucket.jobs file wins on conflict.
func MergeJobBucketSettings(varsConf, bucketJobs map[string]string) map[string]string {
	merged := make(map[string]string, len(varsConf)+len(bucketJobs))
	for key, value := range varsConf {
		merged[key] = value
	}
	for key, value := range bucketJobs {
		merged[key] = value
	}
	return merged
}
