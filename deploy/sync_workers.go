// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"kive/bucket"
	"kive/utils"
	"kive/worker"
	"kive/workspace"
)

func syncWorkerFiles(ctx context.Context, rt *bucket.Runtime, bucketID, workerIP string, jobs []string, applyRules bool) error {
	mkdirPaths := []string{bucket.WorkerBucketPath(bucketID)}
	for _, job := range jobs {
		mkdirPaths = append(mkdirPaths, path.Join(bucket.WorkerJobPath(bucketID, job), "certs"))
	}
	mkdirCmd := "mkdir -p " + strings.Join(mkdirPaths, " ")
	if err := runWorkerCommand(
		ctx,
		rt,
		workerIP,
		bucket.CommandContext{
			Job:    strings.Join(jobs, ","),
			Phase:  "rsync",
			Action: "mkdir",
			Cmd:    mkdirCmd,
		},
		[]string{mkdirCmd},
		nil,
	); err != nil {
		return err
	}
	if _, err := writeRsyncFilter(workerIP, jobs, applyRules); err != nil {
		return err
	}
	if err := injected(normalizeStagedCertModes(bucket.GetTempWorkerPath(workerIP), jobs)); err != nil {
		return err
	}
	if err := runRsync(ctx, rt, bucketID, workerIP, jobs); err != nil {
		return err
	}
	if err := runRsyncCerts(ctx, rt, bucketID, workerIP, jobs); err != nil {
		return err
	}
	return applySyncedFileRules(ctx, rt, bucketID, workerIP, jobs)
}

// RestoreMemorySecrets rewrites encrypted memory secrets on a worker. A reboot
// keeps the blobs; the Quadlet unit decrypts them on the next start.
func RestoreMemorySecrets(ctx context.Context, rt *bucket.Runtime, bucketID, workerIP, job string) error {
	return applySyncedFileRules(ctx, rt, bucketID, workerIP, []string{job})
}

func applySyncedFileRules(ctx context.Context, rt *bucket.Runtime, bucketID, workerIP string, jobs []string) error {
	var script []string
	var logged []string
	for _, job := range jobs {
		staged := path.Join(bucket.GetTempWorkerPath(workerIP), "jobs", job)
		if _, err := os.Stat(staged); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		manifest, err := workspace.Default().GetJobManifest(job)
		if err != nil {
			if errors.Is(err, bucket.ErrInvalidJob) && strings.Contains(err.Error(), "job.conf not found") {
				continue
			}
			return err
		}
		if mem := memoryFileRules(manifest.Files); len(mem) > 0 {
			files, err := resolveSecretFiles(job, mem, readKV, readSecret)
			if err = injected(err); err != nil {
				return err
			}
			cmd, err := memorySecretCommand(bucketID, job, files)
			if err = injected(err); err != nil {
				return err
			}
			if cmd != "" {
				script = append(script, cmd)
				logged = append(logged, memorySecretLog)
			}
		}
		cmds, err := applyJobFileRules(bucketID, job, manifest.Files)
		if err = injected(err); err != nil {
			return err
		}
		script = append(script, cmds...)
		logged = append(logged, cmds...)
	}
	if len(script) == 0 {
		return nil
	}
	return runWorkerCommand(ctx, rt, workerIP, bucket.CommandContext{
		Job:    strings.Join(jobs, ","),
		Phase:  "rsync",
		Action: "files",
		Cmd:    strings.Join(logged, " && "),
	}, script, nil)
}

