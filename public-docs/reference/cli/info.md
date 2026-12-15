---
title: "`kive info` and `kive cat`"
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


Inspect the current bucket catalog without changing state. **`kive info`** prints a one-screen summary; **`kive cat`** prints tabular detail for workers, jobs, allocations, deployments, deploy history, hooks, ports, connect snippets, certs, Prometheus participation, and KV. **`kive version`** prints `kive version <tag> (<hash>) <os>/<arch>` without requiring a bucket; **Kive Build** is the same hash.

Related: [commands.md](/reference/cli/commands) · [debugging-deploy.md](/guides/debugging-deploy) · [certs.md](/reference/certs) · [prometheus](/guides/prometheus) · [kv/namespaces](/reference/kv/namespaces)

---

## `kive info`

```bash
kive info
```

| Field | Meaning |
|-------|---------|
| Kive Build | Git hash embedded in the running binary by `make build` |
| Bucket ID | Catalog id (6-char `[0-9a-z]`); appears in worker paths `/opt/kive/<bucket_id>/` |
| Initialized By | Binary Git hash recorded by the latest `kive init` |
| Content Built By | Binary Git hash recorded by the latest successful `kive build` |
| Bundle Version | Push source-format version produced by build |
| Generation | Incremented on each clean deploy; mirrored in worker `worker.json` |
| Number of Workers | Workers in the catalog |
| Number of Jobs | Jobs in the catalog |
| Number of Allocations | Active + disabled + removed allocation rows |

---

## `kive cat`

```bash
kive cat workers
kive cat jobs
kive cat allocations [--jobs api] [--workers 10.0.0.1]
kive cat deployments [--jobs vault] [--workers 10.0.0.1]
kive cat deploy-history [--jobs api] [--limit 50]
kive cat connect [--jobs j1,j2] [--app cli]
kive cat hooks
kive cat ports [--jobs j1,j2]
kive cat ports --listeners [--jobs j1,j2] [--workers ip,...]
kive cat certs [--jobs api] [--workers 10.0.0.1]
kive cat prometheus [--jobs j1,j2]
kive cat prometheus get <job> <path>
kive cat prometheus scrape [--jobs j1,j2]
kive cat kv
kive cat kv --jobs vault
kive cat kv --jobs vault --active
kive cat kv --deleted
kive cat kv get kive/job/api job_name
kive cat kv get --reveal secrets/job/vault root_token
kive cat kv get --version=-1 --reveal secrets/job/vault admin_password
```

