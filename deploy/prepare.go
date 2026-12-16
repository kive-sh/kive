// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"encoding/json"
	"os"
	"path"

	"kive/bucket"
	"kive/data"
	"kive/store"
)

// marshalWorkerJSON encodes worker.json and jobs.json. Tests replace it to
// exercise the encode-failure returns; encoding these structs cannot fail.
var marshalWorkerJSON = json.MarshalIndent

func getWorkerData(tx store.Tx, workerIP string) (WorkerData, error) {
	bucketID, err := data.GetBucketID(tx)
	if err != nil {
		return WorkerData{}, err
	}

	workerID, err := data.GetWorkerID(tx, workerIP)
	if err != nil {
		return WorkerData{}, err
	}

	labels, err := data.GetWorkerLabels(tx, workerID)
	if err != nil {
		return WorkerData{}, err
	}

	generation, err := data.GetBucketGeneration(tx)
	if err != nil {
		return WorkerData{}, err
	}

	return WorkerData{
		BucketID:   bucketID,
		WorkerID:   workerID,
		WorkerIP:   workerIP,
		Labels:     labels,
		Generation: generation,
	}, nil
}

func prepareWorkersFiles(tx store.Tx, workers []string) error {
	for _, workerIP := range workers {
		if err := prepareOneWorkerFiles(tx, workerIP); err != nil {
			return err
		}
	}
	return nil
}

func prepareOneWorkerFiles(tx store.Tx, workerIP string) error {
	workerDirPath := bucket.GetTempWorkerPath(workerIP)
	if err := os.MkdirAll(workerDirPath, 0o755); err != nil {
		return bucket.UnexpectedError(err)
	}

	deployableWorker, err := getWorkerData(tx, workerIP)
	if err != nil {
		return err
	}

	workerData, err := marshalWorkerJSON(deployableWorker, "", "   ")
	if err != nil {
		return bucket.UnexpectedError(err)
	}
	if err := os.WriteFile(path.Join(workerDirPath, "worker.json"), workerData, 0o644); err != nil {
		return bucket.UnexpectedError(err)
	}

	workerJobs, err := buildWorkerJobsList(tx, workerIP)
	if err != nil {
		return err
	}

	workerJobsData, err := marshalWorkerJSON(workerJobs, "", "   ")
	if err != nil {
		return bucket.UnexpectedError(err)
	}
	if err := os.WriteFile(path.Join(workerDirPath, "jobs.json"), workerJobsData, 0o644); err != nil {
		return bucket.UnexpectedError(err)
	}

	if err := os.MkdirAll(path.Join(workerDirPath, "bin"), 0o755); err != nil {
		return bucket.UnexpectedError(err)
	}
	if err := os.WriteFile(path.Join(workerDirPath, "bin", "runner.py"), runnerPy, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(path.Join(workerDirPath, "bin", "worker.py"), workerPy, 0o644); err != nil {
		return err
	}

	return os.MkdirAll(path.Join(workerDirPath, "jobs"), 0o755)
}

func prepareJobsFiles(tx store.Tx, jobs []string) error {
	for _, job := range jobs {
		workers, err := data.GetNonRemovedAllocations(tx, job)
		if err != nil {
			return err
		}
		for _, workerIP := range workers {
			if err := prepareJobOnWorker(tx, job, workerIP); err != nil {
				return err
			}
		}
	}
	return nil
}

func prepareJobOnWorker(tx store.Tx, job, workerIP string) error {
	workerDirPath := bucket.GetTempWorkerPath(workerIP)

	if err := data.CopyJobFiles(tx, job, path.Join(workerDirPath, "jobs")); err != nil {
		return err
	}

	// Stage certs before template render so a template failure does not leave
	// workers without TLS material if a later path still syncs this tree.
	if err := updateCerts(tx, job, workerIP); err != nil {
		return err
	}
	jobDir := path.Join(workerDirPath, "jobs", job)
	if err := injected(stageBackupUnitFiles(jobDir, job)); err != nil {
		return err
	}
	if err := injected(stageBackupSchedule(tx, jobDir, job)); err != nil {
		return err
	}
	if err := injected(stageKubeUnit(tx, jobDir, job)); err != nil {
		return err
	}
	if err := injected(checkConstraints(job)); err != nil {
		return err
	}
	if err := injected(checkMinAllocationRoles(job)); err != nil {
		return err
	}
	if err := injected(materializeJobSecrets(job)); err != nil {
		return err
	}
	if err := transpile(tx, job, workerIP); err != nil {
		return err
	}
	if err := injected(stageBackupStatus(jobDir, job)); err != nil {
		return err
	}
	if err := injected(stageSecretFiles(jobDir, job)); err != nil {
		return err
	}
	hasPrometheusConfig, err := data.JobHasPrometheusServerConfig(tx, job)
	if err = injected(err); err != nil {
		return err
	}
	if hasPrometheusConfig {
		prometheusJobDir := path.Join(workerDirPath, "jobs", job)
		if err := injected(assemblePrometheusAlertRules(tx, job, prometheusJobDir, workerIP)); err != nil {
			return err
		}
	}
	if err := injected(stageMetricsACLEnv(tx, jobDir, job, workerIP)); err != nil {
		return err
	}
	if err := injected(stageHostACLEnv(tx, jobDir, job, workerIP)); err != nil {
		return err
	}
	return stageQuadletMakefile(jobDir)
}
