// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package bucket

import (
	"os"
	"path"
)

// EnvBucketRoot is the environment variable that overrides bucket root discovery.
const EnvBucketRoot = "BUCKET_ROOT"

// WorkerInstallRoot is the base directory on workers where bucket trees are deployed.
const WorkerInstallRoot = "/opt/kive"

var (
	Location          = "."
	WorkspaceLocation = path.Join(Location, "workspace")
	EditLocation      = path.Join(Location, "workspace")
	ReleaseLocation   = path.Join(Location, "data", "kive")
	CommandsLocation  = path.Join(WorkspaceLocation, "commands")
	TemplatesLocation = path.Join(Location, "templates")
	SecretLocation    = path.Join(Location, "secrets")
	TempLocation      = path.Join(Location, "tmp")
	LogLocation       = path.Join(Location, "logs")
	RunLogLocation    = path.Join(LogLocation, "runs")
)

func UpdatePath() {
	WorkspaceLocation = path.Join(Location, "workspace")
	EditLocation = WorkspaceLocation
	ReleaseLocation = path.Join(Location, "data", "kive")
	CommandsLocation = path.Join(WorkspaceLocation, "commands")
	TemplatesLocation = path.Join(Location, "templates")
	SecretLocation = path.Join(Location, "secrets")
	TempLocation = path.Join(Location, "tmp")
	LogLocation = path.Join(Location, "logs")
	RunLogLocation = path.Join(LogLocation, "runs")
}

// StagingLocation is the temporary dest used to atomically publish data/kive
// after a successful catalog commit. It must not exist except during that publish.
func StagingLocation() string {
	return path.Join(Location, "data", ".kive-staging")
}

// LiveCommandsLocation is workspace/commands inside the live snapshot.
func LiveCommandsLocation() string {
	return path.Join(LiveLocation(), "commands")
}

func GetTempWorkerPath(workerIP string) string {
	return path.Join(TempLocation, "workers", workerIP)
}

// PruneTempDir drops the bucket tmp directory once the command that created it
// has cleaned up its own scratch files, so a finished command leaves no empty
// tmp/ behind. Anything still staged there (a concurrent health sample, for
// example) keeps the directory, so this is safe to call unconditionally.
func PruneTempDir() {
	_ = os.Remove(TempLocation)
}

// WorkerBucketPath returns the deployed bucket directory on a worker.
func WorkerBucketPath(bucketID string) string {
	return path.Join(WorkerInstallRoot, bucketID)
}

// WorkerJobPath returns the deployed job directory on a worker.
func WorkerJobPath(bucketID, job string) string {
	return path.Join(WorkerInstallRoot, bucketID, "jobs", job)
}

// WorkerCredstorePath is the on-disk directory of encrypted memory secrets
// for one job. systemd decrypts them when the Quadlet unit starts.
func WorkerCredstorePath(bucketID, job string) string {
	return path.Join(WorkerJobPath(bucketID, job), "credstore")
}
