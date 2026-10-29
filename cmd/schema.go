// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"errors"
	"fmt"

	"kive/bucket"
	"kive/data"

	"github.com/spf13/cobra"
)

func requireCurrentSchema(cmd *cobra.Command) error {
	if skipBucketContext(cmd) {
		return nil
	}
	if err := data.CheckSchemaVersion(); err != nil {
		if errors.Is(err, bucket.ErrNotInitialized) {
			return fmt.Errorf("%w: %s", bucket.ErrNotInitialized, initBucketHint())
		}
		if errors.Is(err, bucket.ErrSchemaIncompatible) {
			return fmt.Errorf("incompatible database schema: %s (%w)", initBucketHint(), err)
		}
		return err
	}
	return nil
}

func initBucketHint() string {
	return "run kive init in the bucket directory"
}

// skipBucketContext reports commands that must not resolve a bucket root,
// prune run logs, or require a current schema (init, version, help, completion,
// server, and the internal operation worker).
func skipBucketContext(cmd *cobra.Command) bool {
	switch cmd.Name() {
	case "init", "version", "help", "completion", "server", "server-worker":
		return true
	}
	for p := cmd.Parent(); p != nil; p = p.Parent() {
		if p.Name() == "server" {
			return true
		}
	}
	// Bare `kive` (usage only; no subcommand).
	return cmd.Parent() == nil
}

// skipExclusiveLock reports commands that resolve a bucket but must not hold
// data/kive.lock for the whole process lifetime. edit is a long-running local
// UI. health_check stays in the foreground and only reads the catalog, so a
// long --wait must not block deploy, build, or other exclusive commands.
func skipExclusiveLock(cmd *cobra.Command) bool {
	switch cmd.Name() {
	case "edit", "health_check":
		return true
	default:
		return false
	}
}
