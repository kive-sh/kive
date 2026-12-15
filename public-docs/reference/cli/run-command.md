---
title: "`kive run_command`"
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


**run_command** runs an arbitrary shell command on one or more workers over SSH from the kive CLI host.

## CLI

```bash
kive run_command [command] [flags]
```

Provide the command as an argument, or use **`--script <name>`** to run **`workspace/commands/<name>.sh`**. Named scripts are authored in the bucket workspace, indexed by **`kive build`**, and installed on serve buckets only via **`kive push`**. Use **`--list`** to print available script names. Working directory on workers is the bucket dir when deployed.

| Flag | Description |
|------|-------------|
| `--script` | `-s` | Named script under `workspace/commands/<name>.sh` (mutually exclusive with the command argument). |
| `--list` | | Print available script names and exit (no SSH). |
| `--workers` | `-w` | Comma-separated worker IPs (default: all workers). |
| `--labels` | `-l` | Comma-separated worker labels. |
| `--concurrency` | `-c` | Max concurrent SSH sessions (`--health_check`: workers per batch). Default 1; server API rejects values above **64**. With **`--rolling`**, the default does not apply: omit **`-c`** and each job uses **`max_concurrent_restarts`**. An explicit **`-c`** caps how many hosts are patched in one wave. |
| `--health_check` | | After each concurrency batch, wait for worker SSH and job health checks to pass. Catalog SSH retries once per second up to **`health.wait_seconds`** (default 180; **`0`** = single attempt) and overlaps job checks. Manifest `health_check` with no `wait` uses **60** attempts at **2s**; otherwise job checks use **`health.wait_seconds`** in `kive.conf` (default 180). Cannot be combined with **`--rolling`**. |
| `--ignore-failure` | | Continue when some workers fail the command; log partial results. Can be combined with **`--health_check`** (useful for reboot). Cannot be combined with **`--rolling`**. |
| `--rolling` | | Stop deployed jobs on each wave, run the command, wait for SSH, start those jobs, and health-check every deployed job before the next wave. Hosts still come from **`--workers`** or **`--labels`**. Wave membership comes from the jobs allocated on those hosts: each job nominates up to **`max_concurrent_restarts`** hosts in **`rollout_order`**, and a host is accepted only when every job with two or more active allocations keeps at least **`min_allocations_count`** (or 1 when that minimum is unset) outside the wave. Jobs on different hosts share a wave. A host that runs several jobs is patched once. A remote non-zero exit restarts that wave's jobs and stops the rollout. An SSH drop (reboot) waits for the host to return. The Run command page posts the same **`rolling`** field. |

Examples:

```bash
kive run_command "uptime"
kive run_command -s prebuild
kive run_command -s staged --workers 10.0.0.1,10.0.0.2
kive run_command "df -h /opt/kive" --workers 10.0.0.1,10.0.0.2
kive run_command "hostname" --concurrency 4
kive run_command "uptime" --ignore-failure
kive run_command --rolling -l worker -- "sudo apt-get -y upgrade && sudo shutdown -r now"
kive run_command --list
```

## Exit code

Exit **0** when every selected worker succeeds. Exit **1** when any worker fails (including with **`--ignore-failure`**, which still runs reachable workers and writes their logs before reporting failures).

## Prerequisites

- Initialized bucket with workers in `workspace/workers.conf` and a prior **`kive build`**.
- SSH key at `secrets/<ssh_key>` (from `kive.conf`) authorized on workers.
- Host tools: `bash`, `ssh` (checked before SSH).
- Target workers must have `bash` and `timeout` on `PATH` (`sudo` when `ssh.use_sudo` is true).

## Notes

- Commands run on workers as the configured **`ssh.user`** (default `agent`).
- **Working directory:** scripts start in the worker's bucket directory **`/opt/kive/$BUCKET_ID`**, so relative paths like `jobs/<job>/...` resolve directly. If the bucket has not been deployed yet (no such directory), it falls back to the SSH login directory so host-bootstrap commands still work.
- **`BUCKET_ID`** and **`WORKER_IP`** are exported into every script.
- **Concurrency:** without **`--health_check`**, at most **`-c`** workers run at once; the next worker starts as soon as a slot frees (command output streams to the terminal as each worker runs). With **`--health_check`**, workers run in fixed batches of **`-c`**. After each batch, catalog worker SSH is retried (1s apart, **`health.wait_seconds`**) in parallel with job checks until both pass.
- **`--rolling`:** hosts still come from **`--workers`** or **`--labels`**. After that selection, kive reads which deployed jobs sit on those hosts. Each job may nominate up to **`max_concurrent_restarts`** hosts in **`rollout_order`**. A host joins the wave only when every job with two or more active allocations still has at least **`min_allocations_count`** allocations outside the wave (1 when that minimum is unset). A job with a single allocation may be stopped. Jobs on different hosts are patched in the same wave. A shared host is patched once and removed from every job's queue. The wave stops those jobs (dependents first), runs the command on the hosts in parallel, waits for SSH, starts the jobs (dependencies first), then health-checks every deployed job. A script exit restarts the wave and stops the rollout. An SSH drop is treated as a reboot and waits for the host. Kive does not switch a Patroni primary or a ZooKeeper leader; put replicas first in **`rollout_order`**. The Run command page checkbox posts the same **`rolling`** field. Leave its host cap empty for per-job width, or set a number to match **`-c`**.
- With **`--ignore-failure`**, worker command output still streams for reachable workers; each failure is printed to stderr as it happens, and failures are reported again at exit. **`--ignore-failure`** may be combined with **`--health_check`** (for example reboot: ignore the dropped SSH session, then wait for health). **`--rolling`** cannot be combined with **`--health_check`** or **`--ignore-failure`**.
- This is separate from **hooks** (`pre_deploy`, `job_control`, etc.) which use the runtime API and job workspaces.
