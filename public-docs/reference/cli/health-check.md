---
title: "`kive health_check`"
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


**Health check** verifies workers are reachable, then checks each job. Checks target **deployed active** allocations (`removed=0`, `disabled=0`, and a promoted hash — `hash.applied_hash IS NOT NULL`).

**Deploy vs CLI:** During **`kive deploy`**, health gates use the same deployed-active set. Jobs with no promoted allocations are omitted from the default job list; unknown **`--jobs`** names error with `jobs not deployed`.

Each job may define **liveness** and/or **readiness** channels (manifest probes and/or hooks):

| Channel | Meaning | Typical probes / hooks |
|---------|---------|------------------------|
| **Liveness** | Process/service is up | `unit()`, `tcp { … }`, `ssh { command("…"); }`, `executed_on("liveness")` |
| **Readiness** | Ready to serve / participate | `http { path("/health"); … }`, cluster scripts, `executed_on("readiness")` |

**Order:** liveness (if configured) runs first. If it fails, readiness is **not** run. Probes must be declared under `liveness { … }` and/or `readiness { … }`.

`unit()` checks that the job's Quadlet unit `<bucket_id>-<job>.service` is active. The engine builds that command from the catalog ids. Use `ssh { command("…"); }` for any other remote check.

Within each channel: manifest probes first, then that channel’s hooks. Each channel has its own **wait** budget when `--wait` / deploy gates retry.

Order when you run **`kive health_check`**:

1. **Worker health** — TCP dial to each worker’s **SSH port** (`kive.conf` `ssh.port`, default **22**).
2. **Job health** — liveness (if any), then readiness (if any).

Deploy runs **job** health automatically around each rollout or reconcile batch for jobs that define probes or health hooks. Deploy does **not** run the catalog worker SSH probe (use `kive health_check` for that).

When **`kive server`** is running and **`features.observe`** is on (`features { observe(true); }`; default off), optional **background polling** checks deployed jobs on an interval configured in `kive.conf`:

```text
health {
  wait_seconds(180);
  poll_interval_seconds(60);  # default 60; set 0 to disable
}
```

Scheduled polls use a single attempt per channel (`wait=false`). Server samples are stored in ClickHouse (`kive.health_check_history`) when a DSN is configured. Manual **`POST /api/buckets/{id}/health_check`** and the UI **Run now** button are the same server samples. CLI **`kive health_check`** and deploy health gates still run probes and fail the command when a check is unhealthy; they do not persist rows. While a **deploy** is running, scheduled polls are skipped and jobs in that deploy show **gray** on the Health page.

Server polls and **Run now** are **background samples** for the Health tab: they do not take `kive.lock`, do not occupy `reg.active`, and do not consume `max_concurrent_ops`. At most one sample runs per bucket (a second **Run now** returns **409**; a second poll is skipped). Starting an exclusive op (deploy, build, push, …) **cancels** the in-flight sample, then takes the lock. Samples are **one-shot** (no wait-retry): catalog worker SSH dials run in parallel and overlap job probes and hooks. **`kive health_check` on the CLI stays in the foreground** and still honors `--wait`, but it does not take `kive.lock` (it only reads the catalog, so it can overlap deploy, build, and other exclusive commands). Deploy inline health gates stay exclusive — they are part of the deploy worker.

The Health page is a **status page** fed by ClickHouse history. `poll_interval_seconds` defaults to **60**, so the strips fill automatically once samples accrue. Set it to **0** to disable scheduled polling — then Today / 7d / 30d stay dim until you **Run now**, which takes one sample immediately. If ClickHouse is unset or unreachable, the page shows no health data yet.

### Health page (server UI)

The server UI **Health** page presents a status page built from ClickHouse `kive.health_check_history`. It is a separate sidebar page from Observe (Logs and Dashboards). Health, scheduled server polls, and **Run now** follow **`features.observe`** (default off): omitted or `observe(false)` hides the Health nav and **Health check** buttons, returns **404** from health APIs, and skips scheduled polls. Enable with `features { observe(true); }`. CLI **`kive health_check`** and deploy health gates stay available.

