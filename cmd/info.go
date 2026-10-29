// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"kive/cat"

	"github.com/spf13/cobra"
)

var infoCmd = &cobra.Command{
	Use:   "info",
	Short: "Information about the bucket",
	Run: func(cmd *cobra.Command, args []string) {
		err := cat.Info()
		if err != nil {
			cliFatalln(err)
		}
	},
}

func init() {
	kiveCmd.AddCommand(infoCmd)
}
