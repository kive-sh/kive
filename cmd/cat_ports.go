// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"kive/cat"

	"github.com/spf13/cobra"
)

var catPortsCmd = &cobra.Command{
	Use:   "ports",
	Short: "Shows available ports",
	Run: func(cmd *cobra.Command, args []string) {
		flags := cmd.Flags()
		jobsStr, _ := flags.GetString("jobs")
		workersStr, _ := flags.GetString("workers")
		listeners, _ := flags.GetBool("listeners")

		err := cat.Ports(jobsStr, workersStr, listeners)
		if err != nil {
			cliFatalln(err)
		}
	},
}

func init() {
	catCmd.AddCommand(catPortsCmd)
	catPortsCmd.Flags().String("jobs", "", "comma separated jobs")
	catPortsCmd.Flags().String("workers", "", "comma separated workers")
	catPortsCmd.Flags().Bool("listeners", false, "show allocation listener endpoints (worker_ip × port)")
}
