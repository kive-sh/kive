// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"kive/build"
	"kive/deploy"
	"kive/utils"
	"log"

	"github.com/spf13/cobra"
)

var deployCmd = &cobra.Command{
	Use:   "deploy",
	Short: "Deploy bucket to workers",
	Run: func(cmd *cobra.Command, args []string) {
		flags := cmd.Flags()

		jobsStr, _ := flags.GetString("jobs")
		jobsFilter := utils.SplitCSV(jobsStr)

		force, _ := flags.GetBool("force")
		dryRun, _ := flags.GetBool("dry-run")
		if err := build.Execute(); err != nil {
			cliFatalln(err)
		}
		if _, err := previewAfterBuild(); err != nil {
			log.Printf("build: pending rollout preview failed: %v", err)
		}
		opts := deploy.Options{Force: force}
		if dryRun {
			result, err := dryRunDeploy(jobsFilter, opts)
			if err != nil {
				cliFatalln(err)
			}
			deploy.PrintDryRun(result)
			return
		}

		err := executeDeploy(jobsFilter, opts)
		if err != nil {
			cliFatalln(err)
		}
	},
}

var (
	previewAfterBuild = deploy.BestEffortPreviewAfterBuild
	dryRunDeploy      = deploy.DryRun
	executeDeploy     = deploy.Execute
)

func init() {
	kiveCmd.AddCommand(deployCmd)
	deployCmd.Flags().StringP("jobs", "", "", "comma seperated jobs")
	deployCmd.Flags().BoolP("dry-run", "n", false, "show whether deploy is required using allocation hashes (no changes)")
	deployCmd.Flags().Bool("force", false, "Redeploy jobs even when all allocations are already promoted; skips pre-batch health (post-batch health still required)")
}
