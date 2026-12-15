// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"kive/server"

	"github.com/spf13/cobra"
)

var serverWorkerCmd = &cobra.Command{
	Use:          "server-worker",
	Short:        "Run one internal server operation",
	Hidden:       true,
	SilenceUsage: true,
	Args:         cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return server.RunOperationWorker()
	},
}

func init() {
	kiveCmd.AddCommand(serverWorkerCmd)
}
