// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"kive/cat"

	"github.com/spf13/cobra"
)

var catDeployHistoryCmd = &cobra.Command{
	Use:   "deploy-history",
	Short: "Show overall deploy history with per-job outcomes",
	Long: `Show newest-first deploy history recorded by non-dry-run kive deploy.

Each row is one overall deploy (generation / run_id). The jobs column summarizes
per-job outcomes: skipped, deployed, failed, or aborted.

Use --jobs to show only deploys that touched those jobs (comma-separated).
Use --limit to bound how many overall deploys are listed (default 50).`,
	Run: func(cmd *cobra.Command, args []string) {
		flags := cmd.Flags()
		jobsStr, _ := flags.GetString("jobs")
		limit, _ := flags.GetInt("limit")
		if err := cat.DeployHistory(jobsStr, limit); err != nil {
			cliFatalln(err)
		}
	},
}

func init() {
	catCmd.AddCommand(catDeployHistoryCmd)
	catDeployHistoryCmd.Flags().String("jobs", "", "Comma-separated job names")
	catDeployHistoryCmd.Flags().Int("limit", 50, "Maximum overall deploys to list")
}
