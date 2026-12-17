---
title: "`kive deploy`"
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


**Deploy** always runs **`kive build` first** so the catalog matches the workspace, then pushes job artifacts from the database to worker nodes, runs lifecycle actions (start / restart / stop), executes hook commands (`pre_deploy`, `post_deploy`, `job_control`), and updates **allocation hashes** so later deploys can skip unchanged jobs or resume after partial failure.

> **Upgrading kive:** Worker install paths moved from `/opt/worker/<bucket_id>/` to `/opt/kive/<bucket_id>/`. On each worker, move the old tree to the new location (or redeploy fresh), then run `kive deploy`.

---

## CLI

```bash
kive deploy [flags]
```

| Flag | Short | Description |
|------|-------|-------------|
| `--jobs` | | Comma-separated job names. Default: all jobs (per deployment sequence). |
| `--dry-run` | `-n` | Stage locally and compare allocation hashes; report whether deploy is required without changing workers or persisting hash updates. |
| `--force` | | Redeploy jobs even when all allocations are already promoted (restart active allocations). Skips **pre-batch** health; **post-batch** health still required. |

Examples:

```bash
kive deploy
kive deploy --jobs api,worker
kive deploy --dry-run
kive deploy --force --jobs vault
```

---

## Cancellation

Sending **SIGINT** (Ctrl+C) or **SIGTERM** during `kive deploy` soft-cancels the run, but **only while waiting on a health-check gate** (pre- or post-batch readiness/liveness waits during rollout and reconcile):

- During a health wait, cancel returns immediately, stops further batches, skips **post_deploy**, still runs **final worker metadata sync** without **`worker.json`**, and reports **`deploy cancelled`**
- During rsync, lifecycle (start/restart/stop), hooks, or final metadata sync (including **`worker.json`**), soft cancel is **ignored** for that step; it takes effect only at the **next** health gate. If no further health gate remains, cancel is ignored and deploy can succeed
- **Commits partial progress** — batches that **passed** post-batch health stay promoted; the in-flight batch that failed or cancelled health is marked **`health_failed`**. The **`generation`** bump is **reverted** so remotes stay matched. The next `kive deploy` retries `health_failed` allocations without **`--force`**
- Stops the in-process hook runtime before exit

A **second interrupt** force-quits immediately (exit code 130). Worker-side changes already applied (restarts, rsync) are not rolled back. Use force-quit only when a mutation is hung — soft cancel will not interrupt mid-rsync or mid-lifecycle.

### SQLite consistency

Deploy keeps **`data/kive.db`** aligned with what workers already received:

- **Before** `generation` / plan-hash / promote writes — failures roll back; the DB is unchanged.
- **After** those writes begin (including reconcile stops, batch promotes, cancel, and job failures) — deploy **always commits** promotes and plan hashes. Partial success is durable so the next `kive deploy` can resume from hash state. The **`generation`** bump is persisted only when every job in the run deployed or skipped; unclean/cancelled runs revert it.
- Rolling batches record **`deploy_batch_intent`** through **`open`** → **`hooks`** → **`promoted`** until **post-batch health** succeeds. A crash after promote but before health leaves **`state=promoted`**; the next deploy finishes that health gate first (even when the job would otherwise look deploy-complete) and then clears the intent or marks **`health_failed`**.
- Deploy never rolls back promotes after mutating workers — that would leave the catalog behind the cluster.
- After commit, deploy runs **`VACUUM`** on `kive.db` to reclaim free pages.

---

## Prerequisites

1. Initialized bucket with **`kive build`** completed successfully.
2. **Host tools**: `bash`, `ssh`, `rsync`, and `python3` on the CLI host (`bun` when any hook uses `.ts`/`.js`; `ruby` when any hook uses `.rb`). Paths may be overridden in **`kive.conf`**. Deploy checks these before syncing.
3. **`kive.conf`**: `ssh.user`, `ssh.key` (under `secrets/`), optional `ssh.use_sudo`.
4. Workers reachable by SSH from the kive CLI host; ensure `secrets/worker.key` is authorized on workers.
5. The SSH user can run passwordless **`sudo -n`** on each worker (or is root). Deploy runs worker setup before syncing: it pins unpinned host keys, then installs **`python3`**, **`make`**, **`rsync`**, **`bash`**, **`timeout`**, **`podman`** (and **`sudo`** when `ssh.use_sudo` is true) when missing.
6. Each active job has a **`Makefile`** (or **`Makefile.bt`** / **`.tpl`** source) stored in `job_files` at build and materialized at deploy. **`job_control`** replaces Makefile lifecycle at deploy time but does not exempt the job from the build-time Makefile requirement.

---

## High-level pipeline

```mermaid
flowchart TB
  START([kive deploy]) --> TX[Open DB transaction + kv.Initialize]
  TX --> API[Start in-process hook runtime]
  API --> PRE[Host tools + worker setup: trust new hosts, install tools, host profile]
  PRE --> BUMP[Early generation bump + stage worker.json / jobs.json / bin/]
  BUMP --> HASH[Plan hash refresh: stage trees + detect skip/restart/reload]
  HASH --> PD[Global pre_deploy hooks]
  PD -->|failure| ABORT([Abort deploy run])
  PD --> REC[Reconcile once: stop removed/disabled allocations]
  REC -->|stop hook failure| ABORT
  REC --> WAVES["Jobs ordered by deployment_order ASC"]
  WAVES -->|lifecycle/health/rsync failure| ABORT
  WAVES --> META[Final metadata rsync; worker.json only on clean run]
  META --> PO[Global post_deploy hooks]
  PO -->|failure| ABORT
  PO --> COMMIT([Commit — persist generation only if clean])
```

