---
title: "`kive worker`"
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


**worker** manages SSH operations against hosts listed in **`workspace/workers.conf`**: pin host keys, install deploy prerequisites, probe capacity, print clock/boot/uptime, and collect sysstat snapshots.

To provision packages, SSH user, and trust on a new host, see [Prepare a worker](/guides/prepare-worker).

## CLI

```bash
kive worker trust [flags]
kive worker setup [flags]
kive worker facts [flags]
kive worker uptime [flags]
kive worker sysstat [flags]
```

| Flag | Description |
|------|-------------|
| `--workers` | `-w` | Comma-separated worker IPs (default: all entries in `workers.conf`). |
| `--labels` | `-l` | Comma-separated worker labels (any match). |
| `--concurrency` | `-c` | Workers to probe in parallel (default: 1; server API max **64**). |
| `--ignore-failure` | | **`facts`** / **`uptime`** / **`sysstat`:** continue when some workers fail; print partial results. |
| `--generate-workers` | | **`facts` only:** print updated **`workers.conf`** to stdout. |
| `--force` | | **`trust` only:** replace existing host key entries. |

Examples:

```bash
kive worker trust
kive worker trust -w 10.0.0.1 --force
kive worker setup
kive worker setup -w 10.0.0.1,10.0.0.2 -c 2
kive worker facts
kive worker facts --generate-workers > workspace/workers.conf
kive worker facts --generate-workers -w 10.0.0.1,10.0.0.2 -c 2
kive worker uptime -w 10.0.0.1,10.0.0.2 -c 2
kive worker uptime --ignore-failure
kive worker sysstat -w 10.0.0.1,10.0.0.2 -c 2
kive worker sysstat --ignore-failure
```

## Subcommands

### `kive worker trust`

Captures each worker's SSH host key with **`ssh-keyscan`** and stores hashed entries in **`data/.ssh/known_hosts`**. All subsequent kive SSH connections (deploy, rsync, job control, **`worker facts`**, etc.) verify host keys against this file.

For each host, trust prints **`trusted <ip>`** followed by OpenSSH **SHA256** fingerprints so you can validate the key out-of-band before relying on it.

Run from a trusted network when you want to pin keys before deploy, or when validating fingerprints out-of-band. **`kive deploy`** and **`kive worker setup`** automatically pin workers that are not yet in **`known_hosts`**; hosts that are already pinned are not scanned again. Re-run with **`--force`** after a legitimate worker reinstall or host key rotation.

```bash
# optional explicit trust before build/deploy
kive worker trust
kive build
kive deploy
```

If a host key is missing, other commands fail with:

```text
worker 10.0.0.1: host key not trusted. Run: kive worker trust -w 10.0.0.1
```

### `kive worker setup`

Installs missing deploy tools on each selected worker (`python3`, `make`, `rsync`, `bash`, `timeout`, `podman`; `sudo` when `ssh.use_sudo` is true), enables **`podman.service`** and **`podman.socket`** when needed, creates **`/opt/kive`** owned by **`ssh.user`**, and applies the host profile. Setup always runs as root (`sudo -n` when the SSH user is not root). Workers that already have every tool print **`ready`** and do not call a package manager. Otherwise the command prints **`installed:`** with the missing tool names and runs **`apt-get`** / **`dnf`** / **`yum`** for the mapped packages only. RHEL-family hosts also require the Quadlet generator at `/usr/lib/systemd/system-generators/podman-system-generator`.

Use the command to pre-warm workers or to apply a changed `host_profile` in `kive.conf` without deploying. **`kive deploy`** runs the same setup on catalog workers before the generation bump. Setup pins **`ssh-keyscan`** keys only for workers not yet in **`known_hosts`** (prints **`trusted <ip>`** for each new pin).

```text
host_profile {
  overcommit_memory(2);
  overcommit_ratio(80);
};
```

Omit the block for those defaults. `overcommit_memory("unmanaged")` writes the rest of the profile and leaves `vm.overcommit_memory` as the operator set it, so several buckets can share one worker. A job `host_profile` block lists what that job requires; it does not write sysctls. On a shared worker an overcommit mismatch is a warning. Other misses still stop the deploy.

The SSH user needs passwordless **`sudo -n`** for setup unless it is already root. When **`ssh.use_sudo(true)`**, deploy also needs **`sudo`** on the worker for rsync. The command is idempotent and safe to run in production. First pin on a new host still accepts whatever key is live at scan time — same caveat as manual trust from a trusted network.

```bash
kive worker setup
kive worker setup -w 10.0.0.1 -c 2
kive worker setup -l prod
```

### `kive worker facts`

Prints discovered **memory**, **cpu**, and attached **block disk** usage for each worker **as each probe completes** (completion order, not `workers.conf` order):

