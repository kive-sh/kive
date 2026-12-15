---
title: Deployment sequence and demands
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


How **hook demands** express cross-job dependencies, how **`deployment_seq`**
orders **`kive build`** (`post_build`), how **`deployment_priority`** prefers
jobs globally, and how build computes **`deployment_order`** as the final
deploy rank.

Manifest fields: [manifest.md](/reference/manifest). Concepts: [start/concepts](/start/concepts).

---

## Hook demands

A **demand** says: the named upstream job must appear **earlier** in deployment order. Demands are declared on the dependent hook; **`deployment_seq` is computed per job**.

```text
hook hook_migrate {
  executed_on("pre_deploy");
  demands {
    job("database");
    config {
      min_version("2.0.0");
    }
  }
}
```

| Field | Role |
|-------|------|
| `demands.job` | Upstream job name (required when using demands) |
| `demands.hook` | Optional upstream hook on that job |
| `demands.config` | JSON for runtime `GET /demands`; **`min_version`** / **`max_version`** validated at build |

Write demands as a **`demands { ... }` block** inside the hook (not a top-level `demands(...)` call).

**Job-only (default)** — use when you only need catalog validation, version bounds, and deploy order. Omit `demands.hook`; the upstream job does not need a marker hook or `_hooks/` script.

**Hook-specific (optional)** — add `demands.hook` when an upstream hook needs reverse runtime discovery through **`GET /demands`**. A hook cannot be set without `demands.job`. Self-reference is rejected.

```mermaid
flowchart LR
  DB["database<br/>deployment_seq 0"]
  API["api<br/>deployment_seq 1"]
  FE["frontend<br/>deployment_seq 2"]
  DB -->|"job-only: hook_migrate demands database"| API
  API -->|"hook-specific: hook_assets demands hook_migrate"| FE
```

Demands define **catalog validation and order**, not automatic execution or runtime readiness. `min_version` and `max_version` check the upstream manifest target in the current build catalog; they do not require an allocation or prove that version is running. For hook-specific demands, the upstream hook is not re-run when a downstream hook fires unless you invoke it yourself or register it on the same deploy event.

### Build validation

After all jobs sync, **`ValidateHookDemands`** runs:

| Check | Error |
|-------|--------|
| `demands.hook` without `demands.job` | `ErrInvalidHookDemand` |
| Unknown upstream job/hook | `ErrInvalidHookDemand` |
| Missing `version` on dependency participants | `ErrInvalidJobVersion` |
| Upstream version outside min/max | `ErrHookDemandVersionMismatch` |
| Cycle in demand graph | `ErrCircularHookDependency` |

### Runtime behavior

Hook-specific demands do **not** auto-run the upstream hook. Hooks can call **`GET /demands`** (`ListHookDemands`) to see downstream dependents:

```go
demands, err := kivewasm.NewClient().ListHookDemands()
if err != nil {
	panic(err)
}
for _, d := range demands {
	fmt.Println(d.Job, d.Hook, d.DemandConfig)
}
```

API details: [hook-api.md](/reference/hook-api).

Job-only demands have no target hook, so they are not returned by a hook's `GET /demands` lookup.

---

## `deployment_priority`

Set the `deployment_priority` integer in a job manifest to control
global deploy preference. Higher values rank earlier; omitted values default to `0`.
Negative values are allowed and rank after priority `0`.

Demands must remain satisfiable: when job A demands job B, A's priority must be
less than or equal to B's priority. `kive build` rejects a higher-priority
dependent and reports the job, hook, demanded job, and both values.

Priority feeds **`deployment_order`** (below). It is not used alone at deploy time.

---

## `deployment_seq`

Integer assigned to every **job** during
**`kive build`**. Lower numbers mean earlier in the demand graph. Build
`post_build` hooks use sequence order directly. Deploy uses **`deployment_order`**
(which incorporates sequence among equal priorities).

### Computation

After **`BuildAllocations`**, **`BuildDeploymentSequence`**:

1. Builds a graph from **`hooks`** where **`demand_job != ''`** (edge: dependent → upstream).
2. Seeds every catalog job at level **0**, including jobs with no hooks.
3. Recursively assigns level **N+1** to jobs demanding a job at level **N**.
4. Sets each job’s **`deployment_seq`** to the **maximum** level among its hooks.

Jobs with **no hooks** stay at sequence **0**.

### Example chain

```text
database (seq 0)  ──demand──►  api (seq 1)  ──demand──►  frontend (seq 2)
```

| Job | Command | demands | deployment_seq |
|-----|---------|---------|----------------|
| `database` | *(none required)* | *(empty)* | **0** |
| `api` | `hook_migrate` | `database` | **1** |
| `frontend` | `hook_assets` | `api` / `hook_migrate` | **2** |

Multiple demands → **max depth** across chains. Cycles fail build.

```mermaid
flowchart TB
  subgraph seq0["Wave 0 — deployment_seq = 0"]
    D["database: start / restart / hooks"]
  end
  subgraph seq1["Wave 1"]
    A["api: start / restart / hooks"]
  end
  subgraph seq2["Wave 2"]
    F["frontend: start / restart / hooks"]
  end
  seq0 --> seq1 --> seq2
  note1["Jobs in the same wave roll out serially<br/>Each job uses its own max_concurrent_* allocation batches"]
```

Jobs with equal priority follow these waves when computing **`deployment_order`**.
Jobs within a wave roll out serially in name order.

---

## `deployment_order`

