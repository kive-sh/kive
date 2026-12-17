---
title: "`kive build`"
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


**Build** reads your workspace from disk, updates the bucket database (`kive.db`), fills the in-memory **KV store** (then persists it), and generates TLS material. It does **not** contact workers.

---

## CLI

```bash
kive build [--delete-secrets-kv]
```

| Flag | Description |
|------|-------------|
| `--delete-secrets-kv` | Force delete `vars/job/<job>` and `secrets/job/<job>` for workspace jobs with **no active allocations** |
| *(default)* | Full workspace reconcile (no job or worker filter) |

Server UI: **Garbage collection** → **Run GC** ▾ → **GC (Delete secrets KV)** runs build with `delete_secrets_kv: true` then GC. Deployments **Build** stays the default build without this flag.

---

## Prerequisites

1. **`kive init`** in the bucket directory (creates DB schema, default `kive.conf`, CA, SSH key).
2. **`CGO_ENABLED=1`** when compiling kive (SQLite driver).
3. **Host tools** for `post_build` hooks: `python3`, `bun`/`ruby` (if using those runtimes), `bash`, `ssh`, `rsync`.
4. Valid **`workspace/workers.conf`** and at least one job under **`workspace/jobs/<name>/`** with `job.conf` and **`Makefile`**.

Build rejects **symlinks** and other non-regular files under operator-consumed inputs: `kive.conf`, `promotion.conf` / `webhook.conf` (when present), `workspace/`, `templates/`, and `secrets/`. Dependency/cache trees under jobs (`.venv`, `venv`, `node_modules`, `__pycache__`) are skipped, matching job capture.

