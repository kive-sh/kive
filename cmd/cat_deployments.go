// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"kive/cat"

	"github.com/spf13/cobra"
)

var catDeploymentsCmd = &cobra.Command{
	Use:   "deployments",
	Short: "Show allocation content hashes and rollout state",
	Long: `Show pending_hash and applied_hash per allocation for deploy debugging.

Use --jobs and --workers to filter (comma-separated, same as kive cat allocations).
Use --active to show only allocations deploy would target (removed=0, disabled=0).

Rollout: removed, disabled (catalog flags), or new, restart, promoted, health_failed (hash state).`,
	Run: func(cmd *cobra.Command, args []string) {
		flags := cmd.Flags()
		jobsStr, _ := flags.GetString("jobs")
		workersStr, _ := flags.GetString("workers")
		activeOnly, _ := flags.GetBool("active")

		if err := cat.Deployments(jobsStr, workersStr, activeOnly); err != nil {
			cliFatalln(err)
		}
	},
}

func init() {
	catCmd.AddCommand(catDeploymentsCmd)
	catDeploymentsCmd.Flags().String("jobs", "", "Comma-separated job names")
	catDeploymentsCmd.Flags().String("workers", "", "Comma-separated worker IPs")
	catDeploymentsCmd.Flags().Bool("active", false, "Show only active allocations (removed=0, disabled=0)")
}
