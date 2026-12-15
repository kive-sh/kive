// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	"kive/bucket"
)

var commandScriptNameRE = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// ValidateCommandScriptName accepts a script basename without .sh.
func ValidateCommandScriptName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("command script name is required")
	}
	if !commandScriptNameRE.MatchString(name) {
		return fmt.Errorf("invalid command script name %q (use [A-Za-z0-9_-]+)", name)
	}
	return nil
}

// ValidateCommandTree checks an optional workspace/commands tree. Missing root
// is valid. Only top-level *.sh files are accepted.
func ValidateCommandTree(root string) error {
	info, err := os.Stat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return bucket.UnexpectedError(err)
	}
	if !info.IsDir() {
		return fmt.Errorf("commands: %s is not a directory", root)
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return bucket.UnexpectedError(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		display := "commands/" + name
		if entry.IsDir() {
			return fmt.Errorf("command %q: nested directories are not supported", display)
		}
		info, err := entryInfo(entry)
		if err != nil {
			return bucket.UnexpectedError(err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("command %q: only regular *.sh files are supported", display)
		}
		if !strings.HasSuffix(name, ".sh") {
			return fmt.Errorf("command %q: only *.sh files are supported", display)
		}
		scriptName := strings.TrimSuffix(name, ".sh")
		if err := validateScriptName(scriptName); err != nil {
			return fmt.Errorf("command %q: %w", display, err)
		}
		if err := ValidateBundlePath(name); err != nil {
			return fmt.Errorf("command %q: %w", display, err)
		}
	}
	return nil
}
