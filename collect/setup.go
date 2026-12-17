// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package collect

import (
	"context"
	"os"
	"strings"

	"kive/bucket"
	"kive/prereq"
	"kive/worker"
	"kive/workspace"
)

// ExecuteSetup installs missing deploy prerequisites on workers over SSH.
func ExecuteSetup(opts Options) error {
	return ExecuteSetupContext(context.Background(), opts)
}

// ExecuteSetupContext installs deploy prerequisites with cancellation.
func ExecuteSetupContext(ctx context.Context, opts Options) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Concurrency < 1 {
		return errConcurrencyTooLow()
	}
	if opts.WorkerCSV != "" && opts.LabelCSV != "" {
		return errWorkersAndLabelsTogether()
	}

	rt, err := setupWorkerRuntimeFn("", bucket.RunContextFrom(ctx, "worker", 0))
	if err != nil {
		return err
	}
	return runWorkerSubcommand(rt, "setup", func() error {
		if err := prereq.CheckLocalRunCommand(); err != nil {
			return err
		}
		workers, err := workspace.ReadWorkersFile()
		if err != nil {
			return err
		}
		if len(workers) == 0 && opts.WorkerCSV == "" && opts.LabelCSV == "" {
			return errNoWorkersConfigured()
		}
		targetWorkers, err := selectTargetWorkers(workers, opts.WorkerCSV, opts.LabelCSV)
		if err != nil {
			return err
		}
		if len(targetWorkers) == 0 {
			return errNoTargetWorkers()
		}
		targetHosts := make([]string, 0, len(targetWorkers))
		for _, w := range targetWorkers {
			targetHosts = append(targetHosts, strings.TrimSpace(w.Host))
		}
		conf, err := bucket.GetKiveConf()
		if err != nil {
			return err
		}
		profile, err := worker.HostProfileFromKiveConf()
		if err != nil {
			return err
		}
		return worker.SetupWorkersParallel(ctx, rt, targetHosts, conf.UseSUDO, profile, opts.Concurrency, os.Stdout)
	})
}