Step-by-step list (same order):

```text
Open DB transaction + kv.Initialize
Start in-process hook runtime
Check host tools, then worker setup over SSH (pin unpinned host keys, install missing tools, apply host profile)
Early generation bump (+1, in-tx) + prepare worker.json / jobs.json / bin/ for all workers
Plan hash refresh (all deployable jobs, respects --jobs filter):
  stage + plan hash refresh (skip detection)
Global pre_deploy (all deployable jobs, respects --jobs filter):
  pre_deploy (if registered)
  pre_deploy failure aborts entire deploy
Reconcile once (respect --jobs filter), per batch:
  health_check (active allocations)
  stop + rsync (removed/disabled)
  after_allocation_stopped → promote (non-disabled) → health_check
  cleanup (removed job files; hash purge for removed)
  stop hook failure aborts entire deploy
For each job ordered by deployment_order ASC
(respect --jobs filter):
  skip lifecycle when rollout complete (--force overrides)
  deployJob rollout batches:
    new: health → rsync + start → after_allocation_started → promote → health
    upgrade: health → rsync + restart/reload → after_allocation_restarted → promote → health
    restart_policy: never → health → rsync → promote → health (no lifecycle)
  finalizeJobDeploy → idempotent promote sweep
  lifecycle, health, or rsync failure aborts remaining jobs
Final worker metadata rsync (jobs.json, bin/; worker.json only if all jobs skipped/deployed) on all catalog workers — also after abort
Global post_deploy (all deployable jobs with hooks; skipped when the run aborted; failure aborts deploy run)
Revert generation bump unless every job deployed/skipped
Commit transaction (promotes always; generation only if clean)
VACUUM kive.db
Return joined errors if any job failed
```

Before the generation bump, deploy runs the same worker setup as **`kive worker setup`**: for each catalog worker without a pin in **`data/.ssh/known_hosts`**, it runs **`ssh-keyscan`** (existing pins are left alone), then installs missing tools (`python3`, `make`, `rsync`, `bash`, `timeout`, `podman`, and `sudo` when `ssh.use_sudo` is true), enables `podman.service` and `podman.socket`, creates `/opt/kive` owned by `ssh.user`, and applies the host profile from `kive.conf` as root. Setup failure stops deploy before the generation bump. Per-job checks still verify `/opt/kive/host-profile` and kube limit requirements against job manifests. A job `host_profile` block is checked, not written. `--dry-run` does not SSH to workers for this step. After a worker reinstall, re-pin with **`kive worker trust -w <ip> --force`** from a trusted network.

---

## Deployment order

Jobs are processed serially by persisted **`deployment_order`** ascending
(computed at build from **`deployment_priority`**, **`deployment_seq`**, and name).
Build rejects a job whose priority is higher than a job it demands, so the
computed order cannot invert a demand.

Reference: [deployment-sequence.md](/reference/deployment-sequence) — priority,
demand graph, `deployment_seq` / `deployment_order` algorithms, and allocation batching.

Jobs with equal priority retain dependency order through `deployment_seq` inside
the computed rank.

---

## Which jobs run in a deploy

A job is considered only if it appears in the sequence and passes the **`--jobs`** filter.

**`JobNeedsRollout`** and registered hooks decide whether a job runs in a deploy wave:

| Condition | Action |
|-----------|--------|
| Active allocation has **no hash row** yet | Full rollout (first deploy). |
| `applied_hash != pending_hash` on an allocation | Full rollout (updated content). |
| `applied_hash` is **`health_failed`** | Full rollout (retry after post-batch health fail or cancel). |
| `applied_version != version` on an active allocation | Full rollout (version pending). |
| Rollout complete and job has **`post_deploy`** hooks | **Lifecycle skipped**; **`post_deploy`** still runs in the global post-deploy phase at end of deploy. |
| Rollout complete and **no** `post_deploy` hooks | **Skipped** — log: `deploy: skip lifecycle for job "..." (deploy complete on all allocations)`. |
| **`--force`** | Full rollout: stage and **restart** all active allocations (except new ones, which still **start**). Skips pre-batch health; post-batch still required. |

**`pre_deploy`** runs for every deployable job after plan-hash refresh and before reconcile when registered. **`post_deploy`** runs globally at end of deploy when registered, even when allocation hashes are unchanged. **`after_allocation_started`**, **`after_allocation_restarted`**, **`after_allocation_stopped`**, and **`job_control`** run only during rollout/reconcile.

### Hook failures stop the deploy run

| Hook failure | Behavior |
|--------------|----------|
| **`pre_deploy`** | Abort immediately — remaining jobs and later waves are not processed. |
| **`post_deploy`** | Abort immediately — promotions already completed for that job are **kept** (not reverted). |
| Lifecycle, health, rsync | Abort immediately — remaining jobs are not processed. Batches that passed post-batch health stay promoted; the in-flight batch is marked **`health_failed`** so the next deploy retries it. |

### Per-batch promote and deploy completion

