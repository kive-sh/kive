// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"kive/data"
	"kive/sourcerevision"
)

const (
	// WorkerProtocolVersion is the JSON contract version understood by this binary.
	WorkerProtocolVersion = 1

	WorkerControlFDEnv = "KIVE_WORKER_CONTROL_FD"
	WorkerLockFDEnv    = "KIVE_WORKER_LOCK_FD"
)

const (
	WorkerOpBuild           = "build"
	WorkerOpDeploy          = "deploy"
	WorkerOpScheduledDeploy = "scheduled_deploy"
	WorkerOpHealthCheck     = "health_check"
	WorkerOpRunCommand      = "run_command"
	WorkerOpHooks           = "hooks"
	WorkerOpWorkerFacts     = "worker_facts"
	WorkerOpWorkerUptime    = "worker_uptime"
	WorkerOpWorkerSysstat   = "worker_sysstat"
	WorkerOpWorkerSetup     = "worker_setup"
	WorkerOpWorkerTrust     = "worker_trust"
	WorkerOpJobStart        = "job_start"
	WorkerOpJobStop         = "job_stop"
	WorkerOpJobStopForget   = "job_stop_forget"
	WorkerOpJobRestart      = "job_restart"
	WorkerOpJobStatus       = "job_status"
	WorkerOpGC              = "gc"
	WorkerOpInit            = "init"
	WorkerOpPush            = "push"
	WorkerOpSourceRollback  = "source_rollback"
	WorkerOpPromote         = "promote"
)

type WorkerRequest struct {
	Version    int                 `json:"version"`
	BucketID   string              `json:"bucket_id"`
	BucketRoot string              `json:"bucket_root"`
	RunID      string              `json:"run_id"`
	Op         string              `json:"op"`
	Args       WorkerOperationArgs `json:"args"`
}

// WorkerOperationArgs is a tagged union. Exactly the member matching Op must be set.
type WorkerOperationArgs struct {
	Build           *WorkerBuildArgs           `json:"build,omitempty"`
	Deploy          *WorkerDeployArgs          `json:"deploy,omitempty"`
	ScheduledDeploy *WorkerScheduledDeployArgs `json:"scheduled_deploy,omitempty"`
	HealthCheck     *WorkerHealthCheckArgs     `json:"health_check,omitempty"`
	RunCommand      *WorkerRunCommandArgs      `json:"run_command,omitempty"`
	Hooks           *WorkerHooksArgs           `json:"hooks,omitempty"`
	WorkerFacts     *WorkerCollectArgs         `json:"worker_facts,omitempty"`
	WorkerUptime    *WorkerCollectArgs         `json:"worker_uptime,omitempty"`
	WorkerSysstat   *WorkerCollectArgs         `json:"worker_sysstat,omitempty"`
	WorkerSetup     *WorkerCollectArgs         `json:"worker_setup,omitempty"`
	WorkerTrust     *WorkerTrustArgs           `json:"worker_trust,omitempty"`
	JobAction       *WorkerJobActionArgs       `json:"job_action,omitempty"`
	GC              *WorkerGCArgs              `json:"gc,omitempty"`
	Init            *WorkerInitArgs            `json:"init,omitempty"`
	Push            *WorkerPushArgs            `json:"push,omitempty"`
	SourceRollback  *WorkerSourceRollbackArgs  `json:"source_rollback,omitempty"`
	Promote         *WorkerPromoteArgs         `json:"promote,omitempty"`
}

type WorkerBuildArgs struct {
	DeleteSecretsKV bool `json:"delete_secrets_kv,omitempty"`
}

type WorkerDeployArgs struct {
	Jobs   string `json:"jobs,omitempty"`
	Force  bool   `json:"force,omitempty"`
	DryRun bool   `json:"dry_run,omitempty"`
}

// WorkerScheduledDeployArgs marks a build-then-deploy of every job. The scheduler
// does not pass a job filter or force.
type WorkerScheduledDeployArgs struct{}

