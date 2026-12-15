---
name: create-kive-job
description: >-
  Creates or extends a full-featured Kive job under workspace/jobs with
  job.conf, Makefile, placement reservations, and optional ports, health_check,
  certs, hooks, templates, vars.conf, and Prometheus scrape. Use when creating a
  job, adding a service, running kive job create, scaffolding compose,
  systemd, or quadlet, filling a job manifest, or extending an existing job.
---

<!--
This is free and unencumbered software released into the public domain.
Anyone is free to copy, modify, publish, use, compile, sell, or distribute
this software for any purpose. See the LICENSE file (The Unlicense).
-->

# Create a full-featured Kive job

Follow this workflow when adding or extending a job. Read [reference.md](reference.md) before filling a feature. Copy style from `examples/compose-api/`, `examples/systemd-service/`, and `examples/prometheus/` rather than inventing a third.

`--runtime` is a creation scaffold only. It is not a manifest field and does not make Compose, systemd, or Quadlet a Kive runtime.

## 1. Name

Job folder: `workspace/jobs/<name>/` in a bucket, or `examples/<stack>/<name>/` when adding a repo example.

- At most 32 characters
- Lowercase letters and digits with optional **internal** underscores
- Must start with `[a-z]` and must not start or end with `_`

Valid: `api`, `echo_server`, `prometheus`. Invalid: `API`, `_api`, `api_`, `api-server`, `1api`.

`kive job create` and `kive build` reject invalid names.

## 2. Scaffold

Run `kive job create` from the **bucket** directory (the tree with `kive.conf` and `workspace/`). This engine repo is not a bucket.

Pick one:

| Need | Command |
|------|---------|
| Docker Compose on workers | `kive job create <name> --runtime=compose --selectors worker` |
| Host systemd unit | `kive job create <name> --runtime=systemd --selectors worker` |
| Podman Quadlet service (boot, linger, `run/<name>` secrets) | `kive job create <name> --runtime=quadlet --selectors worker` |
| `podman kube play` only. No unit, no boot start, no `run/<name>` secret | `kive job create <name> --runtime=podman --selectors worker` |
| Custom process | `kive job create <name> --selectors worker` |
| Existing `templates/<template>/` | `kive job create <name> --job-template=<template>` |

`--job-template` cannot be combined with `--runtime` or `--selectors`. `templates/` is optional and is not created by `kive init`.

Compose writes `job.conf`, a Compose Makefile, `docker-compose.yml.tpl`, and `.dockerignore`. Replace the placeholder image before build.

Systemd writes `job.conf`, a systemd Makefile, `job.service`, and `job.service.d/harden.conf`. The unit runs as the SSH/deploy user. Place the executable at `$(CURDIR)/bin/<name>` on the worker via `start`; do not check `bin/` into the job tree.

Quadlet writes `job.conf` with a `kube` block, `Makefile.bt`, and `kube.yml.tpl`. Replace the placeholder image in the pod spec. Unit timeouts, `nofile`, `memlock`, `auto_update`, `log_max`, and `shm` belong in that `kube` block. Deploy generates the unit and stages `quadlet.mk`. `start` installs `/etc/containers/systemd/<bucket_id>-<name>.kube` and restarts `<bucket_id>-<name>.service`. Pod names map underscores to hyphens (`my_api` → `kive-my-api`). Do not check in `quadlet.mk` or `job.kube`. A shipped `job.kube.tpl` blocks memory secrets.

Podman writes `job.conf` without a `kube` block, a Makefile, and the same `kube.yml.tpl`. `start` runs `podman kube play --replace kube.yml` and `stop` runs `podman kube down kube.yml`. Nothing starts the pod after reboot. A rootless pod stops when the deploy user's session ends. A `run/<name>` secret fails `kive build` on this scaffold.

When adding an example in this repo, copy a matching example directory instead of running `kive job create` here.

## 3. Replace the stub

`kive job create` writes `version("1.0")` and selectors. Quadlet also writes a `kube` block. Fill features the workload needs. Do not add empty blocks. Field rules: [reference.md](reference.md).

Include a row only when it applies:

