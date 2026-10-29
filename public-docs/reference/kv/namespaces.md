---
title: KV namespaces and variables
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


Practical guide to **global**, **worker**, **job**, and **allocation** KV — what keys exist, how to set them, and how to use them in templates and hooks.

Kive stores configuration in a **KV store** (SQLite `key_value` table). Values are grouped into **namespaces**. Think in four layers:

```mermaid
flowchart TB
  subgraph global["Global (bucket)"]
    VB[vars/bucket ← bucket.conf]
    MB[kive/bucket ← build metadata + ports]
  end
  subgraph worker["Worker"]
    MW[kive/worker / kive/worker/ip]
    TAGS[kive/worker/ip/tags/*]
  end
  subgraph job["Job"]
    MJ[kive/job/name]
    VJ[vars/bucket/job/name + vars/job/name]
    SJ[secrets/job/name]
  end
  subgraph alloc["Allocation (job × worker)"]
    AW[kive/job/name/worker/ip]
  end
  global --> worker --> job --> alloc
```

| Layer | Who sets it | Typical use |
|-------|-------------|-------------|
| **Global (bucket)** | `bucket.conf`, build | Settings shared by every job |
| **Worker** | `workers.conf`, build | Host capacity, labels, peers |
| **Job** | manifest, `vars.conf`, `bucket.jobs.conf`, build, hooks | App config, resource limits |
| **Allocation** | build + deploy | Per (job × worker): certs, peer list |

**Read** values with **`kive cat kv`**, **templates** (`get` with a version), or **hooks** (`GetStoreValue(namespace, key, version)`). Version `0` is current and `-1` is the prior value.  
**Write** user config via workspace files or hooks — not by editing `kive.db`.

Persistence and purge: [persistence.md](/reference/kv/persistence) · [KV index](/reference/kv/).

---

## Namespace map

```text
GLOBAL
  kive/bucket                   ← build: bucket_id, jobs, active_jobs, job port names (active allocations)
  vars/bucket                    ← bucket.conf (your keys)

WORKER
  kive/worker                   ← build: per-label worker lists, CA cert
  kive/worker/<ip>              ← build: one host’s metadata
  kive/worker/<ip>/tags/<key>   ← build: workers.conf tags

JOB
  kive/job/<job>                ← build: catalog metadata (synced)
  kive/prometheus               ← build: scrape catalog only (when prometheus server job exists)
  vars/bucket/job/<job>          ← vars.conf + bucket.jobs*.conf (synced)
  vars/job/<job>                 ← hooks only (merge, not wiped)
  secrets/job/<job>              ← hooks and the secrets block at build and deploy (encrypted)

ALLOCATION (job on one worker)
  kive/job/<job>/worker/<ip>    ← build + deploy: certs, peers
```

### Build-owned vs user-owned

| Namespace | On rebuild | Stale keys removed? |
|-----------|------------|-------------------|
| `kive/bucket`, `kive/worker*`, `kive/job/<job>` | Refreshed from workspace/DB | **Yes** (`syncKeyValues`) |
| `vars/bucket`, `vars/bucket/job/<job>` | Refreshed from `vars.conf` and `bucket.jobs*.conf` | **Yes** |
| `vars/job/<job>` | Hook writes only | **No** (put-only merge) |
| `secrets/job/<job>` | Unchanged unless hooks, the `secrets` block, or GC | **No** |

---

## Global (bucket) variables

### `vars/bucket` — your bucket-wide settings

**Source:** free-form keys from `workspace/bucket.conf`, plus the resolved **`port_range`** from **`kive.conf`** (injected at build).

```text
# workspace/bucket.conf
environment("production");
log_level("info");

# kive.conf (also exposed as vars/bucket/port_range after build)
port_range(30000,39999);
```

After **`kive build`**, every key lands in **`vars/bucket`**.

```bash
kive cat kv get vars/bucket environment
# production
```

Use in templates:

```text
{{ get "vars/bucket" "log_level" 0 }}
```

### `kive/bucket` — system global metadata

**Source:** build (not edited directly).

