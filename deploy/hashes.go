// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/healthcheck"
	"kive/store"
	"kive/utils"
	"kive/workspace"
)

func updateAllocationHash(tx store.Tx, jobs []string) error {
	for _, job := range jobs {
		if err := updateJobAllocationHashes(tx, job); err != nil {
			return err
		}
	}
	return nil
}

func updateJobAllocationHashes(tx store.Tx, job string) error {
	workers, err := data.GetNonRemovedAllocations(tx, job)
	if err != nil {
		return err
	}

	for _, workerIP := range workers {
		workerDirPath := bucket.GetTempWorkerPath(workerIP)
		jobDir := path.Join(workerDirPath, "jobs", job)

		allocID, err := data.GetAllocationID(tx, workerIP, job)
		if err != nil {
			return err
		}

		tree, err := utils.HashDirectoryTree(jobDir)
		if err = injected(err); err != nil {
			return err
		}
		tree = utils.FilterDirectoryTree(tree, workspace.IsJobHostLocalPath)
		tree, err = applyMemorySecretDigests(job, tree)
		if err = injected(err); err != nil {
			return err
		}
		if err := data.UpdateAllocationPlan(tx, allocID, tree.Aggregate, data.FileManifest(tree.Files)); err != nil {
			return err
		}
	}
	return nil
}

func promoteAllocationWorkers(tx store.Tx, job string, workerIPs []string) error {
	if len(workerIPs) == 0 {
		return nil
	}

	for _, workerIP := range workerIPs {
		allocID, err := data.GetAllocationID(tx, workerIP, job)
		if err != nil {
			return err
		}

		if err := data.PromoteAllocationState(tx, allocID); err != nil {
			return err
		}
	}
	return nil
}

// markHealthFailed records a failed health gate. Tests replace it so the
// combined error return runs when the health check already failed.
var markHealthFailed = markAllocationWorkersHealthFailed

func markAllocationWorkersHealthFailed(tx store.Tx, job string, workerIPs []string) error {
	for _, workerIP := range workerIPs {
		allocID, err := data.GetAllocationID(tx, workerIP, job)
		if err != nil {
			return err
		}
		if err := data.MarkAllocationHealthFailed(tx, allocID); err != nil {
			return err
		}
	}
	return nil
}

// promoteThenHealth promotes the batch then runs the post-batch health gate.
// On health failure or cancel, only this batch is marked health_failed so the
// next deploy retries it; earlier batches that already passed health stay promoted.
func promoteThenHealth(
	ctx context.Context,
	tx store.Tx,
	rt *bucket.Runtime,
	job string,
	batch []string,
) error {
	if err := promoteAllocationWorkers(tx, job, batch); err != nil {
		return err
	}
	if err := injected(healthcheck.DeployHealthCheck(deployCancelCtx(ctx), tx, rt, true, job, true)); err != nil {
		if markErr := markHealthFailed(tx, job, batch); markErr != nil {
			return fmt.Errorf("%v; mark health_failed: %w", err, markErr)
		}
		return err
	}
	return nil
}

func applyMemorySecretDigests(job string, tree utils.DirectoryTree) (utils.DirectoryTree, error) {
	manifest, err := workspace.Default().GetJobManifest(job)
	if err != nil {
		if errors.Is(err, bucket.ErrInvalidJob) && strings.Contains(err.Error(), "job.conf not found") {
			return tree, nil
		}
		return tree, err
	}
	digests, err := memorySecretDigests(job, manifest.Files, readKV, readSecret)
	if err = injected(err); err != nil {
		return tree, err
	}
	if len(digests) == 0 {
		return tree, nil
	}
	files := make(map[string]string, len(tree.Files)+len(digests))
	for rel, digest := range tree.Files {
		files[rel] = digest
	}
	for rel, digest := range digests {
		files[rel] = digest
	}
	tree.Files = files
	tree.Aggregate = directoryAggregate(files)
	return tree, nil
}

func directoryAggregate(files map[string]string) string {
	rels := make([]string, 0, len(files))
	for rel := range files {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	combined := md5.New()
	for _, rel := range rels {
		_, _ = combined.Write([]byte(files[rel]))
	}
	return hex.EncodeToString(combined.Sum(nil))
}

func promoteAllocationHash(tx store.Tx, job string) error {
	workers, err := data.GetNonRemovedAllocations(tx, job)
	if err != nil {
		return err
	}
	return promoteAllocationWorkers(tx, job, workers)
}
