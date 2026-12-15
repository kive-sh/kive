// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"github.com/spf13/cobra"
	"kive/cat"
)

var catAllocationsCmd = &cobra.Command{
	Use:   "allocations",
	Short: "Shows available allocations",
	Run: func(cmd *cobra.Command, args []string) {
		flags := cmd.Flags()
		jobsStr, _ := flags.GetString("jobs")
		workersStr, _ := flags.GetString("workers")

		err := cat.Allocations(jobsStr, workersStr)
		if err != nil {
			cliFatalln(err)
		}
	},
}

func init() {
	catCmd.AddCommand(catAllocationsCmd)
	catAllocationsCmd.Flags().String("workers", "", "comma separated workers")
	catAllocationsCmd.Flags().String("jobs", "", "comma separated jobs")
}
