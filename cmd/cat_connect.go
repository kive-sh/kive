// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"kive/cat"

	"github.com/spf13/cobra"
)

var (
	catConnectJobs string
	catConnectApp  string
)

var catConnectCmd = &cobra.Command{
	Use:   "connect",
	Short: "Show client connection cards (manifest connect blocks)",
	Run: func(cmd *cobra.Command, args []string) {
		if err := cat.Connect(catConnectJobs, catConnectApp); err != nil {
			cliFatalln(err)
		}
	},
}

func init() {
	catCmd.AddCommand(catConnectCmd)
	catConnectCmd.Flags().StringVar(&catConnectJobs, "jobs", "", "Comma-separated job filter")
	catConnectCmd.Flags().StringVar(&catConnectApp, "app", "", "Application name for client certificate filenames in snippets")
}
