---
title: Hooks
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


**Hooks** are wasip1 modules at `workspace/jobs/<job>/_hooks/<name>/hook.wasm` that kive runs on the **CLI host**. Each invocation is scoped to one **allocation** (job on a worker).

| Doc | Contents |
|-----|----------|
| [manifest.md](/reference/manifest) | `hooks` block in `job.conf` |
| [hook-api.md](/reference/hook-api) | HTTP API, env vars, runtime helpers |
| [guides/hooks-tutorial.md](/guides/hooks-tutorial) | Hands-on walkthrough |
| [guides/hook-one-shot.md](/guides/hook-one-shot) | Single batch (`BATCH_INDEX=0`, `BATCH_COUNT=1`) |

---

## When to use hooks

| Need | Prefer |
|------|--------|
| Static config in git | `vars.conf`, `bucket.jobs*.conf` |
| Process lifecycle on workers | Makefile + `runner.py` (default deploy) |
| Custom full rollout | **`job_control`** command |
| Batched start + per-batch hooks | **`after_allocation_started`** + parallel counts — [guides/rolling-deploy.md](/guides/rolling-deploy) |
| Batched restart/reload + per-batch hooks | **`after_allocation_restarted`** + parallel counts — [guides/rolling-deploy.md](/guides/rolling-deploy) |
| Drain on stop | **`after_allocation_stopped`** |
| Secrets before `.tpl` render | **`post_build`** + `PutJobSecret` |
| Post-rollout smoke test | **`post_deploy`** |
| Probes | manifest `health_check` (liveness/readiness) and/or **`liveness`** / **`readiness`** commands — [health-check.md](/reference/cli/health-check) |
| Operator one-off | **`cli`** + `kive hooks` |
| One batch / all workers at once | Raise **`max_concurrent_restarts`** — [hook-one-shot.md](/guides/hook-one-shot) |

The module runs on the **CLI host**, not on workers. Reach a worker with `kivewasm.RunSSH`, `RunMakeTarget`, or `RunRunnerTarget`.

**Disabled allocations** still run **`post_build`**, **`pre_deploy`**, **`post_deploy`**, and **`cli`** hooks (non-removed fan-out). **Health** commands and probes skip disabled allocations (same active / deployed-active sets as [health-check.md](/reference/cli/health-check)). Deploy **lifecycle** (start/restart/reload/rsync) skips disabled allocations. **`after_allocation_stopped`** runs during reconcile when a disabled allocation is stopped. See [disable and drain](/guides/disable-and-drain).

---

## CLI (ad-hoc)

```bash
kive hooks <hook_name> [job] [-- <args...>] [--verbose|--quiet]
```

When **job** is omitted, the command runs only on jobs that register the hook for the **`cli`** event. Jobs that do not define the hook, or define it for other events only (for example `pre_deploy`), are skipped. If no jobs match, the command succeeds with no output.

Arguments after `--` are passed as positional argv to the module (**`cli` event only** — not available for deploy/build/liveness/readiness hooks). In the Go guest, `os.Args[0]` is the hook name and `os.Args[1:]` are those arguments.

Examples:

```bash
kive hooks hook_cluster_status   # all jobs with hook_cluster_status + cli
kive hooks hook_migrate api --verbose
kive hooks hook_migrate api -- dry-run --force
kive hooks hook_status -- --format json
```

Requires **`cli`** in manifest **`executed_on`**. Runs in batches of **`max_concurrent_restarts`** over non-removed allocations (rollout order). For a single batch (`BATCH_INDEX=0`, `BATCH_COUNT=1`), see [hook-one-shot.md](/guides/hook-one-shot). KV commits on success.

### Scheduled cli hooks