| Command | Summary |
|---------|---------|
| `kive cat workers` | Worker catalog (includes **`zone`** from `tags.zone`) |
| `kive cat jobs` | Job catalog (includes **`deployment_order`** as `order (priority, seq)`, and `signed`/`unsigned` provenance) |
| `kive cat allocations` | Job × worker rows (`--jobs`, `--workers`; includes worker **`zone`**) |
| `kive cat deployments` | Allocation hashes, versions, rollout state (`--jobs`, `--workers`, `--active`) |
| `kive cat deploy-history` | Newest-first overall deploys with per-job outcomes (`--jobs`, `--limit`; non-dry-run only) |
| `kive cat connect` | Client connection cards from manifest `connect` blocks (`--jobs`, `--app`) |
| `kive cat hooks` | Commands from manifests |
| `kive cat ports` | Declared ports per job; use `--listeners` for allocation endpoints |
| `kive cat certs` | TLS CA and leaf certs with expiry (`--jobs`, `--workers`) — [certs.md](/reference/certs#inspecting-certificates-kive-cat-certs) |
| `kive cat prometheus` | `_prometheus/` participation (scrape, alerts, runbooks, dashboards); `get`, `scrape` subcommands |
| `kive cat kv` | List KV keys (`--jobs`, `--active`, `--deleted`; or `kive cat kv get <ns> <key> [--version N] [--reveal]`) |

### `kive cat allocations`

```bash
kive cat allocations [--jobs j1,j2] [--workers ip,...]
```

| Flag | Description |
|------|-------------|
| `--jobs` | Comma-separated job names |
| `--workers` | Comma-separated worker IPs |

### `kive cat ports`

```bash
kive cat ports [--jobs j1,j2]
kive cat ports --listeners [--jobs j1,j2] [--workers ip,...]
```

| Mode | Columns |
|------|---------|
| Default | `job`, `name`, `port`, `protocol`, `exposure` — declared ports per job |
| `--listeners` | `allocation_id`, `worker_ip`, `job`, `name`, `port`, `protocol`, `exposure`, `ip:port` — one row per allocation × port |

Port numbers are **per job** (the same on every worker for that job). **`protocol`** / **`exposure`** come from the manifest (`tcp`/`cluster` when omitted). **`--listeners`** shows **where** each allocation binds them; **`ip:port`** is `worker_ip:port` for quick copy-paste (curl, scrape targets).

### `kive cat deployments`

```bash
kive cat deployments [--jobs j1,j2] [--workers ip,...] [--active]
```

| Flag | Description |
|------|-------------|
| `--jobs` | Comma-separated job names |
| `--workers` | Comma-separated worker IPs |
| `--active` | Only active allocations (`removed=0`, `disabled=0`) |

Shows `pending_hash`, `applied_hash`, `applied_version`, `version`, and rollout state per allocation. **Rollout** is `removed`, `disabled`, or `disabled_restart` when the allocation flag applies; otherwise hash/version state (`new`, `restart`, `promoted`, `health_failed`). **`deploy`** clears hash rows for removed allocations. See [deploy.md](/reference/cli/deploy#inspect-state) and [debugging-deploy.md](/guides/debugging-deploy).

### `kive cat deploy-history`

```bash
kive cat deploy-history [--jobs j1,j2] [--limit 50]
```

| Flag | Description |
|------|-------------|
| `--jobs` | Comma-separated job names; only deploys that touched at least one listed job |
| `--limit` | Maximum overall deploy rows (default **50**) |

Lists **overall** deploys newest first. Only non-dry-run **`kive deploy`** runs are recorded. Columns: `ended_at`, `generation`, `status`, `changed`, `run_id`, `source_revision` (first 12 chars), `jobs_filter`, `force`, and `jobs`. The **`jobs`** column summarizes per-job outcomes as `name:outcome` entries (`skipped`, `deployed`, `failed`, `aborted`); non-`deployed` outcomes may include a reason in parentheses. Exits with not-found when no history exists. On the server, use `GET …/deploy-history` or MCP `deploy_history`. Promotion and push flows also consult this history — see [bucket-promotion.md](/guides/bucket-promotion).

### `kive cat connect`

```bash
kive cat connect [--jobs j1,j2] [--app <name>]
```

| Flag | Description |
|------|-------------|
| `--jobs` | Comma-separated job filter |
| `--app` | Application name from `workspace/apps.conf`; fills certificate filenames in connect snippets |

Prints resolved **connect** cards (manifest `connect` blocks) as indented JSON. Use with application client certs — [configuration — `apps.conf`](/reference/configuration#workspaceappsconf-optional) and [project files](/start/04-project-files#application-clients-workspaceappsconf).

### `kive cat certs`

```bash
kive cat certs [--jobs j1,j2] [--workers ip,...]
```

Lists the bucket CA (`secrets/ca.crt`) and job leaf certificates from KV with **common name**, **not_after**, **days_left**, **days_to_renewal**, and **status** (`ok`, `expiring`, `expired`, `invalid`). Uses **`certs_renewal_buffer`** from `workspace/bucket.conf` for the **`expiring`** window and **`days_to_renewal`** (CA and leaf). **`kive build`** prints a stderr **warning** for an **`expiring`** or **`invalid`** CA and **fails** when the CA is **`expired`**. See [certs.md](/reference/certs#ca-expiry-warning-vs-error).

### `kive cat prometheus`

```bash
kive cat prometheus [--jobs j1,j2]
kive cat prometheus get <job> <path>
kive cat prometheus scrape [--jobs j1,j2]
```

| Subcommand | Description |
|------------|-------------|
| (default) | Participation summary for jobs that ship `_prometheus/` |
| `get <job> <path>` | Print a single Prometheus artifact path for a job |
| `scrape` | Emit scrape-oriented rows for selected jobs |

See [prometheus](/guides/prometheus).

### `kive cat kv`

```bash
kive cat kv [--jobs j1,j2] [--active] [--deleted]
kive cat kv get <namespace> <key> [--version N] [--reveal]
```

| Flag | Description |
|------|-------------|
| `--jobs` | Comma-separated job names; limits output to KV namespaces accessible to that job (same as hooks/templates: `kive/bucket`, `vars/bucket`, worker/allocation namespaces, upstream demand jobs) |
| `--active` | Only keys with `deleted=0` |
| `--deleted` | Only keys with `deleted=1` |
| `--version` | (`kv get` only) Relative offset. `0` (default) is the current value. `-1` is the prior one. A positive offset is an error. Pass `--version=-1`; a space before `-1` is parsed as another flag. The printed `version:` line is the stored absolute version of the chosen row. |
| `--reveal` | (`kv get` only) Decrypt and show `secrets/job` values (requires `secrets/kv.key`) |

With **`--jobs`**, lists every KV namespace the job can read: shared `kive/bucket` and `vars/bucket`, each allocated worker's `kive/worker/<ip>` and tags, job/allocation namespaces, and upstream jobs referenced in command **demands**.