| Key | Example | Meaning |
|-----|---------|---------|
| `bucket_id` | `k7m2p9` | Bucket catalog id (6-char `[0-9a-z]`) |
| `use_sudo` | `true` | Effective **`ssh.use_sudo`** from **`kive.conf`** at last build; after deploy, build fails when it changes |
| `jobs` | `api,worker` | Comma-separated job names |
| `active_jobs` | `api` | Comma-separated job names with at least one **active** allocation |
| `probe_source_ips` | `10.0.0.5` | Comma-separated IPv4 addresses of the host running kive for `metrics_acl` / `metrics_extra` (refreshed each build; override with `KIVE_PROBE_SOURCE_IPS`) |
| `<port_name>` | `30042` | Assigned port for jobs with at least one **non-removed** allocation (active or disabled) |

```bash
kive cat kv get kive/bucket bucket_id
kive cat kv get kive/bucket api_http_port
```

Templates / hooks: `{{ get "kive/bucket" "bucket_id" 0 }}` / `GetStoreValue("kive/bucket", "bucket_id", 0)`.

Port numbers live **only** in **`kive/bucket`**. Use `get "kive/bucket" "<port_name>" 0` in templates and hooks (including cross-job reads; no `demands` required).

---

## Worker variables

### `kive/worker/<ip>` — one host

**Source:** `workspace/workers.conf` + allocation state at build.

| Key | Meaning |
|-----|---------|
| `worker_ip` | Host IP |
| `worker_id` | Worker catalog id (6-char `[0-9a-z]`); shown by `kive cat workers` |
| `hostname` | From `workers.conf` if set |
| `position` | Order in `workers.conf` |
| `labels` | Comma-separated labels |
| `worker_memory_mb` | Declared memory |
| `worker_cpu_mhz` | Declared CPU |
| `jobs` | Active job names on this worker |
| `<label>_peers` | Other workers with the same label |
| `<label>_allocation_index` | Index among workers with that label |

Example `workers.conf`:

```text
worker {
  host("10.0.0.1");
  hostname("node-a");
  labels("worker", "api");
  memory("8192 mb");
  cpu("4000 mhz");
    tags {
    zone("us-east-1a");
    rack("r1");
  };
};
```

```bash
kive cat kv get kive/worker/10.0.0.1 hostname
kive cat kv get kive/worker/10.0.0.1 worker_id
kive cat kv get kive/worker/10.0.0.1/tags zone
```

### `kive/worker` — shared across workers (by label)

**Source:** build aggregates workers per label.

| Key pattern | Meaning |
|-------------|---------|
| `<label>_workers` | Comma-separated IPs with that label |
| `<label>_workers_length` | Count |
| `<label>_0`, `<label>_1`, … | IP at index |
| `<label>_label_id` | Stable UUID for the label |
| `certs/ca.crt` | Signing CA PEM (build-time signing) |
| `certs/ca-trust.crt` | CA trust bundle PEM (staged on workers at deploy) |

```bash
kive cat kv get kive/worker api_workers
# 10.0.0.1,10.0.0.2
```

---

## Job variables

Three namespaces serve different purposes.

### `kive/job/<job>` — catalog metadata (build)

**Source:** `job.conf`, allocations, resource limits.

| Key | Meaning |
|-----|---------|
| `job_id` | Job catalog id (6-char `[0-9a-z]`) |
| `job_name` | Kive job name; Prometheus scrape `job_name` when `_prometheus/scrape.yaml` exists |
| `version` | Target version from manifest |
| `selectors` | Job selectors |
| `workers`, `workers_length`, `worker_0`, … | **Active** worker IPs (ordered); disabled allocations omitted |
| `rollout_order` | Comma-separated **active** worker IPs for rollout order (synced from catalog on build). Override for one deploy via **`PutRolloutOrder`** in **`pre_deploy`** or **`cli`** — [hook-api.md](/reference/hook-api) |
| `allocation_index_by_host` | `host=index` pairs for non-removed allocations, in allocation order. Each index is assigned when that allocation joins and stays put when an earlier member leaves. Absent when the job has no non-removed allocations. Hooks read this key; they cannot read another allocation's namespace |
| `memory`, `cpu` | Current Kive validation reservation |
| `min_memory_mb`, `max_memory_mb`, `min_cpu_mhz`, `max_cpu_mhz` | Manifest bounds |

