// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package runcommand

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/healthcheck"
	"kive/jobcontrol"
	"kive/rollout"
	"kive/store"
	"kive/worker"
	"kive/workspace"
)

// rollingJob is one deployed job whose hosts may be patched.
// Queue is the selected hosts in rollout order. ActiveHosts is every active
// allocation, including hosts outside the selection, so spare capacity counts
// hosts that stay up.
type rollingJob struct {
	Name        string
	Width       int
	Required    int
	ActiveHosts []string
	Queue       []string
}

type rollingNomination struct {
	Job   string
	Hosts []string
}

type rollingWave struct {
	Hosts     []string
	Nominated []rollingNomination
	ShrunkBy  string
	ShrunkMin int
}

var (
	controlWaveFn = jobcontrol.ControlWithRuntime
	waitWaveSSHFn = healthcheck.WaitSSH
	// waitRebootSSHFn waits out a host that is rebooting. health.wait_seconds
	// can be 0, which is a single probe and returns while the port is still
	// the pre-reboot sshd or while the host is still down.
	waitRebootSSHFn = func(ctx context.Context, tx store.Tx, hosts []string) error {
		return healthcheck.WaitReboot(ctx, tx, hosts, bucket.DefaultHealthWaitSeconds)
	}
	planRollingFn           = buildRollingPlan
	getDeployableJobsFn     = data.GetDeployableJobs
	getActiveAllocsFn       = data.GetActiveAllocations
	resolveRolloutFn        = rollout.ResolveOrder
	maxConcurrentRestartsFn = workspace.GetMaxConcurrentRestarts
	loadJobManifestFn       = func(job string) (workspace.Manifest, error) {
		return workspace.Live().GetJobManifest(job)
	}
)

func buildRollingPlan(tx store.Tx, targets []string, fleetCap int) ([]rollingWave, error) {
	jobs, jobless, err := loadRollingJobs(tx, targets)
	if err != nil {
		return nil, err
	}
	return planRollingWaves(jobs, jobless, fleetCap)
}

func loadRollingJobs(tx store.Tx, targets []string) ([]rollingJob, []string, error) {
	targetSet := make(map[string]struct{}, len(targets))
	for _, host := range targets {
		targetSet[host] = struct{}{}
	}
	names, err := getDeployableJobsFn(tx)
	if err != nil {
		return nil, nil, err
	}
	covered := make(map[string]struct{})
	jobs := make([]rollingJob, 0, len(names))
	for _, name := range names {
		manifest, err := loadJobManifestFn(name)
		if err != nil {
			return nil, nil, err
		}
		active, err := getActiveAllocsFn(tx, name)
		if err != nil {
			return nil, nil, err
		}
		if len(active) == 0 {
			continue
		}
		resolved, err := resolveRolloutFn(tx, name, active)
		if err != nil {
			return nil, nil, err
		}
		queue := make([]string, 0, len(resolved.Ordered))
		for _, host := range resolved.Ordered {
			if _, ok := targetSet[host]; !ok {
				continue
			}
			queue = append(queue, host)
			covered[host] = struct{}{}
		}
		if len(queue) == 0 {
			continue
		}
		required := manifest.MinRequiredAllocations()
		if required < 1 {
			required = 1
		}
		width := maxConcurrentRestartsFn(manifest)
		if width < 1 {
			width = 1
		}
		jobs = append(jobs, rollingJob{
			Name:        name,
			Width:       width,
			Required:    required,
			ActiveHosts: append([]string(nil), active...),
			Queue:       queue,
		})
	}
	jobless := make([]string, 0)
	for _, host := range targets {
		if _, ok := covered[host]; ok {
			continue
		}
		jobless = append(jobless, host)
	}
	return jobs, jobless, nil
}

