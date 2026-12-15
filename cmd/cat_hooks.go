// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"kive/cat"

	"github.com/spf13/cobra"
)

var catHooksCmd = &cobra.Command{
	Use:   "hooks",
	Short: "Shows manifest hooks from the catalog",
	Run: func(cmd *cobra.Command, args []string) {
		err := cat.Hooks()
		if err != nil {
			cliFatalln(err)
		}
	},
}

func init() {
	catCmd.AddCommand(catHooksCmd)
}
