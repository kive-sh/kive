// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"kive/cat"

	"github.com/spf13/cobra"
)

var catWorkersCmd = &cobra.Command{
	Use:   "workers",
	Short: "Shows available workers",
	Run: func(cmd *cobra.Command, args []string) {
		err := cat.Workers()
		if err != nil {
			cliFatalln(err)
		}
	},
}

func init() {
	catCmd.AddCommand(catWorkersCmd)
}