```text
10.0.0.1 memory="8192 mb" cpu="2400 mhz" volume="/dev/sda size=100 gb usage=45 gb usage_pct=45%" volume="/dev/nvme0n1 size=500 gb usage=120 gb usage_pct=24%"
```

Memory is **capacity**: `/proc/meminfo` MemTotal rounded **up** to whole GiB (so ~15.3–15.5 GiB boxes all report `16384 mb`). CPU is **capacity**: logical cores × per-core **max** MHz (`cpufreq` `cpuinfo_max_freq`, else `lscpu` CPU max MHz, else current `/proc/cpuinfo` `cpu MHz` as a last resort).

CPU MHz capacity is used only for Kive's aggregate placement validation. It is not a Docker limit.

Disk volumes list top-level block devices (`TYPE=disk` from `lsblk`), excluding virtual devices (`zram`, `loop`, `ram`, `fd`). For each disk, **size** is **capacity** (device bytes rounded **up** to whole SI GB, e.g. ~238 GiB NVMe → `256 gb`); **usage** sums filesystem used space across mounted partitions on that disk; **usage_pct** is usage ÷ raw device size. Volume data is **print-only** — it is not stored in `workers.conf`, the catalog, or KV.

With **`--generate-workers`**, stdout is valid **`workers.conf`**: the current file with probed **`memory`** / **`cpu`** merged in (other fields preserved). Disk volume data is **not** included in generated JSON. Redirect to update the workspace file:

```bash
kive worker facts --generate-workers > workspace/workers.conf
kive build
```

With **`-w`** / **`-l`**, only matching workers are probed; the printed JSON still includes **all** workers from the current file (unprobed entries unchanged).

With **`--generate-workers`** and **`--ignore-failure`**, successful probes are merged into the printed JSON; failures go to stderr and the exit code is **1**.

### `kive worker uptime`

Prints each worker's local clock, boot time, and uptime **as each probe completes** (completion order, not `workers.conf` order):

```text
10.0.0.1 date="2026-10-02 09:57:01 -0400" boot="2026-09-29 05:45:00 -0400" uptime="up 3 days, 4 hours, 12 minutes"
```

### `kive worker sysstat`

Runs a short **sysstat** snapshot on each worker and **streams** remote lines live (CLI / Activity), not after the full snapshot finishes. Uses **`sar`**, **`mpstat`**, **`iostat`**, and **`pidstat`** when present (CPU queue, memory, swap, per-CPU, disk, network, TCP, top processes). Output has no decorative headers — section markers only (`# cpu`, `# memory`, …).

If none of those tools are installed, the host still succeeds and streams:

```text
10.0.0.1 | STATUS=missing
```

When tools are present, sections appear as they finish (about 1s each):

```text
10.0.0.1 | # cpu
10.0.0.1 | 00:00:01      runq-sz  plist-sz   ldavg-1   ldavg-5  ldavg-15
...
10.0.0.1 | # memory
...
```

## Prerequisites

- Initialized bucket with worker **`host`** entries in **`workspace/workers.conf`**.
- Host keys pinned in **`data/.ssh/known_hosts`** (manually with **`kive worker trust`**, or automatically on first setup/deploy for unpinned workers).
- SSH key at `secrets/<ssh_key>` (from `kive.conf`, mode **`0600`**) authorized on workers.
- Host tools: `bash`, `ssh`, `ssh-keyscan` (checked before SSH).
- Target workers: Linux with `/proc/meminfo` (facts), `bash`, and `timeout` (`sudo` when `ssh.use_sudo` is true). Disk volume data additionally requires `lsblk` and `df` on the worker.

Unlike **`kive run_command`**, **`kive worker facts`** / **`uptime`** / **`sysstat`** do not require a prior **`kive build`**.

## Failure behavior

By default, successful workers are still printed to stdout **as each probe finishes**. If any worker fails, failures are reported after probes complete and the command exits with code **1**.

With **`--ignore-failure`**:

- Successful workers are printed to stdout **as each probe finishes**.
- Failures are summarized on stderr after all probes complete.
- Exit code is **0** only when all workers succeed; otherwise **1**.

Example:

```bash
kive worker uptime --ignore-failure
# stdout:
10.0.0.1 date="2026-10-02 09:57:01 -0400" boot="2026-09-29 05:45:00 -0400" uptime="up 3 days, 4 hours, 12 minutes"
# stderr:
worker uptime failures (1):
worker 10.0.0.2: ssh: connect to host 10.0.0.2 port 22: Connection refused
# exit code: 1
```

If every worker fails, there is no stdout output; stderr lists all failures and the exit code is **1**.

With **`--generate-workers`**, stdout is a single JSON document after all probes finish (not streamed per host).
