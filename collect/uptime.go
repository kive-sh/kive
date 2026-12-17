// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package collect

import (
	"context"
	"fmt"
	"strings"

	"kive/bucket"
	"kive/workspace"
)

const uptimeScript = `set -eu
date_fmt='%Y-%m-%d %H:%M:%S %z'
printf 'date=%s\n' "$(date "+${date_fmt}")"

boot=""
btime=$(awk '/^btime / {print $2; exit}' /proc/stat)
if [ -n "${btime}" ]; then
  boot=$(date -d "@${btime}" "+${date_fmt}" 2>/dev/null || true)
fi
if [ -z "${boot}" ] && command -v uptime >/dev/null 2>&1; then
  boot=$(uptime -s 2>/dev/null || true)
fi
if [ -z "${boot}" ]; then
  echo "boot timestamp unavailable" >&2
  exit 1
fi
printf 'boot=%s\n' "${boot}"

if command -v uptime >/dev/null 2>&1; then
  printf 'uptime=%s\n' "$(uptime -p 2>/dev/null || uptime)"
else
  secs=$(awk '{print int($1)}' /proc/uptime)
  days=$(( secs / 86400 ))
  hours=$(( (secs % 86400) / 3600 ))
  minutes=$(( (secs % 3600) / 60 ))
  printf 'uptime=up %d days, %d hours, %d minutes\n' "${days}" "${hours}" "${minutes}"
fi
`

type uptimeProbeResult struct {
	Date   string
	Boot   string
	Uptime string
}

// ExecuteUptime probes workers and prints host clock, boot time, and uptime as each worker responds.
func ExecuteUptime(opts Options) error {
	return ExecuteUptimeContext(context.Background(), opts)
}

// ExecuteUptimeContext probes uptime with cancellation.
func ExecuteUptimeContext(ctx context.Context, opts Options) error {
	rt, err := setupWorkerRuntimeFn("", bucket.RunContextFrom(ctx, "worker", 0))
	if err != nil {
		return err
	}
	return runWorkerSubcommand(rt, "uptime", func() error {
		// Stream formatted lines as probes complete; do not also reprint a summary
		// (that duplicated each host's uptime= line).
		return executeCollect(ctx, rt, opts, "uptime", probeUptime(ctx, rt), printUptimeResult, nil, nil)
	})
}

func probeUptime(ctx context.Context, rt *bucket.Runtime) func(string) (uptimeProbeResult, error) {
	return func(workerIP string) (uptimeProbeResult, error) {
		output, err := runRemoteScriptCombinedLogged(ctx, rt, workerIP, bucket.CommandContext{
			Phase:  "worker",
			Action: "uptime",
			Quiet:  true, // raw script stdout is reformatted by printUptimeResult
		}, strings.NewReader(uptimeScript))
		if err != nil {
			return uptimeProbeResult{}, err
		}

		parsed, err := parseUptimeOutput(output)
		if err != nil {
			return uptimeProbeResult{}, err
		}
		return parsed, nil
	}
}

func parseUptimeOutput(output string) (uptimeProbeResult, error) {
	values := make(map[string]string)
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		values[strings.ToLower(strings.TrimSpace(key))] = strings.TrimSpace(value)
	}

	date := values["date"]
	boot := values["boot"]
	uptime := normalizeUptimeOutput(values["uptime"])
	if date == "" {
		return uptimeProbeResult{}, fmt.Errorf("probe output missing date")
	}
	if boot == "" {
		return uptimeProbeResult{}, fmt.Errorf("probe output missing boot")
	}
	if uptime == "" {
		return uptimeProbeResult{}, fmt.Errorf("probe output missing uptime")
	}
	return uptimeProbeResult{Date: date, Boot: boot, Uptime: uptime}, nil
}

func normalizeUptimeOutput(output string) string {
	lines := strings.Split(output, "\n")
	parts := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			parts = append(parts, line)
		}
	}
	return strings.Join(parts, " ")
}

func printUptimeResult(host string, result uptimeProbeResult) {
	fmt.Printf("%s date=%q boot=%q uptime=%q\n", host, result.Date, result.Boot, result.Uptime)
}

func printDiscoveredUptime(_ []workspace.WorkerRecord, probedWorkers []workspace.WorkerRecord, values map[string]uptimeProbeResult) error {
	for _, w := range probedWorkers {
		host := strings.TrimSpace(w.Host)
		result, ok := values[host]
		if !ok {
			continue
		}
		printUptimeResult(host, result)
	}
	return nil
}
