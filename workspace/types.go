// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import "kive/schedule"

// DisabledAllocations lists jobs and workers excluded from scheduling.
type DisabledAllocations struct {
	Jobs map[string]struct {
		Allocations []string `json:"allocations"`
	} `json:"jobs"`
	Workers []string `json:"workers"`
}

// Hook is a named hook entry from a job manifest.
// Roles, when set, limits the hook to jobs whose role matches.
// Empty Roles means the hook applies to every role.
type Hook struct {
	Name        string             `json:"name,omitempty"`
	ExecutedOn  []string           `json:"executed_on"`
	Description string             `json:"description,omitempty"`
	Roles       []string           `json:"roles,omitempty"`
	Schedule    *schedule.Schedule `json:"schedule,omitempty"`
	Demands     struct {
		Job        string                 `json:"job"`
		JobSetting string                 `json:"job_setting,omitempty"`
		JobDefault string                 `json:"job_default,omitempty"`
		Hook       string                 `json:"hook"`
		Config     map[string]interface{} `json:"config"`
	} `json:"demands"`
}

// CertSubject describes certificate subject fields in a manifest.
type CertSubject struct {
	CommonName         string `json:"common_name"`
	Organization       string `json:"organization,omitempty"`
	OrganizationalUnit string `json:"organizational_unit,omitempty"`
	Country            string `json:"country,omitempty"`
	Province           string `json:"province,omitempty"`
	Locality           string `json:"locality,omitempty"`
}

// ManifestCert is one named certificate entry under job.conf certs {}.
// When External is true, Kive copies workspace jobs/<job>/certs/<name>.{crt,key}
// into KV (no CA signing). Otherwise Kive generates the leaf from PKCS8/One/Subject.
// PKCS12 and JKS stage encrypted keystores on deploy when KeystoreSecret is set.
type ManifestCert struct {
	External       bool        `json:"external,omitempty"`
	PKCS8          bool        `json:"pkcs8"`
	One            bool        `json:"one"`
	Subject        CertSubject `json:"subject"`
	PKCS12         bool        `json:"pkcs12,omitempty"`
	JKS            bool        `json:"jks,omitempty"`
	KeystoreSecret string      `json:"keystore_secret,omitempty"`
	KeystoreAlias  string      `json:"keystore_alias,omitempty"`
}

// MinAllocationRole is one role rule inside a min_allocations_count block.
// Empty Counts means any number of workers. A non-empty Counts list is the
// only counts allowed for that role.
type MinAllocationRole struct {
	Role   string `json:"role"`
	Counts []int  `json:"counts,omitempty"`
}

// Manifest is the jobs/<name>/job.conf schema.
type Manifest struct {
	Version string `json:"version"`
	// MinKiveVersion is the oldest kive release that can build this kit.
	MinKiveVersion     string   `json:"min_kive_version,omitempty"`
	FixedName          string   `json:"fixed_name,omitempty"`
	Description        string   `json:"description,omitempty"`
	Selectors          []string `json:"selectors"`
	DeploymentPriority int      `json:"deployment_priority,omitempty"`
	Resources          struct {
		Memory struct {
			Min string `json:"min"`
			Max string `json:"max"`
		} `json:"memory"`
		CPU struct {
			Min string `json:"min"`
			Max string `json:"max"`
		} `json:"cpu"`
		Ports ManifestPorts `json:"ports"`
	} `json:"resources"`
	Hooks                     map[string]Hook         `json:"hooks"`
	Certs                     map[string]ManifestCert `json:"certs"`
	HealthCheck               *ManifestHealthCheck    `json:"health_check,omitempty"`
	MaxConcurrentRestarts     int                     `json:"max_concurrent_restarts"`
	MaxConcurrentStarts       int                     `json:"max_concurrent_starts"`
	MaxConcurrentStops        int                     `json:"max_concurrent_stops"`
	MinAllocationsCount       int                     `json:"min_allocations_count"`
	MinAllocationRoles        []MinAllocationRole     `json:"min_allocation_roles,omitempty"`
	RestartPolicy             string                  `json:"restart_policy,omitempty"`
	RestartGlobs              []string                `json:"restart_globs,omitempty"`
	ReloadGlobs               []string                `json:"reload_globs,omitempty"`
	BackwardCompatibilityFrom []string                `json:"backward_compatibility_from,omitempty"`
	AllowRollback             bool                    `json:"allow_rollback,omitempty"`
	// HostRoot requires ssh.use_sudo(true). Nil means rootless is OK.
	HostRoot *HostRoot `json:"host_root,omitempty"`
	// Files are ownership rules applied on the worker after rsync.
	Files []FileRule `json:"files,omitempty"`
	// MetricsACL renders metrics-acl.env when set.
	MetricsACL *MetricsACL `json:"metrics_acl,omitempty"`
	// HostACLs render <name>-acl.env files for host nft allow-lists.
	HostACLs []HostACL `json:"host_acls,omitempty"`
	// Backup stages the daily backup service and timer when backup.sh is present.
	Backup *Backup `json:"backup,omitempty"`
	// Kube stages job.kube for the Quadlet unit.
	Kube *Kube `json:"kube,omitempty"`
	// HostProfile declares worker sysctl requirements checked at deploy.
	// A non-nil value means the job needs the kive host profile applied.
	HostProfile *HostProfile `json:"host_profile,omitempty"`
	// Scrape generates Prometheus scrape items when no scrape file is present.
	Scrape *Scrape `json:"scrape,omitempty"`
	// Constraints are checked before templates render.
	Constraints *Constraints `json:"constraints,omitempty"`
	// Secrets are created once, before templates render and before post_build hooks.
	Secrets []SecretSpec `json:"secrets,omitempty"`
	// Connect describes client-facing endpoints for the console and kive cat connect.
	Connect map[string]ConnectEntry `json:"connect,omitempty"`
	// UpgradeAfter names a job that rolls out before this one when this job is
	// already installed and that job still needs a rollout. It does not change
	// deployment_seq, so a first install keeps demand order.
	UpgradeAfter *JobRef `json:"upgrade_after,omitempty"`
}