type WorkerHealthCheckArgs struct {
	Wait      bool   `json:"wait,omitempty"`
	Jobs      string `json:"jobs,omitempty"`
	Verbose   bool   `json:"verbose,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Scheduled bool   `json:"scheduled,omitempty"`
}

type WorkerRunCommandArgs struct {
	Command       string `json:"command,omitempty"`
	Script        string `json:"script,omitempty"`
	Workers       string `json:"workers,omitempty"`
	Labels        string `json:"labels,omitempty"`
	Concurrency   int    `json:"concurrency,omitempty"`
	HealthCheck   bool   `json:"health_check,omitempty"`
	IgnoreFailure bool   `json:"ignore_failure,omitempty"`
	Rolling       bool   `json:"rolling,omitempty"`
}

type WorkerHooksArgs struct {
	Hook    string   `json:"hook"`
	Job     string   `json:"job,omitempty"`
	Verbose *bool    `json:"verbose,omitempty"`
	Args    []string `json:"args,omitempty"`
}

type WorkerCollectArgs struct {
	Workers       string `json:"workers,omitempty"`
	Labels        string `json:"labels,omitempty"`
	Concurrency   int    `json:"concurrency,omitempty"`
	IgnoreFailure bool   `json:"ignore_failure,omitempty"`
}

type WorkerTrustArgs struct {
	Workers     string `json:"workers,omitempty"`
	Labels      string `json:"labels,omitempty"`
	Concurrency int    `json:"concurrency,omitempty"`
	Force       bool   `json:"force,omitempty"`
}

type WorkerJobActionArgs struct {
	Job         string `json:"job"`
	Allocations string `json:"allocations,omitempty"`
}

type WorkerGCArgs struct {
	RetainDays         int      `json:"retain_days"`
	SourceRevisionPins []string `json:"source_revision_pins,omitempty"`
	Force              bool     `json:"force,omitempty"`
}

type WorkerInitArgs struct{}

type WorkerPushArgs struct {
	BundlePath string `json:"bundle_path"`
	UploadDir  string `json:"upload_dir"`
	Hash       string `json:"hash"`
	Label      string `json:"label,omitempty"`
	Build      bool   `json:"build,omitempty"`
	Deploy     bool   `json:"deploy,omitempty"`
}

type WorkerSourceRollbackArgs struct {
	RevisionHash string `json:"revision_hash,omitempty"`
}

type WorkerPromoteArgs struct {
	SourceBucketID string `json:"source_bucket_id"`
	SourceRoot     string `json:"source_root"`
	SourceRevision string `json:"source_revision"`
	SourceRunID    string `json:"source_run_id,omitempty"`
	Selection      string `json:"selection,omitempty"`
	Force          bool   `json:"force,omitempty"`
}

type WorkerResult struct {
	Version  int          `json:"version"`
	BucketID string       `json:"bucket_id,omitempty"`
	RunID    string       `json:"run_id,omitempty"`
	Op       string       `json:"op,omitempty"`
	Status   string       `json:"status"`
	Result   any          `json:"result,omitempty"`
	Audit    []string     `json:"audit,omitempty"`
	Error    *WorkerError `json:"error,omitempty"`
}

type WorkerError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (r WorkerRequest) Validate() error {
	if r.Version != WorkerProtocolVersion {
		return fmt.Errorf("unsupported worker protocol version %d", r.Version)
	}
	if !data.IsPublicID(r.BucketID) {
		return fmt.Errorf("invalid bucket_id: must be a 6-character [0-9a-z] id")
	}
	if _, err := uuid.Parse(r.RunID); err != nil {
		return fmt.Errorf("invalid run_id: %w", err)
	}
	if r.BucketRoot == "" || !filepath.IsAbs(r.BucketRoot) {
		return fmt.Errorf("bucket_root must be absolute")
	}
	if filepath.Clean(r.BucketRoot) != r.BucketRoot {
		return fmt.Errorf("bucket_root must be clean")
	}
	if filepath.Base(r.BucketRoot) != r.BucketID {
		return fmt.Errorf("bucket_root must identify bucket_id")
	}
	expected, count := r.Args.selected()
	if expected == "" {
		return fmt.Errorf("operation args are required")
	}
	if count != 1 {
		return fmt.Errorf("exactly one operation args member is required")
	}

	valid := false
	switch r.Op {
	case WorkerOpBuild:
		valid = expected == WorkerOpBuild
	case WorkerOpDeploy:
		valid = expected == WorkerOpDeploy
	case WorkerOpScheduledDeploy:
		valid = expected == WorkerOpScheduledDeploy
	case WorkerOpHealthCheck:
		valid = expected == WorkerOpHealthCheck
	case WorkerOpRunCommand:
		valid = expected == WorkerOpRunCommand
	case WorkerOpHooks:
		valid = expected == WorkerOpHooks
	case WorkerOpWorkerFacts:
		valid = expected == WorkerOpWorkerFacts
	case WorkerOpWorkerUptime:
		valid = expected == WorkerOpWorkerUptime
	case WorkerOpWorkerSysstat:
		valid = expected == WorkerOpWorkerSysstat
	case WorkerOpWorkerSetup:
		valid = expected == WorkerOpWorkerSetup
	case WorkerOpWorkerTrust:
		valid = expected == WorkerOpWorkerTrust
	case WorkerOpJobStart, WorkerOpJobStop, WorkerOpJobStopForget, WorkerOpJobRestart, WorkerOpJobStatus:
		valid = expected == "job_action"
	case WorkerOpGC:
		valid = expected == WorkerOpGC
	case WorkerOpInit:
		valid = expected == WorkerOpInit
	case WorkerOpPush:
		valid = expected == WorkerOpPush
	case WorkerOpSourceRollback:
		valid = expected == WorkerOpSourceRollback
	case WorkerOpPromote:
		valid = expected == WorkerOpPromote
	default:
		return fmt.Errorf("unsupported operation %q", r.Op)
	}
	if !valid {
		return fmt.Errorf("operation %q does not match args member %q", r.Op, expected)
	}
	return r.validateOperationArgs()
}

func (a WorkerOperationArgs) selected() (string, int) {
	var selected string
	count := 0
	for name, present := range map[string]bool{
		WorkerOpBuild:           a.Build != nil,
		WorkerOpDeploy:          a.Deploy != nil,
		WorkerOpScheduledDeploy: a.ScheduledDeploy != nil,
		WorkerOpHealthCheck:     a.HealthCheck != nil,
		WorkerOpRunCommand:      a.RunCommand != nil,
		WorkerOpHooks:           a.Hooks != nil,
		WorkerOpWorkerFacts:     a.WorkerFacts != nil,
		WorkerOpWorkerUptime:    a.WorkerUptime != nil,
		WorkerOpWorkerSysstat:   a.WorkerSysstat != nil,
		WorkerOpWorkerSetup:     a.WorkerSetup != nil,
		WorkerOpWorkerTrust:     a.WorkerTrust != nil,
		"job_action":            a.JobAction != nil,
		WorkerOpGC:              a.GC != nil,
		WorkerOpInit:            a.Init != nil,
		WorkerOpPush:            a.Push != nil,
		WorkerOpSourceRollback:  a.SourceRollback != nil,
		WorkerOpPromote:         a.Promote != nil,
	} {
		if present {
			selected = name
			count++
		}
	}
	return selected, count
}

func (r WorkerRequest) validateOperationArgs() error {
	switch r.Op {
	case WorkerOpRunCommand:
		a := r.Args.RunCommand
		if a.Workers != "" && a.Labels != "" {
			return fmt.Errorf("workers and labels cannot be used together")
		}
	case WorkerOpHooks:
		if strings.TrimSpace(r.Args.Hooks.Hook) == "" {
			return fmt.Errorf("hook is required")
		}
	case WorkerOpWorkerFacts, WorkerOpWorkerUptime, WorkerOpWorkerSysstat, WorkerOpWorkerSetup:
		var a *WorkerCollectArgs
		switch r.Op {
		case WorkerOpWorkerFacts:
			a = r.Args.WorkerFacts
		case WorkerOpWorkerUptime:
			a = r.Args.WorkerUptime
		case WorkerOpWorkerSysstat:
			a = r.Args.WorkerSysstat
		default:
			a = r.Args.WorkerSetup
		}
		if a.Workers != "" && a.Labels != "" {
			return fmt.Errorf("workers and labels cannot be used together")
		}
	case WorkerOpWorkerTrust:
		if r.Args.WorkerTrust.Workers != "" && r.Args.WorkerTrust.Labels != "" {
			return fmt.Errorf("workers and labels cannot be used together")
		}
	case WorkerOpJobStart, WorkerOpJobStop, WorkerOpJobStopForget, WorkerOpJobRestart, WorkerOpJobStatus:
		if strings.TrimSpace(r.Args.JobAction.Job) == "" {
			return fmt.Errorf("job is required")
		}
	case WorkerOpPush:
		return validateWorkerPushArgs(r.BucketRoot, *r.Args.Push)
	case WorkerOpSourceRollback:
		if hash := strings.TrimSpace(r.Args.SourceRollback.RevisionHash); hash != "" {
			decoded, err := hex.DecodeString(hash)
			if err != nil || len(decoded) != 32 {
				return fmt.Errorf("source rollback revision_hash must be a SHA-256 hex digest")
			}
		}
	case WorkerOpPromote:
		a := r.Args.Promote
		if !data.IsPublicID(strings.TrimSpace(a.SourceBucketID)) {
			return fmt.Errorf("promote source_bucket_id must be a 6-character [0-9a-z] id")
		}
		if a.SourceRoot == "" || !filepath.IsAbs(a.SourceRoot) {
			return fmt.Errorf("promote source_root must be absolute")
		}
		if filepath.Clean(a.SourceRoot) != a.SourceRoot {
			return fmt.Errorf("promote source_root must be clean")
		}
		if filepath.Base(a.SourceRoot) != a.SourceBucketID {
			return fmt.Errorf("promote source_root must identify source_bucket_id")
		}
		decoded, err := hex.DecodeString(strings.TrimSpace(a.SourceRevision))
		if err != nil || len(decoded) != 32 {
			return fmt.Errorf("promote source_revision must be a SHA-256 hex digest")
		}
	}
	return nil
}

func validateWorkerPushArgs(bucketRoot string, a WorkerPushArgs) error {
	if !filepath.IsAbs(a.BundlePath) || !filepath.IsAbs(a.UploadDir) {
		return fmt.Errorf("push bundle_path and upload_dir must be absolute")
	}
	upload := filepath.Clean(a.UploadDir)
	bundle := filepath.Clean(a.BundlePath)
	rel, err := filepath.Rel(upload, bundle)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("push bundle_path must be inside upload_dir")
	}
	if filepath.Dir(upload) != filepath.Dir(bucketRoot) || !strings.HasPrefix(filepath.Base(upload), pushUploadPrefix) {
		return fmt.Errorf("push upload_dir is not an owned server upload directory")
	}
	decoded, err := hex.DecodeString(a.Hash)
	if err != nil || len(decoded) != 32 {
		return fmt.Errorf("push hash must be a SHA-256 hex digest")
	}
	label := sourcerevision.NormalizeLabel(a.Label)
	if err := sourcerevision.ValidateLabel(label); err != nil {
		return err
	}
	return nil
}

func decodeWorkerRequest(decoder *json.Decoder) (WorkerRequest, error) {
	decoder.DisallowUnknownFields()
	var request WorkerRequest
	if err := decoder.Decode(&request); err != nil {
		return request, fmt.Errorf("decode worker request: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err == nil {
		return request, fmt.Errorf("decode worker request: multiple JSON values")
	} else if !errors.Is(err, io.EOF) {
		return request, fmt.Errorf("decode worker request: trailing data: %w", err)
	}
	return request, nil
}