```bash
kive cat kv --jobs api
kive cat kv get kive/job/api workers
kive cat kv get kive/bucket api_http_port
```

Template (port from global namespace):

```text
{{ get "kive/bucket" "api_http_port" 0 }}
```

### `vars/bucket/job/<job>` — job config from workspace

**Sources:**

1. **`workspace/jobs/<job>/vars.conf`** — checked in with the job; fully synced at build.
2. **`workspace/bucket.jobs.conf`** (or `bucket.jobs.<env>.conf` when `jobs_profile` is set) — bucket overrides per job; wins on key conflict.

```text
# workspace/jobs/api/vars.conf
cluster_name("prod-east");
feature_flags("tls,v2");
```

```text
# workspace/bucket.jobs.conf
job api {
  memory("512 mb");
  cpu("1500 mhz");
  replicas_hint("3");
};
```

`memory` / `cpu` from **`bucket.jobs*.conf`** also drive **`kive/job/api`** reservation fields. Other keys are KV-only.

Rebuild **replaces** the namespace from the merged file contents; keys removed from **`vars.conf`** are deleted from KV.

```bash
kive cat kv get vars/bucket/job/api cluster_name
kive cat kv get vars/bucket/job/api replicas_hint
```

See [resources-and-placement.md](/reference/resources-and-placement).

### `vars/job/<job>` — runtime config from hooks

**Source:** hooks — `PutJobVariable` (`PUT /kv`) in hooks.

```go
// _hooks/hook_setup/main.go (compiled to hook.wasm; e.g. post_build)
package main

import "kivewasm"

func main() {
	if err := kivewasm.NewClient().PutJobVariable("schema_version", "12"); err != nil {
		panic(err)
	}
}
```

Rebuild does **not** delete hook-written keys.

```bash
kive cat kv get vars/job/api schema_version
```

Template:

```text
{{ get "vars/bucket/job/api" "cluster_name" 0 }}
{{ get "vars/job/api" "schema_version" 0 }}
```

### `secrets/job/<job>` — encrypted secrets

