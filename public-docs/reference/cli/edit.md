---
title: "`kive edit`"
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


Included in `make build`.

Local **bucket configurator** UI for operators who prefer forms over hand-editing conf files.

```bash
kive init
kive edit
# browser opens http://127.0.0.1:9091
```

`kive edit` resolves the current bucket (same as other bucket commands), binds **loopback only** (default `127.0.0.1:9091`), and requires **no auth**. Non-loopback addresses are refused.

It does **not** hold `data/kive.lock` for the whole process. Writes and **Validate** (a real `kive build`) take a short exclusive lock.

## What you can do

| Page | Writes |
|------|--------|
| **Home** | Setup checklist |
| **Workers** | `workspace/workers.conf` |
| **Jobs** | Import a job zip under a job name into `workspace/jobs/`; size overrides in `bucket.jobs*.conf` |
| **Disable** | `workspace/disabled.conf` (drain jobs/workers without deleting them) |
| **Bucket** | `workspace/bucket.conf` |
| **Connection** | SSH key, `kive.conf`, `push.conf`, `webhook.conf` (multiple URLs with timeout/retry/events) |
| **Review** | Read-only preview of UI-owned files (and `git diff` when `.git` exists) |

**Validate** is always in the top bar on every page. It runs a real `kive build` (updates `kive.db`, may run `post_build` hooks). If the current form has unsaved changes, you are prompted to save first.

Job source (`job.conf`, Makefile, templates inside a job) is **not** editable here.

### Job zip import

Upload a zip that contains a **single** job tree (with `job.conf` or `job.conf.bt`). You choose the **job name** at import time; the tree is installed under `workspace/jobs/<name>/` and seeded into `bucket.jobs.conf`. Zips with more than one job tree are rejected. Use **Replace if exists** to overwrite an existing job.

## Conf preview

Forms use **Edit** / **Preview** tabs. Preview shows the conf file Git will see (same dialect as hand-edited conf). Connection is split into **SSH** / **Push** / **Webhook** / **Advanced**; Push, Webhook, and Advanced include Edit/Preview. Use **Review** before committing the bucket to Git.

## After Validate

When Validate succeeds, ship with:

```bash
KIVE_SERVE_TOKEN=… kive push
```

Configure the push target under Connection → Push (`push.conf`). The bearer token stays in the environment, not in the file.

## Flags

| Flag | Default | Meaning |
|------|---------|---------|
| `--addr` | `127.0.0.1:9091` | Loopback listen address |
| `--open` | `true` | Open the system browser |

## Related

- [Project files](/start/04-project-files) — what the UI writes
- [Configuration](/reference/configuration) — conf dialect reference
- [Push](/reference/cli/push) — ship to `kive server`
- [Job create](/reference/cli/job) — CLI template clone
