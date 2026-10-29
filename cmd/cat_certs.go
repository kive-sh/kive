// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"kive/cat"

	"github.com/spf13/cobra"
)

var catCertsCmd = &cobra.Command{
	Use:   "certs",
	Short: "List TLS certificates and expiration dates",
	Run: func(cmd *cobra.Command, args []string) {
		flags := cmd.Flags()
		jobsStr, _ := flags.GetString("jobs")
		workersStr, _ := flags.GetString("workers")

		if err := cat.Certs(jobsStr, workersStr); err != nil {
			cliFatalln(err)
		}
	},
}

func init() {
	catCmd.AddCommand(catCertsCmd)
	catCertsCmd.Flags().String("jobs", "", "Comma-separated job names")
	catCertsCmd.Flags().String("workers", "", "Comma-separated worker IPs")
}