Contiguous zero-based rank assigned to every catalog job during **`kive build`**
by **`BuildDeploymentOrder`**, after **`BuildDeploymentSequence`**. This is the
single field **`kive deploy`** and dry-run use for job iteration.

### Computation

Rank all jobs by:

1. `deployment_priority` descending
2. `deployment_seq` ascending
3. job name ascending

Then assign `deployment_order = 0, 1, 2, …` in that order. Stored on **`jobs`**
and exposed through **`kive cat jobs`**.

### Example

| Job | priority | seq | deployment_order |
|-----|----------|-----|------------------|
| `database` | 10 | 0 | **0** |
| `api` | 0 | 1 | **1** |
| `frontend` | 0 | 2 | **2** |

A higher-priority job can rank before a lower-priority job with a smaller
sequence; build validation guarantees this cannot invert a demand edge.

---

## Where sequence is used

### `kive deploy`

```text
Early generation bump + prepare worker metadata
Plan hash refresh (all deployable jobs): stage → plan hash refresh
Global pre_deploy (all deployable jobs): pre_deploy (if registered)

reconcile once (all jobs): per batch — health → stop + rsync → after_allocation_stopped → promote → health → cleanup

jobs ← all jobs ordered by deployment_order ASC
       (respect --jobs filter)
for each job in jobs:
  skip lifecycle if deploy complete (--force overrides)
  rollout batches:
    new: health → rsync + start → after_allocation_started → promote → health
    upgrade: health → rsync + restart/reload → after_allocation_restarted → promote → health
    never: health → rsync → promote → health
  promote sweep (finalizeJobDeploy)
  lifecycle, health, or rsync failure aborts remaining jobs (post_deploy skipped)

final worker metadata rsync (jobs.json, bin/; worker.json only if all jobs skipped/deployed)
global post_deploy (all deployable jobs with hooks; skipped when the run aborted)
commit (partial deploy: keep promotions already completed)
```

Jobs roll out serially in **`deployment_order`**. A lifecycle, health, or rsync
failure **aborts remaining jobs**; promotions already completed are kept and the
next `kive deploy` resumes failed and never-started jobs. Each job applies its own
**`max_concurrent_starts`** (starts) and **`max_concurrent_restarts`** (upgrades:
restart or reload). Worker order within batches uses KV **`rollout_order`**.
A higher-priority job can therefore run before a lower-priority job with a lower
sequence; build validation guarantees this cannot invert a demand edge.

Rolling batch details: [guides/rolling-deploy.md](/guides/rolling-deploy).

### `kive build` — `post_build`

After the main transaction commits, **`post_build`** hooks run in **sequence order** (0 first). Any failure **fails the build**.

### Not ordered by `deployment_seq`

| Command | Ordering |
|---------|----------|
| `kive job start/stop/restart/reload` | Manual |
| `kive hooks` (cli) | Selected job only |
| `kive health_check` | Per `--jobs` flag |
| `kive run_command` | Unrelated |
| `kive worker facts --generate-workers` | Updates `workspace/workers.conf` **memory/cpu** only (disk usage is print-only; no DB until **`kive build`**) |

---

## End-to-end example

**Goal:** Deploy the database job before the API migration without a database marker hook.

**`workspace/jobs/database/job.conf`:**

```text
version("1.0.0")
selectors("worker")
```

**`workspace/jobs/api/job.conf`:**

```text
version("1.0.0")
selectors("worker")
hook hook_migrate {
  executed_on("pre_deploy", "cli");
  demands {
    job("database");
    config {
      min_version("1.0.0");
    }
  }
}
```

```bash
kive build
kive cat jobs          # e.g. database 0 (0, 0); api 1 (0, 1)
kive deploy            # wave 0: database; wave 1: api
```

---

## upgrade_after

`upgrade_after` is a job-level block, not a demand. It does not change `deployment_seq`, so a first install keeps demand order. After `pre_deploy`, `kive deploy` moves job J to sit immediately after job X when all three hold:

- J's manifest resolves `upgrade_after` to X. `job("name")` or `job_setting("key")` — a blank setting is no constraint.
- J already has a promoted allocation hash.
- X still needs a rollout.

```text
upgrade_after {
  job_setting("be_job");
}
```

`--jobs` that selects J and not X adds X when X still needs a rollout. `kive deploy --dry-run` uses the same order. A cycle with `demands` is not recorded in `deployment_seq`: the frontend can demand nothing from the backend, and still roll after it on an upgrade.

## Inspect and debug

```bash
kive cat jobs
kive cat hooks
kive cat allocations
kive deploy --dry-run
```

---

## Quick reference

| Concept | Stored in | Set by |
|---------|-----------|--------|
| Command + demand | `hooks` | `kive build` |
| `deployment_seq` | `jobs.deployment_seq` | `BuildDeploymentSequence` |
| `deployment_order` | `job.deployment_order` | `BuildDeploymentOrder` |
| Deploy job order | — | `kive deploy` (`deployment_order` ASC, then `upgrade_after`) |
| `post_build` order | — | `kive build` (`deployment_seq` 0 → max) |
| Rolling upgrades | `max_concurrent_restarts` | Per job, per wave (restart or reload) |
| Rolling first deploy | `max_concurrent_starts` | Per job, per wave |
| Rollout worker order | `rollout_order` KV | Build sync; optional `pre_deploy` override |

---

## Related

- [manifest.md](/reference/manifest)
- [cli/deploy.md](/reference/cli/deploy)
- [cli/build.md](/reference/cli/build)
- [guides/debugging-deploy.md](/guides/debugging-deploy)