// JobRef names another job, either directly or through a job setting.
// A blank resolved Job means there is no constraint.
type JobRef struct {
	Job        string `json:"job,omitempty"`
	JobSetting string `json:"job_setting,omitempty"`
	JobDefault string `json:"job_default,omitempty"`
}

// SecretSpec is one entry in a secrets block.
// Generate, HexBytes, Value, SHA256, FromEnv, and CopySetting fill a missing
// key. Require fails when the key is still empty after those steps.
type SecretSpec struct {
	Name        string           `json:"name"`
	Generate    int              `json:"generate,omitempty"`
	HexBytes    int              `json:"hex_bytes,omitempty"`
	Value       string           `json:"value,omitempty"`
	HasValue    bool             `json:"has_value,omitempty"`
	SHA256      string           `json:"sha256,omitempty"`
	SHA256Once  string           `json:"sha256_once,omitempty"`
	Bcrypt      string           `json:"bcrypt,omitempty"`
	FromEnv     string           `json:"from_env,omitempty"`
	CopySetting string           `json:"copy_setting,omitempty"`
	CopyDefault string           `json:"copy_default,omitempty"`
	Sync        bool             `json:"sync,omitempty"`
	Rotate      string           `json:"rotate,omitempty"`
	Require     bool             `json:"require,omitempty"`
	When        *HealthCheckWhen `json:"when,omitempty"`
}

// Constraints rejects a deploy whose settings or worker count cannot work.
type Constraints struct {
	Settings []HealthCheckWhen  `json:"settings,omitempty"`
	Workers  []WorkerConstraint `json:"workers,omitempty"`
	Required []RequiredSetting  `json:"required,omitempty"`
	Forbid   []HealthCheckWhen  `json:"forbid,omitempty"`
	Integers []IntegerSetting   `json:"integers,omitempty"`
	Matches  []MatchSetting     `json:"matches,omitempty"`
	Patterns []PatternSetting   `json:"patterns,omitempty"`
}

// PatternSetting requires a job setting to match a RE2 pattern when the when
// condition applies. A blank setting is allowed when Default is set.
type PatternSetting struct {
	When    *HealthCheckWhen `json:"when,omitempty"`
	Setting string           `json:"setting"`
	RE      string           `json:"re"`
	Default string           `json:"default,omitempty"`
	HasDef  bool             `json:"has_default,omitempty"`
}

// MatchSetting requires this job's setting to equal the same setting on the
// job named by FromJobSetting. A blank FromJobSetting skips the rule (seed
// jobs). DefaultJobName treats a blank setting as that job's name.
type MatchSetting struct {
	Setting        string `json:"setting"`
	FromJobSetting string `json:"from_job_setting"`
	DefaultJobName bool   `json:"default_job_name,omitempty"`
}

// IntegerSetting requires a job setting to parse as an integer in range when
// the when condition matches. An unset setting uses Default when Default >= 0.
type IntegerSetting struct {
	When    *HealthCheckWhen `json:"when,omitempty"`
	Setting string           `json:"setting"`
	Min     int              `json:"min"`
	Default int              `json:"default"`
	HasDef  bool             `json:"has_default,omitempty"`
}

// WorkerConstraint limits how many workers a quorum job may have.
// A count of zero is allowed so a job can be built before it is allocated.
// Contains matches when a comma-separated setting includes one of the values.
type WorkerConstraint struct {
	When     *HealthCheckWhen `json:"when,omitempty"`
	Contains string           `json:"contains,omitempty"`
	Values   []string         `json:"values,omitempty"`
	Counts   []int            `json:"counts"`
}

// RequiredSetting requires a job setting to be non-empty.
type RequiredSetting struct {
	When     *HealthCheckWhen `json:"when,omitempty"`
	Nonempty string           `json:"nonempty,omitempty"`
	Setting  string           `json:"setting"`
}