func normalizeStagedCertModes(workerDir string, jobs []string) error {
	for _, job := range jobs {
		certsDir := path.Join(workerDir, "jobs", job, "certs")
		info, err := os.Stat(certsDir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("stat staged certs for job %s: %w", job, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("staged certs path for job %s is not a directory", job)
		}

		if err := filepath.WalkDir(certsDir, func(filePath string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if !entry.Type().IsRegular() {
				return nil
			}

			var mode os.FileMode
			switch filepath.Ext(filePath) {
			case ".crt":
				mode = 0o644
			case ".key", ".pem":
				mode = 0o600
			default:
				return nil
			}
			return os.Chmod(filePath, mode)
		}); err != nil {
			return fmt.Errorf("normalize staged cert modes for job %s: %w", job, err)
		}
	}
	return nil
}

func syncWorkers(ctx context.Context, rt *bucket.Runtime, bucketID string, workers []string, jobs []string, applyRules bool) error {
	workers = utils.Unique(workers)
	if err := worker.EnsureSSHStateDir(); err != nil {
		return err
	}
	limit, err := maxConcurrentSyncs()
	if err = injected(err); err != nil {
		return err
	}
	err = runParallelWorkers(ctx, workers, limit, func(ip string) error {
		if err := syncWorkerFiles(ctx, rt, bucketID, ip, jobs, applyRules); err != nil {
			return fmt.Errorf("worker %s: %w", ip, err)
		}
		return nil
	})
	if err != nil {
		if ctx.Err() != nil {
			return cancelSyncResult(ctx, err)
		}
		return fmt.Errorf("rsync failed:\n%s", err.Error())
	}
	return nil
}

func buildRsyncFilterLines(jobs []string, applyRules bool) []string {
	lines := append([]string{}, workspace.JobRuntimeDirRsyncProtectFilterLines()...)
	lines = append(lines, "P jobs/*/certs/\n")
	// worker.json is uploaded only on the final metadata rsync after a clean run.
	lines = append(lines, "- worker.json\n")
	if applyRules {
		for _, job := range jobs {
			lines = append(lines, fmt.Sprintf("+ jobs/%s/\n", job))
		}
		lines = append(lines, "- jobs/*\n")
	}
	lines = append(lines, "- jobs/**/*.tpl\n")
	return lines
}

func buildMetadataRsyncFilterLines(includeWorkerJSON bool) []string {
	lines := make([]string, 0, 6)
	if includeWorkerJSON {
		lines = append(lines, "+ worker.json\n")
	}
	lines = append(lines,
		"+ jobs.json\n",
		"+ bin/\n",
		"+ bin/**\n",
		"- *\n",
	)
	return lines
}

func writeRsyncFilter(workerIP string, jobs []string, applyRules bool) (string, error) {
	lines := buildRsyncFilterLines(jobs, applyRules)

	mergePath := path.Join(bucket.TempLocation, "workers", workerIP+".rsync")
	if err := os.MkdirAll(path.Dir(mergePath), 0o755); err != nil {
		return "", bucket.UnexpectedError(err)
	}
	if err := os.WriteFile(mergePath, []byte(strings.Join(lines, "")), 0o644); err != nil {
		return "", err
	}
	return mergePath, nil
}

func writeMetadataRsyncFilter(workerIP string, includeWorkerJSON bool) (string, error) {
	mergePath := path.Join(bucket.TempLocation, "workers", workerIP+".metadata.rsync")
	if err := os.MkdirAll(path.Dir(mergePath), 0o755); err != nil {
		return "", bucket.UnexpectedError(err)
	}
	if err := os.WriteFile(mergePath, []byte(strings.Join(buildMetadataRsyncFilterLines(includeWorkerJSON), "")), 0o644); err != nil {
		return "", err
	}
	return mergePath, nil
}

func syncWorkerMetadata(ctx context.Context, rt *bucket.Runtime, bucketID, workerIP string) error {
	mkdirCmd := fmt.Sprintf("mkdir -p %s", bucket.WorkerBucketPath(bucketID))
	if err := runWorkerCommand(
		ctx,
		rt,
		workerIP,
		bucket.CommandContext{
			Phase:  "rsync",
			Action: "mkdir",
			Cmd:    mkdirCmd,
		},
		[]string{mkdirCmd},
		nil,
	); err != nil {
		return err
	}
	return runRsyncMetadata(ctx, rt, bucketID, workerIP)
}

func syncWorkersMetadata(ctx context.Context, rt *bucket.Runtime, bucketID string, workers []string, includeWorkerJSON bool) error {
	workers = utils.Unique(workers)

	filterFiles := make([]string, 0, len(workers))
	defer func() {
		for _, file := range filterFiles {
			_ = os.Remove(file)
		}
	}()

	if err := worker.EnsureSSHStateDir(); err != nil {
		return err
	}

	for _, workerIP := range workers {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		mergePath, err := writeMetadataRsyncFilter(workerIP, includeWorkerJSON)
		if err = injected(err); err != nil {
			return err
		}
		filterFiles = append(filterFiles, mergePath)
	}

	limit, err := maxConcurrentSyncs()
	if err != nil {
		return err
	}
	err = runParallelWorkers(ctx, workers, limit, func(ip string) error {
		if err := injected(syncWorkerMetadata(ctx, rt, bucketID, ip)); err != nil {
			return fmt.Errorf("worker %s: %w", ip, err)
		}
		return nil
	})
	if err = injected(err); err != nil {
		if ctx.Err() != nil {
			return cancelSyncResult(ctx, err)
		}
		return fmt.Errorf("metadata rsync failed:\n%s", err.Error())
	}
	return nil
}

// cancelSyncResult keeps worker failures that runParallelWorkers already
// joined with the context error.
func cancelSyncResult(ctx context.Context, err error) error {
	if utils.IsContextErr(err) {
		return err
	}
	return ctx.Err()
}

// kiveConfForSync reads deploy sync parallelism. A parsed kive.conf rejects
// max_concurrent_syncs below 1, so tests replace this to take that branch.
var kiveConfForSync = bucket.GetKiveConf

// CapToMaxConcurrentSyncs clamps a per-job batch size to kive.conf
// max_concurrent_syncs, the bucket-wide limit on parallel worker SSH.
func CapToMaxConcurrentSyncs(n int) (int, error) {
	hardCap, err := maxConcurrentSyncs()
	if err != nil {
		return 0, err
	}
	if n < 1 {
		n = 1
	}
	if n > hardCap {
		n = hardCap
	}
	return n, nil
}

func maxConcurrentSyncs() (int, error) {
	conf, err := kiveConfForSync()
	if err != nil {
		return 0, err
	}
	if conf.MaxConcurrentSyncs < 1 {
		return bucket.DefaultMaxConcurrentSyncs, nil
	}
	return conf.MaxConcurrentSyncs, nil
}
