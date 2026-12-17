// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"context"

	"kive/bucket"
	"kive/gc"

	"github.com/spf13/cobra"
)

var gcExecuteOptionsFn = gc.ExecuteOptions

var gcCmd = &cobra.Command{
	Use:   "gc",
	Short: "Cleanup unused objects in the bucket",
	Long:  "Removes soft-deleted allocations from kive.db, purges KV references for removed allocations, deletes worker data/logs/bin for removed allocations, purges old key_value history, and prunes old logs/runs/ session directories.",
	Run: func(cmd *cobra.Command, args []string) {
		var retainDays int
		if cmd.Flags().Changed("retain-days") {
			retainDays, _ = cmd.Flags().GetInt("retain-days")
		} else {
			var err error
			retainDays, err = bucket.KVRetainDaysFromConfig()
			if err != nil {
				cliFatalln(err)
			}
		}
		force, _ := cmd.Flags().GetBool("force")
		if err := gcExecuteOptionsFn(context.Background(), gc.Options{
			RetainDays: retainDays,
			Force:      force,
		}); err != nil {
			cliFatalln(err)
		}
	},
}

func init() {
	kiveCmd.AddCommand(gcCmd)
	gcCmd.Flags().Int("retain-days", bucket.DefaultKVRetainDays, "Days to retain deleted KV rows before purge (overrides bucket.conf kv_retain_days; 0 = aggressive)")
	gcCmd.Flags().Bool("force", false, "Remove worker job trees for removed allocations that are still applied (run kive deploy first unless forcing)")
}
