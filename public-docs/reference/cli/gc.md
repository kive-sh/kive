---
title: "`kive gc`"
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


**GC** removes soft-deleted catalog rows, KV references for removed allocations, and old KV history from `kive.db`. It also deletes the full **`jobs/<job>/`** tree on workers for allocations still marked `removed = 1`, and prunes old **`logs/runs/<run_id>/`** session directories (see [logging.md](/reference/observability/logging)).

Run **`kive build`** after removing workers or jobs in the workspace so allocations are marked `removed = 1`. **`kive deploy`** stops removed allocations and removes deployed job files and **`bin/`** from workers (**`data/`** and **`logs/`** are preserved). **`kive gc`** deletes remaining worker **`data/`** and **`logs/`** and the full **`jobs/<job>/`** tree. Deploy drops the full **`/opt/kive/<bucket_id>/`** tree only for hosts removed from **`workers.conf`**.

## CLI

```bash
kive gc [--retain-days N] [--force]
```

| Flag | Description |
|------|-------------|
| `--retain-days` | Override **`kv_retain_days`** from **`workspace/bucket.conf`** for this run (default from config, usually `7`). Use `0` for immediate purge. |
| `--force` | Remove worker **`jobs/<job>/`** trees for removed allocations whose **`applied_hash`** is still set (not yet stopped by **`kive deploy`**). Default: refuse and error. |

## What it does

1. For each allocation still marked `removed = 1`: refuse to run unless **`--force`** when that allocation still has **`applied_hash`** set in **`allocation_hashes`** (the job was promoted and not yet stopped by **`kive deploy`** reconcile, or stop failed). **`kive build`** does not clear **`applied_hash`** on disable; only a successful deploy stop (or **`kive job stop --forget`**) clears it. When allowed, SSH to the worker and `rm -rf` `/opt/kive/<bucket_id>/jobs/<job>/` (entire job directory). Workers no longer in **`workers.conf`** are assumed dead when unreachable.
2. Purge KV namespaces for removed allocations (`kive/job/<job>/worker/<ip>`, and `kive/worker/<ip>` / tags when the worker is off-catalog). When a job has **no non-removed allocations** (disabled pairs still count as retained), also purge all job-level namespaces (`vars/job/<job>`, `secrets/job/<job>`, `kive/job/<job>`, `vars/bucket/job/<job>`). **`kive deploy`** purges the same job-level namespaces when reconcile leaves no non-removed allocations; **`kive build`** clears build-owned namespaces when the job is inactive; GC purges any remainder.
3. Delete hash rows and allocation rows for removed allocations.
4. Purge stale `key_value` history (keeps the latest `MaxVersionsToKeep` versions per key; age gated by **`kv_retain_days`** in **`workspace/bucket.conf`**, overridable with **`--retain-days`**).
5. Prune old **`logs/runs/<run_id>/`** directories per **`log_config.run_retention_count`** and **`log_config.run_retention_days`** in **`kive.conf`** (also runs on every kive startup).
6. Trim **promotion history** and **deploy history** for revisions that no longer exist on disk, then reconcile **`.kive/source-revisions/`** (skipped when the bucket has no **`.kive/`** directory yet — typical pure CLI buckets without push/promote — but deploy history rows with empty `source_revision` are still capped):
   - Keep **`current`** and **`last_successful`**.
   - Keep every **`source_revision`** still referenced by **local** promotion history (`history[]` and `last_source_revision`).
   - Keep every **`source_revision`** still referenced by the newest retained **deploy history** window (promotion candidate artifacts).
   - Keep every revision listed in **consumer marker** files under `.kive/source-revisions/markers/` (written on successful promote).
   - If any marker has **`selection=fifo`**, also keep every distinct promotable (`succeeded`+`changed`) deploy-history revision.
   - If **no markers** exist, keep the **newest 50** revision artifacts (plus the pins above).
   - On the **server**, also keep revisions referenced by **downstream buckets'** promotion history where this bucket is the configured **`source_bucket_id`** (peer scan at GC start; pins passed into the worker).
   - Push, build, and rollback runs use the same pin + history reconciliation when reconciling source revisions.
   - Remove orphan revision directories under **`.kive/source-revisions/`** that are not pinned.
   - **Invariant:** if a revision artifact still exists, related deploy/promotion history rows for that revision are retained.

## When to run

After build marks allocations removed:

```bash
kive build
kive deploy    # stop, remove deployed job files and bin/ (keep data/logs), drop removed allocation hashes
kive gc        # delete remaining worker data/logs and jobs/<job>/ trees, purge removed allocation rows, KV references, old KV history, old logs/runs/ session dirs, and reconcile promotion/deploy history + source-revisions
```

To tombstone `vars/job/<job>` and `secrets/job/<job>` for workspace jobs that still exist but have **no active allocations**, run **`kive build --delete-secrets-kv`** then **`kive gc`** (server UI: **Garbage collection** → **Run GC** ▾ → **GC (Delete secrets KV)**).

Redeploying a removed job to the same worker before GC reuses existing **`data/`** and **`logs/`** (deploy preserves them; rsync excludes those paths). **`bin/`** is removed on deploy reconcile and recreated by **`make start`** on redeploy.
