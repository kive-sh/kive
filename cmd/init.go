// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"kive/initialize"

	"github.com/spf13/cobra"
)

var initCmd = &cobra.Command{
	Use:   "init",
	Short: "Initialize the bucket",
	Long: `Create a new kive bucket in the current directory, or refresh an existing one.

The first run creates kive.db, workspace layout, secrets, and tmp staging directories.
If data/kive.db exists with an incompatible schema version, remove it and run init again
(workspace and secrets may remain). Re-running init on a current schema is a no-op for the DB.`,
	Run: func(cmd *cobra.Command, args []string) {
		if err := initialize.Execute(); err != nil {
			cliFatalln(err)
		}
	},
}

func init() {
	kiveCmd.AddCommand(initCmd)
}
