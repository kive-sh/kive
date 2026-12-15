// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package build

import (
	"fmt"
	"math"
	"path"
	"sort"
	"strconv"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/hooks"
	"kive/jobsign"
	"kive/schedule"
	"kive/store"
	"kive/utils"
	"kive/workspace"
)

// JobSignatureAudit describes the provenance accepted for one built job.
type JobSignatureAudit struct {
	Job    string
	Status string
	Signer string
	Digest string
}

// BuildJobsOptions controls optional job build reporting.
type BuildJobsOptions struct {
	Audits *[]JobSignatureAudit
}

func rejectReservedJobPath(jobName, filePath string) error {
	if workspace.IsReservedJobRuntimePath(jobName, filePath) {
		return fmt.Errorf("%w: job %s, %s is reserved for runtime use on workers", bucket.ErrInvalidJob, jobName, path.Base(filePath))
	}
	if path.Base(filePath) == "quadlet.mk" && path.Dir(filePath) == jobName {
		return fmt.Errorf("%w: job %s, quadlet.mk is reserved for the quadlet runtime", bucket.ErrInvalidJob, jobName)
	}
	return nil
}

// BuildJobsWithOptions builds jobs from one immutable snapshot per job.
func BuildJobsWithOptions(tx store.Tx, jobWorkspace *workspace.DefaultWorkspace, options BuildJobsOptions) ([]string, error) {
	workspaceJobNames, err := jobWorkspace.GetJobs()
	if err != nil {
		return nil, err
	}
	workspaceJobNames = sortedJobNames(workspaceJobNames)

	snapshots := make(map[string]jobsign.Snapshot, len(workspaceJobNames))
	signatures := make(map[string]jobsign.Verification, len(workspaceJobNames))
	manifests := make(map[string]workspace.Manifest, len(workspaceJobNames))
	var trustBundle []byte
	var trustErr error
	trustLoaded := false
	for _, jobName := range workspaceJobNames {
		snapshot, err := jobsign.CaptureAt(jobName, jobWorkspace.JobDir(jobName))
		if err != nil {
			return nil, err
		}
		snapshots[jobName] = snapshot
		filePaths := make([]string, 0, len(snapshot.Files))
		for _, file := range snapshot.Files {
			if !file.IsDir {
				filePaths = append(filePaths, file.Path)
			}
			if err := rejectReservedPath(jobName, file.Path); err != nil {
				return nil, err
			}
		}
		_, signaturePresent := snapshot.Signature()
		if !signaturePresent {
			signatures[jobName] = jobsign.Verification{Status: "unsigned"}
		} else {
			if !trustLoaded {
				trustLoaded = true
				conf, err := bucket.GetKiveConf()
				if err != nil {
					return nil, err
				}
				trustBundle, trustErr = bucket.LoadJobSignerTrustBundle(conf)
			}
			if trustErr != nil {
				signatures[jobName] = jobsign.Verification{Status: "invalid"}
			} else {
				verification, err := jobsign.Verify(snapshot, trustBundle)
				if err != nil {
					signatures[jobName] = jobsign.Verification{Status: "invalid"}
				} else {
					signatures[jobName] = verification
				}
			}
		}
		if err := workspace.CheckTemplatePathConflicts(jobName, filePaths); err != nil {
			return nil, err
		}
		if err := workspace.ValidateRequiredJobFilePaths(jobName, filePaths); err != nil {
			return nil, err
		}
		fixed, err := snapshot.ManifestFixedName()
		if err != nil {
			return nil, fmt.Errorf("%w: job %s\n%w", bucket.ErrInvalidManifest, jobName, err)
		}
		if err := workspace.ValidateJobFixedName(jobName, fixed); err != nil {
			return nil, err
		}
		manifestBytes, err := snapshotManifestBytes(snapshot)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", bucket.ErrInvalidManifest, err)
		}
		manifest, err := workspace.ParseJobConf(jobName+"/"+workspace.JobConfName, manifestBytes)
		if err != nil {
			return nil, fmt.Errorf("%w: job %s\n%w", bucket.ErrInvalidManifest, jobName, err)
		}
		if err := workspace.ValidateConnect(jobName, manifest, filePaths); err != nil {
			return nil, err
		}
		manifests[jobName] = manifest
	}
	if err := validateHostRootRequirements(jobWorkspace, manifests); err != nil {
		return nil, err
	}
	if err := workspace.ValidateConnectSecretOwners(manifests, jobWorkspace.MergedJobSettings); err != nil {
		return nil, err
	}

	portAllocator, err := buildPortAllocator(tx, workspaceJobNames, manifests)
	if err != nil {
		return nil, err
	}

	defaultTimezone, err := bucket.TimezoneFromConfig()
	if err != nil {
		return nil, err
	}

	bucketID, err := data.GetBucketID(tx)
	if err != nil {
		return nil, err
	}

	for _, jobName := range workspaceJobNames {
		jobID, err := data.EnsurePublicID(tx, data.PublicIDKindJob, jobName, data.JobPublicIDSeed(bucketID, jobName))
		if err != nil {
			return nil, err
		}

		if err := tx.DeleteJobCerts(jobID); err != nil {
			return nil, err
		}

		manifest := manifests[jobName]

		minCPUMHz, err := utils.ParseCPUMHz(manifest.MinCPU())
		if err != nil {
			return nil, fmt.Errorf("%w: job %s %w", bucket.ErrInvalidManifest, jobName, err)
		}
		maxCPUMHz, err := utils.ParseCPUMHz(manifest.MaxCPU())
		if err != nil {
			return nil, fmt.Errorf("%w: job %s %w", bucket.ErrInvalidManifest, jobName, err)
		}

		if minCPUMHz != 0 && maxCPUMHz == 0 {
			maxCPUMHz = minCPUMHz
		}
		if minCPUMHz > maxCPUMHz {
			return nil, fmt.Errorf("%w: job %s minCPUMhz > maxCPUMhz", bucket.ErrInvalidManifest, jobName)
		}

		minMemoryMB, err := utils.ParseMemoryMB(manifest.MinMemory())
		if err != nil {
			return nil, fmt.Errorf("%w: job %s %w", bucket.ErrInvalidManifest, jobName, err)
		}
		maxMemoryMB, err := utils.ParseMemoryMB(manifest.MaxMemory())
		if err != nil {
			return nil, fmt.Errorf("%w: job %s %w", bucket.ErrInvalidManifest, jobName, err)
		}
		if minMemoryMB != 0 && maxMemoryMB == 0 {
			maxMemoryMB = minMemoryMB
		}
		if minMemoryMB > maxMemoryMB {
			return nil, fmt.Errorf("%w: job %s minMemoryMb > maxMemoryMb", bucket.ErrInvalidManifest, jobName)
		}

		bucketJobsConfigFile, jobConfig, err := loadJobBucketConfig(jobName)
		if err != nil {
			return nil, err
		}

		if _, ok := jobConfig["memory"]; ok {
			requestedMemoryMB, err := utils.ParseMemoryMB(jobConfig["memory"])
			if err != nil {
				return nil, err
			}

			if minMemoryMB == 0 && maxMemoryMB == 0 {
				minMemoryMB = requestedMemoryMB
				maxMemoryMB = requestedMemoryMB
			}

			if requestedMemoryMB > maxMemoryMB {
				return nil, fmt.Errorf("%w: %s, job %s max_memory_mb %.2f mb, requested %.2f mb", bucket.ErrUnsupportedResourceConfiguration, bucketJobsConfigFile, jobName, maxMemoryMB, requestedMemoryMB)
			}
			if requestedMemoryMB < minMemoryMB {
				return nil, fmt.Errorf("%w: %s, job %s min_memory_mb %.2f mb, requested %.2f mb", bucket.ErrUnsupportedResourceConfiguration, bucketJobsConfigFile, jobName, minMemoryMB, requestedMemoryMB)
			}
		}

		if _, ok := jobConfig["cpu"]; ok {
			requestedCPUMHz, err := utils.ParseCPUMHz(jobConfig["cpu"])
			if err != nil {
				return nil, err
			}

			if minCPUMHz == 0 && maxCPUMHz == 0 {
				minCPUMHz = requestedCPUMHz
				maxCPUMHz = requestedCPUMHz
			}

			if requestedCPUMHz > maxCPUMHz {
				return nil, fmt.Errorf("%w: %s, job %s max_cpu_mhz %.2f mhz, requested %.2f mhz", bucket.ErrUnsupportedResourceConfiguration, bucketJobsConfigFile, jobName, maxCPUMHz, requestedCPUMHz)
			}
			if requestedCPUMHz < minCPUMHz {
				return nil, fmt.Errorf("%w: %s, job %s min_cpu_mhz %.2f mhz, requested %.2f mhz", bucket.ErrUnsupportedResourceConfiguration, bucketJobsConfigFile, jobName, minCPUMHz, requestedCPUMHz)
			}
		}

		memorySource := "manifest"
		if _, ok := jobConfig["memory"]; ok {
			memorySource = bucketJobsConfigFile
		}

		cpuSource := "manifest"
		if _, ok := jobConfig["cpu"]; ok {
			cpuSource = bucketJobsConfigFile
		}

		if err := workspace.ValidateHealthCheck(jobName, manifest); err != nil {
			return nil, err
		}
		if err := workspace.ValidateRestartPolicy(jobName, manifest); err != nil {
			return nil, err
		}
		if err := validateRestartGlobs(jobName, manifest); err != nil {
			return nil, err
		}
		if err := workspace.ValidateMinAllocationsManifest(jobName, manifest); err != nil {
			return nil, err
		}
		healthCheckJSON := ""
		if manifest.HealthCheck != nil {
			manifest.HealthCheck.Normalize()
			if manifest.HealthCheck.HasAnyProbes() {
				encoded, err := jsonMarshal(manifest.HealthCheck)
				if err != nil {
					return nil, fmt.Errorf("%w: job %s health_check: %w", bucket.ErrInvalidManifest, jobName, err)
				}
				healthCheckJSON = string(encoded)
			}
		}

		signature := signatures[jobName]
		if _, err := normalizeRestartPolicy(manifest.RestartPolicy); err != nil {
			return nil, fmt.Errorf("%w: job %s %w", bucket.ErrInvalidManifest, jobName, err)
		}
		if _, err := encodeRestartGlobs(manifest.RestartGlobs); err != nil {
			return nil, fmt.Errorf("%w: job %s %w", bucket.ErrInvalidManifest, jobName, err)
		}
		if _, err := encodeReloadGlobs(manifest.ReloadGlobs); err != nil {
			return nil, fmt.Errorf("%w: job %s %w", bucket.ErrInvalidManifest, jobName, err)
		}
		_ = healthCheckJSON
		_ = memorySource
		_ = cpuSource
		_ = signature

		if err := syncPorts(tx, jobID, jobName, manifest.Resources.Ports, portAllocator); err != nil {
			return nil, err
		}

		for _, hook := range manifest.ListedHooks() {
			if !strings.HasPrefix(hook.Name, "hook_") {
				return nil, fmt.Errorf("%w: invalid hook name, name: %s, excepted prefix : %s", bucket.ErrInvalidHookConfiguration, hook.Name, "hook_")
			}
			if len(hook.ExecutedOn) == 0 {
				return nil, fmt.Errorf("%w: job %s, hook %s missing executed_on", bucket.ErrInvalidHookConfiguration, jobName, hook.Name)
			}
			invalidExecutedOnEvents := utils.Difference(hook.ExecutedOn, []string{
				"post_build", "liveness", "readiness", "cli", "pre_deploy", "post_deploy", "job_control",
				"after_allocation_started", "after_allocation_stopped", "after_allocation_restarted",
			})
			if len(invalidExecutedOnEvents) > 0 {
				return nil, fmt.Errorf("%w: job %s, hook %s invalid executed_on %v", bucket.ErrInvalidHookConfiguration, jobName, hook.Name, invalidExecutedOnEvents)
			}
			if hook.Schedule != nil {
				schedule.ApplyDefaultTimezone(hook.Schedule, defaultTimezone)
				if err := schedule.Normalize(hook.Schedule, "schedule"); err != nil {
					return nil, fmt.Errorf("%w: job %s, hook %s: %v", bucket.ErrInvalidHookConfiguration, jobName, hook.Name, err)
				}
				hasCLI := false
				for _, ev := range hook.ExecutedOn {
					if ev == "cli" {
						hasCLI = true
						break
					}
				}
				if !hasCLI {
					return nil, fmt.Errorf("%w: job %s, hook %s schedule requires executed_on(\"cli\")", bucket.ErrInvalidHookConfiguration, jobName, hook.Name)
				}
			}
			if hook.Demands.Job == jobName {
				return nil, fmt.Errorf("%w: job %s, hook %s invalid configuration, self referencing", bucket.ErrInvalidHookConfiguration, jobName, hook.Name)
			}
			if err := workspace.ValidateHookDemand(jobName, hook.Name, hook); err != nil {
				return nil, err
			}
			hooksDir := path.Join(jobWorkspace.JobDir(jobName), "_hooks")
			if _, _, err := hooks.ResolveHookScript(hooksDir, hook.Name); err != nil {
				return nil, fmt.Errorf("job %s hook %s: %w", jobName, hook.Name, err)
			}

			if hook.Schedule != nil {
				if _, err := jsonMarshal(hook.Schedule); err != nil {
					return nil, err
				}
			}
			for range hook.ExecutedOn {
				if _, err := jsonMarshal(hook.Demands.Config); err != nil {
					return nil, err
				}
			}
		}

		for _, file := range snapshots[jobName].Files {
			if err := rejectReservedPath(jobName, file.Path); err != nil {
				return nil, err
			}
		}

		// hash update manifest's cert config (+ external PEM content)
		pendingHash, err := certsBuildHash(jobName, manifest.Certs)
		if err != nil {
			return nil, err
		}

		err = data.UpdateHash(tx, "build_certs", jobName, pendingHash)
		if err != nil {
			return nil, err
		}

		for name, config := range manifest.Certs {
			subject, err := jsonMarshal(config.Subject)
			if err != nil {
				return nil, err
			}
			pkcs8 := 0
			if config.PKCS8 {
				pkcs8 = 1
			}
			one := 0
			if config.One {
				one = 1
			}
			external := 0
			if config.External {
				external = 1
			}
			if err := tx.InsertCert(store.CertRow{
				JobID:    jobID,
				Name:     name,
				PKCS8:    pkcs8,
				One:      one,
				Subject:  string(subject),
				External: external,
			}); err != nil {
				return nil, err
			}
		}
	}

	storedJobs, err := data.ListPublicIDs(tx, data.PublicIDKindJob)
	if err != nil {
		return nil, err
	}
	liveJobs := make(map[string]struct{}, len(workspaceJobNames))
	for _, name := range workspaceJobNames {
		liveJobs[name] = struct{}{}
	}

	removedJobs := make([]string, 0)
	for _, rec := range storedJobs {
		if _, ok := liveJobs[rec.NaturalKey]; ok {
			continue
		}
		removedJobs = append(removedJobs, rec.NaturalKey)
		if err := tx.DeleteJobPorts(rec.PublicID); err != nil {
			return nil, err
		}
		if err := tx.DeleteJobCerts(rec.PublicID); err != nil {
			return nil, err
		}
		if err := tx.DeleteBuildHash("build_certs", rec.NaturalKey); err != nil {
			return nil, err
		}
	}
	if options.Audits != nil {
		for _, jobName := range workspaceJobNames {
			signature := signatures[jobName]
			*options.Audits = append(*options.Audits, JobSignatureAudit{
				Job: jobName, Status: signature.Status, Signer: signature.Signer, Digest: signature.Digest,
			})
		}
	}
	return removedJobs, nil
}