| Section | Shows |
|---------|-------|
| **Banner** | Overall state — *All systems operational* (all green), *Degraded performance* (any yellow), *Service outage* (any red), or *No health data yet* (when polling is off, the copy tells you to set `health.poll_interval_seconds`) |
| **Uptime** | One segmented control for **Today**, **7 days**, and **30 days** (overall % is job-only). A **Workers** group (SSH reachability per catalog worker) sits above a **Jobs** group. Each row has that window’s %, a shared-axis bar strip, and an Up / Degraded / Down badge |
| **Detail** | Workers: last SSH result and recent SSH history. Jobs: per-allocation liveness/readiness and recent check history, with a link to each run's Activity. Clicking a bar filters history to that UTC hour or day |

Bars and percentages count only `healthy` and `unhealthy` results; skipped checks are ignored.

The three windows are fixed, not fitted to first-check history. **Today** is 24 UTC hours (`00`–`23`), with future hours dim and a marker on the current hour. **7 days** and **30 days** are that many UTC day bars, including empty dim days. Choosing a window redistributes the bars across the strip. When a window has no checks yet, its percentage is blank.

---

## CLI

```bash
kive health_check [flags]
```

| Flag | Default | Description |
|------|---------|-------------|
| `--jobs` | all deployed jobs | Comma-separated job names. Must be **deployed** (at least one promoted allocation). Unknown names error. |
| `--wait` | false | Retry job probes until success. Does **not** retry the catalog worker SSH dial. **Per channel:** kind-local `wait`, else outer `health_check.wait` (omitted wait defaults to **60** attempts at **2s**), else `health.wait_seconds` in `kive.conf` (default **180**, 1s apart) for jobs with hooks but no manifest wait. |
| `--kind` | `all` | `all`, `liveness`, or `readiness` — which channel(s) to run. |
| `--verbose` | false | Per-worker success lines (`health check passed: <job> <ip>`) and stream health hook stdout. Default prints one `health check passed: <job>` line per job and suppresses hook stdout. |

Examples:

```bash
kive health_check
kive health_check --jobs api,worker
kive health_check --jobs api --wait --verbose
kive health_check --kind liveness --wait
```

---

## Prerequisites

1. **`kive build`** (allocations and `hooks` in DB).
2. **Host tools**: `python3`, `bun`/`ruby` (if needed), `bash`, `ssh`.
3. Jobs need a **`health_check`** section in `job.conf` and/or hooks with **`executed_on("liveness")`** or **`executed_on("readiness")`**.

If a job has **neither** probes nor commands for the selected kind(s), or no non-removed allocations, kive prints a skip line and continues (exit code **0** for that job):

```text
health check skipped: <job> (no allocations)
health check skipped: <job> (no health_check config or commands)
```

---

## Built-in manifest health (recommended)

Declare probes next to `resources.ports`. Port names reference manifest keys; kive resolves assigned numbers at check time and probes **each active allocation** in rollout order, **`max_concurrent_restarts`** workers per batch (`worker_ip:port`). **Disabled** allocations are **skipped** for manifest probes (no error).

**Liveness + readiness**:

```text
selectors("cassandra");
resources {
  ports {
    cassandra_cql_port { };
    cassandra_http_port { };
  };
};
health_check {
  timeout_seconds(5);
  wait { attempts(30); interval_seconds(1); };
  liveness {
    wait { attempts(10); interval_seconds(1); };
    tcp { port("cassandra_cql_port"); };
    ssh { command("systemctl is-active cassandra"); };
  };
  readiness {
    wait { attempts(60); interval_seconds(2); };
    http {
      port("cassandra_http_port");
      path("/metrics");
      expect_status(200);
    };
  };
};
```

TLS application probe (ZooKeeper `srvr` Mode):

```text
tcp {
  port("zookeeper_port_client");
  scheme("tls");
  client_cert("quorum");
  send("srvr");
  expect_re("(?i)Mode: (leader|follower|observer|standalone)\\b");
};
```