func planRollingWaves(jobs []rollingJob, jobless []string, fleetCap int) ([]rollingWave, error) {
	queues := make([][]string, len(jobs))
	for i, job := range jobs {
		queues[i] = append([]string(nil), job.Queue...)
		for _, host := range job.Queue {
			if blocker := spareBlock(host, nil, jobs); blocker != "" {
				blocked := rollingJobByName(jobs, blocker)
				return nil, fmt.Errorf("job %s has no spare allocation (%d active, min_allocations_count %d); cannot patch %s", blocker, len(blocked.ActiveHosts), blocked.Required, host)
			}
		}
	}
	remainingJobless := append([]string(nil), jobless...)

	var waves []rollingWave
	for !queuesEmpty(queues) || len(remainingJobless) != 0 {
		wave := rollingWave{}
		for i := range jobs {
			width := jobs[i].Width
			if width < 1 {
				width = 1
			}
			taken := 0
			for taken < width && len(queues[i]) > 0 {
				if fleetCap > 0 && len(wave.Hosts) >= fleetCap {
					break
				}
				host := queues[i][0]
				if blocker := spareBlock(host, wave.Hosts, jobs); blocker != "" {
					if wave.ShrunkBy == "" {
						wave.ShrunkBy = blocker
						wave.ShrunkMin = rollingJobByName(jobs, blocker).Required
					}
					break
				}
				wave.Hosts = append(wave.Hosts, host)
				nominate(&wave, jobs[i].Name, host)
				removeHost(queues, host)
				taken++
			}
		}
		for len(remainingJobless) > 0 {
			if fleetCap > 0 && len(wave.Hosts) >= fleetCap {
				break
			}
			host := remainingJobless[0]
			if spareBlock(host, wave.Hosts, jobs) != "" {
				break
			}
			wave.Hosts = append(wave.Hosts, host)
			remainingJobless = remainingJobless[1:]
		}
		if len(wave.Hosts) == 0 {
			host := firstQueuedHost(queues, remainingJobless)
			return nil, fmt.Errorf("cannot patch %s without dropping a deployed job below its minimum", host)
		}
		waves = append(waves, wave)
	}
	return waves, nil
}

func spareBlock(host string, wave []string, jobs []rollingJob) string {
	proposed := append(append([]string(nil), wave...), host)
	for _, job := range jobs {
		active := len(job.ActiveHosts)
		if active <= 1 {
			continue
		}
		down := 0
		for _, candidate := range proposed {
			if hostListed(job.ActiveHosts, candidate) {
				down++
			}
		}
		required := job.Required
		if required < 1 {
			required = 1
		}
		if active-down < required {
			return job.Name
		}
	}
	return ""
}

func nominate(wave *rollingWave, job, host string) {
	for i := range wave.Nominated {
		if wave.Nominated[i].Job == job {
			wave.Nominated[i].Hosts = append(wave.Nominated[i].Hosts, host)
			return
		}
	}
	wave.Nominated = append(wave.Nominated, rollingNomination{Job: job, Hosts: []string{host}})
}

func removeHost(queues [][]string, host string) {
	for i := range queues {
		next := queues[i][:0]
		for _, queued := range queues[i] {
			if queued != host {
				next = append(next, queued)
			}
		}
		queues[i] = next
	}
}

func queuesEmpty(queues [][]string) bool {
	for _, queue := range queues {
		if len(queue) > 0 {
			return false
		}
	}
	return true
}

func firstQueuedHost(queues [][]string, jobless []string) string {
	for _, queue := range queues {
		if len(queue) > 0 {
			return queue[0]
		}
	}
	if len(jobless) > 0 {
		return jobless[0]
	}
	return ""
}

func rollingJobByName(jobs []rollingJob, name string) rollingJob {
	for _, job := range jobs {
		if job.Name == name {
			return job
		}
	}
	return rollingJob{Name: name}
}

func hostListed(hosts []string, host string) bool {
	for _, candidate := range hosts {
		if candidate == host {
			return true
		}
	}
	return false
}