During rollout, kive **promotes** each allocation batch **after `after_allocation_started` or `after_allocation_restarted` hooks succeed** and **before** the health gate for that phase. Hook failure blocks promote for that batch. Post-batch health failure or cancel marks **only that in-flight batch** `health_failed` (`applied_hash = __kive_health_failed__`); earlier batches that already passed health stay **promoted**. Deploy-mode pre-batch health skips `health_failed` rows so retry is not blocked by the still-unhealthy containers. Standalone **`kive health-check`** still probes them.

A job is **rollout complete** when all non-removed allocations are promoted (`JobNeedsRollout` false). **`finalizeJobDeploy`** runs an idempotent promote sweep. **`post_deploy`** runs once globally after all sequence waves and the final metadata rsync, unless the run aborted.

After a successful deploy wave, **`promoteAllocationHash`** (or per-batch promote) sets `applied_hash = pending_hash` and **`hash.applied_version = allocations.version`**. A re-run of `kive deploy` **resumes `health_failed`, unpromoted, and never-started jobs** without **`--force`**. Use **`--force`** to roll already-promoted jobs again without a workspace change.

---

## Allocation version tracking

Each active allocation tracks **running** vs **target** version alongside content hashes in **`allocation_hashes`** (`alloc_id` primary key).

| Field | Meaning |
|-------|---------|
| **`applied_version`** (`allocation_hashes`) | Last **promoted** (running) version on that allocation |
| **`version`** (`allocations` table) | Target version from **`kive build`** (`job.conf` → `jobs.version`) |

**Defaults:** Omitted manifest **`version`** → **`unknown`** in **`job.version`**; KV and allocation fields normalize to **`0.0.0`**. Build still requires an explicit version when the job participates in the demand graph.

```mermaid
sequenceDiagram
  participant B as kive build
  participant D as kive deploy
  participant W as worker Makefile
  Note over B,W: Per allocation across rolling batches
  B->>B: set version from manifest
  D->>W: start/restart/reload with CURRENT_VERSION + NEW_VERSION
  W-->>D: lifecycle complete
  D->>D: promote: applied_version := version
  Note over D: Other workers may still be on old applied_version until their batch promotes
```

**Lifecycle** (mirrors content hash promote):

```text
First deploy:     applied_version=0.0.0   version=2.0.0
                  → make start with CURRENT_VERSION=0.0.0 NEW_VERSION=2.0.0
                  → promote → applied_version=2.0.0

Upgrade:          applied_version=2.0.0   version=2.1.0
                  → restart/reload (per restart_policy) → promote → applied_version=2.1.0

Same version, unchanged tree: hash unchanged and `applied_version = version` → no lifecycle; **`pre_deploy`** / **`post_deploy`** still run when registered

Version-only bump: **`build`** updates `allocations.version`; **`deploy`** runs lifecycle when `hash.applied_version != allocations.version` even if the content hash is unchanged (typically **`reload`** when policy is **`reload`**)
```

During a **rolling deploy**, allocations on different workers can briefly differ (`applied_version` updated per allocation as each wave promotes).

**Where to read versions**

| Surface | Keys / fields |
|---------|----------------|
| Job-level KV (target) | `kive cat kv get kive/job/<job> version` |
| Catalog (per allocation) | `hash.applied_version` (running), `allocations.version` (target) — `kive cat deployments` |
| Templates (`.tpl`) | `{{ .CurrentVersion }}`, `{{ .NewVersion }}` on allocation context |
| Worker **`make`** env | `CURRENT_VERSION`, `NEW_VERSION` on `start` / `restart` / `reload` |
| Hook scripts | Same env vars (plus `NEW_ALLOCATIONS` / `UPDATED_ALLOCATIONS` for `job_control`) |

Per-allocation KV namespace **`kive/job/<job>/worker/<ip>`** does **not** store a **`version`** key — deploy clears any legacy copy on promote. Use job-level KV or template context **`.NewVersion`** for the build target.

Example Makefile upgrade hook:

```makefile
restart:
	@echo "Upgrading $(CURRENT_VERSION) -> $(NEW_VERSION)"
	./bin/upgrade.sh
```