Probes must sit under **`liveness { … }`** and/or **`readiness { … }`** — top-level `tcp` / `http` / `ssh` under `health_check` is rejected.

| Probe | Fields |
|-------|--------|
| **`tcp`** | `port` (required). Optional `send("…")` writes after dial; `expect("…")` requires a substring; `expect_re("…")` requires a regexp match. `scheme("tls")` (or `https`) wraps the dial in TLS using system roots plus `kive/worker` `certs/ca-trust.crt` (chain verify, hostname skipped — same as hook `TLSExchange`). `client_cert("name")` loads `kive/job/<job>/worker/<ip>/certs/<name>.{crt,key}` for mTLS (requires `scheme("tls")`). |
| **`http`** | `port`, `path` (default `/`), `expect_status` (default `200`), `scheme` (default `http`). `scheme("https")` trusts system roots plus `kive/worker` `certs/ca-trust.crt`. Leaves include worker IP SANs, so the probe dials the allocation IP. `client_cert("name")` adds mTLS from `kive/job/<job>/worker/<ip>/certs/<name>.{crt,key}` (requires `scheme("https")`). `expect` / `expect_re` match the response body after a successful status. `basic_auth { user("…"); secret("…"); }` sends HTTP basic auth. `secret` is a key in `secrets/job/<job>`. `user_secret` overrides `user` when that secret is non-empty. `when { setting("role", "", "both", "fe"); }` runs the probe only when that job setting matches. |
| **`ssh`** | `command` (required) — one shell line on the **worker** over SSH (no job workspace staging) |

**Wait resolution** per channel (when waiting): kind-local `wait(...)` → outer `health_check.wait` (omitted → **60** attempts at **2s**) → `health.wait_seconds` (default 180 @ 1s) when there is no manifest wait. Channels retry independently.

All checks in a channel must pass on **every deployed active allocation** in the batch (AND). Built-in probes need no Python/Bun script. If the job has **no deployed active allocations**, both probes and commands are **skipped**.

Example **`ssh`** probe (systemd on the worker):

```text
ssh { command("systemctl is-active cassandra"); }
```

---

## Custom command health (escape hatch)

```text
  selectors("worker");
  hook hook_alive {
    executed_on("liveness");
  };
  hook hook_ready {
    executed_on("readiness");
  };

```

Module: `_hooks/hook_ready/hook.wasm`. Use for cluster readiness when manifest probes are not enough. You may combine with manifest probes; the module runs after that channel’s probes pass.

**Health-fast workspace:** for liveness/readiness commands only, kive stages **`_hooks/<name>/`** (`hook.wasm` and source beside it) and certs — not the full job tree (Makefile, templates, etc.). A flat `_hooks/<name>.wasm` is not a hook.

### TLS certificates in health hooks

Health hook processes run from the staged `_hooks/` directory. Kive places the
allocation's certificates in `certs/` beneath that directory, including the CA
trust bundle at **`certs/ca-trust.crt`**.

