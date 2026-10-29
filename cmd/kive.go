// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

// Package cmd provides interfaces to work with kive
package cmd

import (
	"log"

	"kive/bucket"
	"kive/logs"

	"github.com/spf13/cobra"
)

var cliBucketLock *bucket.ExclusiveLock

var kiveCmd = &cobra.Command{
	Use:   "kive",
	Short: "Agentless orchestrator for a local bucket",
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		if skipBucketContext(cmd) {
			return nil
		}
		if err := bucket.ResolveRoot(); err != nil {
			return err
		}
		if !skipExclusiveLock(cmd) {
			lock, err := bucket.TryExclusive(bucket.Location)
			if err != nil {
				return err
			}
			cliBucketLock = lock
		}
		if _, err := logs.PruneRunLogsFromConfig(); err != nil {
			log.Printf("logs: prune run logs: %v", err)
		}
		if err := requireCurrentSchema(cmd); err != nil {
			releaseCLIBucketLock()
			return err
		}
		return nil
	},
	PersistentPostRun: func(cmd *cobra.Command, args []string) {
		releaseCLIBucketLock()
	},
	Run: func(cmd *cobra.Command, args []string) {
		_ = cmd.Usage()
	},
}

func releaseCLIBucketLock() {
	if cliBucketLock == nil {
		return
	}
	_ = cliBucketLock.Unlock()
	cliBucketLock = nil
}

func Execute() {
	if err := kiveCmd.Execute(); err != nil {
		cliFatalln(err)
	}
}
