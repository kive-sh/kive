// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"fmt"
	"regexp"
	"strings"

	"kive/bucket"
)

const MaxJobNameLen = 32

var jobNamePattern = regexp.MustCompile(`^[a-z](?:[a-z0-9_]{0,30}[a-z0-9])?$`)

// ValidateJobName checks workspace job folder name syntax.
func ValidateJobName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("%w: job name cannot be empty", bucket.ErrInvalidJobName)
	}
	if len(name) > MaxJobNameLen {
		return fmt.Errorf("%w: job name %q exceeds %d characters", bucket.ErrInvalidJobName, name, MaxJobNameLen)
	}
	if !jobNamePattern.MatchString(name) {
		return fmt.Errorf("%w: job name %q must be lowercase alphanumeric with optional internal underscores, start with a letter, and not start or end with underscore", bucket.ErrInvalidJobName, name)
	}
	return nil
}