func executeRolling(ctx context.Context, tx store.Tx, rt *bucket.Runtime, bucketID string, scriptContent []byte, commandLabel string, targets []string, fleetCap int) error {
	waves, err := planRollingFn(tx, targets, fleetCap)
	if err != nil {
		return err
	}
	if len(waves) == 0 {
		return nil
	}
	cancelHealthCheck, err := prepareHealthCheckRuntimeFn(tx)
	if err != nil {
		return err
	}
	defer cancelHealthCheck()

	jobNames, err := getJobsFn(tx)
	if err != nil {
		return err
	}

	for waveNumber, wave := range waves {
		if err := ctx.Err(); err != nil {
			return err
		}
		logRollingWave(waveNumber+1, wave)
		hosts := strings.Join(wave.Hosts, ",")
		if err := stopRollingWave(ctx, tx, rt, bucketID, hosts); err != nil {
			if startErr := startRollingWave(ctx, tx, rt, bucketID, hosts); startErr != nil {
				return fmt.Errorf("%w; also failed to start jobs after stop failure: %v", err, startErr)
			}
			return err
		}

		failures := runScriptOnWorkers(ctx, rt, bucketID, scriptContent, commandLabel, wave.Hosts, len(wave.Hosts), nil)
		if err := ctx.Err(); err != nil {
			return commandResult(ctx, failures)
		}
		rebooted := sshSessionDropped(failures)
		scriptFailures := scriptExitFailures(failures)
		if len(scriptFailures) > 0 {
			scriptErr := newRunCommandError(scriptFailures)
			if startErr := startRollingWave(ctx, tx, rt, bucketID, hosts); startErr != nil {
				return fmt.Errorf("%w; also failed to start jobs after patch failure: %v", scriptErr, startErr)
			}
			return scriptErr
		}

		if rebooted {
			dropSSHControls(wave.Hosts)
			if err := waitRebootSSHFn(ctx, tx, wave.Hosts); err != nil {
				return fmt.Errorf("after rolling wave %d: %w", waveNumber+1, err)
			}
		} else if err := waitWaveSSHFn(ctx, tx, wave.Hosts); err != nil {
			return fmt.Errorf("after rolling wave %d: %w", waveNumber+1, err)
		}
		if err := startRollingWave(ctx, tx, rt, bucketID, hosts); err != nil {
			if !isSSHDrop(err) {
				return fmt.Errorf("after rolling wave %d: %w", waveNumber+1, err)
			}
			log.Printf("run_command: rolling wave %d: start lost SSH; waiting for the host to finish rebooting", waveNumber+1)
			dropSSHControls(wave.Hosts)
			if waitErr := waitRebootSSHFn(ctx, tx, wave.Hosts); waitErr != nil {
				return fmt.Errorf("after rolling wave %d: %w", waveNumber+1, waitErr)
			}
			if startErr := startRollingWave(ctx, tx, rt, bucketID, hosts); startErr != nil {
				return fmt.Errorf("after rolling wave %d: %w", waveNumber+1, startErr)
			}
		}
		if err := runJobsHealthCheck(ctx, tx, rt, true, true, jobNames, healthcheck.CheckOptions{}); err != nil {
			return fmt.Errorf("after rolling wave %d: %w", waveNumber+1, err)
		}
	}
	return nil
}

func stopRollingWave(ctx context.Context, tx store.Tx, rt *bucket.Runtime, bucketID, hosts string) error {
	return controlWaveFn(ctx, tx, rt, bucketID, jobcontrol.Request{
		WorkersCSV:      hosts,
		Target:          jobcontrol.TargetStop,
		ReverseSequence: true,
		HostSubset:      true,
	})
}

func startRollingWave(ctx context.Context, tx store.Tx, rt *bucket.Runtime, bucketID, hosts string) error {
	return controlWaveFn(ctx, tx, rt, bucketID, jobcontrol.Request{
		WorkersCSV: hosts,
		Target:     jobcontrol.TargetStart,
		HostSubset: true,
	})
}

func logRollingWave(number int, wave rollingWave) {
	log.Printf("run_command: rolling wave %d: %s", number, strings.Join(wave.Hosts, ", "))
	for _, nominated := range wave.Nominated {
		log.Printf("run_command: rolling wave %d: job %s nominated %s", number, nominated.Job, strings.Join(nominated.Hosts, ", "))
	}
	if wave.ShrunkBy != "" {
		log.Printf("run_command: rolling wave %d: width reduced to keep job %s at min_allocations_count %d", number, wave.ShrunkBy, wave.ShrunkMin)
	}
}

func sshSessionDropped(failures map[string]error) bool {
	for _, err := range failures {
		if isSSHDrop(err) {
			return true
		}
	}
	return false
}

func dropSSHControls(hosts []string) {
	for _, host := range hosts {
		worker.DropSSHControl(host)
	}
}

func scriptExitFailures(failures map[string]error) map[string]error {
	if len(failures) == 0 {
		return nil
	}
	script := make(map[string]error)
	for workerIP, err := range failures {
		if isSSHDrop(err) {
			log.Printf("run_command: worker %s closed SSH during rolling patch; waiting for it to return", workerIP)
			continue
		}
		script[workerIP] = err
	}
	if len(script) == 0 {
		return nil
	}
	return script
}

func isSSHDrop(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var exitCoder interface{ ExitCode() int }
	if errors.As(err, &exitCoder) {
		return exitCoder.ExitCode() == 255
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "exit status 255") || strings.Contains(msg, "exit 255") {
		return true
	}
	for _, needle := range []string{
		"connection reset",
		"connection refused",
		"broken pipe",
		"connection closed",
		"no route to host",
		"connection timed out",
		"timed out or connection error",
		"network is unreachable",
		"i/o timeout",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}
