// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"fmt"
	"path"
	"strings"

	"kive/bucket"
	"kive/buildinfo"
	"kive/conf"
)

const (
	JobConfName   = "job.conf"
	JobConfBTName = JobConfName + JobTemplateExt
)

var manifestKnownFields = []string{
	"version", "min_kive_version", "name", "description", "selectors", "deployment_priority",
	"resources", "hooks", "certs", "health_check",
	"max_concurrent_restarts", "max_concurrent_starts", "max_concurrent_stops",
	"min_allocations_count", "restart_policy", "restart_globs", "reload_globs",
	"backward_compatibility_from", "allow_rollback", "host_root",
	"memory", "cpu", "ports",
}

// ParseJobConf lowers a parsed conf file into a Manifest.
// Accepts bare top-level statements only (no job { ... } wrapper).
func ParseJobConf(filePath string, data []byte) (Manifest, error) {
	f, err := conf.Parse(filePath, data)
	if err != nil {
		return Manifest{}, err
	}
	return lowerManifestFile(f)
}

func lowerManifestFile(f *conf.File) (Manifest, error) {
	if jobs := f.Blocks("job"); len(jobs) > 0 {
		return Manifest{}, conf.Err(f.Path, jobs[0].NamePos.Line, jobs[0].NamePos.Column,
			"job.conf does not use a job { ... } wrapper").
			WithHint("write bare job settings at the top level")
	}
	if err := checkMinKiveVersion(f); err != nil {
		return Manifest{}, err
	}

	var m Manifest
	var sawMinAllocationsCount bool
	var sawMinAllocationsBlock bool
	seen := map[string]bool{}
	for _, stmt := range f.Stmts {
		switch s := stmt.(type) {
		case *conf.Call:
			if s.Name == "resources" || s.Name == "health_check" || s.Name == "certs" {
				return Manifest{}, conf.Err(f.Path, s.NamePos.Line, s.NamePos.Column,
					fmt.Sprintf("use %s { ... };", s.Name)).
					WithHint(fmt.Sprintf("use %s { ... };", s.Name))
			}
			if s.Name == "min_allocations_count" {
				if sawMinAllocationsCount {
					return Manifest{}, conf.Err(f.Path, s.NamePos.Line, s.NamePos.Column,
						"duplicate min_allocations_count")
				}
				if sawMinAllocationsBlock {
					return Manifest{}, conf.Err(f.Path, s.NamePos.Line, s.NamePos.Column,
						"min_allocations_count cannot be both a count and a role block")
				}
				sawMinAllocationsCount = true
			}
			if err := applyManifestCall(&m, f.Path, s); err != nil {
				return Manifest{}, err
			}
		case *conf.Block:
			if s.Name == "min_allocations_count" {
				if sawMinAllocationsBlock {
					return Manifest{}, conf.Err(f.Path, s.NamePos.Line, s.NamePos.Column,
						"duplicate min_allocations_count")
				}
				if sawMinAllocationsCount {
					return Manifest{}, conf.Err(f.Path, s.NamePos.Line, s.NamePos.Column,
						"min_allocations_count cannot be both a count and a role block")
				}
				sawMinAllocationsBlock = true
				if err := applyManifestMinAllocationsBlock(&m, f.Path, s); err != nil {
					return Manifest{}, err
				}
				continue
			}
			if err := applyRegisteredBlock(&m, f.Path, s, seen); err != nil {
				return Manifest{}, err
			}
		}
	}
	for _, validate := range manifestValidators {
		if err := validate(&m); err != nil {
			return Manifest{}, err
		}
	}
	if jobName := jobNameFromManifestPath(f.Path); jobName != "" {
		if err := ValidateJobFixedName(jobName, m.FixedName); err != nil {
			return Manifest{}, err
		}
	}
	return m, nil
}

// jobNameFromManifestPath returns workspace/jobs/<name> from a manifest path
// such as "api/job.conf".
func jobNameFromManifestPath(filePath string) string {
	dir := path.Dir(filePath)
	if dir == "." || dir == "" {
		return ""
	}
	return path.Base(dir)
}

func joinKnown(fields []string) string {
	return strings.Join(fields, ", ")
}

