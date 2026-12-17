// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"fmt"
	"os"

	"kive/build"

	"github.com/spf13/cobra"
)

var buildCmd = &cobra.Command{
	Use:   "build",
	Short: "Plan and build objects in the bucket",
	Run: func(cmd *cobra.Command, args []string) {
		deleteSecretsKV, _ := cmd.Flags().GetBool("delete-secrets-kv")
		if err := build.Execute(build.Options{
			DeleteSecretsKV: deleteSecretsKV,
		}); err != nil {
			fmt.Fprintln(os.Stderr, formatCommandError("build", err))
			cliExit(1)
		}
	},
}

func init() {
	kiveCmd.AddCommand(buildCmd)
	buildCmd.Flags().Bool(
		"delete-secrets-kv",
		false,
		"Force delete vars/job/<job> and secrets/job/<job> for workspace jobs with no active allocations",
	)
}