// formatResourceQuantity stores memory/CPU as whole MB/MHz for KV and templates
// that call int(get ...). Fractional inputs (e.g. "1.4 gb" → 1433.6) are rounded.
func formatResourceQuantity(v float64) string {
	return strconv.FormatInt(int64(math.Round(v)), 10)
}

// certsBuildHash hashes the certs manifest plus content of external PEM files
// so edits to jobs/<job>/certs/<name>.{crt,key} invalidate build_certs.
func certsBuildHash(jobName string, certs map[string]workspace.ManifestCert) (string, error) {
	certData, err := jsonMarshal(certs)
	if err != nil {
		return "", err
	}
	material := append([]byte(nil), certData...)

	names := make([]string, 0, len(certs))
	for name, cfg := range certs {
		if cfg.External {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		crtPath, keyPath := workspace.ExternalCertPaths(jobName, name)
		crtHash, err := utils.HashFile(crtPath)
		if err != nil {
			return "", fmt.Errorf("%w: job %s external cert %s: %w", bucket.ErrInvalidJob, jobName, name+".crt", err)
		}
		keyHash, err := utils.HashFile(keyPath)
		if err != nil {
			return "", fmt.Errorf("%w: job %s external cert %s: %w", bucket.ErrInvalidJob, jobName, name+".key", err)
		}
		material = append(material, []byte(name+"\x00"+crtHash+"\x00"+keyHash+"\x00")...)
	}
	return utils.HashBytes(material)
}