// Scrape is the Prometheus scrape list for this job.
type Scrape struct {
	Require *HealthCheckWhen `json:"require,omitempty"`
	Targets []ScrapeTarget   `json:"targets,omitempty"`
}

// ScrapeTarget is one Prometheus scrape item.
type ScrapeTarget struct {
	Name          string           `json:"name"`
	Port          string           `json:"port"`
	Scheme        string           `json:"scheme,omitempty"`
	Path          string           `json:"path,omitempty"`
	Timeout       string           `json:"timeout,omitempty"`
	SampleLimit   int              `json:"sample_limit,omitempty"`
	BodySizeLimit string           `json:"body_size_limit,omitempty"`
	Job           string           `json:"job,omitempty"`
	JobSuffix     string           `json:"job_suffix,omitempty"`
	Prefix        string           `json:"prefix,omitempty"`
	Keep          []string         `json:"keep,omitempty"`
	RenameFrom    string           `json:"rename_from,omitempty"`
	RenameTo      string           `json:"rename_to,omitempty"`
	Labels        []ScrapeLabel    `json:"labels,omitempty"`
	CAFile        string           `json:"ca_file,omitempty"`
	When          *HealthCheckWhen `json:"when,omitempty"`
}

// ScrapeLabel is one static label on a scrape target.
type ScrapeLabel struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Kube is the Quadlet kube unit staged as job.kube.
type Kube struct {
	Description string   `json:"description"`
	StartSec    int      `json:"start_sec,omitempty"`
	StopSec     int      `json:"stop_sec,omitempty"`
	OOMScore    int      `json:"oom_score,omitempty"`
	NoFile      int      `json:"nofile,omitempty"`
	NProc       int      `json:"nproc,omitempty"`
	THP         bool     `json:"thp,omitempty"`
	AutoUpdate  bool     `json:"auto_update,omitempty"`
	Memlock     bool     `json:"memlock,omitempty"`
	LogMax      string   `json:"log_max,omitempty"`
	SHM         *KubeSHM `json:"shm,omitempty"`
}

// KubeSHM mounts a tmpfs before the containers start. Size is memory/div plus add_mb.
type KubeSHM struct {
	Path  string `json:"path"`
	Div   int    `json:"div"`
	AddMB int    `json:"add_mb"`
}

// Backup is the daily systemd timer for backup.sh.
type Backup struct {
	Description    string            `json:"description"`
	Delay          string            `json:"delay"`
	Timeout        string            `json:"timeout,omitempty"`
	OnFailure      bool              `json:"on_failure,omitempty"`
	EnabledSetting string            `json:"enabled_setting,omitempty"`
	Require        *HealthCheckWhen  `json:"require,omitempty"`
	StatusWhen     []HealthCheckWhen `json:"status_when,omitempty"`
}

// HostACL is one host nft allow-list. Table is the prefix; the rendered
// table is <table>_<job>. Allow tokens choose who may connect.
type HostACL struct {
	Name       string           `json:"name"`
	Table      string           `json:"table"`
	Require    *HealthCheckWhen `json:"require,omitempty"`
	Ports      []MetricsACLPort `json:"ports,omitempty"`
	Allow      []string         `json:"allow,omitempty"`
	OmitUnless string           `json:"omit_unless,omitempty"`
}

// MetricsACL names the host ports deploy locks to the worker allow-list.
type MetricsACL struct {
	Require *HealthCheckWhen `json:"require,omitempty"`
	Ports   []MetricsACLPort `json:"ports,omitempty"`
	Extra   []string         `json:"extra,omitempty"`
}

// MetricsACLPort is one catalog port. When, if set, includes the port only
// when that job setting matches.
type MetricsACLPort struct {
	Name string           `json:"name"`
	When *HealthCheckWhen `json:"when,omitempty"`
}

// FileRule sets owner and mode for one path under the job directory.
// Recurse applies to chown. Mode applies to the path itself.
type FileRule struct {
	Path           string           `json:"path"`
	UID            *int             `json:"uid,omitempty"`
	GID            *int             `json:"gid,omitempty"`
	Mode           string           `json:"mode,omitempty"`
	Recurse        bool             `json:"recurse,omitempty"`
	Optional       bool             `json:"optional,omitempty"`
	SELinux        string           `json:"selinux,omitempty"`
	Read           []int            `json:"read,omitempty"`
	Exec           []int            `json:"exec,omitempty"`
	Secret         string           `json:"secret,omitempty"`
	FromJobSetting string           `json:"from_job_setting,omitempty"`
	When           *HealthCheckWhen `json:"when,omitempty"`
	// Memory keeps the secret out of rsync. The path must be run/<name>, and a
	// secret at run/<name> sets Memory without an explicit memory(true).
	// Deploy encrypts it on the worker. The Quadlet unit decrypts it into
	// /run/kive-<bucket>-<job>/<name> on every start, including boot.
	Memory bool `json:"memory,omitempty"`
}
