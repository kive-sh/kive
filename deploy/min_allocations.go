// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"kive/bucket"
	"kive/workspace"
)

// checkMinAllocationRoles rejects a deploy whose role or worker count is
// outside the job's min_allocations_count role block. It runs before templates
// render. A job with no workers skips the check.
func checkMinAllocationRoles(job string) error {
	manifest, err := workspace.Default().GetJobManifest(job)
	if err != nil {
		if errors.Is(err, bucket.ErrInvalidJob) && strings.Contains(err.Error(), "job.conf not found") {
			return nil
		}
		return err
	}
	if len(manifest.MinAllocationRoles) == 0 {
		return nil
	}
	return evalMinAllocationRoles(job, manifest.MinAllocationRoles, readKV)
}

func evalMinAllocationRoles(job string, rules []workspace.MinAllocationRole, get func(namespace, key string) (string, error)) error {
	if len(rules) == 0 {
		return nil
	}
	raw, err := get("kive/job/"+job, "workers")
	if err != nil {
		return err
	}
	count := workerCount(raw)
	if count == 0 {
		return nil
	}
	role, err := get("vars/bucket/job/"+job, "role")
	if err != nil {
		return err
	}
	role = strings.TrimSpace(role)
	if role == "" {
		return fmt.Errorf("job %s min_allocations_count needs a role in bucket.jobs.conf, for example role(%q)", job, exampleMinAllocationRole(rules))
	}
	var matched *workspace.MinAllocationRole
	for i := range rules {
		if strings.EqualFold(strings.TrimSpace(rules[i].Role), role) {
			matched = &rules[i]
			break
		}
	}
	if matched == nil {
		return fmt.Errorf("job %s role %q is not in min_allocations_count\n%s", job, role, formatMinAllocationGroups(rules))
	}
	if len(matched.Counts) == 0 || containsInt(matched.Counts, count) {
		return nil
	}
	return fmt.Errorf("job %s role %q has %d workers; use %s", job, role, count, formatCountPhrase(matched.Counts))
}

func workerCount(raw string) int {
	count := 0
	for _, ip := range strings.Split(raw, ",") {
		if strings.TrimSpace(ip) != "" {
			count++
		}
	}
	return count
}

func exampleMinAllocationRole(rules []workspace.MinAllocationRole) string {
	for _, rule := range rules {
		if len(rule.Counts) == 0 {
			name := strings.TrimSpace(rule.Role)
			if name != "" {
				return name
			}
		}
	}
	for _, rule := range rules {
		name := strings.TrimSpace(rule.Role)
		if name != "" {
			return name
		}
	}
	return "data"
}

func formatMinAllocationGroups(rules []workspace.MinAllocationRole) string {
	type group struct {
		counts []int
		roles  []string
	}
	var groups []group
	groupAt := map[string]int{}
	var bare []string
	for _, rule := range rules {
		name := strings.TrimSpace(rule.Role)
		if len(rule.Counts) == 0 {
			bare = append(bare, name)
			continue
		}
		key := formatCountPhrase(rule.Counts)
		if i, ok := groupAt[key]; ok {
			groups[i].roles = append(groups[i].roles, name)
			continue
		}
		groupAt[key] = len(groups)
		groups = append(groups, group{counts: rule.Counts, roles: []string{name}})
	}
	lines := make([]string, 0, len(groups)+1)
	for _, g := range groups {
		lines = append(lines, "  "+formatCountHeading(g.counts)+": "+strings.Join(g.roles, " | "))
	}
	if len(bare) > 0 {
		lines = append(lines, "  any number: "+strings.Join(bare, " | "))
	}
	return strings.Join(lines, "\n")
}

func formatCountHeading(counts []int) string {
	phrase := formatCountPhrase(counts)
	if len(counts) == 1 {
		return phrase + " worker"
	}
	return phrase + " workers"
}

func formatCountPhrase(counts []int) string {
	parts := make([]string, len(counts))
	for i, n := range counts {
		parts[i] = strconv.Itoa(n)
	}
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	case 2:
		return parts[0] + " or " + parts[1]
	default:
		return strings.Join(parts[:len(parts)-1], ", ") + ", or " + parts[len(parts)-1]
	}
}