- **version / description / selectors** — `version` is required when this job has `demands` or another job demands it. Use `selectors("worker")` for the shared pool. Omit `selectors` only when the worker is labeled with the job name.
- **resources memory and CPU** — the manifest holds **min/max bounds**. The live reservation is the active `workspace/bucket.jobs*.conf` block `job <name> { memory(...); cpu(...); }` and must sit inside those bounds. CPU MHz is placement metadata, not a Compose or Docker limit.
- **ports** — keys prefixed with `<job>_` (`api` → `api_http_port`).
- **health_check** — liveness and/or readiness (`tcp` / `http` / `ssh`; tcp may use `send`/`expect`/`expect_re`/`scheme("tls")`/`client_cert`). Probe `port` must name a declared port.
- **secrets** — `generate` / `rotate("flag")` / `sha256_once`. Request with `kive secrets rotate <job>` (or a thin `hook_rotate_password`). Deploy finishes staged rotations after readiness/post_deploy. Read the prior password with `{{ getSecret "name" -1 }}`.
- **certs** — generated leaves need `subject.common_name`. `external(true)` plus workspace `certs/<name>.{crt,key}`. Generated PEMs are not files in the job tree.
- **files** — ownership, mode, `selinux("container_file_t")`, `read(uid)`, `exec(uid)`, and `secret("key")` for paths the container or a host unit opens. `from_job_setting` reads that secret from the job named by a setting. `when` writes the secret only when a setting matches. Relative paths stay in the job directory. A path starting with `/` is applied on the worker as written.
- **restart_policy** — `always` (default), `reload`, or `never`. `restart_globs` only with `reload`; `reload_globs` only with `always`. The Makefile must define the targets the policy calls.
- **rolling / HA** — `max_concurrent_starts`, `max_concurrent_restarts`, `max_concurrent_stops`, `min_allocations_count`. An integer `min_allocations_count` is a build minimum. A role block is checked on deploy: `count(1, 3, 5) { role("master") }` allows only those sizes, and a bare `role("data")` allows any number. `deployment_priority` cannot be higher than a job this job demands.
- **hooks** — CLI-host logic only: `hook hook_<name>` plus `_hooks/<name>/hook.wasm` (source lives in that directory), or one shared `_hooks/hook.wasm` that dispatches on `HOOK`. A flat `_hooks/<name>.wasm` is not a hook. `_hooks/` and any `_`-prefixed directory stay on the CLI host.
- **vars.conf / templates / Prometheus** — `vars.conf` for checked-in app config. One source form per output (`*.tpl` / `*.bt`). Manifest is `job.conf` or `job.conf.bt` only. Scrape under `_prometheus/` when the job is scraped.

## 4. Makefile contract

Required targets: `start`, `stop`, `restart` (`restart` = stop then start unless there is a real in-place restart). Add `reload` when policy uses it, and `status` when useful. New allocations always run `make start`. Quadlet kits: set `REQUIRE_FILES` before `include quadlet.mk` for shared path preflight; use `reload-cert` / `reload-signal` for cert-only soft reloads.

Do not add `data/`, `logs/`, `bin/`, `run/`, or `credstore/` under the job folder in the workspace. A `files` rule with `recurse(true)` creates that directory on the worker during deploy. A memory secret uses the path `run/<name>`; `path("run/<name>"); secret("<key>");` implies `memory(true)`. Deploy encrypts it under `credstore/` on the worker, and the Quadlet unit copies the plaintext to `/run/kive-<bucket>-<job>/<name>`. The job needs a `kube` block and must not ship its own `*.kube`. `kive build` fails if those paths exist in the job tree.

Compose `start` uses `docker compose up -d --force-recreate --remove-orphans`. Systemd `start` installs `/etc/systemd/system/kive-<name>.service` (override `UNIT` if two jobs on one worker would collide). Quadlet `start` installs `/etc/containers/systemd/<bucket_id>-<name>.kube` and restarts `<bucket_id>-<name>.service`. Compose and systemd scaffolds chmod cert files before start (`*.key` `0600`). The Quadlet scaffold does not.

## 5. Placement

Every selector must appear as a worker label in `workers.conf` (workers also have the automatic `worker` label). Worker memory and CPU must cover the reservation. An integer `min_allocations_count` is checked at build and skipped when the job has zero allocations. A `min_allocations_count` role block is checked on deploy against the job `role` and is skipped when the job has no workers.

## 6. Validate

```bash
kive build
kive cat jobs
```

Fix catalog errors before deploy. Run `kive deploy` only when the user asked.

## Working trees

| Stack | Path | Worker needs |
|-------|------|----------------|
| Compose | `examples/compose-api/` | Docker + Compose plugin |
| systemd | `examples/systemd-service/` | Passwordless sudo for systemctl/install |
| Prometheus | `examples/prometheus/` | Docker + Compose plugin |

## Additional resources

- Field rules: [reference.md](reference.md)
- Manifest: [manifest.md](https://kive.sh/reference/manifest.md)
- CLI create and scaffolds: [job.md](https://kive.sh/reference/cli/job.md)