Optional nested **`schedule { … }`** on a hook (same recurrence windows as [bucket promotion](/reference/cli/server/#bucket-layer-promotion)) requires **`executed_on("cli")`**. While `kive server` is running, a ~1m ticker starts a forked hooks run **once per window opening** (same path as `POST /api/buckets/{id}/hooks`). If the bucket is busy, the fire is retried on later ticks while the window remains open. Optional **`description("…")`** is catalog metadata only.

---

## Command events (`executed_on`)

All events below run hooks in rollout order, batched by **`max_concurrent_restarts`** (or **`max_concurrent_starts`** for first-start **`after_allocation_started`** hooks). Scripts receive **`BATCH_*`**, **`DEPLOY_PHASE`**, and **`ROLLOUT_ORDER`** — see [hook-api.md](/reference/hook-api#batching).

| Event | Triggered by | Summary |
|-------|----------------|---------|
| **`post_build`** | **`kive build`** | After catalog commit; **build fails** on error; runs in `deployment_seq` order |
| **`pre_deploy`** | **`kive deploy`** | After plan-hash refresh, before reconcile; runs every deploy when registered; **failure stops the deploy run** |
| **`post_deploy`** | **`kive deploy`** | After promote sweep; runs every deploy when registered (even when rollout skipped); **failure stops the deploy run** |
| **`job_control`** | **`kive deploy`**, **`kive job run`** | Custom lifecycle; deploy sets `NEW_/UPDATED_ALLOCATIONS`; CLI sets `TARGET` |
| **`liveness`** | **`kive health_check`**, deploy | Liveness channel hooks (before readiness); KV read-only — [health-check.md](/reference/cli/health-check) |
| **`readiness`** | **`kive health_check`**, deploy | Readiness channel hooks; KV read-only — [health-check.md](/reference/cli/health-check) |
| **`cli`** | **`kive hooks`** | Operator-triggered; all catalog jobs when job name omitted |
| **`after_allocation_started`** | **`kive deploy`** | After each Makefile **start** batch, before health gate |
| **`after_allocation_restarted`** | **`kive deploy`** | After each Makefile **restart/reload** batch, before health gate |
| **`after_allocation_stopped`** | **`kive deploy`** | After batched allocation stops during reconcile |

**`pre_deploy`** may override **`rollout_order`** with **`PutRolloutOrder`** for one deploy; build resets it on the next **`kive build`**. See [hook-api.md](/reference/hook-api).

```mermaid
sequenceDiagram
  autonumber
  participant D as kive deploy
  Note over D: One job, one rollout batch
  D->>D: pre-batch health_check
  D->>D: rsync + make start/restart/reload
  D->>D: after_allocation_started / restarted
  D->>D: promote hash + version
  D->>D: post-batch health_check
  Note over D: Global post_deploy runs after all waves
```

### Demands

Optional upstream dependency for **`deployment_seq`**. See [deployment-sequence.md](/reference/deployment-sequence).

---

## Event behavior (detail)

### `post_build`

Validate artifacts, codegen, seed **`vars/job/*`**, cross-job checks. Runs in **`deployment_seq`** order. Any failure fails **`kive build`**.

### `pre_deploy`

Override rollout order with **`PutRolloutOrder([]string{"10.0.0.2", "10.0.0.1"})`**, external prerequisite checks, migration prep. Runs after plan-hash refresh and before reconcile on every deploy when registered. KV writes persist to the deploy transaction but do not affect `.tpl` rendering on the current deploy — use **`post_build`** to write secrets consumed by templates. **Failure stops the deploy run.**

### `post_deploy`

Smoke tests, cache warming, service registration. Runs after the promote sweep on every deploy when registered (including when rollout is skipped). **Failure stops the deploy run**; promotions already completed are kept.

### `job_control`

Custom rollout via `NEW_ALLOCATIONS` / `UPDATED_ALLOCATIONS` (deploy) or `TARGET` (`kive job run`). Batched like other events. Still followed by health check and **`post_deploy`** when invoked from deploy.

### `liveness` / `readiness`

See [health-check.md](/reference/cli/health-check). Liveness runs first when configured; readiness runs only after liveness passes. Probes and command scripts share rollout order and **`max_concurrent_restarts`**. KV writes rejected.

### `after_allocation_started` / `after_allocation_restarted` / `after_allocation_stopped`

Hooks for cluster join, leader election, or drain. **`after_allocation_started`** runs on the same worker batch as the Makefile **start** that preceded it. **`after_allocation_restarted`** runs on the same batch as **restart** or **reload**. **`after_allocation_stopped`** runs on batched stops during reconcile. See [guides/rolling-deploy.md](/guides/rolling-deploy).

### `cli`

Operator maintenance and testing. Batched over non-removed allocations; KV commits on success.

---

## File layout

| Rule | Detail |
|------|--------|
| Command name | Prefix **`hook_`** |
| Script | `_hooks/<name>/hook.wasm`, else the shared `_hooks/hook.wasm`. A flat `_hooks/<name>.wasm` is not a hook. |

```text
hook hook_init {
  executed_on("pre_deploy", "cli");
};
hook hook_rotate_password {
  executed_on("cli");
  roles("master");
};
```

**`roles`** limits the hook to jobs whose **`role`** is listed. The role is read from **`vars.conf`**, then the active **`bucket.jobs`** file, which wins. A hook with **`roles`** is left out of **`kive cat hooks`** and is not run on deploy, health check, schedule, or **`kive hooks`** when the job role is missing or different. Omit **`roles`** to keep the hook active for every role. `roles()` with no names, a blank name, or a duplicate name fails the manifest parse.

---

## WASM hooks

A hook is a wasip1 module at `_hooks/<name>/hook.wasm`. Source for that hook lives in the same directory. Kive runs the module in-process (no `wasmtime` on PATH, and no need to match the CLI host OS or CPU). The guest gets the allocation environment and arguments (not the host shell; see [hook-api.md](/reference/hook-api#environment-variables-hook-scripts)). Before each run, kive copies the staged `_hooks` tree into a private read-only sandbox for WASI; the guest working directory is that sandbox root, so the hook reads its source at `/<name>/`.

One module can serve every hook of a job. Put it at `_hooks/hook.wasm` and dispatch on `HOOK` (`kivewasm.HookName()`). A `_hooks/<name>/hook.wasm` takes precedence for that hook. Job trees often ship one shared module so the archive holds a single copy.

WASI preview 1 cannot open TCP connections. The host import `kive.call` dispatches the guest call to the in-process runtime handler. The Go SDK [`kivewasm`](https://github.com/kive-sh/kive/tree/main/hooks/sdk/go/kivewasm) wraps that import (`AllocationID`, `IsOneShot`, KV, secrets, demands, semaphores, HTTP, TLS, TCP, SSH).

```bash
cd workspace/jobs/api/_hooks/hook_smoke_test
GOOS=wasip1 GOARCH=wasm go build -o hook.wasm .
```

`kive build` checks that `_hooks/<name>/hook.wasm` or `_hooks/hook.wasm` exists. It does not compile the module. A file at `_hooks/<name>.wasm` is not a hook. Anything else in `_hooks/` (`.py`, `.ts`, `.js`, `.rb`, `.sh`, or an extensionless binary) is not a hook implementation.

---

## Default deploy without `job_control`

Deploy runs global **`pre_deploy`**, Makefile lifecycle (batched), **`after_allocation_started`** / **`after_allocation_restarted`** (if registered), health checks, global **`post_deploy`**.

Full pipeline: [deploy.md](/reference/cli/deploy#default-deploy-path-deploy-job).

---

## Example: secret bootstrap + template

**`_hooks/hook_bootstrap/hook.wasm`** (`pre_deploy`), via `kivewasm`:

```go
client := kivewasm.NewClient()
client.PutJobSecret("db_password", fetchFromVault())
client.PutJobVariable("db_host", "db.internal")
```

**`config.toml.tpl`**:

```toml
db_host = "{{ get "vars/job/api" "db_host" 0 }}"
db_password = "{{ getSecret "db_password" 0 }}"
```

---

## Checklist

1. Add `_hooks/<name>/hook.wasm` (source may sit beside it), or one shared `_hooks/hook.wasm`. A flat `_hooks/<name>.wasm` is not accepted.
2. Register in **`job.conf`** with **`executed_on`** and optional **`demands { ... }`** (job-only `job("other")` is the usual case; add `hook("...")` only when you need a specific hook on the other job).
3. **`kive build`**
4. Test: **`kive hooks hook_<name> [job] [-- <args...>] --verbose`** (if `cli` listed)
5. Wire deploy events as needed.

Single-batch runs (`BATCH_COUNT=1`): [hook-one-shot.md](/guides/hook-one-shot).

---

## CLI errors

| Error | Meaning |
|-------|---------|
| `NotFoundError` | Command not allowed for this event on this job |
| `RunError` | One or more allocations failed |
| `WorkerFailure` | Script exited non-zero or SSH failure |
| File not found | Missing both `_hooks/<name>/hook.wasm` and `_hooks/hook.wasm` |

HTTP API errors: [hook-api.md](/reference/hook-api#http-api-errors).

---

## Who runs what

```mermaid
flowchart LR
  subgraph build["kive build"]
    PB[post_build]
  end
  subgraph deploy["kive deploy"]
    PRE[pre_deploy]
    ROLL[rollout hooks + lifecycle]
    POST[post_deploy]
    HC1[health_check gates]
  end
  subgraph cli["Operator CLI"]
    HC2[kive health_check]
    HOOKS[kive hooks — cli event]
  end
  build --> PB
  deploy --> PRE --> ROLL --> HC1
  ROLL --> POST
  cli --> HC2
  cli --> HOOKS
```

```text
                    post_build   pre_deploy   deploy roll   post_deploy   health_check   cli
kive build              ✓            —            —            —              —         —
kive deploy             —            ✓            ✓*           ✓              ✓*        —
kive health_check       —            —            —            —              ✓         —
kive hooks        —            —            —            —              —         ✓

* deploy: health_check after lifecycle (restart/reload/start)/job_control; roll = job_control OR Makefile path
                         (+ after_allocation_started/restarted/stopped when registered)
```

---

## Related

- [hook-api.md](/reference/hook-api)
- [cli/deploy.md](/reference/cli/deploy) · [cli/build.md](/reference/cli/build)
- [kv/namespaces.md](/reference/kv/namespaces)
