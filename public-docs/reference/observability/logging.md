---
title: Logging and observability
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


Kive writes structured logs for deploy, rsync, SSH, hooks, GC, health checks, and related operations.

Related: [configuration.md](/reference/configuration#kive-conf-bucket-root) (`log_config.format`) · [debugging-deploy.md](/guides/debugging-deploy)

---

## Log files

| Path | Contents |
|------|----------|
| `logs/<worker_ip>.log` | All lines for commands targeting that worker (append-only) |
| `logs/kive.log` | Bucket-local commands and job-level events (`worker=-`) |
| `logs/runs/<run_id>/` | Copy of one CLI invocation (same line format per worker) |

Every `kive` command gets a **run id** (UUID). Begin/end lines include `run=<uuid>` so you can correlate workers touched in one invocation.

**Session cleanup:** Per-run directories under **`logs/runs/<run_id>/`** are pruned automatically on **kive startup** (before each subcommand) and during **`kive gc`**, using **`log_config.run_retention_count`** and **`log_config.run_retention_days`** in **`kive.conf`**. Aggregate files **`logs/<worker_ip>.log`** and **`logs/kive.log`** are append-only and not rotated.

## Server Activity (ClickHouse)

This is **server-only**. When a bucket ClickHouse DSN is set (`observe.conf` `clickhouse.dsn`, or the server `--clickhouse-dsn` / `KIVE_CLICKHOUSE_DSN` fallback), kive inserts each completed server run into **`kive.run_activity`** (log files plus run fields) and deletes that `logs/runs/<run-id>/` directory. A later completed run also uploads leftover terminal run directories still on disk. The DSN user must be allowed to `CREATE`, `INSERT`, and `DELETE` on that table (the auto `default` user from `kive_clickhouse` can; a read-only Observe user cannot, and that case leaves the directory on disk).

While a run is still **running**, Activity tails `activity.log` on disk. After a successful insert, Activity and the run list reload from ClickHouse. If ClickHouse is not configured or an insert fails, the run directory stays and those APIs keep reading the folder.

`kive logs show` and the aggregate **`logs/kive.log`** / **`logs/<worker_ip>.log`** files are unchanged. The same `log_config.run_retention_count` and `log_config.run_retention_days` values delete old `kive.run_activity` rows (both `0` disables ClickHouse cleanup).

The same ClickHouse database also holds **server-only** observe history:

- **`kive.health_check_history`** — job and worker samples from the Health scheduler and **Run now**. 30-day TTL. The Health page reads latest status, uptime strips, and history from this table.
- **`kive.alert_history`** — Prometheus alert transitions (`pending`, `firing`, `resolved`) recorded by a 15s server sampler. 30-day TTL. The Alerts **History** tab and `GET /api/buckets/{id}/observe/alerts/history` read this table. The **Analytics** tab and `GET /api/buckets/{id}/observe/alerts/analytics` aggregate it over 24 hours, 7 days, and 30 days. Live Alerts stay a pass-through scrape of Prometheus.

---

## On-disk format

Set **`log_config.format`** in **`kive.conf`**:

| Value | Encoding |
|-------|----------|
| `kv` (default) | Space-separated `key=value` lines |
| `json` or `jsonl` | One JSON object per line |

### Command boundaries

```text
ts=2026-06-02T22:07:01.123Z level=INFO event=run_begin run=<uuid> kive=deploy seq=17 worker=-
ts=2026-06-02T22:07:01.123Z level=INFO event=command_begin run=<uuid> kive=deploy seq=17 worker=10.48.200.3 job=postgres phase=reconcile action=stop cmd="python3 ... runner.py stop postgres"
ts=2026-06-02T22:07:01.200Z level=INFO run=<uuid> kive=deploy seq=17 worker=10.48.200.3 job=postgres phase=reconcile action=stop stream=stdout msg="Container postgres  Stopping"
ts=2026-06-02T22:07:02.456Z level=INFO event=command_end run=<uuid> kive=deploy worker=10.48.200.3 job=postgres phase=reconcile action=stop exit=0 duration_ms=1333
ts=2026-06-02T22:07:03.000Z level=INFO event=run_end run=<uuid> kive=deploy worker=- exit=0 duration_ms=45000
```

Subprocess stdout/stderr are structured `stream=stdout` / `stream=stderr` lines, or payload-only `| msg` / `! msg` lines. Parsers accept both.

### Events

Common **`event`** values: `run_begin`, `run_end`, `command_begin`, `command_end`, `step_complete`, `deploy_skip`, `reconcile_skip_stop`.

Common **`phase`** values: `reconcile`, `rsync`, `rollout`, `hook`, `run_command`, `gc`, `post_build`, `validate`, `job_control`, `build`, `worker`, `health_check`.

**Build milestones** (`event=step_complete`, `phase=build`): `build_workers`, `build_jobs`, `build_allocations`, `validate_compatibility`, `build_variables`, `build_certs`, `build_prometheus`, `commit_catalog`, `post_build_hooks`.

**Worker subcommands** (`kive=worker`): SSH probes use `phase=worker`, `action=facts|uptime|trust`.

**Push** (`kive=push`): client-side push lines land in the local bucket logs; the server-side build that follows is a separate run under the server bucket’s **`logs/runs/<run-id>/`** (also visible in the UI Activity panel as `activity.log` / `kive.log`). Filter with **`kive logs show --kive push`** on the local side, or inspect Activity / `logs/runs/` on the server bucket.

Job-level messages use **`worker=-`**. Per-worker commands include **`worker=<ip>`** and usually **`job=<name>`**.

---

## Terminal output (live CLI)

While a command runs, kive prints a **human-readable** stream view to stderr (via the Go log package):

```text
hooks: zookeeper
zookeeper@10.48.200.1 | ensemble: 3 nodes
postgres@10.48.200.3 | Container postgres  Stopping
cassandra@10.48.200.1 | seed: 10.48.200.1
```

With **`kive hooks --verbose`** (and other callers that pass verbose), progress chrome is also printed:

```text
hooks: api preparing (3 workers)...
hooks: api batch 2/5 hook_migrate...
api@10.0.0.1 hook_migrate running...
api@10.0.0.1 | migration step 1 complete
api@10.0.0.1 hook_migrate ok (1.2s)
```

- Hook progress (verbose only): **`hooks: <job> preparing (N workers)...`**, **`hooks: <job> batch i/N <hook>...`**, **`job@worker <hook> running...`**, **`job@worker <hook> ok (duration)`**
- Hook failures always print: **`job@worker <hook> failed`**
- Stream lines: **`job@worker | message`** (stderr uses **`!`**)
- Job-only context: **`job | message`**
- Multi-job **`kive hooks`**: **`hooks: <job>`** header before each job’s block

On-disk logs keep the full structured fields (`ts=... event=run_begin`, `command_begin`, `step_complete`, and so on). Those audit lines are **not** printed to the terminal; use `kive logs show` or grep the log files to inspect them. The terminal view is for readability only.

Deploy skip messages are plain text on the terminal; the matching `deploy_skip` structured event is written to logs only:

```text
deploy: skip job "cassandra" (already promoted on all allocations)
```

---

## `kive logs show`

```bash
kive logs show [flags]
```

| Flag | Description |
|------|-------------|
| `--format` | **`raw`** (default): lines as stored; **`human`**: grouped command blocks |
| `--worker` | Filter by worker IP (omit to search all `logs/*.log`) |
| `--run` | Filter by run id; with `--run-dir`, read from `logs/runs/<run>/` |
| `--job` | Filter by job name |
| `--phase` | Filter by phase |
| `--event` | Filter by event name |
| `--kive` | Filter by kive command (`deploy`, `job`, `build`, `run_command`, `worker`, `gc`) |
| `--tail N` | Last N matching lines (`raw`) or command blocks (`human`) |
| `--run-dir` | Read per-run files under `logs/runs/<run>/` instead of aggregate logs |

### Human format

```bash
kive logs show --worker 10.48.200.3 --job postgres --format human
```

Example:

```text
2026-06-02 22:07:01  deploy  seq=17  run=8f3a2c12
  reconcile  stop  postgres@10.48.200.3
  $ python3 .../runner.py stop postgres
  postgres@10.48.200.3 | Container postgres  Stopping
  ok  exit=0  1.3s
```

Stream lines in human view include **`job@worker`** when known.

### Examples

```bash
kive logs show --worker 10.48.200.3 --job postgres --phase reconcile --format human
kive logs show --kive deploy --worker 10.0.0.1 --format human
kive logs show --kive build --event step_complete --format raw
kive logs show --kive worker --phase worker --action facts
kive logs show --event deploy_skip --format human
kive logs show --run 8f3a2c1d-... --run-dir --worker 10.48.200.3 --format human
grep 'event=command_begin' logs/10.48.200.3.log
grep 'job=cassandra' logs/10.48.200.1.log
```

Use **`--format human`** for debugging; use **`raw`** or grep for automation.

---

## Server Logs UI (ClickHouse)

Each bucket’s **Logs** page (`#/buckets/<id>/observe/logs`) can query the observe store (`kive.logs`) when a ClickHouse HTTP DSN is available:

1. **Bucket** `observe.conf` `clickhouse.dsn` at the local Git bucket root (installed by `kive push`), or
2. **Server fallback** `--clickhouse-dsn` / `KIVE_CLICKHOUSE_DSN` (or a dsn file)

```text
# observe.conf — local Git bucket root
observe {
  clickhouse {
    dsn("http://ro_user:pass@clickhouse.example:8123");
  };
};
```

| UI filter | ClickHouse field |
|-----------|------------------|
| Job | `Job` |
| Allocation | `Allocation` |
| Time range | `Timestamp >= from` / `Timestamp < to` |

Default guided query selects `Timestamp`, `source_ip` (`SourceIP`), and `Body`. Job/allocation stay as filters (not result columns). Time uses quick ranges (15m / 1h / 6h / 24h / 7d, default **1h**) or a custom local-time window converted to UTC. Prefer a **read-only** ClickHouse user for this explorer. The Activity dock is the kive run stream (`kive.run_activity` when ClickHouse is configured, otherwise `activity.log` on disk); it is separate from this explorer.

Job, allocation, and time-range filter values are always sent to ClickHouse as native bind parameters (`{name:Type}` placeholders), never concatenated into SQL text, for the guided view and both built-in presets (**Recent**, **Errors**) — including the live 5s auto-load poll. The only place free-form SQL is accepted is the advanced SQL box, and every query — guided, preset, or advanced — is **read-only SQL only**: only `SELECT` / `WITH` / `SHOW` / `DESCRIBE` / `EXPLAIN` statements are allowed, multi-statement (`;`) queries are rejected, and table functions/schemas that reach outside `kive.logs` (`url`, `file`, `s3`, `remote`, `mysql`, `postgresql`, `executable`, `merge`, `system.*`, `information_schema.*`, an inline `SETTINGS` clause, etc.) are blocked.

APIs: `GET /api/buckets/{id}/observe/clickhouse`, `POST /api/buckets/{id}/observe/clickhouse/query` (read-only SQL only, bounded to `max_rows` ≤ 2000, per-bucket concurrency-limited).
