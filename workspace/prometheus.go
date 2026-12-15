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
)

const (
	prometheusConfigFile    = "prometheus.yml"
	prometheusConfigTplFile = "prometheus.yml.tpl"
)

// prometheusServerConfigFileNames are accepted workspace/job_files names for the prometheus server config.
func prometheusServerConfigFileNames() []string {
	return []string{
		prometheusConfigFile,
		prometheusConfigFile + JobTemplateExt,
		prometheusConfigTplFile,
		prometheusConfigTplFile + JobTemplateExt,
	}
}

// JobHasPrometheusServerConfigFile reports whether the job defines prometheus.yml in any template form.
func JobHasPrometheusServerConfigFile(jobName string) bool {
	jobDir := JobFilePath(jobName)
	for _, name := range prometheusServerConfigFileNames() {
		if fileExists(path.Join(jobDir, name)) {
			return true
		}
	}
	return false
}

// ValidatePrometheusServerFiles ensures a job does not define conflicting prometheus config sources.
func ValidatePrometheusServerFiles(jobName string) error {
	var present []string
	for _, name := range prometheusServerConfigFileNames() {
		rel := path.Join(jobName, name)
		if fileExists(JobFilePath(rel)) {
			present = append(present, rel)
		}
	}
	if len(present) > 1 {
		return fmt.Errorf(
			"%w: job %s has conflicting template sources for %s: %s",
			bucket.ErrInvalidJob, jobName, prometheusConfigFile, strings.Join(present, ", "),
		)
	}
	return nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
