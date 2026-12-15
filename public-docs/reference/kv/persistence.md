---
title: KV persistence and access control
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


When KV changes are written to **`kive.db`**, who can read/write which namespaces, and how purge/GC works.

**Key reference and examples:** [namespaces.md](/reference/kv/namespaces) · [KV index](/reference/kv/)

Inspect:

```bash
kive cat kv
kive cat kv --jobs api --active
kive cat kv get --reveal secrets/job/api db_password
```

---

## Namespace overview

| Namespace | Written by | Survives rebuild? | Notes |
|-----------|------------|-------------------|-------|
| `kive/bucket` | build | yes (synced) | Global: `bucket_id`, `jobs`, `active_jobs`, port names |
| `kive/worker/<ip>` | build | yes | Worker metadata, `worker_id`, labels, peers |
| `kive/worker/<ip>/tags/<key>` | build | yes | From `workers.conf` tags |
| `kive/job/<job>` | build | yes (when job active) | Job metadata, `job_id`, `version`, `rollout_order`, workers |
| `kive/job/<job>/worker/<ip>` | build + deploy | yes (when alloc active) | Certs, peers, `allocation_id` |
| `vars/bucket` | build | yes | From `bucket.conf` |
| `vars/bucket/job/<job>` | build | yes (when job active) | From `vars.conf` + `bucket.jobs*.conf` |
| `vars/job/<job>` | build + hooks | **yes** | App config; not wiped on rebuild |
| `secrets/job/<job>` | hooks and the `secrets` block (build, then deploy) | **yes** | AES-256-GCM encrypted. Rotate flags are `requested`, `staged`, or cleared. Version `-1` is the value from before the current rotation. |
| `kive/prometheus` | build | yes (synced) | **Scrape configs only** — alerts/runbooks/dashboards stay in `job_files` — [prometheus](/guides/prometheus) |

When a job is **removed from the workspace**, **`kive build`** tombstones **`vars/job/<job>`** and **`secrets/job/<job>`** automatically. While the job remains in the workspace, both namespaces are retained unless you pass **`--delete-secrets-kv`** and the job has **no active allocations** (`removed = 0` and `disabled = 0`). Build-owned namespaces for jobs whose allocations are all removed are still purged each build; **`kive gc`** purges remainder. See [cli/gc.md](/reference/cli/gc).

---

## Who can read which namespaces

**Hooks** and **templates** on allocation `(job, worker_ip)` may read:

- `kive/bucket`, `vars/bucket`
- `kive/worker`, `kive/worker/<ip>`, `kive/worker/<ip>/tags`
- `kive/job/<job>`, `vars/bucket/job/<job>`, `vars/job/<job>`, `secrets/job/<job>`
- `kive/job/<job>/worker/<ip>`
- Upstream jobs in command **demands**: `kive/job/<upstream>`, `vars/bucket/job/<upstream>`, `vars/job/<upstream>`, `secrets/job/<upstream>`

**`kive cat kv --jobs <job>`** lists the same union across all non-removed allocations.

Writes from hooks are limited to **`vars/job/<current job>`** and **`secrets/job/<current job>`**. Full matrix: [hook-api.md](/reference/hook-api#kv-read-vs-write).

---

## Persistence timing

| Context | When writes hit `kive.db` |
|---------|---------------------------|
| **`kive build`** | End of the catalog transaction (`PersistToTransaction` then commit). Failure before that commit rolls back — prior catalog unchanged. **`post_build`** hooks persist in a follow-up transaction |
| **`kive deploy`** | After each job's `pre_deploy` and after each `deployJob` (KV checkpoint) |
| **`kive hooks`** | On successful CLI exit |
| **`kive health_check`** | Read-only (mutations rejected) |

Deploy checkpoints roll back if the deploy transaction aborts before commit. Partial deploy commits KV for successful jobs.

---

## Version history

KV keeps multiple versions per key. Template `get` / `getSecret` and hook `GetStoreValue` take a relative offset: `0` is the current value and `-1` is the prior one. A positive offset is an error. **`kive build`** and **`kive gc`** trim deleted history using **`kv_retain_days`** in **`workspace/bucket.conf`** (default `7`). Override for one GC run with **`kive gc --retain-days N`**. Latest active keys: **`kive cat kv --active`**.

---

## Key TTL

Hooks may set an optional **`ttl`** (seconds) on PUT **`/kv`** and **`/kv/secret`**. **`0`** or omitted means the key does not expire.

| Phase | Behavior |
|-------|----------|
| **Write** | Stores `ttl` and `created_date` (Unix seconds) on the new version row |
| **`kive build`** | Tombstones keys where `created_date + ttl <= now` (skipped for keys changed in the same build) |
| **`kive gc`** | Purges tombstoned rows and old version history per **`kv_retain_days`** / **`--retain-days`** |

Build-synced namespaces (`kive/*`, `vars/bucket/*`, workspace `vars.conf` keys) always write **`ttl = 0`**. TTL applies mainly to runtime-written **`vars/job/<job>`** and **`secrets/job/<job>`** keys.

Example (Go guest):

```go
// Expire after 1 hour; tombstoned on next build after expiry
err := kivewasm.NewClient().PutJobVariable("session_token", token, 3600)
```

Between builds, an expired key remains readable until **`kive build`** runs. After tombstone, **`Get`** and hook reads treat the key as missing.

---

## Related

- [namespaces.md](/reference/kv/namespaces) — keys, examples, cookbook
- [hook-api.md](/reference/hook-api)
- [templates.md](/reference/templates)
- [cli/build.md](/reference/cli/build)
