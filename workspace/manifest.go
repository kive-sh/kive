// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"fmt"
	"strings"

	"kive/bucket"
)

// MinMemory returns the manifest minimum memory requirement with a default.
func (m Manifest) MinMemory() string {
	if m.Resources.Memory.Min == "" {
		return "0 mb"
	}
	return m.Resources.Memory.Min
}

// MaxMemory returns the manifest maximum memory requirement with a default.
func (m Manifest) MaxMemory() string {
	if m.Resources.Memory.Max == "" {
		return "0 mb"
	}
	return m.Resources.Memory.Max
}

// MinCPU returns the manifest minimum CPU requirement with a default.
func (m Manifest) MinCPU() string {
	if m.Resources.CPU.Min == "" {
		return "0 mhz"
	}
	return m.Resources.CPU.Min
}

// MaxCPU returns the manifest maximum CPU requirement with a default.
func (m Manifest) MaxCPU() string {
	if m.Resources.CPU.Max == "" {
		return "0 mhz"
	}
	return m.Resources.CPU.Max
}

// JobVersion returns the manifest version with a default.
func (m Manifest) JobVersion() string {
	if m.Version == "" {
		return "0.0.0"
	}
	return m.Version
}

// AllowsRollback reports whether version downgrades are permitted at build time.
func (m Manifest) AllowsRollback() bool {
	return m.AllowRollback
}

// GetMaxConcurrentStarts returns max_concurrent_starts (0 = all-at-once on first deploy).
func GetMaxConcurrentStarts(manifest Manifest) int {
	if manifest.MaxConcurrentStarts < 0 {
		return 0
	}
	return manifest.MaxConcurrentStarts
}

// GetMaxConcurrentStops returns max_concurrent_stops (0 = all-at-once on stop reconcile).
func GetMaxConcurrentStops(manifest Manifest) int {
	if manifest.MaxConcurrentStops < 0 {
		return 0
	}
	return manifest.MaxConcurrentStops
}

// GetMaxConcurrentRestarts returns max_concurrent_restarts (minimum 1).
func GetMaxConcurrentRestarts(manifest Manifest) int {
	if manifest.MaxConcurrentRestarts <= 0 {
		return 1
	}
	return manifest.MaxConcurrentRestarts
}
func (m Manifest) MinRequiredAllocations() int {
	if m.MinAllocationsCount < 0 {
		return 0
	}
	return m.MinAllocationsCount
}

// ValidateMinAllocationsManifest checks the integer form and role rules.
// A positive count and a role block cannot both be set. Empty Counts on a
// role means any number of workers.
func ValidateMinAllocationsManifest(jobName string, m Manifest) error {
	if m.MinAllocationsCount < 0 {
		return fmt.Errorf("%w: job %s min_allocations_count must be >= 0", bucket.ErrInvalidManifest, jobName)
	}
	if m.MinAllocationsCount > 0 && len(m.MinAllocationRoles) > 0 {
		return fmt.Errorf("%w: job %s min_allocations_count cannot be both a count and a role block", bucket.ErrInvalidManifest, jobName)
	}
	seen := map[string]struct{}{}
	for _, rule := range m.MinAllocationRoles {
		role := strings.TrimSpace(rule.Role)
		if role == "" {
			return fmt.Errorf("%w: job %s min_allocations_count role name is empty", bucket.ErrInvalidManifest, jobName)
		}
		key := strings.ToLower(role)
		if _, ok := seen[key]; ok {
			return fmt.Errorf("%w: job %s min_allocations_count role %q is duplicated", bucket.ErrInvalidManifest, jobName, role)
		}
		seen[key] = struct{}{}
		seenCount := map[int]struct{}{}
		for _, n := range rule.Counts {
			if n < 1 {
				return fmt.Errorf("%w: job %s min_allocations_count role %q count must be >= 1", bucket.ErrInvalidManifest, jobName, role)
			}
			if _, ok := seenCount[n]; ok {
				return fmt.Errorf("%w: job %s min_allocations_count role %q duplicates count %d", bucket.ErrInvalidManifest, jobName, role, n)
			}
			seenCount[n] = struct{}{}
		}
	}
	return nil
}

// PlacementSelectors returns worker labels required to place this job.
// When manifest selectors are set, only those are used; otherwise the job name is the selector.
func PlacementSelectors(jobName string, manifest Manifest) []string {
	if len(manifest.Selectors) > 0 {
		selectors := make([]string, 0, len(manifest.Selectors))
		seen := make(map[string]struct{}, len(manifest.Selectors))
		for _, selector := range manifest.Selectors {
			if selector == "" {
				continue
			}
			if _, ok := seen[selector]; ok {
				continue
			}
			seen[selector] = struct{}{}
			selectors = append(selectors, selector)
		}
		return selectors
	}
	return []string{jobName}
}

// ListedHooks returns manifest hooks with names filled from map keys.
func (m Manifest) ListedHooks() []Hook {
	hooks := make([]Hook, 0, len(m.Hooks))
	for name, hook := range m.Hooks {
		hook.Name = name
		if hook.Demands.Config == nil {
			hook.Demands.Config = make(map[string]interface{})
		}
		hooks = append(hooks, hook)
	}
	return hooks
}

// ActiveFor reports whether this hook runs for a job role.
// No roles means the hook is active for every role, including none.
// Otherwise role must match one entry exactly after trimming.
func (h Hook) ActiveFor(role string) bool {
	if len(h.Roles) == 0 {
		return true
	}
	role = strings.TrimSpace(role)
	if role == "" {
		return false
	}
	for _, allowed := range h.Roles {
		if allowed == role {
			return true
		}
	}
	return false
}