Hooks write with `PutJobSecret`. A `secrets` block also fills keys during build, before `post_build`, and again on deploy prepare, before templates. That includes rotate flags (`requested`, then `staged`). Read the current value with **`getSecret "name" 0`** and the value from before the current rotation with **`getSecret "name" -1`**. See [manifest.md](/reference/manifest#secrets).

```go
err := kivewasm.NewClient().PutJobSecret("db_password", "s3cret")
```

```bash
kive cat kv get --reveal secrets/job/api db_password
```

Never put secrets in **`vars.conf`** or the workspace.

---

## Allocation variables (job × worker)

Namespace: **`kive/job/<job>/worker/<ip>`**

| Key | Set by | Meaning |
|-----|--------|---------|
| `certs/<name>.crt`, `.key` | build | TLS material — [certs.md](/reference/certs) |
| `allocation_id` | build | Allocation catalog id (6-char `[0-9a-z]`); shown by `kive cat allocations` / deployments / ports |
| `<job>_allocation_index` | build | Stable index assigned when the allocation joined. Removing an earlier member does not renumber survivors. A fresh cluster starts at 0 |
| `peer_workers` | build | Comma-separated peer IPs for this job (**non-removed**, includes disabled) |

Target deploy version is **not** stored here — use job-level **`kive/job/<job>/version`**, catalog fields in **`kive cat deployments`**, or template context **`.NewVersion`** / **`CURRENT_VERSION`** / **`NEW_VERSION`** in hooks.

```bash
kive cat kv get kive/job/api/worker/10.0.0.1 peer_workers
kive cat kv get kive/job/api/worker/10.0.0.1 allocation_id
kive cat kv get kive/job/api/worker/10.0.0.1 api_allocation_index
```

Template (rendered per allocation):

```text
{{ .NewVersion }}
```

Use template context **`.WorkerIP`** so one `.tpl` works on every worker:

```json
{
  "peers": "{{ get (printf "kive/job/api/worker/%s" .WorkerIP) "peer_workers" 0 }}",
  "target_version": "{{ .NewVersion }}"
}
```

---

## End-to-end example

**Layout**

```text
workspace/
├── bucket.conf
├── bucket.jobs.conf
├── workers.conf
└── jobs/
    └── api/
        ├── job.conf
        ├── vars.conf
        ├── Makefile
        └── config.json.tpl
```

**`bucket.conf`**

```text
environment("staging");
```

**`kive.conf`** (excerpt)

```text
port_range(30000,39999);
```

**`workers.conf`**

```text
worker {
  host("10.0.0.1");
  labels("worker", "api");
  memory("4096 mb");
  cpu("2000 mhz");
};

worker {
  host("10.0.0.2");
  labels("worker", "api");
  memory("4096 mb");
  cpu("2000 mhz");
};
```

**`job.conf`**

```text
version("1.2.0")
selectors("worker", "api")
resources {
  memory {
    min("256 mb")
    max("1 gb")
  }
  ports {
    api_http_port { }
  }
}
```

**`bucket.jobs.conf`**

```text
job api {
  memory("512 mb");
};
```

**`vars.conf`**

```text
service_name("api-gateway");
```

**`config.json.tpl`**

```json
{
  "env": "{{ get "vars/bucket" "environment" 0 }}",
  "service": "{{ get "vars/bucket/job/api" "service_name" 0 }}",
  "listen": "{{ get "kive/bucket" "api_http_port" 0 }}",
  "peers": "{{ get (printf "kive/job/api/worker/%s" .WorkerIP) "peer_workers" 0 }}",
  "version": "{{ .NewVersion }}"
}
```

**Build and inspect**

```bash
kive build

kive cat kv get vars/bucket environment          # staging
kive cat kv get kive/job/api workers              # 10.0.0.1,10.0.0.2
kive cat kv get vars/bucket/job/api service_name          # api-gateway
kive cat kv get kive/worker/10.0.0.1 worker_memory_mb
kive cat kv get kive/job/api/worker/10.0.0.1 peer_workers   # 10.0.0.2
```

**Deploy** renders `config.json.tpl` per worker using that worker’s allocation namespace, then rsyncs to `/opt/kive/<bucket_id>/jobs/api/`.

**Runtime update from a hook** (`pre_deploy`):

```go
package main

import "kivewasm"

func main() {
	if err := kivewasm.NewClient().PutJobVariable("deployed_at", kivewasm.HookEvent()); err != nil {
		panic(err)
	}
}
```

Persisted when deploy checkpoints KV for that job.

---

## Quick reference: where to put config

| I want… | Put it in… | Namespace |
|---------|------------|-----------|
| Bucket-wide setting | `workspace/bucket.conf` | `vars/bucket` |
| Per-job bucket override | `workspace/bucket.jobs*.conf` | `vars/bucket/job/<job>` |
| App config in git | `workspace/jobs/<job>/vars.conf` | `vars/bucket/job/<job>` |
| Hook-written config | hooks | `vars/job/<job>` |
| Secret | `secrets` block or a hook | `secrets/job/<job>` |
| Port numbers | `job.conf` + build | `kive/bucket` |
| Workers / version | `job.conf` + build | `kive/job/<job>` |
| Host metadata | `workers.conf` + build | `kive/worker/<ip>` |
| Peers / certs on one node | automatic at build/deploy | `kive/job/<job>/worker/<ip>` |

---

## Inspecting KV

```bash
kive cat kv                              # all namespaces (truncated values)
kive cat kv --jobs api                   # job-related namespaces
kive cat kv --jobs api --workers 10.0.0.1
kive cat kv --active                     # latest non-deleted versions only
kive cat kv get kive/job/api version
kive cat kv get --reveal secrets/job/api my_secret
```

---

## Related

- [persistence.md](/reference/kv/persistence) — persistence, purge, access control
- [templates.md](/reference/templates) — `get`, `getSecret`, template context
- [hook-api.md](/reference/hook-api) — runtime API for reads/writes
- [configuration.md](/reference/configuration) — `bucket.conf`, `bucket.jobs.conf`, `vars.conf`
