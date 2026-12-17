// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"log"

	"kive/collect"

	"github.com/spf13/cobra"
)

var workerCmd = &cobra.Command{
	Use:   "worker",
	Short: "Worker operations over SSH",
	Run: func(cmd *cobra.Command, args []string) {
		_ = cmd.Usage()
	},
}

var workerFactsCmd = &cobra.Command{
	Use:   "facts",
	Short: "Probe worker memory and CPU over SSH",
	Long: `SSH to workers listed in workspace/workers.conf, read host memory and CPU
capacity, and print the discovered values.

Memory comes from /proc/meminfo (MemTotal). CPU is computed as logical cores
times per-core MHz from /proc/cpuinfo or lscpu.

By default this command does not modify workers.conf. Use --generate-workers to
write the updated workers.conf in place, then run kive build to sync the catalog.

Examples:
  kive worker facts
  kive worker facts --generate-workers
  kive worker facts -w 10.0.0.1,10.0.0.2 -c 2
  kive worker facts -l prod`,
	Run: runWorkerFacts,
}

var workerUptimeCmd = &cobra.Command{
	Use:   "uptime",
	Short: "Print worker clock, boot time, and uptime over SSH",
	Long: `SSH to workers listed in workspace/workers.conf and print each host's
local clock, boot time, and uptime.

Examples:
  kive worker uptime
  kive worker uptime -w 10.0.0.1,10.0.0.2 -c 2
  kive worker uptime -l prod`,
	Run: runWorkerUptime,
}

var workerSysstatCmd = &cobra.Command{
	Use:   "sysstat",
	Short: "Print worker sysstat snapshot over SSH",
	Long: `SSH to workers listed in workspace/workers.conf and print a short sysstat
snapshot (sar, mpstat, iostat, pidstat). Hosts without sysstat tools report
status="missing" and still succeed.

Examples:
  kive worker sysstat
  kive worker sysstat -w 10.0.0.1,10.0.0.2 -c 2
  kive worker sysstat -l prod`,
	Run: runWorkerSysstat,
}

var workerSetupCmd = &cobra.Command{
	Use:   "setup",
	Short: "Install missing deploy prerequisites on workers",
	Long: `SSH to workers listed in workspace/workers.conf and install missing
deploy tools (python3, make, rsync, bash, timeout, podman; sudo when
ssh.use_sudo is true), enable podman.service and podman.socket, create
/opt/kive owned by ssh.user, and apply the host profile. Setup always runs
as root (sudo -n when the SSH user is not root).

kive deploy runs the same setup on catalog workers before the generation bump.
Run setup without a deploy to pre-warm workers, or after changing host_profile
overcommit_memory or overcommit_ratio in kive.conf. overcommit_memory("unmanaged")
leaves the live overcommit sysctls unchanged.

Workers that already have every tool print ready and do not call a package
manager. Hosts without a pin in data/.ssh/known_hosts are trusted via
ssh-keyscan first (trusted <ip>); already-pinned hosts are not scanned again.
The command is idempotent and safe to run in production.

Use kive worker trust --force after a worker reinstall or host key rotation.

Examples:
  kive worker setup
  kive worker setup -w 10.0.0.1,10.0.0.2 -c 2
  kive worker setup -l prod`,
	Run: runWorkerSetup,
}

var workerTrustCmd = &cobra.Command{
	Use:   "trust",
	Short: "Pin SSH host keys for workers",
	Long: `Capture each worker's SSH host key with ssh-keyscan and store it in
data/.ssh/known_hosts. Subsequent kive SSH connections verify keys against this file.

Run from a trusted network when adding workers. Re-run with --force after a
legitimate worker reinstall or host key rotation.

Examples:
  kive worker trust
  kive worker trust -w 10.0.0.1
  kive worker trust --force`,
	Run: runWorkerTrust,
}

func runWorkerFacts(cmd *cobra.Command, _ []string) {
	opts := workerOptions(cmd)
	if err := collect.Execute(opts); err != nil {
		log.Println(err)
		cliExit(1)
	}
}

func runWorkerUptime(cmd *cobra.Command, _ []string) {
	opts := workerOptions(cmd)
	if err := collect.ExecuteUptime(opts); err != nil {
		log.Println(err)
		cliExit(1)
	}
}

func runWorkerSysstat(cmd *cobra.Command, _ []string) {
	opts := workerOptions(cmd)
	if err := collect.ExecuteSysstat(opts); err != nil {
		log.Println(err)
		cliExit(1)
	}
}

func runWorkerSetup(cmd *cobra.Command, _ []string) {
	opts := workerOptions(cmd)
	if err := collect.ExecuteSetup(opts); err != nil {
		log.Println(err)
		cliExit(1)
	}
}

func runWorkerTrust(cmd *cobra.Command, _ []string) {
	opts := workerOptions(cmd)
	force, _ := cmd.Flags().GetBool("force")
	if err := collect.ExecuteTrust(opts, force); err != nil {
		log.Println(err)
		cliExit(1)
	}
}

func workerOptions(cmd *cobra.Command) collect.Options {
	flags := cmd.Flags()
	workerCSV, _ := flags.GetString("workers")
	labelCSV, _ := flags.GetString("labels")
	concurrency, _ := flags.GetInt("concurrency")
	ignoreFailure, _ := flags.GetBool("ignore-failure")
	generateWorkers, _ := flags.GetBool("generate-workers")
	return collect.Options{
		WorkerCSV:       workerCSV,
		LabelCSV:        labelCSV,
		Concurrency:     concurrency,
		IgnoreFailure:   ignoreFailure,
		GenerateWorkers: generateWorkers,
	}
}

func bindWorkerTargetFlags(cmd *cobra.Command) {
	cmd.Flags().StringP("workers", "w", "", "Comma-separated worker IPs")
	cmd.Flags().StringP("labels", "l", "", "Comma-separated worker labels")
	cmd.Flags().IntP("concurrency", "c", 1, "Workers to probe in parallel")
	cmd.Flags().Bool("ignore-failure", false, "Continue when some workers fail; print partial results")
}

func init() {
	kiveCmd.AddCommand(workerCmd)
	workerCmd.AddCommand(workerFactsCmd)
	workerCmd.AddCommand(workerUptimeCmd)
	workerCmd.AddCommand(workerSysstatCmd)
	workerCmd.AddCommand(workerSetupCmd)
	workerCmd.AddCommand(workerTrustCmd)
	bindWorkerTargetFlags(workerFactsCmd)
	bindWorkerTargetFlags(workerUptimeCmd)
	bindWorkerTargetFlags(workerSysstatCmd)
	bindWorkerTargetFlags(workerSetupCmd)
	bindWorkerTargetFlags(workerTrustCmd)
	workerFactsCmd.Flags().Bool("generate-workers", false, "Write updated facts to workspace/workers.conf in place")
	workerTrustCmd.Flags().Bool("force", false, "Replace existing host key entries")
}
