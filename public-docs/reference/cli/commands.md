---
title: Command reference
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


Kive resolves the **bucket root** automatically: if **`BUCKET_ROOT`** is set, that absolute path is used; otherwise kive walks from the current directory upward until it finds **`kive.conf`** or **`data/kive.db`**. You can run commands from a subdirectory of the bucket. Use `kive <command> --help` for flags.

Configuration files: [configuration.md](/reference/configuration) · KV: [KV persistence](/reference/kv/persistence) · Templates: [templates.md](/reference/templates)

**Exclusive bucket lock:** Bucket-scoped CLI commands take a non-blocking exclusive flock on **`data/kive.lock`**. A second CLI (or a server async run on the same bucket) fails with **`bucket busy: another kive operation is in progress`**. **`kive init`**, **`kive version`**, and **`kive health_check`** do not hold this lock. **`kive health_check`** stays in the foreground and still honors **`--wait`**; it only reads the catalog, so it can overlap an exclusive command. **`kive server`** does not hold it for the whole process; the server acquires it per async run. See [server.md](/reference/cli/server#exclusivity-and-cancel).

## Workflow commands

| Command | Summary | Details |
|---------|---------|---------|
| `kive init` | Create bucket (DB, workspace layout, CA, secrets) | — |
| `kive build` | Read workspace → update `kive.db`, KV, certs; run `post_build` hooks | [build.md](/reference/cli/build) |
| `kive deploy` | Push jobs to workers, roll out, run deploy hooks | [deploy.md](/reference/cli/deploy) · [rolling-deploy](/guides/rolling-deploy) · [debugging-deploy.md](/guides/debugging-deploy) |
| `kive health_check` | Catalog worker SSH probe (not a job gate) + per-job health (manifest probes or commands). CLI stays in the foreground and honors `--wait`, and does not take `kive.lock`. Server polls / UI **Run now** are background samples for the Health tab. Deploy health gates stay exclusive | [health-check.md](/reference/cli/health-check) |
| `kive gc` | Purge removed allocations, worker data, old KV history | [gc.md](/reference/cli/gc) |

## Server and UI commands

Included in `make build`.

| Command | Summary | Details |
|---------|---------|---------|
| `kive push` | Replace server bucket source from a disposable local build (`push.conf` `server` + `bucket_id`); always local-builds then uploads; always runs a server build (optional `--server-deploy`, `--label`, `--ca-cert`, `--skip-tls-verify`) | [push.md](/reference/cli/push) |
| `kive push revisions` | Show current vs last-successful retained source revisions | [push.md](/reference/cli/push) |
| `kive push rollback` | Roll server source back to a retained revision and rebuild | [push.md](/reference/cli/push) |
| `kive server` | Multi-bucket HTTP API + ops UI (token required; default `127.0.0.1:9090`; optional TLS) | [server.md](/reference/cli/server) |

## Inspect commands

| Command | Summary |
|---------|---------|
| `kive version` | Release tag, git hash, and platform (no bucket required) |
| `kive info` | Binary/build hashes, bundle version, bucket ID, generation, counts | [info.md](/reference/cli/info) |
| `kive cat workers` | Worker catalog (includes **`zone`** from `tags.zone`) |
| `kive cat jobs` | Job catalog (includes **`deployment_order`** as `order (priority, seq)`, and `signed`/`unsigned` provenance) |
| `kive cat allocations` | Job × worker rows (`--jobs`, `--workers` filters; includes worker **`zone`**) |
| `kive cat deployments` | Allocation hashes, versions, rollout state (`--jobs`, `--workers`) |
| `kive cat deploy-history` | Newest-first overall deploys with per-job outcomes (`--jobs`, `--limit`; non-dry-run only) | [info.md](/reference/cli/info#kive-cat-deploy-history) |
| `kive cat connect` | Client connection cards from manifest `connect` blocks (`--jobs`, `--app`) | [info.md](/reference/cli/info#kive-cat-connect) |
| `kive cat hooks` | Commands from manifests |
| `kive cat ports` | Declared ports per job; use `--listeners` for allocation endpoints |
| `kive cat certs` | TLS CA and leaf certs with expiry (`--jobs`, `--workers`) — [certs.md](/reference/certs#inspecting-certificates-kive-cat-certs) |
| `kive cat prometheus` | `_prometheus/` participation (scrape, alerts, runbooks, dashboards); `get`, `scrape` subcommands |
| `kive cat kv` | List KV keys (`--jobs`, `--active`, `--deleted`; or `kive cat kv get <ns> <key> [--version N] [--reveal]`) |
| `kive logs show` | Filter structured bucket logs (`--worker`, `--run`, `--job`, `--phase`, `--event`, `--kive`, `--format`, `--run-dir`, `--tail`) | [logging.md](/reference/observability/logging) |

## Job control

Manual lifecycle on workers (requires prior deploy; validates `worker.json` / `generation`).

| Command | Summary | Details |
|---------|---------|---------|
| `kive job start <job>` | `make start` via `runner.py` | [job.md](/reference/cli/job) |
| `kive job stop <job>` | `make stop` | [job.md](/reference/cli/job) |
| `kive job restart <job>` | `make restart` | [job.md](/reference/cli/job) |
| `kive job run <job> --target reload` | `make reload` (manual; deploy uses `restart_policy`) | [job.md](/reference/cli/job) |
| `kive job run <job> --target <name>` | Arbitrary Makefile target | [job.md](/reference/cli/job) |
| `kive job status <job>` | `make status` | [job.md](/reference/cli/job) |
| `kive job create <job>` | Scaffold `workspace/jobs/<job>/`, optionally with operator-owned Compose/systemd/Quadlet lifecycle files, or copy from `templates/` | [job.md](/reference/cli/job) |
| `kive job sign generate-ca-cert` | Generate the configured vendor signing CA under `secrets/` | [job.md](/reference/cli/job#vendor-job-signing) |
| `kive job sign <job>` | Sign the job’s source paths and bytes | [job.md](/reference/cli/job#vendor-job-signing) |

Common flags: `--allocations ip,...`, `--health_check` (start/stop/restart/run), `--forget` (stop only).

## Certs and secrets

Bucket TLS CA rotation and manifest secret rotation (local bucket only unless noted).

| Command | Summary | Details |
|---------|---------|---------|
| `kive certs rotate-ca` | Prepare, activate, abort, or clean up bucket TLS CA rotation | [certs.md](/reference/cli/certs) |
| `kive secrets rotate <job>` | Set each `rotate` flag to `requested` for the next deploy | [below](#kive-secrets-rotate) |

## Hooks (hooks & CLI)

| Command | Summary | Details |
|---------|---------|---------|
| `kive hooks <hook> [job] [-- <args...>]` | Run one manifest hook with event **`cli`** (`hook` alias) | [hooks.md](/reference/cli/hooks) |

Flags: `--verbose` (default on) or `--quiet`. Arguments after `--` are passed as positional argv to the hook script. Batch width follows **`max_concurrent_restarts`** in each job manifest.

The same hooks run automatically on events: `post_build`, `pre_deploy`, `post_deploy`, `job_control`, `liveness`, `readiness`, `after_allocation_started`, `after_allocation_stopped`, `after_allocation_restarted`.

## Ad-hoc worker shell

| Command | Summary | Details |
|---------|---------|---------|
| `kive worker trust` | Pin SSH host keys for workers | [worker.md](/reference/cli/worker) |
| `kive worker setup` | Install missing deploy prerequisites and apply the host profile as root | [worker.md](/reference/cli/worker) |
| `kive worker facts` | Probe workers; print memory/cpu/disk usage or regenerate `workers.conf` (memory/cpu only) | [worker.md](/reference/cli/worker) |
| `kive worker uptime` | Print current time, boot time, and uptime per worker | [worker.md](/reference/cli/worker) |
| `kive worker sysstat` | Short sar/mpstat/iostat/pidstat snapshot per worker | [worker.md](/reference/cli/worker) |
| `kive run_command "<shell>"` | Run a command on workers over SSH | [run-command.md](/reference/cli/run-command) |

Flags for **`worker facts`**: `--workers`, `--labels`, `--concurrency`, `--generate-workers`, `--ignore-failure`.

Flags for **`run_command`**: `--workers`, `--labels`, `--concurrency`, `--health_check`, `--ignore-failure`.

---

## `kive init`

```bash
kive init
```

Creates (first run) or upgrades (later runs):

- `data/kive.db` with the current schema
- `workspace/workers.conf` (empty `[]`), `workspace/jobs/`, `workspace/bucket.conf`, `workspace/bucket.jobs.conf` (empty), `workspace/apps.conf` (empty)
- `kive.conf` defaults — see [configuration.md](/reference/configuration#kive-conf-bucket-root)
- Bucket CA in `secrets/ca.crt` / `ca.key`
- KV encryption key `secrets/kv.key`
- `logs/` directory

Not created: `tmp/` (scratch; commands create it on demand and remove it when
they finish) and `templates/` (optional, read by `kive job create --job-template`).

Does not contact workers. Re-running **`kive init`** on a current schema refreshes layout without changing **`bucket_id`** or the CA. An incompatible **`kive.db`** must be removed and recreated.

Other commands (except **`kive version`**) check the database schema before running. If **`kive.db`** is missing or incompatible, they fail with a hint to remove it and run **`kive init`**.

---

## `kive build`

```bash
kive build [--delete-secrets-kv]
```

| Flag | Description |
|------|-------------|
| `--delete-secrets-kv` | Force delete `vars/job/<job>` and `secrets/job/<job>` for workspace jobs with **no active allocations** |

Reconciles the entire workspace. No filters. Validates job **demands** and **version** constraints. See [build.md](/reference/cli/build#job-version).

**Host prerequisites:** `python3`, `bun`/`ruby` (if those command languages), for `post_build` hooks.

---

## `kive deploy`

```bash
kive deploy [--jobs j1,j2] [--dry-run] [--force]
```

| Flag | Description |
|------|-------------|
| `--jobs` | Limit to named jobs (still respects deployment sequence) |
| `-n`, `--dry-run` | Stage locally and compare hashes; prints per-allocation actions (**start**, **restart**, **reload**, **sync**, **skip**) without worker changes |
| `--force` | Redeploy even when all allocations are already promoted (skips pre-batch health; post-batch still required) |

After rsync, deploy applies **`restart_policy`** (**`always`** → **`make restart`**, **`reload`** → **`make reload`**, **`never`** → rsync + promote only). See [deploy.md](/reference/cli/deploy#applying-changes-on-workers).

**Host prerequisites:** `bash`, `ssh`, `rsync`, `python3`, optional JS engine/`ruby`.  
**Worker prerequisites:** `python3`, `make`, `rsync`, `bash`, `timeout`, `podman`, and `sudo` when `ssh.use_sudo` is true. Deploy runs worker setup over SSH before the generation bump (pin unpinned host keys, install missing tools, enable `podman.service` / `podman.socket`, create `/opt/kive` owned by `ssh.user`, apply the host profile as root). **`kive worker setup`** does the same work without a deploy. Already-pinned workers are not re-scanned. RHEL-family workers need the Quadlet generator and cgroup v2. A dry-run does not SSH to workers for this step.

Always runs **`kive build` first** (including `--dry-run`). See [deploy.md](/reference/cli/deploy).

---

## `kive push`

Included in `make build`.

```bash
KIVE_SERVE_TOKEN=... kive push
```

Uploads a tar of `bundle.json` plus `kive.conf` and other
source files after a local catalog build. Serve replaces
`kive.conf`, `workspace/`, and `templates/`, preserves server runtime state,
retains an immutable source revision, and runs a server-side build. Add
`--server-deploy` to also deploy in the same run. Optional `--label` attaches a
unique overall version alias that follows the revision through deploy and promotion.
`kive push revisions` / `kive push rollback` inspect or restore retained
revisions. For HTTPS servers with a private CA or self-signed certificate, use
`--ca-cert` or `--skip-tls-verify`. See [push.md](/reference/cli/push) and
[CLI and server workflows](/guides/cli-and-server-workflows).

---

## `kive job`

```bash
kive job start|stop|restart|status <job> [--allocations ip,...] [--health_check]
kive job stop <job> [--allocations ip,...] [--health_check] [--forget]
kive job run <job> --target start|stop|restart|reload|<make-target> [--allocations ip,...] [--health_check]
kive job create <job> [--selectors s1,s2]
kive job create <job> --runtime=compose|systemd|quadlet [--selectors s1,s2]
kive job create <job> --job-template=<template>
```

**`--forget`** (stop only): after stop, clear promoted deploy state so the next deploy starts without pre-batch health; post-health still runs. See [job.md](/reference/cli/job#unhealthy-recover-forget).

**`--runtime`** (`create` only) generates operator-owned lifecycle files behind Kive's normal Make targets. `compose` writes a Compose Makefile, `docker-compose.yml.tpl`, and `.dockerignore`; `systemd` writes a Makefile, an editable `job.service`, and a separate `job.service.d/harden.conf` drop-in; `quadlet` writes `Makefile.bt`, `kube.yml.tpl`, and a `kube` block in `job.conf` that generates the unit. Deploy stages `quadlet.mk`, which installs `/etc/containers/systemd/<bucket_id>-<job>.kube`. `podman` writes a Makefile that runs `podman kube play` and `podman kube down` on the same `kube.yml.tpl`, with no unit and no `kube` block. It does not add a manifest runtime. `--runtime` and `--job-template` are mutually exclusive. See [job.md](/reference/cli/job#runtime-scaffolds).

---

## `kive secrets rotate`

```bash
kive secrets rotate <job>
```

Sets each `rotate("…")` flag in the job's `secrets` block to `requested`. A flag that is already `requested` or `staged` is left alone. The command writes those flags and does nothing else; the next deploy regenerates the secrets. It needs a current build (`data/kive`; run `kive build` first). There is no server route for this command. Flag values and when deploy clears the flag: [manifest.md](/reference/manifest#secrets). The value from before the current rotation is `{{ getSecret "<name>" -1 }}`.

---

## `kive certs rotate-ca`

```bash
kive certs rotate-ca status|prepare|activate|abort|cleanup [--retire]
```

See [certs.md](/reference/cli/certs) and [Rotating the CA](/reference/certs#rotating-the-ca-zero-downtime).

---

## `kive hooks`

```bash
kive hooks <hook_name> [job] [--verbose|--quiet] [-- <args...>]
```

Omit **job** to run on every catalog job that defines the command for **`cli`**. Batch width follows each job’s **`max_concurrent_restarts`**. Use **`--quiet`** to suppress per-worker progress lines; arguments after `--` are passed to the script (**`cli` event only**).

Command must include **`cli`** in manifest `executed_on`. Module: `workspace/jobs/<job>/_hooks/<name>/hook.wasm`, else the shared `workspace/jobs/<job>/_hooks/hook.wasm`. A flat `_hooks/<name>.wasm` is not a hook.

The module runs in-process. No hook interpreter is required. Deploy still needs `python3` and `bash` on PATH for `runner.py` and worker scripts.

See [hooks.md](/reference/cli/hooks) and [hook-api.md](/reference/hook-api).

---

## `kive health_check`

```bash
kive health_check [--jobs j1,j2] [--wait] [--verbose]
```

| Flag | Description |
|------|-------------|
| `--jobs` | Limit to named jobs |
| `--wait` | Retry until pass. Manifest `health_check` with no `wait` uses **60** attempts at **2s**; otherwise `health.wait_seconds` from `kive.conf` (usually 180) |
| `--verbose` | Per-worker pass lines and stream health_check hook output |

See [health-check.md](/reference/cli/health-check).

---

## `kive run_command`

```bash
kive run_command "<hook>" [-w ip,...] [-l label,...] [-c N] [--health_check] [--rolling]
```

**Host prerequisites:** `bash`, `ssh`.  
**Worker prerequisites:** `bash`, `timeout`, optional `sudo`.

See [run-command.md](/reference/cli/run-command).

---

## `kive worker`

```bash
kive worker trust [-w ip,...] [-l label,...] [-c N] [--force]
kive worker setup [-w ip,...] [-l label,...] [-c N]
kive worker facts [-w ip,...] [-l label,...] [-c N] [--generate-workers] [--ignore-failure]
kive worker uptime [-w ip,...] [-l label,...] [-c N] [--ignore-failure]
kive worker sysstat [-w ip,...] [-l label,...] [-c N] [--ignore-failure]
```

**Host prerequisites:** `bash`, `ssh`, `ssh-keyscan`.  
**Worker prerequisites:** Linux, `bash`, `timeout`, optional `sudo` (`facts` also needs `/proc/meminfo`; disk usage additionally needs `lsblk` and `df`).

Run **`worker trust`** to pin host keys explicitly in **`data/.ssh/known_hosts`**, or rely on **`deploy`** / **`worker setup`** to pin only workers that are not yet pinned. Use **`worker facts`** to print discovered **`memory`** / **`cpu`** and attached block disk usage. With **`--generate-workers`**, redirect stdout to update **`memory`** / **`cpu`** in **`workspace/workers.conf`** (disk data is not included), then run **`kive build`**.

See [worker.md](/reference/cli/worker).

---

## `kive gc`

```bash
kive gc [--retain-days N]
```

See [gc.md](/reference/cli/gc).

---

## `kive server`

Included in `make build`.

```bash
kive server --root /path/to/server-root --token "$KIVE_SERVE_TOKEN"
# durable settings: <root>/kive.server.conf
```

Non-secret settings load from **`<root>/kive.server.conf`** (block dialect). Precedence: default → conf → env → explicit flag. Token is never read from the conf file.

| Flag / env / conf | Description |
|-------------------|-------------|
| `--root` / `KIVE_SERVE_ROOT` | Directory that **contains** managed buckets (not a bucket itself); locates `kive.server.conf` |
| `--addr` / `addr` | Listen address (default `127.0.0.1:9090`; non-loopback requires TLS) |
| `--token` / `KIVE_SERVE_TOKEN` | Required bearer token (**not** in conf) |
| `--tls-cert` / `--tls-key` / `tls_cert` / `tls_key` | HTTPS PEM paths (required together; required off-loopback) |
| `--max-concurrent-ops` / `max_concurrent_ops` | Max concurrent async bucket ops server-wide (default **2**; `0` = unlimited) |

See [server.md](/reference/cli/server). MCP clients (Cursor, Claude, Copilot): [server.md](/reference/cli/server#mcp).

---

## `kive info` and `kive cat`

```bash
kive info
kive cat workers
kive cat jobs
kive cat allocations [--jobs api] [--workers 10.0.0.1]
kive cat deployments [--jobs vault] [--workers 10.0.0.1]
kive cat hooks
kive cat ports [--jobs j1,j2]
kive cat ports --listeners [--jobs j1,j2] [--workers ip,...]
kive cat certs [--jobs api] [--workers 10.0.0.1]
kive cat prometheus [--jobs j1,j2]
kive cat prometheus get <job> <path>
kive cat prometheus scrape [--jobs j1,j2]
kive cat kv
kive cat kv get kive/job/api job_name
kive cat kv get --version=-1 secrets/job/api admin_password
```

Full flag tables and column descriptions: [info.md](/reference/cli/info).

## Recommended command order

```text
kive init
# hand-edit workspace
kive build
kive deploy
kive health_check        # optional
# day-2: kive job *, kive hooks, kive worker facts, kive run_command, kive gc
# optional: kive push, kive server
```

Operations: [disable and drain](/guides/disable-and-drain), [rolling-deploy](/guides/rolling-deploy), [debugging-deploy.md](/guides/debugging-deploy).

Tutorials: [First deploy](/start/02-first-deploy), [day-2-ops](/guides/day-2-ops).
