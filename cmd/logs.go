// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"kive/logs"

	"github.com/spf13/cobra"
)

var logsCmd = &cobra.Command{
	Use:   "logs",
	Short: "Read structured bucket logs",
}

var logsShowCmd = &cobra.Command{
	Use:   "show",
	Short: "Show filtered structured log lines",
	Run: func(cmd *cobra.Command, args []string) {
		flags := cmd.Flags()
		worker, _ := flags.GetString("worker")
		runID, _ := flags.GetString("run")
		job, _ := flags.GetString("job")
		phase, _ := flags.GetString("phase")
		event, _ := flags.GetString("event")
		kiveCmd, _ := flags.GetString("kive")
		tail, _ := flags.GetInt("tail")
		format, _ := flags.GetString("format")
		runDir, _ := flags.GetBool("run-dir")

		err := logs.Show(logs.ShowOptions{
			Worker:  worker,
			RunID:   runID,
			Job:     job,
			Phase:   phase,
			Event:   event,
			KiveCmd: kiveCmd,
			Tail:    tail,
			RunDir:  runDir,
			Format:  format,
		})
		if err != nil {
			cliFatalln(err)
		}
	},
}

func init() {
	kiveCmd.AddCommand(logsCmd)
	logsCmd.AddCommand(logsShowCmd)

	logsShowCmd.Flags().String("worker", "", "filter by worker IP")
	logsShowCmd.Flags().String("run", "", "filter by run id (UUID prefix match on aggregate logs)")
	logsShowCmd.Flags().String("job", "", "filter by job name")
	logsShowCmd.Flags().String("phase", "", "filter by phase (reconcile, rsync, rollout, ...)")
	logsShowCmd.Flags().String("event", "", "filter by event (command_begin, deploy_skip, run_begin, ...)")
	logsShowCmd.Flags().String("kive", "", "filter by kive command (deploy, job, build, run_command, worker, gc)")
	logsShowCmd.Flags().Int("tail", 0, "print only the last N matching lines (human: last N events and command blocks)")
	logsShowCmd.Flags().Bool("run-dir", false, "read logs/runs/<run>/ instead of aggregate logs (requires --run; run id may be a unique prefix)")
	logsShowCmd.Flags().String("format", logs.FormatRaw, "output format: raw (structured lines) or human (grouped blocks)")
}