Prefer **`kivewasm.NewClient().HTTPRequest` / `POST /http`** for HTTPS to a bucket
worker — Go trusts the bucket CA and allows only worker IPs in this bucket
(see [Hook runtime API](/reference/hook-api#outbound-http-post-http)). For mutual TLS protocols (such as ZooKeeper 4lw), use **`TLSExchange` / `POST /tls`** with the staged `certs/` files.

For an authenticated endpoint, the hook must also supply the required
credentials. A successful worker SSH check only proves that the worker's SSH
port is reachable; it does not validate the service's TLS chain,
authentication, or HTTP response.

See [TLS certificates](/reference/certs#hooks) for the complete hook certificate
layout.

---

## Worker SSH health

Before job checks, `kive health_check` dials **`worker_ip:ssh.port`** for **every worker in the catalog** (same rows as `kive cat workers`) in a **single pass**. Results roll up to one **Workers** strip on the Health tab; clicking a bar opens Detail with per-host SSH failures. A down worker does **not** skip job probes — remaining workers are still dialed, then job checks always run. The run still fails at the end if any worker SSH dial failed and/or any job failed. Skips with `worker health check skipped: no workers` when the catalog is empty. `--wait` does not retry the SSH dial; it only retries job probes and deploy gates.

Configure in `kive.conf`:

```text
ssh {
  port(22);
};
health {
  wait_seconds(180);   # --wait / deploy gates: default max seconds (1 attempt/s); 0 = single attempt
};
```

Output:

```text
worker health check passed
```

or one `worker health check failed: …` line per unreachable worker. The SSH dial is not retried with `--wait`.

---

## What happens internally

```mermaid
flowchart TB
  START([kive health_check]) --> DB[Open DB + StartRuntimeAPI]
  DB --> WH[Worker SSH probe: TCP dial every catalog worker]
  WH --> JOBS[Job probes still run]
  JOBS --> PROBE{Manifest probes?}
  PROBE -->|yes| MP[Batch by rollout_order × max_concurrent_restarts]
  MP --> CMD{liveness/readiness hooks?}
  PROBE -->|no| CMD
  CMD -->|yes| HC[Run hook scripts per batch]
  CMD -->|no| OK[Skip or pass]
  HC --> OK
  OK --> PERSIST([Short persist txs for workers then each job])
```

```text
Open kive.db (probe handle + persist handle)
Begin read transaction on the probe handle
kv.Initialize + StartRuntimeAPI (in-process hook runtime)
SetupRuntime (healthcheck run context)
CheckWorkers — TCP dial worker_ip:ssh.port for every catalog worker in parallel (persist worker_health_status in a short write)
  down workers do not skip job checks; server samples overlap worker SSH with job checks
Resolve job list (--jobs filter or all **deployed** jobs from hash table)
Run jobs (probe tx stays read-only; overlaps catalog SSH)
  For each job:
    Skip when no deployed active allocations
    Skip when no manifest probes and no liveness/readiness commands
    runChecks (with --wait retry using manifest health_check.wait when set):
      1. Manifest probes (if defined) — **deployed active** allocations:
           resolve rollout order → batches of max_concurrent_restarts
           for each batch (sequential concurrency limit):
             all checks × all workers in batch in parallel
           **continue** remaining batches if a batch fails; aggregate failures
      2. liveness then readiness commands (if defined) — **deployed active** allocations:
           resolve rollout order → batches of max_concurrent_restarts
           for each command in DB order:
             for each batch (sequential concurrency limit):
               run hook scripts on batch workers (parallel within batch)
             **continue** remaining batches if a batch fails; aggregate failures
    Persist that job's health_status in a short write (partial persist on cancel is fine)
```

### Probes

Built-in probes dial `worker_ip:assigned_port` from the CLI host (or run **`ssh`** probes on the worker). No hook scripts, no batch env vars. **Deploy** targets **active** allocations; **`kive health_check`** targets **deployed active** allocations (promoted hash required). Within a batch, every probe runs against every worker in that batch **in parallel**. If any allocation fails, remaining allocations/batches still run; all failures are reported.

### Command scripts

For each **deployed active** allocation in the current batch, kive:

1. Stages files under `tmp/workers/<ip>/jobs/<job>/` (health-fast: `_hooks/<name>/hook.wasm` with source in that directory, or only the shared `_hooks/hook.wasm`, plus certs from KV).
2. Runs the script on the CLI host with per-allocation env (`ALLOCATION_*`, `JOB`, `EVENT`, `COMMAND`, versions, …) plus batch env (`BATCH_*`, `DEPLOY_PHASE=health_check`, `ROLLOUT_ORDER`, …).

Failed allocations are collected across batches; the job fails if any allocation failed. Multiple failed jobs produce a **batch error** listing each job.

---

## `--wait` behavior

When **`--wait`** is set:

**Worker SSH** is still a single pass (it does not consume the wait budget).

**Per job** (manifest probes, then commands):

- Retry interval and attempt count come from **`health_check.wait`** in `job.conf` when set (omitted wait defaults to **60** attempts at **2s**); otherwise **`health.wait_seconds`** from **`kive.conf`** (default **180**) and **1** second apart for jobs with hooks but no manifest wait.
- On failure, sleep and retry the **whole** job check (probes then commands).
- Success prints: `health check passed: <job>` (or per-worker `health check passed: <job> <ip>` with **`--verbose`**)
- Failure returns **`HealthCheckError`** with the last underlying error.

Without **`--wait`**, worker and job checks run once across **all** allocations; failures are aggregated and returned after every allocation has been checked.

---

## Relationship to deploy

| Context | Allocation scope | `wait` | `verbose` |
|---------|------------------|--------|-----------|
| **`kive deploy`** (rollout/reconcile batches) | **Deployed active** allocations (`hash.applied_hash` set; new allocations excluded until promote) | **true** (wait for recovery) | **true** |
| **`kive health_check`** | **Deployed active** allocations (`hash.applied_hash` set) | User-controlled (`--wait`) | User-controlled (`--verbose`) |

Production deploy waits for health to pass before and after each batch; ad-hoc CLI checks can be one-shot unless you pass `--wait`. Use **`kive deploy --force`** to redeploy without a workspace change — it **skips pre-batch** health but **post-batch** health still applies. If you need to clear promoted state and start fresh, use **`kive job stop --forget`** then redeploy. See [`deploy.md`](/reference/cli/deploy#unhealthy-cluster-force-or-stop-and-redeploy) and [`job.md`](/reference/cli/job#unhealthy-recover-forget).

---

## Relationship to build / demands

- **`liveness`** and **`readiness`** are valid `executed_on` values at build time.
- They do **not** affect **`deployment_seq`** unless paired with demands (demands are between jobs; health hooks alone do not create edges).
- **`post_build`** hooks run at end of build; liveness/readiness do not run automatically on build.

---

## Parallelism

| Scope | Limit |
|-------|--------|
| Jobs in one CLI run | Up to **16** jobs at once (goroutines; one DB transaction) |
| Manifest probes | **Deployed active** allocations; **`max_concurrent_restarts`** per batch |
| Command scripts | **Deployed active** allocations; same batch width and rollout order |
| Within a probe batch | All workers × all checks in parallel |
| Within a command batch | All allocations in the batch in parallel |

Batches within a job run sequentially. Tune burst size with **`max_concurrent_restarts`** in `job.conf` — see [manifest.md](/reference/manifest) and [rolling-deploy.md](/guides/rolling-deploy).

---

## Errors

| Error | Meaning |
|-------|---------|
| `HealthCheckError` | One job failed (wraps probe, command, SSH, or script error). |
| `WorkerHealthCheckError` | One or more catalog workers failed the SSH TCP dial. Job checks still ran. |
| Batch error | Multiple jobs failed; message lists each job. |
| Skip (not an error) | `health check skipped: <job> (no allocations)` or `(no health_check config or commands)` |
| `jobs not deployed: [...]` | Bad **`--jobs`** name, or job has no promoted allocations yet. |
| `NotFoundError` | Command not registered for `health_check` on that job. |

---

## Typical usage patterns

**After deploy:**

```bash
kive deploy
kive health_check --wait
```

**Single job smoke test:**

```bash
kive health_check --jobs myservice --verbose
```

**CI gate:**

```bash
kive health_check --wait && echo OK
```

**Force redeploy** (no workspace change — skips pre-batch health; post-batch still required):

```bash
kive deploy --force --jobs api
```

**Unhealthy recover** (stop + forget promoted state, then start via deploy; post-health still required):

```bash
kive job stop api --forget
kive deploy --jobs api
```

---

## Writing health check scripts

Use the same libraries as other events — see [hook-api.md](/reference/hook-api):

- `kivewasm` → KV get/put, demands, semaphores.

Modules should exit **0** when healthy, non-zero when not. Keep checks read-only when possible; mutations go to KV and persist only if you also run deploy or call persist APIs appropriately.

---

## Related commands

- [`deploy.md`](/reference/cli/deploy) — automatic health check after rollout.
- [hooks.md](/reference/cli/hooks) — events and patterns · [hook-api.md](/reference/hook-api) — runtime API
- [`build.md`](/reference/cli/build) — register commands in the catalog.