func applyManifestCall(m *Manifest, path string, c *conf.Call) error {
	switch c.Name {
	case "version":
		s, err := conf.SingleStringArg(c, path)
		if err != nil {
			return err
		}
		m.Version = s
	case "min_kive_version":
		s, err := conf.SingleStringArg(c, path)
		if err != nil {
			return err
		}
		m.MinKiveVersion = s
	case "name":
		if m.FixedName != "" {
			return conf.Err(path, c.NamePos.Line, c.NamePos.Column, "duplicate name")
		}
		s, err := conf.SingleStringArg(c, path)
		if err != nil {
			return err
		}
		if err := ValidateJobName(s); err != nil {
			return err
		}
		m.FixedName = s
	case "description":
		s, err := conf.SingleStringArg(c, path)
		if err != nil {
			return err
		}
		m.Description = s
	case "selectors":
		sels, err := conf.AsStrings(c, path)
		if err != nil {
			return err
		}
		m.Selectors = sels
	case "deployment_priority":
		n, err := conf.SingleIntArg(c, path)
		if err != nil {
			return err
		}
		m.DeploymentPriority = n
	case "max_concurrent_restarts":
		n, err := conf.SingleIntArg(c, path)
		if err != nil {
			return err
		}
		m.MaxConcurrentRestarts = n
	case "max_concurrent_starts":
		n, err := conf.SingleIntArg(c, path)
		if err != nil {
			return err
		}
		m.MaxConcurrentStarts = n
	case "max_concurrent_stops":
		n, err := conf.SingleIntArg(c, path)
		if err != nil {
			return err
		}
		m.MaxConcurrentStops = n
	case "min_allocations_count":
		n, err := conf.SingleIntArg(c, path)
		if err != nil {
			return err
		}
		m.MinAllocationsCount = n
	case "restart_policy":
		s, err := conf.SingleStringArg(c, path)
		if err != nil {
			return err
		}
		m.RestartPolicy = s
	case "restart_globs":
		globs, err := conf.AsStrings(c, path)
		if err != nil {
			return err
		}
		m.RestartGlobs = globs
	case "reload_globs":
		globs, err := conf.AsStrings(c, path)
		if err != nil {
			return err
		}
		m.ReloadGlobs = globs
	case "backward_compatibility_from":
		specs, err := conf.AsStrings(c, path)
		if err != nil {
			return err
		}
		m.BackwardCompatibilityFrom = specs
	case "allow_rollback":
		v, err := conf.SingleBoolArg(c, path)
		if err != nil {
			return err
		}
		m.AllowRollback = v
	case "host_root":
		return applyHostRootCall(m, path, c)
	default:
		return unknownManifestSetting(path, c)
	}
	return nil
}

// checkMinKiveVersion runs before other lowering so a kit that also uses
// settings this binary does not know still reports the version mismatch.
func checkMinKiveVersion(f *conf.File) error {
	var calls []*conf.Call
	for _, stmt := range f.Stmts {
		switch s := stmt.(type) {
		case *conf.Block:
			if s.Name != "min_kive_version" {
				continue
			}
			return conf.Err(f.Path, s.NamePos.Line, s.NamePos.Column, "min_kive_version must be a call").
				WithHint(`write min_kive_version("0.9.7");`)
		case *conf.Call:
			if s.Name != "min_kive_version" {
				continue
			}
			if len(calls) > 0 {
				return conf.Err(f.Path, s.NamePos.Line, s.NamePos.Column, "duplicate min_kive_version")
			}
			calls = append(calls, s)
		}
	}
	if len(calls) == 0 {
		return nil
	}
	return requireKiveVersion(f.Path, calls[0])
}

func requireKiveVersion(path string, c *conf.Call) error {
	raw, err := conf.SingleStringArg(c, path)
	if err != nil {
		return err
	}
	need, err := ParseVersion(raw)
	if err != nil {
		return conf.Err(path, c.NamePos.Line, c.NamePos.Column, err.Error())
	}
	label := buildinfo.VersionLabel()
	if label == "" || label == "dev" {
		return nil
	}
	have, err := ParseVersion(label)
	if err != nil {
		return nil
	}
	if have.Compare(need) >= 0 {
		return nil
	}
	return conf.Err(path, c.NamePos.Line, c.NamePos.Column,
		fmt.Sprintf("kit requires kive >= %s (this binary is %s)", kiveVersionLabel(need), label)).
		WithHint("upgrade the kive binary, or use an older kit version from the catalog")
}

func kiveVersionLabel(v Version) string {
	return "v" + v.String()
}

// unknownManifestSetting adds an upgrade hint when the name is not a typo for
// a setting this binary already knows.
func unknownManifestSetting(path string, c *conf.Call) error {
	err := conf.UnknownSetting(path, c.NamePos, c.Name, manifestKnownFields)
	if conf.SuggestClosest(c.Name, manifestKnownFields) != "" {
		return err
	}
	return err.WithHint(fmt.Sprintf(
		"this kit may target a newer kive (running %s); check the kit's required kive version",
		buildinfo.VersionLabel(),
	))
}

