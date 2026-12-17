// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

// WorkerJobs is the jobs.json entry for a worker staging directory.
type WorkerJobs struct {
	Job      string `json:"job"`
	Disabled int    `json:"disabled"`
}

// WorkerData is worker.json written before rsync.
type WorkerData struct {
	BucketID   string   `json:"bucket_id"`
	WorkerID   string   `json:"worker_id"`
	WorkerIP   string   `json:"worker_ip"`
	Labels     []string `json:"labels"`
	Generation int      `json:"generation"`
}

// AllocationData is template context for .tpl files under a job directory.
type AllocationData struct {
	AllocationID        string `json:"allocation_id"`
	Job                 string `json:"job"`
	CurrentVersion      string `json:"current_version"`
	NewVersion          string `json:"new_version"`
	CurrentMajorVersion int    `json:"current_major_version"`
	NewMajorVersion     int    `json:"new_major_version"`
	WorkerData
	BucketPath string
	JobPath    string
	// Rootless is true when ssh.use_sudo is false. Quadlet then runs rootless Podman.
	Rootless bool
	// SecretDir is the runtime directory for memory secrets.
	// Rootful: /run/kive-<bucket>-<job>. Rootless: /run/user/1000/kive-<bucket>-<job>.
	SecretDir string
}
