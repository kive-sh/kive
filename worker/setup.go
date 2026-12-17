// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package worker

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"

	"kive/bucket"
	"kive/prereq"
	"kive/utils"
)

// SetupWorker installs missing deploy tools on one worker and writes
// "<ip> ready" or "<ip> installed: <tools>" to w.
func SetupWorker(ctx context.Context, rt *bucket.Runtime, workerIP string, useSudo bool, profile prereq.HostProfileOptions, w io.Writer) error {
	bucketUser, err := setupBucketUser()
	if err != nil {
		return err
	}
	status, err := runWorkerSetupScript(ctx, rt, workerIP, prereq.BuildWorkerInstallScript(useSudo, profile, bucketUser))
	if err != nil {
		return err
	}
	if w != nil {
		if len(status.Installed) > 0 {
			fmt.Fprintf(w, "%s installed: %s\n", workerIP, strings.Join(status.Installed, " "))
		} else {
			fmt.Fprintf(w, "%s ready\n", workerIP)
		}
	}
	return nil
}

func runWorkerSetupScript(ctx context.Context, rt *bucket.Runtime, workerIP, script string) (prereq.InstallStatus, error) {
	if err := ctx.Err(); err != nil {
		return prereq.InstallStatus{}, err
	}
	output, err := runSetupScriptFn(ctx, rt, workerIP, script)
	status, ok := prereq.ParseWorkerInstallOutput(output)
	if len(status.Missing) > 0 {
		return status, &PrerequisitesError{WorkerIP: workerIP, Missing: status.Missing}
	}
	if err != nil {
		if ctx.Err() != nil {
			return status, ctx.Err()
		}
		detail := strings.TrimSpace(output)
		if detail == "" {
			detail = err.Error()
		}
		return status, fmt.Errorf("worker %s: %s", workerIP, detail)
	}
	if !ok || (!status.Ready && len(status.Installed) == 0) {
		return status, fmt.Errorf("worker %s: prerequisite setup returned no status", workerIP)
	}
	return status, nil
}

// SetupWorkersParallel installs deploy prerequisites on workers with bounded concurrency.
func SetupWorkersParallel(ctx context.Context, rt *bucket.Runtime, workerIPs []string, useSudo bool, profile prereq.HostProfileOptions, concurrency int, w io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(workerIPs) == 0 {
		return nil
	}
	if concurrency < 1 {
		return fmt.Errorf("%w: concurrency must be at least 1", bucket.ErrWorkerPrerequisites)
	}
	if err := ValidateSSHConfig(); err != nil {
		return fmt.Errorf("%w: %s", bucket.ErrWorkerPrerequisites, err.Error())
	}
	if err := EnsureSSHStateDir(); err != nil {
		return err
	}

	workerIPs = utils.Unique(workerIPs)

	newlyTrusted, err := TrustUntrustedHostsContext(ctx, rt, workerIPs, concurrency)
	if err != nil {
		return err
	}
	if w != nil {
		for _, ip := range newlyTrusted {
			fmt.Fprintf(w, "trusted %s\n", ip)
		}
	}
	if err := CheckTrustedHostsContext(ctx, workerIPs); err != nil {
		return err
	}
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		errs      []error
		sem       = make(chan struct{}, concurrency)
		cancelled error
		out       io.Writer
	)
	if w != nil {
		out = lockedWriter{mu: &mu, w: w}
	}
	for _, workerIP := range workerIPs {
		if err := ctx.Err(); err != nil {
			cancelled = err
			break
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			cancelled = ctx.Err()
		}
		if cancelled != nil {
			break
		}
		wg.Add(1)
		go func(ip string) {
			defer wg.Done()
			defer func() { <-sem }()
			err := SetupWorker(ctx, rt, ip, useSudo, profile, out)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, err)
			}
		}(workerIP)
	}
	wg.Wait()
	return prerequisitesResult(ctx, cancelled, errs)
}

// prerequisitesResult reports cancellation first, keeping real worker
// failures that happened before the cancel.
func prerequisitesResult(ctx context.Context, cancelled error, errs []error) error {
	if cancelled == nil {
		cancelled = ctx.Err()
	}
	if cancelled != nil {
		errs = utils.NonContextErrors(errs)
		if len(errs) == 0 {
			return cancelled
		}
		return utils.CancelResult(cancelled, fmt.Errorf("%w:\n%s", bucket.ErrWorkerPrerequisites, joinPrerequisiteErrors(errs)))
	}
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("%w:\n%s", bucket.ErrWorkerPrerequisites, joinPrerequisiteErrors(errs))
}

// setupRemoteCommand runs the setup script as root without remote timeout.
// timeout is one of the tools the script may need to install.
func setupRemoteCommand() string {
	return `sh -c 'if [ "$(id -u)" -eq 0 ]; then exec sh -s; else exec sudo -n -E sh -s; fi'`
}

func setupBucketUser() (string, error) {
	user, _, _, err := sshSettingsFromConf()
	if err != nil {
		return "", err
	}
	return user, nil
}

var runSetupScriptFn = runSetupScript

func runSetupScript(ctx context.Context, rt *bucket.Runtime, workerIP, script string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	user, keyPath, _, err := sshSettingsFromConf()
	if err != nil {
		return "", err
	}
	if err := EnsureSSHStateDir(); err != nil {
		return "", err
	}
	args := SSHClientArgs(keyPath, workerIP)
	args = append(args, sshTarget(user, workerIP), setupRemoteCommand())

	execCtx, cancel := contextWithRemoteTimeout(ctx)
	defer cancel()

	cmd := exec.CommandContext(execCtx, "ssh", args...)
	cmd.Stdin = strings.NewReader(script)
	if rt != nil {
		return rt.RunCommandCapture(workerIP, bucket.CommandContext{
			Phase:  "validate",
			Action: "prerequisites",
		}, cmd)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), WrapSSHError(workerIP, err, string(out))
	}
	return string(out), nil
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