// EmitJobConf serializes a Manifest to block conf text.
func EmitJobConf(m Manifest) string {
	f := &conf.File{}
	if m.Version != "" {
		f.Stmts = append(f.Stmts, conf.CallStmt("version", m.Version))
	}
	if m.MinKiveVersion != "" {
		f.Stmts = append(f.Stmts, conf.CallStmt("min_kive_version", m.MinKiveVersion))
	}
	if m.Description != "" {
		f.Stmts = append(f.Stmts, conf.CallStmt("description", m.Description))
	}
	if len(m.Selectors) > 0 {
		f.Stmts = append(f.Stmts, conf.CallStmt("selectors", m.Selectors...))
	}
	if m.DeploymentPriority != 0 {
		f.Stmts = append(f.Stmts, conf.CallStmtInt("deployment_priority", m.DeploymentPriority))
	}
	if m.MaxConcurrentRestarts != 0 {
		f.Stmts = append(f.Stmts, conf.CallStmtInt("max_concurrent_restarts", m.MaxConcurrentRestarts))
	}
	if m.MaxConcurrentStarts != 0 {
		f.Stmts = append(f.Stmts, conf.CallStmtInt("max_concurrent_starts", m.MaxConcurrentStarts))
	}
	if m.MaxConcurrentStops != 0 {
		f.Stmts = append(f.Stmts, conf.CallStmtInt("max_concurrent_stops", m.MaxConcurrentStops))
	}
	if block := emitMinAllocationsBlock(m); block != nil {
		f.Stmts = append(f.Stmts, block)
	} else if m.MinAllocationsCount != 0 {
		f.Stmts = append(f.Stmts, conf.CallStmtInt("min_allocations_count", m.MinAllocationsCount))
	}
	if m.RestartPolicy != "" {
		f.Stmts = append(f.Stmts, conf.CallStmt("restart_policy", m.RestartPolicy))
	}
	if len(m.RestartGlobs) > 0 {
		f.Stmts = append(f.Stmts, conf.CallStmt("restart_globs", m.RestartGlobs...))
	}
	if len(m.ReloadGlobs) > 0 {
		f.Stmts = append(f.Stmts, conf.CallStmt("reload_globs", m.ReloadGlobs...))
	}
	if len(m.BackwardCompatibilityFrom) > 0 {
		f.Stmts = append(f.Stmts, conf.CallStmt("backward_compatibility_from", m.BackwardCompatibilityFrom...))
	}
	if m.AllowRollback {
		f.Stmts = append(f.Stmts, conf.CallStmtBool("allow_rollback", true))
	}
	if m.HostRoot != nil && m.HostRoot.Unconditional {
		f.Stmts = append(f.Stmts, conf.CallStmtBool("host_root", true))
	}
	appendEmittedBlocks(f, m)
	return conf.Emit(f, conf.EmitOptions{})
}

// LoadJobConfBytes reads job.conf or transpiles job.conf.bt from the edit tree.
func LoadJobConfBytes(jobName string) ([]byte, error) {
	return LoadJobConfBytesAt(JobFilePath(jobName), jobName)
}

// LoadJobConfBytesAt reads job.conf or transpiles job.conf.bt from jobDir.
func LoadJobConfBytesAt(jobDir, jobName string) ([]byte, error) {
	confPath := path.Join(jobDir, JobConfName)
	confBTPath := path.Join(jobDir, JobConfBTName)

	hasConf := manifestFileExists(confPath)
	hasBT := manifestFileExists(confBTPath)

	if hasConf && hasBT {
		return nil, fmt.Errorf(
			"%w: job %s has both job.conf and job.conf.bt",
			bucket.ErrInvalidJob, jobName,
		)
	}
	if hasConf {
		data, err := conf.ReadBytes(confPath)
		if err != nil {
			return nil, fmt.Errorf("%w:%w", bucket.ErrUnexpectedError, err)
		}
		return data, nil
	}
	if hasBT {
		data, err := conf.ReadBytes(confBTPath)
		if err != nil {
			return nil, fmt.Errorf("%w:%w", bucket.ErrUnexpectedError, err)
		}
		return []byte(Transpile(string(data), JobTemplateVarsForName(jobName))), nil
	}
	return nil, fmt.Errorf("%w: job %s job.conf not found", bucket.ErrInvalidJob, jobName)
}