Job signatures are informational vendor provenance and source-change markers for a trusted operator. Unsigned jobs and jobs with invalid signatures still build; their status is recorded in `kive cat jobs`, Workspace → Jobs, and build audit logs. See [Job signing](/reference/configuration#job-signing-purpose-and-trust).

---

## Workspace inputs

### `workspace/workers.conf`

Worker blocks (hosts are SSH targets from the kive CLI host):

```text
worker {
  host("10.0.0.1");
  labels("worker", "gpu");
  memory("4096 mb");
  cpu("2000 mhz");
    tags {
    zone("a");
  };
};
```

- **`host`**: Worker IP or hostname (required, unique).
- **`labels`**: Used for job **selectors** (label matching). The label `worker` is always added automatically.
- **`memory` / `cpu`**: Parsed to MB / MHz; stored on the worker row and exposed in KV. Set manually or probe with **`kive worker facts --generate-workers`** — [worker.md](/reference/cli/worker).
- **`tags`**: Arbitrary key/value strings → namespace `kive/worker/<ip>/tags/<key>`.
- **`position`**: Ordering field (assigned from file order on read when omitted).

Optional fields are omitted from the file when unset.

Workers removed from `workers.conf` are marked **`removed`** on allocations (not deleted until deploy/GC).

### `workspace/jobs/<job>/job.conf`

```text
version("1.0.0")
selectors("worker")
max_concurrent_restarts(2)
max_concurrent_starts(0)
max_concurrent_stops(0)
resources {
  memory {
    min("128 mb")
    max("512 mb")
  }
  cpu {
    min("100 mhz")
    max("500 mhz")
  }
  ports {
    http_port { }
  }
}

hook hook_setup {
  executed_on("post_build", "pre_deploy")
  demands {
    job("other_job")
  }
}

certs {
  tls {
    pkcs8(false)
    one(true)
    subject {
      common_name("app.example")
    }
  }
}
```


| Field | Purpose |
|-------|---------|
| `version` | Job version string — see [Job version](#job-version) below |
| `selectors` | Worker **labels** for placement. When omitted, the **job name** is used (all selectors must match worker labels). |
| `max_concurrent_restarts` | Rolling restart batch size during **deploy** upgrades (minimum 1; default 1). |
| `restart_policy` | Default **`always`**. **`reload`** runs `make reload` on upgrades; **`never`** rsyncs without lifecycle. |
| `restart_globs` | Only with **`reload`**. Changed paths matching a glob run **`restart`** instead of **`reload`**. |
| `reload_globs` | Only with **`always`**. Reload when **all** changed paths match a glob; otherwise **`restart`**. Mutually exclusive with **`restart_globs`**. |
| `max_concurrent_starts` | Rolling **start** batch size on first deploy (0 = all new allocations at once). |
| `max_concurrent_stops` | Rolling **stop** batch size during deploy reconcile (0 = all stop targets at once). |
| `min_allocations_count` | Integer minimum of non-removed allocations, checked at build when the job has at least one allocation. A role block is checked on deploy instead. |
| `resources.memory` / `cpu` | **Min/max bounds** in manifest; **actual** reservation from `bucket.jobs.conf` or `bucket.jobs.<env>.conf` (`jobs_profile` in `kive.conf`) — [resources-and-placement.md](/reference/resources-and-placement). |
| `resources.ports` | Named ports: `{}` or object (kive assigns from pool), integer or object with `port` (fixed). Optional `protocol` (`http`/`https`/`tcp`/`udp`) and `exposure` (`cluster`/`public`); defaults `tcp` + `cluster` |
| `hooks` | Named commands (must be prefixed `hook_`). |
| `certs` | Per-job cert definitions → generated into KV per worker. |

### Job version

Each job may declare **`version`** in `job.conf`. Build stores the raw value in **`job.version`** (omitted manifest → **`unknown`**) and the normalized value in KV **`kive/job/<job>/version`** (**`0.0.0`** when omitted). **`NormalizeDeployVersion`** maps empty and **`unknown`** to **`0.0.0`** for allocations and deploy.

Per-allocation **target** version (`allocations.version`) is set on **`kive build`** from `job.conf`. **Running** version (`hash.applied_version`) is updated on **deploy** promote — see [deploy.md](/reference/cli/deploy#allocation-version-tracking).

**Format** (validated when the field is present or required):

- Semver-like: `major.minor.patch` (missing segments default to `0`, so `"1"` → `1.0.0`)
- Optional leading `v` (`v2.1.0`)
- Optional prerelease suffix (`2.0.0-rc1`)
- Rejected: empty string, `unknown`, more than three numeric segments

**When `version` is required**

| Job role | Rule |
|----------|------|
| Standalone job (no demands, not demanded) | Optional — omit allowed |
| Job with **`demands.job`** set on any command | Must declare **`version`** |
| Upstream job referenced by another job’s demand | Must declare **`version`** |

**Version constraints on dependencies**

In **`demands.config`**, optional bounds are checked against the **upstream job’s `version`** at build (inside a hook’s **`demands { ... }` block**):

```text
hook hook_migrate {
  executed_on("pre_deploy");
  demands {
    job("database");
    config {
      min_version("2.0.0");
      max_version("3.0.0");
    }
  }
}
```


- `min_version` / `max_version`: string (`"2.1.0"`) or integer (`2` → `2.0.0`)
- Build fails with **`ErrHookDemandVersionMismatch`** when upstream version is out of range
- `hook` is optional. Omit it when catalog presence, version validation, and deployment ordering are sufficient; the upstream job then needs no marker hook script.
- These checks use the upstream manifest target in the build catalog. They do not require an allocation or prove that version is already running.

Full rules: [manifest.md](/reference/manifest#version) · [deployment-sequence.md](/reference/deployment-sequence#build-validation)

### Job directory rules

- **`job.conf`** or **`job.conf.bt`** is **required** (`.bt` stays on disk as-is; `[[job_name]]` / `[[bucket_id]]` / `[[job_id]]` / `[[kive_git_hash]]` are transpiled when materializing for deploy/hooks, and when build reads the manifest for metadata).
- **`Makefile`**, **`Makefile.bt`**, **`Makefile.tpl`**, or **`Makefile.tpl.bt`** is **required** at build for every job (including jobs that use **`job_control`** for deploy lifecycle). Default deploy without **`job_control`** runs **`runner.py`** → **`make start|stop|restart|reload`** per **`restart_policy`**.
- Each output file may use **one** source form only: plain, `.bt`, `.tpl`, or combined **`.tpl.bt`** (not `.bt.tpl`). Build fails when multiple forms target the same path.
- Reserved directories on disk: **`data/`**, **`logs/`**, **`bin/`** must **not** exist under the job folder (they are created on workers at runtime).
- Job, template, and command files stay on disk (`workspace/jobs/`, `templates/`, `workspace/commands/`). Build validates those trees and writes catalog metadata (`jobs`, `hooks`, `job_ports`, `job_certs`, …). Deploy stages from `workspace/jobs/`.

### Health check (build validation)

A job may define **manifest probes**, **health hooks**, or **both**:

- **`health_check`** in `job.conf` (built-in tcp/http/ssh probes under `liveness` / `readiness`), and/or
- A **`hook_*`** with **`executed_on("liveness")`** or **`executed_on("readiness")`**

Liveness runs before readiness. Within each channel, manifest probes run first, then hooks. Manifest probes are stored in **`job.health_check`** (JSON). Command-based health is stored in **`hooks`** like other events. See [health-check.md](/reference/cli/health-check).

### `workspace/disabled.conf` (optional)

How-to: [disable-and-drain.md](/guides/disable-and-drain).

```text
disabled {
  job myjob { allocations("10.0.0.1"); };
  workers("10.0.0.2");
};
```

- Disable entire job: `job myjob { };`.
- Disable specific workers for a job: `job myjob { allocations("<worker_ip>"); };`.
- Disable all jobs on a worker: `workers("<ip>");`.


Disabled allocations are not **active** for deploy lifecycle (start/restart/reload/rsync) but still receive hook fan-out and deploy staging; rows remain until removed from workspace/build.

### `workspace/bucket.jobs.conf` (optional)

Per-job **reservations** for memory and CPU in the current environment. Values must fall within manifest **min/max** (`resources.memory` / `resources.cpu`). CPU MHz is validation metadata only and is not applied to Docker.

```text
job myjob {
  memory("256 mb");
  cpu("500 mhz");
};
```

| `jobs_profile` in `kive.conf` | File used |
|---------------------------------------|-----------|
| `""` | `bucket.jobs.conf` |
| `"prod"` | `bucket.jobs.prod.conf` |

See [configuration.md](/reference/configuration#job-memory-and-cpu-manifest-bounds-vs-bucket-overrides) and [resources-and-placement.md](/reference/resources-and-placement).

### `workspace/jobs/<job>/vars.conf` (optional)

Flat per-job settings synced at build into **`vars/bucket/job/<job>`**, merged with that job’s block in the active `bucket.jobs*.conf` (`bucket.jobs` wins on conflict). Stale keys are removed from the build-owned namespace; hook keys in **`vars/job/<job>`** are kept.

```text
# workspace/jobs/api/vars.conf
cluster_name("prod-east");
log_level("info");
```

Full format, merge rules, and when to use `vars.conf` vs `bucket.jobs*.conf`: [configuration.md](/reference/configuration#workspacejobsjobvars-conf-optional).

### `workspace/bucket.conf`

Bucket-wide free-form settings and **`kv_retain_days`**. Created on **`kive init`** with:

```text
kv_retain_days(7);
```

### Port pool, certs, jobs profile (`kive.conf`)

These settings live in **`kive.conf`** (legacy leftover values in **`workspace/bucket.conf`** are used when the key is unset in **`kive.conf`**):

```text
port_range(30000, 39999)
certs_ttl(60)
certs_renewal_buffer(10)
# jobs_profile("prod");
```

When **`port_range`** is omitted or empty in **`kive.conf`**, build falls back to a leftover value in **`workspace/bucket.conf`** (older buckets), then to **`30000,39999`**.

Job manifests declare named ports as:

- **`portname()`** — kive assigns the lowest free port in the inclusive **`port_range`** pool at build time (`protocol`/`exposure` default to **`tcp`** / **`cluster`**).
- **`portname(5432)`** — you pin the port number in the manifest (any valid port; not limited to the bucket pool; same defaults).
- **Named args** — `portname(protocol("http"), exposure("public"))` (provisioned) or `portname(protocol("tcp"), port(5432), exposure("cluster"))` (fixed). **`protocol`**: `http` \| `https` \| `tcp` \| `udp`. **`exposure`**: `cluster` (bidirectional among workers) \| `public` (inbound from outside). Stored for catalog/UI. They do not open or close host ports. Host firewalling uses per-job **`metrics_acl`** and **`host_acl`** (nftables).

Assigned numbers (and protocol/exposure) are stored in **`job_ports`** and port numbers are exposed in KV namespace **`kive/bucket`** (key `<port_name>`). Kive-provisioned ports keep the same number across rebuilds while it remains inside **`port_range`**. Changing a port from a **fixed integer** to **`portname()`** reassigns from the pool when the stored number is outside that range (for example fixed `9500` → pool with default `30000,39999`). Fixed ports always follow the manifest value.

```text
resources {
  ports {
    database_port {
      port(5432)
    }
    http_port {
      protocol("http")
      exposure("public")
    }
  }
}
```


Port names must be lowercase identifiers prefixed with `<job>_` (for example `api_http_port`, `echo_server_http`) so keys stay distinct in the shared `kive/bucket` KV namespace. The same port number cannot be used by two jobs or two port names in the bucket.

Free-form string keys in `bucket.conf` are copied to KV namespace **`vars/bucket`**. Operational key `kv_retain_days` is not synced to KV. Build injects the resolved **`port_range`** into **`vars/bucket`**.

### `kive.conf`

Bucket-root SSH, logging, **`port_range`**, certs, and **`jobs_profile`** settings. Full field reference: [configuration.md](/reference/configuration#kive-conf-bucket-root).

---

## What `build` does (order)

```mermaid
flowchart TB
  INIT[kv.Initialize] --> BW[BuildWorkers]
  BW --> BJ[BuildJobsWithOptions: manifest, hooks, files, ports, certs]
  BJ --> VD[ValidateHookDemands]
  VD --> BA[BuildAllocations: label match]
  BA --> VR[ValidateRollbackPolicy]
  VR --> VB[ValidateBackwardCompatibility]
  VB --> DS[BuildDeploymentSequence]
  DS --> BV[BuildVariables + CA check + BuildCerts]
  BV --> BP[BuildPrometheusCatalog]
  BP --> VWR[ValidateWorkerResources]
  VWR --> PERSIST[PersistToTransaction]
  PERSIST --> COMMIT([Commit transaction])
  COMMIT --> PB[runPostBuildHooks — separate txn]
  PB --> VAC[VACUUM]
```

All steps through **Commit** run in one **transaction** (except post-build hooks). **`VACUUM`** runs last after post_build:

| Step | Function | Summary |
|------|----------|---------|
| 1 | `kv.Initialize` | Load KV from DB into memory. |
| 2 | `BuildWorkers` | Sync `workers.conf` → `workers`, labels, tags; drop removed workers from catalog. |
| 3 | `BuildJobsWithOptions` | Sync each job manifest → `jobs`, `job_selectors`, `hooks`, `job_ports`, `job_certs`. Validates job files on disk. Rejects workspace jobs that contain `data/`, `logs/`, or `bin/` at the job root (reserved for worker runtime). |
| 4 | `ValidateHookDemands` | Verify demand job and optional hook refs; parse **`version`**; check **`min_version`** / **`max_version`**. |
| 5 | `BuildAllocations` | Label-match jobs to workers → `allocations` rows (`alloc_id`, initially `version`). |
| 5b | `ValidateRollbackPolicy` | Unless **`allow_rollback`** is `true`, reject builds where the manifest target version is lower than any allocation's running **`applied_version`**. |
| 5c | `ValidateBackwardCompatibility` | When **`backward_compatibility_from`** is set, verify each allocation's running **`applied_version`** satisfies the specifier set. |
| 6 | `BuildDeploymentSequence` | Compute `jobs.deployment_seq` from **command demands** (dependency order). |
| 6b | `BuildDeploymentOrder` | Compute contiguous `deployment_order` from priority, seq, and name. |
| 7 | `BuildVariables` | Populate KV namespaces (workers, jobs, bucket vars, job/allocation metadata). |
| 7b | `checkCAExpiry` | Read **`secrets/ca.crt`**; **warn** on stderr when CA is expiring or invalid PEM; **fail** when CA is expired (before **`BuildCerts`**). |
| 8 | `BuildCerts` | Regenerate leaf certs when CA/manifest changed or within renewal window; write cert PEMs into KV. |
| 9 | `BuildJobAllocationVariables` | Per-allocation keys (`*_allocation_index`, `peer_workers`) after certs so cert sync does not delete them. |
| 10 | `BuildPrometheusCatalog` | When a **prometheus server job** exists (`prometheus.yml` or `.tpl`): validate all `_prometheus/` (alerts, runbook refs, scrape shape); write **scrape-only** KV. Jobs with `kive:port/*` targets and **no active allocations** are omitted from aggregate `scrape_jobs` / `scrape_configs` but keep per-job `scrape/<job>` KV. Without a prometheus server job, scrape KV is cleared and `_prometheus/` validation is skipped. |
| 11 | `PurgeStaleVersions` | Trim old KV versions (keep `MaxVersionsToKeep` per key; age gated by **`kv_retain_days`** in **`workspace/bucket.conf`**). |
| 12 | `ValidateWorkerResources` | Ensure allocated jobs fit worker memory/CPU. |
| 13 | `PersistToTransaction` | Write KV changes into `key_value` table. |
| 14 | **Commit** | Persist catalog. |
| 15 | `runPostBuildHooks` | **Separate transaction**; runs `post_build` commands, then **persists `vars/job` KV**; failures **fail the build**. |
| 16 | **`VACUUM`** | Reclaim free pages in `kive.db` after a successful run. |

After the CLI **`kive build`** (and server build ops) return successfully, kive **best-effort** stages job trees and refreshes allocation **`pending_hash`** so content/KV changes show as a pending rollout before deploy. That step is not part of the build transaction above.

### Deployment sequence (`deployment_seq`)

Derived from **`hooks.demand_job`** edges. See **[deployment-sequence.md](/reference/deployment-sequence)** for the full reference.

Summary:

- Jobs with no upstream demands → sequence **0**.
- If job B’s command demands job A → B’s sequence is greater than A’s (max chain depth if multiple demands).
- **Circular demands** fail the build with `ErrCircularHookDependency`.
- Stored on **`jobs.deployment_seq`**.
- **`BuildDeploymentOrder`** then assigns **`jobs.deployment_order`** (priority DESC, seq ASC, name ASC).

Deploy iterates jobs by **`deployment_order` ASC**. **`post_build`** hooks still use **`deployment_seq`** (`0 .. max`).

### Catalog IDs

New catalog ids are stable 6-char `[0-9a-z]` values. Mint input is salted with **`bucket_id`** so the preferred hash differs across buckets (stored ids stay 6 chars; uniqueness is still per-bucket DB):

- **`worker_id`**: minted from `bucketID|workerHost`
- **`job_id`**: minted from `bucketID|jobName`
- **`alloc_id`**: minted from `bucketID|job|workerIP`

Existing rows keep their ids; mint runs only when a new worker/job/allocation is created.

### Allocations

- One row per **(worker_ip, job)** match.
- **`alloc_id`**: Stable 6-char `[0-9a-z]` catalog id (see Catalog IDs above; unique in the bucket).
- **`removed`**: Set when worker or job disappears from workspace (cleaned on deploy).
- **`disabled`**: From `disabled.conf` or resource validation.

### KV namespaces (build output)

Build populates catalog-backed namespaces (`kive/*`, `vars/bucket/*`, worker and job metadata, certs). Stable app config lives in **`vars/job/<job>`** and **`secrets/job/<job>`**.

Full namespace reference: [KV namespaces](/reference/kv/namespaces). Persistence and purge: [KV persistence](/reference/kv/persistence).

### Certificates

See [certs.md](/reference/certs) for the full guide (CA, manifest options, auto-rotation, deploy paths). Summary:

- Bucket **CA** in `secrets/ca.crt` / `ca.key` (created on `kive init`; default TTL **10 years**).
- Before **`BuildCerts`**, build runs **`checkCAExpiry`**: **warning** on stderr when the CA is **`expiring`** or PEM is **`invalid`**; **build fails** when the CA is **`expired`**. Same **`certs_renewal_buffer`** window as **`kive cat certs`**. The CA is **not** auto-renewed — rotate it with **`kive certs rotate-ca`** ([certs.md](/reference/certs#rotating-the-ca-zero-downtime)).
- Per-job **leaf** certs from manifest → KV per allocation → `jobs/<job>/certs/` on workers at deploy.
- Leaf certs regenerate when CA or manifest `certs` hash changes, or when within the **`certs_renewal_buffer`** window.
- Removing `certs` from the manifest purges `certs/*` KV keys on the next build.

## `post_build` hooks

After the main commit, build runs every command registered with **`executed_on` containing `post_build`**, in **deployment sequence** order on **non-removed allocations** (includes disabled) on the **CLI host** (same runtime as deploy hooks).

- Uses `hooks.Hook` (same as deploy/CLI).
- **Any hook failure fails `kive build`** (main catalog commit already succeeded; fix hooks and re-run build).
- Useful for validation or codegen that must run before deploy.

### Resource validation

If allocated jobs require memory or CPU (`resources.memory` / `resources.cpu` in the manifest), each worker hosting those jobs **must** declare `memory` / `cpu` in `workers.conf`. Build fails when requirements exceed capacity or when a worker omits capacity while jobs require it.

When **`min_allocations_count`** is an integer, build fails with **`ErrInsufficientAllocations`** if label matching produces fewer non-removed allocations than the minimum **and the job has at least one allocation**. A job with **zero** allocations skips the check. A **`role(...)`** block is not checked at build. Deploy checks it against the job's **`role`** and worker list. See [Minimum allocations](/reference/manifest#minimum-allocations).

---

## Database tables touched

`workers`, `worker_labels`, `worker_tags`, `jobs`, `job_selectors`, `hooks`, `job_ports`, `job_certs`, `allocations`, `allocation_hashes`, `allocation_file_hashes`, `build_hashes`, `key_value`, `bucket`, `schema_version`.

### SQLite consistency

Build updates **`data/kive.db`** in one catalog transaction:

- **Before catalog commit** — any failure rolls back the open transaction. The previous successful catalog remains intact (no partial workers/jobs/allocations/KV/hashes). All catalog SQL runs on that transaction; session KV stays in memory until **`PersistToTransaction`** and is discarded on rollback.
- **Catalog commit** — workers, jobs, allocations, hashes, KV, certs, and related tables land together (all-or-nothing).
- **`post_build`** runs after catalog commit in a separate transaction. Catalog state stays consistent even if hooks fail; fix hooks and re-run build.
- **`VACUUM`** runs last after a successful post_build commit to reclaim free pages in `kive.db`.

Inspect with:

```bash
kive cat workers
kive cat jobs
kive cat allocations
kive cat hooks
kive cat certs
kive cat kv
```

---

## Common errors

| Error | Typical cause |
|-------|----------------|
| `ErrInvalidWorkerJSON` | Duplicate host, bad memory/cpu format |

| `ErrInvalidManifest` | Bad resources, missing Makefile |
| `ErrInvalidHookDemand` | Unknown demand job/hook, or `demands.hook` without `demands.job` |
| `ErrInvalidJobVersion` | Invalid or missing version on dependency participant |
| `ErrHookDemandVersionMismatch` | Upstream version outside demand min/max |
| `ErrPortKeyFormat` | Invalid port name in manifest |
| `ErrInvalidManifestPort` | Port value is not `portname()`, an integer, or protocol/exposure/port args |
| `ErrInvalidPortRange` | Bad `port_range` in `kive.conf` (must be `port_range(min,max)` with two integers) |
| `ErrPortRangeExhausted` | No free ports left in the pool |
| `ErrCircularHookDependency` | Demand cycle between jobs |
| `ErrInsufficientAllocations` | Job has some allocations but fewer than an integer `min_allocations_count` (zero allocations skip this check) |
| `bucket CA certificate (secrets/ca.crt) expired on …` | Signing CA is past **`NotAfter`**. **`kive certs rotate-ca prepare`** then **`activate`**, then build — see [certs.md](/reference/certs#rotating-the-ca-zero-downtime) |
| `ssh.use_sudo changed from … to … after deploy` | **`ssh.use_sudo`** in **`kive.conf`** differs from the value last built after deploy. Do not flip rootful/rootless on a live bucket. |
| Worker resource validation | Job memory/CPU exceeds worker capacity, or worker missing memory/CPU when jobs require it |

---

## When to run build

- After changing **workers.conf**, **jobs**, **disabled.conf**, or **bucket.jobs.conf**.
- **`kive deploy`** already runs build first (including `--dry-run`); standalone **`kive build`** still refreshes the catalog without pushing to workers.
- When you need **cert** rotation or catalog refresh without deploying.

Build does **not** start or restart processes on workers; that is **deploy**.

After a successful build (including **`post_build`**), kive **best-effort** refreshes allocation **`pending_hash`** from the staged job tree and prints a pending rollout summary (`restart` / `reload` / `start`). That makes content and KV-driven changes visible in **`kive cat deployments`** / the UI before deploy. Staging failures are logged; they do not fail the build. Deploy still owns promote and lifecycle.

---

## Related

- [deploy.md](/reference/cli/deploy) — push artifacts and roll out
- [hooks.md](/reference/cli/hooks) · [hook-api.md](/reference/hook-api)
- [KV namespaces](/reference/kv/namespaces) · [KV persistence](/reference/kv/persistence)
- [templates.md](/reference/templates) — `.tpl` rendering
- [configuration.md](/reference/configuration) — `kive.conf`, `bucket.conf`
- [health-check.md](/reference/cli/health-check) — liveness/readiness probes and hooks