Build-time **`version`** rules and demand **`min_version`** / **`max_version`** are separate — see [manifest.md](/reference/manifest#version).

---

Use **`kive deploy --dry-run`** to see whether a real deploy would run, without rsync, lifecycle, or hash promotion:

1. Stages job files under `tmp/workers/` and refreshes plan hashes from build-time catalog content (same as deploy). Then runs **`pre_deploy`** hooks when registered — in the same order as deploy (after hashes, before reconcile). **`pre_deploy` may SSH to workers** when the hook runs on allocations.
2. Computes **MD5** of each active allocation’s staged tree and compares to **`applied_hash`** in the database (rolled back afterward).
3. Prints per job whether deploy is required and per allocation the planned action: **start**, **restart**, **reload**, **sync**, or **skip**. When **`restart_globs`** or outside **`reload_globs`** paths force a restart, the line includes **`matched=`** with the changed paths. When **`reload_globs`** triggers reload, **`matched=`** lists the changed paths under the globs.

```bash
kive deploy --dry-run
kive deploy --dry-run --jobs api
kive deploy --dry-run --force    # preview forced redeploy
```

Example output when content changed since last promote:

```text
deploy dry-run: deployment required

deployment sequence 0:
  job "api": deploy required
    10.0.0.1  reload  applied_hash=abc... pending_hash=def...
    10.0.0.2  restart applied_hash=abc... pending_hash=def... matched=Makefile
```

When everything is promoted and the job has no post_deploy hooks:

```text
deploy dry-run: no deployment required

deployment sequence 0:
  job "api": skip (already promoted on all allocations)
```

When rollout is complete but post_deploy hooks are registered:

```text
deploy dry-run: deployment required

deployment sequence 0:
  job "api": post_deploy hooks only (no rollout)
```

---

## Default deploy path (`deployJob`)

For each job in a sequence wave that needs rollout (or when **`--force`**):

1. **Plan hashes** already refreshed during the staging phase (before **`pre_deploy`**)
2. **`deployJob`** — rollout batches below
3. **`finalizeJobDeploy`** — idempotent promote sweep
4. **KV checkpoint** after `deployJob`

When the job has **no** `job_control` commands, **`deployJob`** runs:

```mermaid
sequenceDiagram
  participant D as deploy
  participant W as worker
  participant H as health_check
  Note over D,H: Per batch (rollout_order × max_concurrent_*)
  D->>H: pre-batch health (deployed active)
  H-->>D: pass
  D->>W: rsync job files
  alt new allocation
    D->>W: make start (+ after_allocation_started hooks)
  else upgraded allocation
    D->>W: make restart or reload (+ after_allocation_restarted hooks)
  else restart_policy never
    Note over W: rsync only — no Makefile lifecycle
  end
  D->>D: promote hash + version
  D->>H: post-batch health (wait/retry)
  H-->>D: pass
  Note over D: next batch or finalizeJobDeploy promote sweep
```

| Phase | Path | Per-batch order |
|-------|------|-----------------|
| **New allocations** | **`handleNewAllocations`** | health → rsync + **start** → **`after_allocation_started`** → **promote** → health |
| **Updated allocations** | **`handleUpdatedAllocations`** | reload workers first, then restart workers; per batch: health → rsync + lifecycle → **`after_allocation_restarted`** → **promote** → health |
| **`restart_policy: never`** | config-only upgrades | health → rsync → **promote** → health (no lifecycle, no allocation hooks) |

When **`job_control`** commands exist, Makefile lifecycle is replaced by batched **`job_control`** scripts; per batch: health → rsync → commands → **promote** → health. **`finalizeJobDeploy`** is unchanged.

**Reconcile** (after plan-hash refresh and global **`pre_deploy`**, respects **`--jobs`** when set): per batch — health → stop + rsync → **`after_allocation_stopped`** → promote (non-disabled) → health → cleanup. Stop hook failure **aborts the entire deploy** (no cleanup, no job waves).

### Makefile lifecycle detail

1. **`handleNewAllocations`**: Workers where `applied_hash IS NULL` (new alloc) → per batch: health, rsync +  
   `python3 /opt/kive/<bucket_id>/bin/runner.py <bucket_id> start --jobs <job>`  
   in batches of **`max_concurrent_starts`** (0 = all at once), ordered by **`rollout_order`**.  
   **`after_allocation_started`** hooks run after each batch, then **promote**, then **health_check** (wait/retry).
   Before those starts, deploy rsyncs and runs **`make metrics-acl`** on nodes that still need a restart. Existing nodes still have the previous transport allow-list, and a spare cannot join until that list includes it. Restarting those nodes first would drop the cluster below quorum.
2. **`handleUpdatedAllocations`**: Workers where hash or version changed → lifecycle per **`restart_policy`** (see below) in batches of **`max_concurrent_restarts`**, ordered by **`rollout_order`**.  
   Per batch: health → rsync + **`make restart`** / **`make reload`** → **`after_allocation_restarted`** hooks → **promote** → **health_check** (wait/retry) before the next batch.
3. **`restart_policy: never`**: Per batch: health → rsync → **promote** → health (no Makefile targets).
4. **`finalizeJobDeploy`**: Idempotent promote sweep for any allocation not yet promoted (e.g. disabled).
5. **Global `post_deploy`**: Hooks with event `post_deploy` (job-wide wave, batched per allocation) run after all sequence waves and final metadata rsync. Each deployable job then finishes staged secret rotations: refresh `sha256_once` for rotated sources and clear the rotate flag. The log line is `password rotation applied for job`. A failed **`post_deploy`** skips that finish and leaves the flag `staged`. A job with no `post_deploy` hook still finishes. See [manifest.md](/reference/manifest#secrets).

When allocations are **stopped** during reconcile (removed/disabled), **`after_allocation_stopped`** hooks run once per stopped batch; **cleanup runs only after hooks pass**. If the job directory is already gone from **`workspace/jobs/`** (operator deleted the job), stop hooks are skipped — there is no `job.conf` or `_hooks/` left to run — and reconcile still stops workers and removes deploy artifacts.

**Makefile** on the worker (under `jobs/<job>/`) receives **`CURRENT_VERSION`** and **`NEW_VERSION`** in the environment for **`start`**, **`restart`**, and **`reload`**. Use them for upgrade logic (see [Allocation version tracking](#allocation-version-tracking)):

```makefile
start:
stop:
restart:
reload:
```

Job `data/`, `logs/`, `bin/`, `run/`, and `credstore/` on workers are excluded from rsync transfer (`--exclude=jobs/*/data`, etc.) and protected from `--delete` via rsync `P` filter rules so runtime state survives **rolling upgrades**. Memory secrets (`memory(true)`, or any `secret` rule at `run/<name>`) are encrypted under `/opt/kive/<bucket>/jobs/<job>/credstore/`. The Quadlet unit decrypts them into `/run/kive-<bucket>-<job>/` on start, including boot. Allocation removal unmounts a leftover `run/` tmpfs and deletes `credstore/` with the other deployed job files (see [Removed and disabled allocations](#removed-and-disabled-allocations)).

Any job subdirectory whose name starts with **`_`** (for example **`_hooks/`**, **`_prometheus/`**, **`_docs/`**) is **host-local**: it is staged on the CLI host, excluded from worker rsync (`--exclude=_*/`), and omitted from the allocation content hash so edits there do not trigger restart/reload.

---

## Applying changes on workers

Deploy runs **health_check** on **deployed active allocations** before each rollout or reconcile batch, then **rsyncs** and runs lifecycle when needed. A failed health gate avoids pushing new files or stopping workers when the cluster is already unhealthy. **`--force` skips the pre-batch gate** so an already-unhealthy job can be redeployed; **post-batch** health still applies after promote.

Deploy and **`kive health_check`** both use **deployed active allocations** (active rows with a promoted hash — `hash.applied_hash IS NOT NULL`). New allocations (`applied_hash` empty) are excluded until after promote. See [health-check.md](/reference/cli/health-check#relationship-to-deploy).

While a deploy health gate is still retrying, kive prints **`make status`** on failing workers every **10 seconds** for the operator (same as **`kive job status`**). Output is display-only: a missing **`status`** target or a non-zero **`make`** does not change whether the gate passes or times out.

### Unhealthy cluster: force or stop and redeploy

When the job is already unhealthy, pre-batch health blocks a normal deploy. Use **`kive deploy --force`** to skip that gate and restart (post-batch health still required). For rolling recovery of a fully unhealthy multi-allocation job (post-health would still see unhealthy siblings), clear promoted state with **`kive job stop --forget`**, then deploy:

```bash
kive deploy --force --jobs api
# or:
kive job stop api --forget
kive deploy --jobs api
```

Forgotten allocations have empty **`applied_hash`**, so they are not pre-health targets; deploy **starts** them and still requires **post-batch** health after promote. See [job.md](/reference/cli/job#unhealthy-recover-forget).

### What triggers rollout

| Situation | Typical action |
|-----------|----------------|
| First deploy on a worker (`applied_hash` empty) | **`make start`** |
| Pending tree differs from last promote (`applied_hash ≠ pending_hash`) | Lifecycle per **`restart_policy`** (below) |
| Only **`_hooks/**`** script content changed | **Skip** lifecycle — hooks still run from staged tree |
| Version target changed (`applied_version ≠ version`, same tree) | Same lifecycle policy (usually **`reload`** when policy is `reload`) |
| Already promoted on all active allocations | **Skip** — no rsync wave for that job |
| **`--force`** | Rollout all active allocations even when hash and version match |

**New allocations always start.** No policy or flag can replace `start` with rsync-only — use normal deploy for first boot, then tune policy for upgrades.

### Default path: Makefile + `runner.py`

When the job has no **`job_control`** commands, deploy calls **`runner.py`** on the worker, which runs **`make`** targets in the job directory:

| Target | When |
|--------|------|
| **`start`** | New allocation |
| **`restart`** | Full recreate / stop-start (policy **`always`** without **`reload_globs`**, or **`reload`** + **`restart_globs`** match, or **`always`** + outside **`reload_globs`**) |
| **`reload`** | Soft apply — config reload, HTTP `/-/reload`, `systemctl reload`, etc. (policy **`reload`**, or **`always`** + all changed paths match **`reload_globs`**) |

Each target receives **`CURRENT_VERSION`** and **`NEW_VERSION`** in the environment (see [Allocation version tracking](#allocation-version-tracking)).

Rolling batches use **`max_concurrent_starts`** (starts) and **`max_concurrent_restarts`** (restarts/reloads/sync), ordered by **`rollout_order`**. Each batch runs health before rsync/lifecycle and again after promote.

### Hook scripts (`_hooks/**`)

Hook scripts live under **`_hooks/`** on the CLI host staging tree. Like every other **`_`**-prefixed job directory, they are **not** rsynced to workers and do **not** change the allocation content hash. Edits to hook scripts alone do **not** trigger restart/reload — **`pre_deploy`** and **`post_deploy`** still run with the updated scripts on every deploy. Do **not** add `_hooks/**` to **`reload_globs`** for this behavior; it is automatic.

### `restart_policy` (manifest)

Set in **`job.conf`**. Default **`always`**. Applies to **updated** allocations only.

| Value | After rsync | Makefile |
|-------|-------------|----------|
| **`always`** | Recreate or full restart | `make restart` (see **`reload_globs`**) |
| **`reload`** | Soft apply when possible | `make reload` (see **`restart_globs`**) |
| **`never`** | Files only | — (rsync + promote) |

Example — Prometheus picks up rule and config changes without restarting the process when only non-critical files change:

```text
restart_policy("reload");
```

```makefile
reload:
	curl -sf -X POST http://127.0.0.1:$(PROM_PORT)/-/reload
```

Prometheus needs **`--web.enable-lifecycle`**. See [guides/prometheus.md](/guides/prometheus).

Stateful jobs (databases, queues) usually keep **`always`**. Stateless HTTP services and monitoring stacks often use **`reload`**.

### `restart_globs` (manifest, with `reload` only)

Optional list of **job-relative globs** (`*`, `?`, `**` — gitignore-style). **`kive build`** rejects **`restart_globs`** unless **`restart_policy`** is **`reload`**.

Kive stores **per-file digests** on each allocation in **`allocation_file_hashes`** (`alloc_id` + job-relative `path`): `pending_hash` / `applied_hash` for the last staged and rolled-out trees. On upgrade it diffs those maps:

```mermaid
flowchart TD
  A[Content or version changed?] -->|no| SKIP[Skip lifecycle]
  A -->|yes| NEW{New allocation?}
  NEW -->|yes| START[make start]
  NEW -->|no| POL{restart_policy}
  POL -->|never| RSYNC[rsync + promote only]
  POL -->|always| RG{All changed paths match reload_globs?}
  RG -->|yes| RELOAD1[make reload]
  RG -->|no| RESTART1[make restart]
  POL -->|reload| RG2{Any changed path matches restart_globs?}
  RG2 -->|yes| RESTART2[make restart]
  RG2 -->|no| RELOAD2[make reload]
```

- If **any changed path** matches a glob → **`make restart`**
- Otherwise → **`make reload`**

| Changed files | `restart_globs` | Result |
|---------------|-----------------|--------|
| `rules/alerts.yaml` | `["prometheus.yml", "Makefile"]` | reload |
| `Makefile` | same | restart |
| Version bump only (no file diff) | any | reload |
| No promoted file manifest yet | any | reload (conservative default) |

Example — reload for most edits, restart when compose or binaries change:

```text
  restart_policy("reload");
  restart_globs(
    "docker-compose.yml",
    "docker-compose.yml.tpl",
    "Dockerfile",
    "bin/**"
  );

```

Dry-run shows which paths triggered restart:

```text
10.0.0.3  restart applied_hash=... pending_hash=... matched=Makefile,bin/app
10.0.0.4  reload  applied_hash=... pending_hash=...
```

### `reload_globs` (manifest, with `always` only)

Optional list of **job-relative globs** (`*`, `?`, `**` — gitignore-style). **`kive build`** rejects **`reload_globs`** unless **`restart_policy`** is **`always`**. **`restart_globs`** and **`reload_globs`** cannot both be set on the same job.

Kive stores **per-file digests** on each allocation in **`allocation_file_hashes`** (`alloc_id` + job-relative `path`): `pending_hash` / `applied_hash` for the last staged and rolled-out trees. On upgrade it diffs those maps:

- If **every changed path** matches a glob → **`make reload`**
- If **any changed path** is outside the globs → **`make restart`**

| Changed files | `reload_globs` | Result |
|---------------|----------------|--------|
| `jenkins-files/config.yaml` | `["jenkins-files/**"]` | reload |
| `jenkins-files/config.yaml` + `Makefile` | same | restart |
| Version bump only (no file diff) | any | reload |
| No promoted file manifest yet | any | restart (conservative default) |

Example — restart when binaries or compose change, reload when only Jenkins config changes:

```text
  restart_policy("always");
  reload_globs("jenkins-files/**");

```

Dry-run shows which paths triggered reload or restart:

```text
10.0.0.3  restart applied_hash=... pending_hash=... matched=Makefile
10.0.0.4  reload  applied_hash=... pending_hash=... matched=jenkins-files/config.yaml
```

### Config-only push (`restart_policy: never`)

Set **`restart_policy: never`** in **`job.conf`** to rsync and promote without **`start`**, **`restart`**, or **`reload`** on upgrades. Deploy runs per-batch health → rsync → promote → health. **New allocations still start** on first deploy — there is no rsync-only substitute for **`start`**.

Use when the process reads files directly from disk, or when you will run **`kive job run <job> --target reload`** yourself afterward.

```text
restart_policy("never");
```

Dry-run reports **`sync`** for these allocations.

### `job_control` (custom lifecycle)

If the manifest registers **`job_control`**, default **`start` / `restart` / `reload`** are **not** used. Your script receives **`NEW_ALLOCATIONS`**, **`UPDATED_ALLOCATIONS`**, **`CURRENT_VERSION`**, and **`NEW_VERSION`** — implement canary, blue/green, or sync logic there. See [hook-api.md](/reference/hook-api).

**`restart_policy`**, **`restart_globs`**, and **`reload_globs`** do not apply on this path.

---

## Staging and rsync

### Staging (`tmp/workers/<worker_ip>/`)

| Path | Content |
|------|---------|
| `worker.json` | `bucket_id`, `worker_id`, labels, `generation` |
| `jobs.json` | Active jobs on this worker (removed jobs omitted) |
| `bin/runner.py`, `bin/worker.py` | Embedded helpers |
| `jobs/<job>/` | Copy of `job_files` + rendered `.tpl` + `certs/` |

### Rsync

- From the bucket directory on the CLI host to **`agent@<worker>:/opt/kive/<bucket_id>/`** (user from `kive.conf`).
- **Staging rsync**: per rollout/reconcile batch via **`syncWorkerFiles`** (filter includes only jobs in that batch).
- **Certificate rsync**: before the job sync, kive creates each selected job's worker-side **`certs/`** directory if needed. The job-tree pass excludes and protects that directory; a second filtered pass updates only its contents with **`--inplace`** and deletes obsolete certificate files. This preserves the directory inode used by live bind mounts while refreshing PEM bytes.
- **Final metadata rsync**: one pass on **all catalog workers** — refreshes **`jobs.json`** and **`bin/`**. Job trees untouched. Runs even after soft cancel. **`worker.json`** is included only when every job in the run skipped or deployed successfully (health failures / cancel count as unclean; remotes keep the previous `worker.json` and catalog **`generation`** is reverted). Mid-rollout job rsync never transfers `worker.json`.

### Templates (`.tpl`)

Files under `jobs/<job>/` ending in **`.tpl`** are rendered at staging time. Full reference: [templates.md](/reference/templates).

### Prometheus job staging

When the staged job ships **`prometheus.yml`** or **`prometheus.yml.tpl`**, kive assembles monitoring artifacts **before** rsync (from **`job_files`**, not from `kive/prometheus` KV except scrape expansion):

| Output (under `jobs/kive_prometheus/` on worker) | Source |
|---------------------------------------------|--------|
| `rules/<kive_job>/*.yaml` | Each job's `_prometheus/alerts/` (as authored, including `annotations.runbook`), only if the job has ≥1 non-removed allocation (active or disabled) |
| `rules/kive/certs.yaml` | Embedded cert alert rules when server config exists |
| `prometheus.yml` (rendered) | Template with `{{ scrapeConfigs }}` / `{{ ruleFiles }}` |

Runbooks and Observe dashboard plugins stay in the kive catalog; they are not copied onto the Prometheus worker.

**`{{ scrapeConfigs }}`** reads scrape KV (`kive/prometheus/scrape*`), expands `kive:port/*` using **active** allocations, and **skips** jobs that would expand to zero targets (does not fail the whole render).

**`{{ ruleFiles }}`** lists assembled alert paths for jobs with ≥1 **non-removed** allocation (active or disabled), matching deploy assemble.

After deploy **commits**, kive **best-effort** pushes cert expiry metrics via Prometheus remote write (see [certs.md](/reference/certs#prometheus-metrics-optional)).

Details: [prometheus.md](/guides/prometheus).

---

## Removed and disabled allocations

| State | Behavior |
|-------|----------|
| **`removed=1`** (worker/job dropped at build) | If previously deployed: **stop**, then remove deployed job files on the worker, including **`bin/`** (**`data/`** and **`logs/`** are left in place for redeploy). Local staging under `tmp/workers/<ip>/jobs/<job>/` is removed. File rules are skipped when that job is absent from the staged tree, so `chown` does not run on paths rsync just deleted. Workers removed from **`workers.conf`**: after all their removed allocations are processed, **`rm -rf /opt/kive/<bucket_id>/`**. Unreachable removed workers are assumed dead (logged, deploy continues). |
| **`disabled=1`** | Excluded from start/restart/reload/rsync targets; **stop on every deploy** during reconcile (even if `applied_hash` is empty), **before** any hash/version promote; **keep** deployed job files and KV. **`kive build` does not clear `applied_hash`** on disable (so **`kive gc`** can still refuse removed allocations until deploy stops them). After a **successful** reconcile stop, deploy clears **`applied_hash`** and **`applied_version`**; failed stop leaves them set. Content and version changes are still **staged and hashed** (`pending_hash` / file digests updated on deploy); **`applied_hash` is not promoted** while disabled (rollout shows `disabled` or `disabled_restart` in `kive cat deployments`). After re-enable (`kive build` clears `disabled.conf`) and a prior successful stop (empty **`applied_hash`**), deploy **starts** the allocation via **`GetNewAllocations`**. **`kive job stop --forget`** can clear promoted state without a full deploy. |

Redeploying the same job on the same worker reuses existing **`data/`** and **`logs/`** (rsync excludes those paths); **`bin/`** is recreated by **`make start`**. **`deploy`** deletes the allocation **hash row** when reconciling **`removed=1`** allocations (even if the job is skipped from rollout), so a later redeploy treats it as a **new** rollout (`make start`) while worker **`data/`** and **`logs/`** remain. After **`build`**, kive best-effort refreshes **`pending_hash`** so content/KV changes show as pending rollout before **`deploy`** promotes (`applied_hash = pending_hash`) and applies lifecycle.

When reconcile finishes and a job has **no non-removed allocations** (every row `removed=1`), deploy purges all job-scoped KV namespaces. Jobs with **disabled-only** allocations retain KV. **`kive build`** also clears build-owned namespaces when the job is inactive. Run **`kive gc`** to delete worker **`jobs/<job>/`** trees and purge removed allocation rows from the catalog.

**Stop concurrency:** Catalog jobs honor **`max_concurrent_stops`** (**0** / unset = all stop targets in one parallel batch). Off-catalog jobs always stop all workers in one batch. Each stop batch runs health before stop and again after promote.

---

## `pre_deploy` and `post_deploy`

- Registered in manifest with `executed_on`: `pre_deploy` / `post_deploy`.
- Run via **`hooks`** on the CLI host (Python or Bun).
- **`pre_deploy`**: runs for every deployable job **after plan-hash refresh and before reconcile** (respects **`--jobs`** filter). Plan hashes are computed from build-time staged content; KV writes in `pre_deploy` do not affect template rendering or hashes for the current deploy.
- **`post_deploy`**: runs **globally at end of deploy** for every deployable job with hooks registered, even when lifecycle was skipped. Skipped when the run aborted (lifecycle/health/rsync failure, **`pre_deploy`** failure, reconcile stop-hook failure, or soft cancel).
- **`pre_deploy` failure**: **stops the deploy run** immediately (reconcile and waves are not processed).
- **`post_deploy` failure**: **stops the deploy run** immediately; promotions already completed are **kept** (not reverted). Staged secret rotation for that job is left `staged`.
- After a successful **`post_deploy`**, or immediately when the job has no **`post_deploy`** hook, deploy finishes staged secret rotations. See [manifest.md](/reference/manifest#secrets).

### KV checkpoint

Hooks can write to the in-memory KV store (e.g. connection strings for templates). After each job’s global **`pre_deploy`** phase and after each job’s **`deployJob`**, kive flushes pending KV changes into the **deploy transaction** via **`kv.PersistToSessionTransaction`**.

Those writes commit when deploy commits (including **partial deploy** — successful jobs persist even if a later job fails and remaining jobs are not started). If deploy aborts before commit, KV checkpoint writes roll back with the rest of the catalog state.

---

## Partial deploy and retry

1. Job A succeeds → content hashes and **`applied_version`** **promoted**.
2. Job B fails mid-rollout (e.g. health on batch 2) → batch 1 allocations stay **promoted**; batch 2 is marked **`health_failed`**; later batches of B are not started; **later jobs are not started**.
3. Global **`post_deploy`** is **skipped** (the run aborted).
4. Transaction still **commits**; command returns **`deploy failed`** with errors.
5. Fix and run **`kive deploy`** again:
   - Job A: lifecycle skipped; **`post_deploy`** runs again when hooks registered.
   - Job B: resumes rollout from **`health_failed`** and unpromoted allocations (restart, not skipped as deploy-complete).
   - Jobs after B that never started: full rollout.

Use **`kive deploy --force`** to redeploy promoted jobs without a workspace change (skips **pre-batch** health; **post-batch** still applies). For a clean **start** after clearing promoted state, use **`kive job stop --forget`** then **`kive deploy`**.

---

## `generation`

At the start of every deploy (after prerequisites), **`bucket.generation`** increments once in the open transaction before global **`pre_deploy`** and reconcile (for in-run logs / staging). The bump is **persisted** only when every job in the run skipped or deployed successfully; unclean or cancelled runs **revert** it before commit so remotes stay matched. Workers receive the new value in **`worker.json`** only on that clean path.

**`kive deploy --dry-run`** never bumps **`generation`**.

---

## Configuration

Uses **`kive.conf`** at the bucket root (SSH user, key file under `secrets/`, sudo for remote rsync). See [configuration.md](/reference/configuration).

Worker key path: **`secrets/<ssh_key>`** relative to the bucket root.

---

## Inspect state

```bash
kive cat allocations
kive cat deployments
kive cat jobs
kive info
```

Plan hash state lives in **`allocation_hashes`** (keyed by `alloc_id`). **`kive cat deployments`** shows **`pending_hash`**, **`applied_hash`**, versions, and rollout (`removed`, `disabled`, or hash-derived `new` / `restart` / `promoted` / `health_failed`). Use **`--active`** to see only allocations deploy would target.

---

## Common failures

| Symptom | Likely cause |
|---------|----------------|
| SSH / rsync errors | Wrong key, firewall, worker down, sudo needed (`ssh.use_sudo=true`) |
| `deploy: skip job` on first deploy | Run `build` first; allocation should have no hash row until first successful promote |
| `deploy: skip job` after workspace edit | Run **`kive build`** then **`kive deploy`**; build best-effort refreshes plan hashes, and deploy refreshes again before the skip check |
| Job not staging | `pre_deploy` failed or `JobNeedsRollout` false |
| Template panic | KV key missing; namespace not allowed in `.tpl` |
| `health check failed` | `health_check` command returned non-zero |
| Stale files on worker | Deploy removes deployed job files and **`bin/`** on dealloc (keeps `data/`/`logs/`); GC deletes remaining runtime dirs; rolling-upgrade rsync never touches `bin/` |

---

## Related

- [build.md](/reference/cli/build) — catalog and sequences
- [templates.md](/reference/templates) — `.tpl` rendering
- [KV namespaces](/reference/kv/namespaces) · [KV persistence](/reference/kv/persistence)
- [hooks.md](/reference/cli/hooks) · [hook-api.md](/reference/hook-api)
- [disable and drain](/guides/disable-and-drain) — disable/re-enable
- [rolling-deploy](/guides/rolling-deploy) — `max_concurrent_restarts`, version upgrades
- [debugging-deploy.md](/guides/debugging-deploy) — dry-run, `cat deployments`, failures
- [health-check.md](/reference/cli/health-check) — standalone health checks
- [job.md](/reference/cli/job) — manual start/stop/restart/reload
- [gc.md](/reference/cli/gc) — purge removed allocations
