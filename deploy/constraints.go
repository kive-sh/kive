// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"kive/bucket"
	"kive/workspace"
)

// checkConstraints rejects a deploy whose job settings or worker count cannot
// work. It runs before templates render.
func checkConstraints(job string) error {
	manifest, err := workspace.Default().GetJobManifest(job)
	if err != nil {
		if errors.Is(err, bucket.ErrInvalidJob) && strings.Contains(err.Error(), "job.conf not found") {
			return nil
		}
		return err
	}
	if manifest.Constraints == nil {
		return nil
	}
	return evalConstraints(job, manifest.Constraints, readKV)
}

func evalConstraints(job string, constraints *workspace.Constraints, get func(namespace, key string) (string, error)) error {
	if constraints == nil {
		return nil
	}
	settings := "vars/bucket/job/" + job
	for _, rule := range constraints.Settings {
		value, err := get(settings, rule.Setting)
		if err != nil {
			return err
		}
		if !rule.Matches(value) {
			return fmt.Errorf("constraints: %s=%q is not one of %s", rule.Setting, value, strings.Join(rule.Values, ", "))
		}
	}
	for _, forbid := range constraints.Forbid {
		value, err := get(settings, forbid.Setting)
		if err != nil {
			return err
		}
		if forbid.Matches(value) {
			return fmt.Errorf("constraints: %s=%q is not allowed", forbid.Setting, value)
		}
	}
	for _, required := range constraints.Required {
		ok, err := requiredApplies(settings, required, get)
		if err = injected(err); err != nil {
			return err
		}
		if !ok {
			continue
		}
		value, err := get(settings, required.Setting)
		if err = injected(err); err != nil {
			return err
		}
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("constraints: %s is required", required.Setting)
		}
	}
	for _, integer := range constraints.Integers {
		if integer.When != nil {
			value, err := get(settings, integer.When.Setting)
			if err != nil {
				return err
			}
			if !integer.When.Matches(value) {
				continue
			}
		}
		raw, err := get(settings, integer.Setting)
		if err != nil {
			return err
		}
		raw = strings.TrimSpace(raw)
		if raw == "" {
			if integer.HasDef {
				continue
			}
			return fmt.Errorf("constraints: %s is required", integer.Setting)
		}
		n, err := strconv.Atoi(raw)
		if err != nil {
			return fmt.Errorf("constraints: %s=%q is not an integer", integer.Setting, raw)
		}
		if n < integer.Min {
			return fmt.Errorf("constraints: %s=%d must be >= %d", integer.Setting, n, integer.Min)
		}
	}
	for _, workers := range constraints.Workers {
		if workers.When != nil || workers.Contains != "" {
			key := workers.Contains
			if workers.When != nil {
				key = workers.When.Setting
			}
			value, err := get(settings, key)
			if err != nil {
				return err
			}
			if workers.Contains != "" {
				if !containsToken(value, workers.Values) {
					continue
				}
			} else if !workers.When.Matches(value) {
				continue
			}
		}
		raw, err := get("kive/job/"+job, "workers")
		if err != nil {
			return err
		}
		count := 0
		for _, ip := range strings.Split(raw, ",") {
			if strings.TrimSpace(ip) != "" {
				count++
			}
		}
		if count == 0 || containsInt(workers.Counts, count) {
			continue
		}
		allowed := make([]string, len(workers.Counts))
		for i, n := range workers.Counts {
			allowed[i] = strconv.Itoa(n)
		}
		return fmt.Errorf("constraints: job has %d workers; allowed counts are %s", count, strings.Join(allowed, ", "))
	}
	for _, match := range constraints.Matches {
		peer, err := get(settings, match.FromJobSetting)
		if err != nil {
			return err
		}
		peer = strings.TrimSpace(peer)
		if peer == "" {
			continue
		}
		if err := workspace.ValidateJobName(peer); err != nil {
			return fmt.Errorf("constraints: %s=%q: %w", match.FromJobSetting, peer, err)
		}
		local, err := get(settings, match.Setting)
		if err != nil {
			return err
		}
		local = strings.TrimSpace(local)
		if local == "" && match.DefaultJobName {
			local = job
		}
		remote, err := get("vars/bucket/job/"+peer, match.Setting)
		if err != nil {
			return err
		}
		remote = strings.TrimSpace(remote)
		if remote == "" && match.DefaultJobName {
			remote = peer
		}
		if strings.EqualFold(local, remote) {
			continue
		}
		return fmt.Errorf("constraints: %s=%q must match %s (%q)", match.Setting, local, peer, remote)
	}
	for _, pattern := range constraints.Patterns {
		if pattern.When != nil {
			value, err := get(settings, pattern.When.Setting)
			if err != nil {
				return err
			}
			if !pattern.When.Matches(value) {
				continue
			}
		}
		raw, err := get(settings, pattern.Setting)
		if err = injected(err); err != nil {
			return err
		}
		raw = strings.TrimSpace(raw)
		if raw == "" {
			if pattern.HasDef {
				continue
			}
			return fmt.Errorf("constraints: %s is required", pattern.Setting)
		}
		matched, err := regexp.MatchString(pattern.RE, raw)
		if err != nil {
			return fmt.Errorf("constraints: %s pattern: %w", pattern.Setting, err)
		}
		if !matched {
			return fmt.Errorf("constraints: %s=%q does not match %s", pattern.Setting, raw, pattern.RE)
		}
	}
	return nil
}

func requiredApplies(settings string, required workspace.RequiredSetting, get func(namespace, key string) (string, error)) (bool, error) {
	if required.Nonempty != "" {
		value, err := get(settings, required.Nonempty)
		if err != nil {
			return false, err
		}
		return strings.TrimSpace(value) != "", nil
	}
	if required.When != nil {
		value, err := get(settings, required.When.Setting)
		if err != nil {
			return false, err
		}
		return required.When.Matches(value), nil
	}
	return true, nil
}

func containsToken(raw string, values []string) bool {
	allowed := map[string]struct{}{}
	for _, value := range values {
		allowed[strings.ToLower(strings.TrimSpace(value))] = struct{}{}
	}
	for _, token := range strings.Split(raw, ",") {
		if _, ok := allowed[strings.ToLower(strings.TrimSpace(token))]; ok {
			return true
		}
	}
	return false
}

func containsInt(values []int, n int) bool {
	for _, value := range values {
		if value == n {
			return true
		}
	}
	return false
}
