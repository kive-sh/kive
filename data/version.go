// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"kive/store"
	"strings"
)

// DefaultAllocationVersion is the running version before the first successful promote.
const DefaultAllocationVersion = "0.0.0"

// NormalizeDeployVersion maps an empty catalog version to DefaultAllocationVersion.
func NormalizeDeployVersion(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultAllocationVersion
	}
	return raw
}

// TargetJobVersion returns the deploy target version string for a job.
func TargetJobVersion(tx store.Tx, job string) (string, error) {
	version, err := GetJobVersion(tx, job)
	if err != nil {
		return "", err
	}
	return NormalizeDeployVersion(version), nil
}

// AllocationVersions holds per-allocation applied (running) and target versions.
type AllocationVersions struct {
	AppliedVersion string
	Version        string
}
