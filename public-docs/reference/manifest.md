---
title: Job manifest reference
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


Canonical schema for **`workspace/jobs/<name>/job.conf`**. Same block dialect as other operator conf — see [Block vs call](/reference/configuration#block-vs-call). Hooks are identity blocks (`hook <name> { ... }`); fields like `resources` and `demands` are nested calls. For concepts (worker, job, allocation), see [start/concepts](/start/concepts). For dependency ordering, see [deployment-sequence.md](/reference/deployment-sequence).

---

## Job layout

```text
workspace/jobs/database/
├── job.conf       # required: job.conf or job.conf.bt
├── Makefile            # required at build (plain, .bt, .tpl, or .tpl.bt)
├── Makefile.bt         # alternative: [[job_name]]/[[bucket_id]]/[[job_id]]/[[kive_git_hash]] transpile on materialize
├── Makefile.tpl        # alternative: deploy-time Go template
├── Makefile.tpl.bt     # alternative: both templates (.tpl.bt order)
├── vars.conf           # optional job config → vars/bucket/job/<job>
├── _hooks/           # optional: hook.wasm or <name>/hook.wasm plus source (host-local)
├── *.tpl               # optional Go templates (rendered at deploy)
└── _prometheus/        # optional metrics — see [guides/prometheus](/guides/prometheus) (host-local)
```

**Host-local paths:** Any job subdirectory whose name starts with **`_`** (including **`_hooks/`** and **`_prometheus/`**) stays on the CLI host: not rsynced to workers, excluded from the allocation content hash. Build still indexes them in **`job_files`** for hooks and Prometheus assembly.

**Reserved paths:** Do not add `data/`, `logs/`, `bin/`, `run/`, or `credstore/` directly under the job folder. Those names are reserved for runtime directories on workers (`data/`, `logs/`, and `bin/` are typically created by `make start`). Deploy rsync excludes them from transfer and uses protect (`P`) filter rules so `--delete` never removes them on workers. **`kive build`** fails with `ErrInvalidJob` if any of these paths exist in the workspace. `run/<name>` is the manifest path of a memory secret; a `secret` rule on that path implies `memory(true)`. The bytes are not stored there. Deploy encrypts them on the worker under `credstore/`, and the Quadlet unit places the plaintext at `/run/kive-<bucket>-<job>/<name>` while the unit is active. A reboot keeps the encrypted blob.

Scaffold:

```bash
kive job create myservice --selectors worker
kive job create compose_service --runtime=compose --selectors worker
kive job create system_service --runtime=systemd --selectors worker
kive job create quadlet_service --runtime=quadlet --selectors worker
kive job create podman_service --runtime=podman --selectors worker
```

The optional runtime value is a **creation scaffold**, not a manifest field or native Kive runtime. Compose, systemd, and Quadlet remain operator-owned implementations behind the required Makefile targets. The Compose scaffold also writes `docker-compose.yml.tpl` and `.dockerignore`; the systemd scaffold writes `job.service` and `job.service.d/harden.conf` (installed by the generated Makefile); the quadlet scaffold writes `Makefile.bt`, `kube.yml.tpl`, and a `kube` block in `job.conf`. Deploy stages `quadlet.mk` when the Makefile includes it. The podman scaffold writes a Makefile and `kube.yml.tpl` and does not write a `kube` block, so nothing starts that pod after reboot. See [`kive job create`](/reference/cli/job#runtime-scaffolds).

Inspect built catalog:

```bash
kive cat jobs              # deployment_order column shows order (priority, seq)
kive cat hooks
```

---

## Job naming

The job folder name (`workspace/jobs/<name>/`) must satisfy:

- At most **32** characters
- Lowercase letters and digits only, with optional **internal** underscores (`_`)
- Must start with a letter `[a-z]`
- Must not start or end with `_`

Examples: `api`, `echo_server`, `prometheus`. Invalid: `API`, `_api`, `api_`, `api-server`, `1api`.

`kive job create` and `kive build` reject invalid names.

Optional `name("api")` pins the job directory. When set, the manifest value must equal the folder name under `workspace/jobs/`. `kive job create other --job-template=api` and `kive build` both fail. Omit `name()` on templates that may be copied under another folder. The value is read from raw `job.conf` or `job.conf.bt` before `[[job_name]]` transpile, so `name("[[job_name]]")` is invalid.

---

## Top-level fields

| Field | Purpose |
|-------|---------|
| `version` | Semver-like release id; see [Version](#version) |
| `min_kive_version` | Oldest kive release that can build this job; see [Minimum kive version](#minimum-kive-version) |
| `name` | Optional pin that the job directory must match; see [Job naming](#job-naming) |
| `description` | Optional short summary shown in the serve UI Templates list |
| `deployment_priority` | Prefer jobs earlier in deploy ranking; higher values first, negatives last (default **0**). Feeds calculated **`deployment_order`**. |
| `allow_rollback` | When `true`, permits building a target version lower than running `applied_version` (default **false**) — see [Version rollback](#version-rollback) |
| `host_root` | Requires **`ssh.use_sudo(true)`** when the requirement applies; omitted means rootless is OK — [host_root](#host_root) |
| `backward_compatibility_from` | Optional pip-style specifiers; build fails when running `applied_version` is not allowed — see [Backward compatibility](#backward-compatibility) |
| `selectors` | Worker **labels** required for placement (all must match). When omitted, the **job name** is used — see [Placement selectors](#placement-selectors). |
| `max_concurrent_restarts` | Rolling **restart** batch size during deploy (default **1**) |
| `max_concurrent_starts` | Rolling **start** batch size on first deploy (**0** = all at once, hard-capped by **`deploy.max_concurrent_syncs`**) |
| `max_concurrent_stops` | Rolling **stop** batch size during deploy reconcile (**0** = all at once, hard-capped by **`deploy.max_concurrent_syncs`**) |
| `min_allocations_count` | Integer minimum of non-removed allocations at build (zero allocations skip the check), or a role block checked on deploy |
| `restart_policy` | How deploy applies **updated** allocations after rsync: `always`, `reload`, or `never` (default `always`) |
| `restart_globs` | With `reload` only — globs; matching changed paths trigger `restart` instead of `reload` |
| `reload_globs` | With `always` only — globs; reload when **all** changed paths match, otherwise `restart` |
| `resources` | Memory, CPU, ports — [resources-and-placement.md](/reference/resources-and-placement) |
| `hooks` | Named hooks (`hook_*`) — [cli/hooks.md](/reference/cli/hooks) |
| `health_check` | Liveness/readiness probes (tcp/http/ssh) and/or health hooks (liveness first, then readiness) |
| `certs` | TLS definitions → KV per allocation — [certs.md](/reference/certs) |
| `secrets` | Fill `secrets/job/<job>` before templates — [secrets](#secrets) |
| `constraints` | Reject a deploy whose settings or worker count cannot work — [constraints](#constraints) |
| `files` | Owner, mode, and secret files on the worker — [files](#files) |
| `metrics_acl` | Host nft allow-list for metrics ports — [metrics_acl and host_acl](#metrics_acl-and-host_acl) |
| `host_acl` | Named host nft allow-lists — [metrics_acl and host_acl](#metrics_acl-and-host_acl) |
| `backup` | Daily backup timer staged from the manifest — [backup](#backup) |
| `kube` | Quadlet `job.kube` staged from the manifest — [kube](#kube) |

Example:

```text
version("2.1.0")
min_kive_version("0.12.1")
description("Primary database service")
deployment_priority(100)
selectors("worker")
max_concurrent_restarts(2)
max_concurrent_starts(1)
max_concurrent_stops(0)
resources {
  memory {
    min("256 mb")
    max("1 gb")
  }
  cpu {
    min("200 mhz")
    max("1000 mhz")
  }
  ports {
    database_port {
      port(5432)
    }
    database_http_port {
      protocol("http")
      exposure("public")
    }
  }
}

hook hook_schema {
  executed_on("post_build", "pre_deploy")
}
```

`deployment_priority` prefers jobs when build computes **`deployment_order`**. A job cannot
have a higher deployment priority than a job it demands; `kive build` rejects
that configuration. Equal priorities are valid and retain demand-derived
`deployment_seq` ordering inside **`deployment_order`**. See [Deployment sequence](/reference/deployment-sequence).

Port declarations:

| Form | Meaning |
|------|---------|
| `portname()` | Assign from the `kive.conf` `port_range` pool; **`protocol`** defaults to **`tcp`**, **`exposure`** to **`cluster`** |
| `portname(5432)` | Fix the port number; same defaults as `portname()` |
| `portname(protocol(...), exposure(...), port(...))?` | Named args — **`protocol`**: `http` \| `https` \| `tcp` \| `udp`; **`exposure`**: `cluster` (bidirectional among workers) \| `public` (inbound from outside); optional **`port`** for a fixed number |

Each port key must be prefixed with `<job>_` (for example job `database` → `database_port`, job `echo_server` → `echo_server_http`). **`protocol`** and **`exposure`** are catalog metadata stored on the **`job_ports`** row. They do not open or close host ports. Host firewalling uses per-job **`metrics_acl`** and **`host_acl`** (nftables).

---

## Memory and CPU validation (`resources`)

Use **`resources.memory`** and **`resources.cpu`** in the manifest to declare **min** and **max** bounds for the job. These limits travel with the job in git and define what reservations are allowed on any bucket.

CPU MHz values are Kive scheduling metadata only. The min/max bounds validate the effective `cpu` reservation, and build sums that reservation against worker MHz capacity. Kive does **not** convert these values to Docker or Compose runtime controls.

```text
resources {
  memory {
    min("256 mb")
    max("2 gb")
  }
  cpu {
    min("500 mhz")
    max("2000 mhz")
  }
}
```

| Field | Meaning |
|-------|---------|
| `min` | Lower bound for reservations (omit or `0` = no lower bound) |
| `max` | Upper bound for reservations (if `min` is set and `max` omitted, `max` defaults to `min`) |

Build fails when **`min` > `max`**.

### Actual reservation (not in the manifest)

The manifest does **not** set how much memory or CPU the job uses **today**. That comes from **`workspace/bucket.jobs.conf`** (or an environment-specific file — see below). Each job section sets the **current** reservation:

```text
# workspace/bucket.jobs.prod.conf
job api {
    memory("1 gb");
    cpu("1500 mhz");
};
```

The value must satisfy **`manifest min ≤ reservation ≤ manifest max`**. Build stores it as **`current_memory_mb`** / **`current_cpu_mhz`** and sums it per worker for capacity checks against **`workers.conf`**.

### Choosing an environment

Set **`jobs_profile`** in **`kive.conf`** to pick which override file build reads:

| `jobs_profile` | File |
|-----------------------|------|
| `""` | `workspace/bucket.jobs.conf` |
| `"prod"` | `workspace/bucket.jobs.prod.conf` |
| `"staging"` | `workspace/bucket.jobs.staging.conf` |

Use the same manifest bounds in every environment; tune **`memory`** / **`cpu`** per file without changing `job.conf`.

KV keys **`kive/job/<job>`** expose `min_memory_mb`, `max_memory_mb`, `memory`, `min_cpu_mhz`, `max_cpu_mhz`, and `cpu` for templates and commands.

Details: [resources-and-placement.md](/reference/resources-and-placement) · [configuration.md](/reference/configuration#job-memory-and-cpu-manifest-bounds-vs-bucket-overrides).

---

## Placement selectors

If `selectors` is set in the manifest, **only** those labels are used for placement. If `selectors` is omitted or empty, the **job name** is the sole selector. A worker must have every required selector as a label (plus the automatic `worker` label from `workers.conf`).

| Manifest | Effective selectors | Worker labels needed |
|----------|---------------------|----------------------|
| *(empty)* | `prometheus` | `prometheus`, `worker` |
| `selectors("worker")` | `worker` | `worker` |
| `selectors("worker", "prod")` | `worker`, `prod` | `worker`, `prod` |

Dedicated jobs (for example **`prometheus`**) can omit `selectors` when the target worker is labeled with the job name — the job folder name is the implicit selector.

Label that worker in **`workers.conf`**:

```text
worker {
  host("10.0.0.5");
  labels("prometheus");
  memory("4 gb");
  cpu("2 ghz");
};
```

Shared pool jobs use `selectors("worker")`. Environment-specific jobs add labels such as `"prod"` / `"staging"` — see [resources-and-placement.md](/reference/resources-and-placement).

### Minimum allocations

Set **`min_allocations_count`** when a job must land on a required number of workers.

The integer form is a minimum, checked at **build**. Build counts **non-removed** allocation rows (disabled allocations still count) and fails with **`ErrInsufficientAllocations`** when the count is below the minimum **and at least one allocation exists**. Jobs with **zero** allocations skip this check. Omit the field or set **`0`** for no minimum.

```text
selectors("worker")
min_allocations_count(2)
```

`min_allocations_count(1)` still allows a second allocation.

The block form is checked on **deploy**, the same way `constraints` checks a role and a worker count. It reads **`role`** from **`bucket.jobs.conf`** (or `vars.conf`, with the bucket file winning). A job with no workers skips the check, so it can be deployed before it is placed. The integer form and the block cannot be combined. The integer form ignores `role`.

`count(1, 3, 5) { role(...) }` allows only those worker counts. A bare `role(...)` allows any number. `role("master", [1, 3, 5])` is the same rule as a count block with one role. Exactly one worker is `count(1) { role("...") }` or `role("...", [1])`.

```text
min_allocations_count {
  count(1, 3, 5) {
    role("master,data")
    role("master")
    role("cluster_manager")
    role("master,ingest")
    role("master,data,ingest")
    role("cluster_manager,data")
    role("cluster_manager,ingest")
    role("cluster_manager,data,ingest")
  }
  role("data")
  role("data,ingest")
  role("coordinator")
  role("coordinating")
  role("coordinating_only")
}
```

```text
job opensearch {
  role("master");
}
```

Once the job has workers, a missing or unknown `role` fails the deploy and lists the roles from this block. The role string must match in full. `data,master` does not match `master,data`.

---

## Version

**`version`** identifies the job release for KV, templates, dependency checks, and deploy upgrade tracking.

### Minimum kive version

Optional **`min_kive_version`** is the oldest kive release that can build this job. It is not the job's `version`.

```text
version("2.1.0")
min_kive_version("0.12.1")
```

`kive build` and `kive deploy` compare it with the running binary. A binary older than the declared release fails immediately:

```text
kit requires kive >= v0.12.1 (this binary is v0.9.5)
hint: upgrade the kive binary, or use an older kit version from the catalog
```

Upgrade the kive binary, or use an older job tree or release that matches your kive version. The check is skipped when `kive version` reports `dev` (a local build) or an unparsable label. A malformed `min_kive_version` is still an error.

A release from before this field existed reports `unknown setting "min_kive_version"`. That message means the same thing: the binary is too old for the job manifest. Later releases add a hint on other unknown manifest settings that are not close to a known name: `this kit may target a newer kive` (wording from the CLI).

### Build target vs running version

| Layer | When | Where | Meaning |
|-------|------|-------|---------|
| **Target** | `kive build` | `job.version` (raw), `kive/job/<job>/version` (normalized) | Omitted manifest → **`unknown`** in `job.version`; KV and allocations use **`0.0.0`** |
| **Per allocation** | build / deploy | `hash.applied_version`, `allocations.version` | Running vs build target (catalog) |
| **Templates (`.tpl`)** | deploy | `{{ .CurrentVersion }}`, `{{ .NewVersion }}` | Running vs target on allocation context |

After deploy **promote** (per batch during rollout), catalog **`applied_version`** becomes **`version`**. **`pre_deploy`** and **`post_deploy`** run every deploy when registered. Job-level KV **`kive/job/<job>/version`** holds the normalized build target. First deploy starts at **`applied_version = 0.0.0`**.

```mermaid
flowchart LR
  BUILD["kive build<br/>version = target"] --> DEPLOY["kive deploy<br/>CURRENT_VERSION / NEW_VERSION env"]
  DEPLOY --> PROMOTE["promote batch<br/>applied_version := version"]
  PROMOTE --> KV["kive/job/name/version<br/>normalized target for templates"]
```

Worker **`make start`/`restart`** and hooks receive **`CURRENT_VERSION`** and **`NEW_VERSION`**. Details: [cli/deploy.md](/reference/cli/deploy#allocation-version-tracking).

### Format

| Input | Parsed as |
|-------|-----------|
| `"1.0.0"` | 1.0.0 |
| `"v2.1"` | 2.1.0 |
| `"3"` | 3.0.0 |
| `"2.0.0-rc1"` | 2.0.0-rc1 |

Invalid: empty, `unknown`, `1.2.3.4`, non-numeric segments.

### When required

| Job type | `version` in manifest |
|----------|----------------------|
| Standalone (no demands) | Optional (catalog stores **`unknown`**; deploy/KV normalize to **`0.0.0`**) |
| Has `demands` on a command | **Required** |
| Upstream job demanded by another | **Required** |

### Backward compatibility

Optional **`backward_compatibility_from`** declares which **running** allocation versions (`hash.applied_version` from the last promoted deploy) are allowed before this build succeeds. Checked at **`kive build`** after allocations are synced.

When omitted or empty, no check runs. When set, every non-removed allocation with a known `applied_version` must satisfy **at least one** entry (OR). Comma within an entry means AND (pip-style).

| Form | Meaning |
|------|---------|
| `2.0.0` | Shorthand for `==2.0.0` |
| `==2.0.0` | Exact equality |
| `>=2.0.0` | Greater or equal |
| `<=2.1.0` | Less or equal |
| `>2.0.0` | Strictly greater |
| `<3.0.0` | Strictly less |
| `~=2.1.0` | Compatible release: `>=2.1.0` and `<2.2.0` |
| `>=2.0.0,<3.0.0` | Compound AND within one entry |

Allocations with no hash row or empty `applied_version` (never promoted) are skipped — first deploy does not require listing `0.0.0`.

Example:

```text
version("2.2.0")
backward_compatibility_from(
  ">=2.0.0,<2.1.0",
  ">=2.1.0,<3.0.0"
)
```

`applied_version` `2.0.5` matches the first entry and passes. `1.9.0` matches neither and fails the build.

### Version rollback

Optional **`allow_rollback`** (boolean, default **`false`**) controls whether the build target version may be **lower** than a worker allocation's running **`applied_version`**.

When omitted or `false`, **`kive build`** fails if any non-removed allocation with a known `applied_version` would receive a lower target version. Upgrades and same-version builds always pass. Allocations that were never promoted (empty `applied_version`) are skipped.

When `true`, downgrades are permitted — deploy will roll out the lower version like any other version change.

Example (intentional rollback):

```text
version("1.5.0")
allow_rollback(true)
selectors("api")
```

Build validates **`demands.config.min_version`** / **`max_version`** against upstream `version`. See [deployment-sequence.md](/reference/deployment-sequence).

### Inspect

```bash
kive cat kv get kive/job/database version
kive cat deployments --jobs api
kive cat certs --jobs api
```

---

## `host_root`

Declare when a job needs a **rootful** bucket (`ssh.use_sudo(true)`). This is not `runAsUser: 0` inside a container. Omitted means the job builds on the default rootless bucket.

```text
host_root(true);
```

Conditional requirement (for example a VIP enabled only when a job setting is set):

```text
host_root {
  when { nonempty("vip"); };
};
```

`kive build` fails when the requirement applies and **`ssh.use_sudo`** is false. Clear the setting, remove the job, or set **`ssh.use_sudo(true)`** in `kive.conf`.

---

## Hooks block

Hooks live in **`job.conf`** as **`hook <name> { ... }`** blocks and as scripts under **`_hooks/`**.

| Rule | Detail |
|------|--------|
| Name | Must start with **`hook_`** |
| Script | `_hooks/<name>/hook.wasm`, else the shared `_hooks/hook.wasm` (flat `_hooks/<name>.wasm` is not a hook) |
| `executed_on` | One or more allowed events (see [cli/hooks.md](/reference/cli/hooks#command-events-executed-on)) |
| `description` | Optional human-readable summary |
| `roles` | Optional allowlist. The hook is left out of the catalog and does not run unless the job's `role` is one of these names. The role is `vars.conf`, then the active `bucket.jobs` file, which wins. Omit `roles` to run for every role |
| `schedule` | Optional recurrence allow windows (same DSL as [bucket promotion](/reference/cli/server/#bucket-layer-promotion)); requires **`cli`** in `executed_on`. The server fires the hook **once per window opening** via a forked hooks run |
| `demands` | Optional upstream job dependency (`demands { job(...); ... }`); **`demands.hook`** is optional — [deployment-sequence.md](/reference/deployment-sequence) |
| `upgrade_after` | Optional job-level block. On an existing install, roll this job immediately after the named job when that job still needs a rollout. A blank `job_setting` is no constraint. Not part of `deployment_seq` — [deployment-sequence.md](/reference/deployment-sequence) |

Allowed **`executed_on`** values:

`post_build`, `pre_deploy`, `post_deploy`, `job_control`, `liveness`, `readiness`, `cli`, `after_allocation_started`, `after_allocation_stopped`, `after_allocation_restarted`

Each `(hook, executed_on)` pair becomes one row in the **`hooks`** table.

Empty dependency (default — omit `demands`):

```text
hook hook_ready {
  executed_on("cli");
  description("Cluster readiness probe");
  schedule {
    timezone("UTC");
    window {
      recurrence("daily");
      start("02:00");
      end("03:00");
    };
  };
};
```

`schedule` uses the same recurrence windows as promotion (`timezone` + `window` with `daily` / `weekly` / `monthly` / `yearly`). Omit `timezone` to inherit the bucket default from **`kive.conf`** (`timezone`, default **`UTC`**); an explicit schedule `timezone(...)` overrides. While a window is open, the **kive server** starts at most one forked `hooks` run for that hook; if the bucket is busy it retries on the next minute tick until the window closes. Use a window long enough to absorb deploy contention.

Limit a hook to one or more job roles:

```text
hook hook_rotate_password {
  executed_on("cli");
  roles("master");
};
```

`roles("master", "leader")` allows either role. With no matching `role` on the job, the hook is absent from `kive cat hooks` and from deploy, health check, scheduled, and `kive hooks` runs. Its `demands` do not order deploys. Build still checks the hook's events, schedule, and module, so changing the job role later does not make the manifest invalid.

Job-only dependency (the upstream job needs no marker hook or script):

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

Hook-specific dependency (add when the upstream hook needs **`GET /demands`**):

```text
hook hook_migrate {
  executed_on("pre_deploy");
  demands {
    job("database");
    hook("hook_schema");
    config {
      min_version("2.0.0");
    }
  }
}
```

`demands.job` validates that the upstream job exists in the current build catalog and that its manifest target version satisfies any `min_version` / `max_version` bounds. This does not require an allocation or prove the target version is running. `demands.hook` is optional, but cannot be set without `demands.job`.

`job_setting` names a key in this job's `vars.conf`, overridden by the same key in the active `bucket.jobs*.conf` block. The value is the upstream job name. The second argument is the job name used when that key is missing or blank. With no second argument, a blank value means this hook has no upstream (a combined cluster that only demands a clone's `master_job` or `fe_job` when that key is set). `job` and `job_setting` cannot both be set. Deploy order, version checks, and upstream KV reads use the resolved name.

```text
demands {
  job_setting("zookeeper_job", "zookeeper");
  config { min_version("1.0.0"); };
}
```

---

## `health_check` (manifest probes)

Optional built-in probes stored in **`job.health_check`** (JSON in the catalog). Organize probes under **`liveness`** and/or **`readiness`**. Hooks: `executed_on("liveness")` and/or `executed_on("readiness")`. Liveness runs first; readiness runs only if liveness passes or is absent. See [cli/health-check.md](/reference/cli/health-check).

```text
health_check {
  timeout_seconds(5);
  wait {
    attempts(30);
    interval_seconds(1);
  };
  liveness {
    wait {
      attempts(10);
      interval_seconds(1);
    };
    tcp {
      port("api_http_port");
    };
    ssh {
      command("systemctl is-active myservice");
    };
  };
  readiness {
    wait {
      attempts(60);
      interval_seconds(2);
    };
    http {
      port("api_http_port");
      path("/health");
      expect_status(200);
      scheme("http");
    };
  };
};
```

| Field | Purpose |
|-------|---------|
| `liveness` / `readiness` | Probe groups (optional per-kind `wait`; nested `tcp` / `http` / `ssh`) |
| `port` | Required for **`tcp`** / **`http`** — must name a key in **`resources.ports`** |
| `path` | HTTP path (default **`/`**; must start with **`/`**) |
| `expect_status` | HTTP status code (default **200**) |
| `scheme` | HTTP: default **`http`**; **`https`** trusts system roots plus the bucket CA. TCP: omit for plain dial; **`tls`** / **`https`** wrap the dial (same CA trust; chain verify, hostname skipped). |
| `send` | TCP only. Writes after dial. |
| `expect` / `expect_re` | TCP (with `send`) or HTTP: substring / regexp match on the reply or response body. |
| `client_cert` | TCP with `scheme("tls")`, or HTTP with `scheme("https")`. Names a job cert; loads `kive/job/<job>/worker/<ip>/certs/<name>.{crt,key}` for mTLS. |
| `basic_auth` | HTTP only. `secret("…")` is the password key in `secrets/job/<job>`. `user("…")` is the username. `user_secret("…")` overrides `user` when that secret is non-empty. |
| `when` | Runs this probe only when `vars/bucket/job/<job>` matches. `setting("role", "", "both", "fe")` compares case-insensitively. An unset key matches `""`. |
| `command` | Required for **`ssh`** — remote shell command over SSH. In `job.conf.bt`, `[[bucket_id]]` and `[[job_id]]` are filled from the catalog when the probe runs (`[[job_name]]` is filled when the manifest is read). |
| `timeout_seconds` | Per-probe timeout (optional; shared across kinds) |
| `wait.attempts` / `wait.interval_seconds` | Default retry budget for kinds without a local `wait` (deploy gates and **`kive health_check --wait`**). Kind-local `wait` overrides. When outer `wait` is omitted, **60** attempts at **2s**. Jobs with health hooks but no `health_check.wait` still use **`health.wait_seconds`** from **`kive.conf`** (180, 1s). `timeout_seconds` is not defaulted. |

Negative **`max_concurrent_starts`** and **`max_concurrent_stops`** values are treated as **`0`** (all targets at once).

---

## `files`

After rsync, deploy applies each rule on the worker. A relative path is under the job directory. A path that starts with `/` is used as written on the worker and cannot contain `..`. `recurse(true)` creates the directory and is `chown -R`. `mode` is octal and applies to that path only. `optional(true)` skips a path that is not already there. `selinux("container_file_t")` runs `chcon -t container_file_t -l s0` when `/sys/fs/selinux` is present (`chcon -R` when the rule recurses). A missing `chcon` or a refused label does not fail the deploy. `secret("key")` writes `secrets/job/<job>` `key` to that path before the files are synced, and adds a trailing newline when the secret has none. `memory(true)` keeps that secret out of the rsync tree. The path must be `run/<name>`. A `secret` rule whose path is `run/<name>` is a memory secret without `memory(true)`, because `run/` is never synced. `memory(false)` on that path, a `run/` rule without `secret`, and a nested `run/a/b` path fail `kive build`. The job must have a `kube` block and must not ship its own `*.kube` or `*.kube.tpl`, because deploy writes `LoadCredentialEncrypted=` into the generated unit. After rsync, deploy encrypts the secret with `systemd-creds encrypt --with-key=host` into `/opt/kive/<bucket>/jobs/<job>/credstore/<name>`. When `ssh.use_sudo` is false the same step uses `systemd-creds encrypt --user`, because the user service manager cannot decrypt a host-key credential. A rootless file rule whose uid or gid is 0 or 1000 does not run `chown`; any other id fails the deploy. The log line is `stage memory secrets` and does not include the secret. An existing blob is left in place when it decrypts to the same bytes. The Quadlet unit loads the blob and copies it to `/run/kive-<bucket>-<job>/<name>` with this rule's uid, gid, and mode before the container starts. A reboot keeps the blob, and the next start decrypts it again. Workers need systemd 250 or newer. The allocation file manifest records the sha256 of the plaintext, so a password change still changes the content hash. For a memory secret, `read(uid)` runs in the unit before the container starts, and a failed check fails the unit. When `ssh.use_sudo` is false, uid 0 or 1000 is a plain `test` in that unit, and any other uid fails the deploy before the unit is written. `from_job_setting("master_job")` reads the same key from the job named by that setting when the setting is not blank. `when { setting("snapshot_repo_type", "s3"); }` writes the file only when the setting matches, and removes it otherwise. `read(uid)` and `exec(uid)` on a file that is not `memory(true)` check the path with `setpriv` after the mode is applied. A missing `setpriv` skips the check. The check fails the deploy when that uid cannot read or execute the path. When `ssh.use_sudo` is false, uid 0 or 1000 is a plain `test`, because `setpriv --clear-groups` needs root, and any other uid fails the deploy. A later deploy can rewrite a secret file whose mode is `0400`: the staged copy is chmodded before it is replaced, then the declared mode is restored.

File rules are skipped when that job is absent from the staged tree. That covers a removed job that is no longer staged for the worker, and a stop whose rsync just deleted the tree, so `chown` does not run on paths that are already gone.

```text
files {
  certs { uid(99); gid(99); recurse(true); };
  cfg { path("haproxy.cfg"); uid(99); gid(99); mode("0640"); };
  admin_password {
    path("run/admin_password");
    secret("admin_password");
    mode("0400");
    uid(99);
    gid(99);
  };
};
```

## `secrets`

A `secrets` block fills `secrets/job/<job>` during build, before that deployment sequence's `post_build` hooks, and again on deploy prepare, before templates render. Existing values are left in place unless `sync()` or rotation applies. Request a rotation with [`kive secrets rotate`](/reference/cli/commands#kive-secrets-rotate).

```text
secrets {
  admin_password {
    generate(24);
    rotate("rotate_password");
  };
  admin_password_sha256 {
    sha256("admin_password");
  };
  fe_password {
    copy_setting("fe_job");
    sync();
  };
};
```

Each entry allows one of `generate`, `hex`, `value`, `sha256`, `sha256_once`, `bcrypt`, or `from_env`. `copy_setting` and `require` can stand alone.

| Field | Behavior |
|-------|----------|
| `generate(n)` | `n` random bytes (1–64) when the key is empty. |
| `hex(n)` | `n` random bytes as hex (1–32) when the key is empty. |
| `value("…")` | Fixed string when the key is empty. |
| `from_env("NAME")` | Environment value when the key is empty. |
| `sha256("source")` | Hex digest of `source`. Rewritten when the source changes. |
| `sha256_once("source")` | Hex digest written only when this key is empty. |
| `bcrypt("source")` | bcrypt of `source` (cost 12), written only when this key is empty. |
| `copy_setting("key")` | Copy this key from the job named by that setting. Optional second argument is the job name when the setting is blank. Fails while the upstream secret is still empty. |
| `sync()` | With `copy_setting`, always overwrite from that job. |
| `rotate("flag")` | With `generate`, `hex`, or `value`. When `flag` is `requested`, regenerate, refresh dependent `sha256` and `bcrypt` entries, and set the flag to `staged`. The value replaced by that rotation is readable as version `-1`. |
| `require()` | Fail when the key is still empty after the other steps. |
| `when { setting(…); }` | Skip the whole entry unless that job setting matches. |

`kive secrets rotate <job>` sets each distinct `rotate` flag to `requested`. A flag that is already `requested` or `staged` is left alone. The next deploy does the regeneration. An entry that also `copy_setting`s from another job skips local rotation; the upstream job owns the flag. After a successful global `post_deploy` (or immediately when the job has no `post_deploy` hook), deploy refreshes `sha256_once` for rotated sources and clears the flag. A failed `post_deploy` leaves the flag `staged`. The deploy log line is `password rotation applied for job`. Read the password from before the current rotation with `{{ getSecret "admin_password" -1 }}`. `copy_setting` plus `sync()` records that overwrite as a new version, so `-1` on the clone is the value it held before the sync.

## `constraints`

A `constraints` block is checked on deploy prepare, before templates render. A failing rule stops that job's deploy.

```text
constraints {
  setting("role", "fe", "be", "both");
  workers {
    count(1, 3, 5);
    when { contains("role", "master"); };
  };
  required {
    setting("fe_job");
    when { setting("role", "be"); };
  };
  forbid { setting("snapshot_repo_type", "s3"); };
  integer {
    setting("backup_max_count");
    min(1);
    default(14);
    when { setting("backup_repo_type", "s3"); };
  };
  match {
    setting("cluster_name");
    from_job_setting("master_job");
    default_job_name(true);
  };
  pattern {
    setting("snapshot_max_age");
    re("^[1-9]\\d*[smhdw]$");
    default("14d");
  };
};
```

| Field | Behavior |
|-------|----------|
| `setting("key", "value", …)` | The job setting must be one of the listed values. |
| `workers { count(…); }` | Allocated worker count must be one of the counts. Zero is allowed so a job can be built before it is allocated. |
| `when { setting(…); }` / `when { contains("role", "master"); }` | Limit that worker rule to a matching setting. `contains` matches one token in a comma-separated value. An empty contains value matches a blank setting. |
| `required { setting("fe_job"); }` | Fail when that setting is blank. `when { setting("role", "be"); }` or `when { nonempty("vip"); }` limits when the rule applies. |
| `forbid { setting("key", "value"); }` | Reject those values. |
| `integer` | The setting must parse as an integer `>= min`. A blank setting is allowed when `default` is set. `when` limits when the rule applies. |
| `match` | This job's setting must equal the same setting on the job named by `from_job_setting`. A blank peer job skips the rule. `default_job_name(true)` treats a blank value as that job's name. |
| `pattern` | The setting must match the RE2 pattern. A blank value is allowed when `default` is set. |

## `metrics_acl` and `host_acl`

`metrics_acl` renders `metrics-acl.env` during deploy. A job that already has that file keeps it. The rendered table is `kive_metrics_<job>`. The allow-list is `127.0.0.1`, this worker, `kive/worker` `worker_workers`, `kive/bucket` `probe_source_ips` (computed on each `kive build` on the host running kive), `vars/bucket` `metrics_acl_extra_ips` (operator-chosen extras only), and any `extra("setting")` job setting. When only `*-acl.env` files change, deploy rsyncs them and runs `make metrics-acl` without restarting the job. `port` names must be keys in `resources.ports`. A `port { name("…"); when { … }; }` is included only when that job setting matches. `setting("key", "value", …)` on the block fails the deploy when the job setting is outside that list. When every port's `when` misses, no file is written.

```text
metrics_acl {
  port("metrics_port");
  extra("metrics_extra_ips");
};
```

`host_acl <name>` renders `<name>-acl.env` for the other host lists. The rendered table is `<table>_<job>`. `omit_unless("key")` skips the file when that job setting is empty. `setting("key", "value", …)` fails the deploy when the job setting is outside that list.

```text
host_acl http {
  table("kive_http");
  port("app_port_http");
  allow("loopback", "self", "job");
  omit_unless("http_acl");
};
```

| `allow` source | Addresses |
|----------------|-----------|
| `loopback` | `127.0.0.1` |
| `self` | This worker |
| `bucket` | `kive/worker` `worker_workers` |
| `job` | `kive/job/<job>` `workers` |
| `metrics_extra` | `vars/bucket` `metrics_acl_extra_ips` and `kive/bucket` `probe_source_ips` |
| `setting:<key>` | That job setting, comma-separated |
| `cluster:<key>` | Workers of each job named by that setting. A blank setting uses this job. |
| `label:<role>:<setting>` | When this job's `role` is `<role>`, `kive/worker` `<peer>_workers`, where `<peer>` is the setting. A blank peer fails the deploy. |
| `catalog:<role>:<setting>` | Same role gate. Reads `kive/job/<peer>` `workers`. |

`install-unit` applies each rendered `*-acl.env` through the staged `metrics-acl.sh` when `METRICS_ACL_TABLE` and `METRICS_PORTS` are set. `stop` deletes those nft tables. A job that ships its own `metrics-acl.sh` keeps that script. Before a spare starts, deploy refreshes this list on nodes that still need a restart — see [cli/deploy.md](/reference/cli/deploy#applying-changes-on-workers).

## `backup`

A `backup` block stages `backup.service` and `backup.timer` from `description` and `delay`. The job must already ship `backup.sh` (or `backup.sh.tpl` / `backup.service`). A unit file the job already has is kept. `timeout` sets `TimeoutStartSec`. `on_failure(true)` adds `OnFailure` and stages `backup-failed.service`. When `backup.sh` is present, deploy also stages the backup status service and timer, the backup metrics socket and service, and `backup-metrics.sh`, unless the job already has that file. `stop` removes those units. `make backup` runs `backup.sh` when that script exists. `install-unit` skips backup install when `backup.service` and `backup.timer` are not both present.

```text
backup {
  description("Postgres pgBackRest backup");
  delay("15m");
  timeout("2h");
  on_failure(true);
  enabled_setting("backup");
  status_when {
    setting("role", "leader");
  };
};
```

| Field | Behavior |
|-------|----------|
| `description` / `delay` | Required. The timer is daily. `delay` is `RandomizedDelaySec`. `timeout` is `TimeoutStartSec`. Both are systemd durations (`15m`, `2h`). |
| `enabled_setting` | Blank or `true` keeps the job's backup scripts. `false` writes a skip script and the idle status script. Any other value fails the deploy. |
| `status_when` | Idle status and a skip script unless every listed setting matches. |
| `setting("key", "value", …)` | Fail the deploy when the job setting is outside that list. |

## `host_profile`

A `host_profile` block lists what the job requires of the worker. It does not change the host. **`kive worker setup`** and **`kive deploy`** write the profile from `kive.conf`; deploy then checks per-job requirements against that stamp. An empty block still requires `/opt/kive/host-profile` to match this kive version. `kube` `nofile`, `nproc`, `memlock`, and `thp` require that stamp even when this block is omitted.

```text
host_profile {
  overcommit(0, 1);
  sysctl("vm.swappiness", "<=", 1);
  prefer_sysctl("vm.overcommit_memory", "=", 2);
};
```

| Call | Deploy |
|------|--------|
| `overcommit` | `vm.overcommit_memory` must be one of the listed modes (`0`, `1`, `2`). A warning when `kive.conf` sets `overcommit_memory("unmanaged")`. |
| `sysctl` | Live sysctl must satisfy `>=`, `<=`, or `=`. A miss refuses the deploy. |
| `prefer_sysctl` | Same comparison. A miss is logged and the deploy continues. |

## `kube`

A `kube` block stages `job.kube.tpl`, rendered to `job.kube` for the Quadlet unit. The unit points `Yaml` at `{{ .JobPath }}/kube.yml`, or at `kube.yaml` when the job ships only a `kube.yaml` source. The `--runtime=quadlet` scaffold writes `kube.yml.tpl`. `--runtime=podman` writes the same pod spec and no `kube` block. A job that already has a `*.kube` or `*.kube.tpl` keeps that file. `shm` mounts a tmpfs at `path` before the containers start. The size in MiB is `kive/job/<job>` `memory` divided by `div`, plus `add_mb`.

```text
kube {
  description("API");
  start_sec(120);
  stop_sec(30);
  oom_score(-500);
  nofile(65536);
  nproc(4096);
  thp(true);
  auto_update(false);
  memlock(true);
  log_max("50m");
  shm {
    path("shm");
    div(2);
    add_mb(256);
  };
};
```

| Field | Unit setting |
|-------|----------------|
| `description` | Unit `Description` |
| `start_sec` / `stop_sec` | `TimeoutStartSec` / `TimeoutStopSec`. Omitted values are 180 and 40. |
| `oom_score` | `OOMScoreAdjust` when non-zero |
| `nofile` / `nproc` | `LimitNOFILE` / `LimitNPROC` when non-zero |
| `thp` | `ExecStartPre` writes `never` to transparent hugepage `enabled` and `defrag` |
| `auto_update` | `AutoUpdate=local` |
| `memlock` | `LimitMEMLOCK=infinity` |
| `log_max` | `PodmanArgs=--log-opt=max-size=` (`50m`, `1g`) |
| `shm` | `ExecStartPre` tmpfs mount and `ExecStopPost` umount |

Quadlet Makefile knobs (`REQUIRE_FILES`, `reload-cert`, `reload-signal`, `START_STAMP_*`) stay on the scaffold page: [cli/job.md](/reference/cli/job#runtime-scaffolds).

## Deploy rollout

These fields control **how** deploy applies an upgrade after files are rsynced. They do not affect **build** or placement. Full behavior: [cli/deploy.md](/reference/cli/deploy#applying-changes-on-workers).

### `restart_policy`

| Value | Meaning |
|-------|---------|
| **`always`** (default) | Run **`make restart`** on every content or version upgrade; pair with **`reload_globs`** to soft-reload when only certain paths change |
| **`reload`** | Run **`make reload`** when possible; pair with **`restart_globs`** for paths that need a full restart |
| **`never`** | Rsync and promote only; no Makefile lifecycle on upgrade |

New allocations always run **`make start`**, regardless of policy.

### Hook scripts (`_hooks/**`)

Changes under **`_hooks/`** (and any other **`_`**-prefixed job directory) do **not** trigger restart, reload, or rsync lifecycle. Hook scripts are staged on the CLI host and run on every deploy when registered (`pre_deploy`, `post_deploy`, etc.); they are not rsynced to workers. You do **not** need to list `_hooks/**` in **`reload_globs`**.

### `restart_globs`

Optional string list. Valid **only** when **`restart_policy`** is **`reload`**. Each entry is a glob relative to the job directory (`Makefile`, `bin/**`, `docker-compose.yml`, etc.).

Kive diffs per-file content hashes between the staged tree and the last promoted tree. If any **changed** path matches a glob, deploy runs **`restart`** instead of **`reload`** on that allocation.

```mermaid
flowchart TD
  UP[Upgrade on existing allocation] --> DIFF[Diff pending vs applied file digests]
  DIFF --> POL{restart_policy}
  POL -->|always| RG{All changes match reload_globs?}
  RG -->|yes| RELOAD[make reload]
  RG -->|no| RESTART[make restart]
  POL -->|reload| RG2{Any change matches restart_globs?}
  RG2 -->|yes| RESTART
  RG2 -->|no| RELOAD
  POL -->|never| SYNC[rsync + promote only]
```

Example:

```text
  restart_policy("reload");
  restart_globs("docker-compose.yml", "Dockerfile", "bin/**");

```

Requires a **`reload:`** target in the Makefile (and **`restart:`** for glob-triggered full restarts).

### `reload_globs`

Optional string list. Valid **only** when **`restart_policy`** is **`always`**. Mutually exclusive with **`restart_globs`**. Each entry is a glob relative to the job directory.

Kive diffs per-file content hashes between the staged tree and the last promoted tree. If **every changed path** matches a glob, deploy runs **`reload`** instead of **`restart`** on that allocation.

Example — restart by default, but reload when only Jenkins config under `jenkins-files/` changed:

```text
  restart_policy("always");
  reload_globs("jenkins-files/**");

```

Requires both **`reload:`** and **`restart:`** targets in the Makefile.

---

## Rollout fields (summary)

| Field / KV | Purpose | Guide |
|------------|---------|-------|
| `max_concurrent_starts` | Batch size for **first deploy** starts | [guides/rolling-deploy](/guides/rolling-deploy) |
| `max_concurrent_restarts` | Batch size for **restart** / **reload** upgrades | [guides/rolling-deploy](/guides/rolling-deploy) |
| `max_concurrent_stops` | Batch size for **stop** reconcile | [guides/rolling-deploy](/guides/rolling-deploy) |
| `restart_policy` | `always` / `reload` / `never` on updated allocations | [cli/deploy.md](/reference/cli/deploy#applying-changes-on-workers) |
| `restart_globs` | Critical paths when policy is `reload` | [cli/deploy.md](/reference/cli/deploy#applying-changes-on-workers) |
| `reload_globs` | Soft-reload paths when policy is `always` | [cli/deploy.md](/reference/cli/deploy#applying-changes-on-workers) |
| `rollout_order` KV | Worker order within batches (build-synced; override via **`PutRolloutOrder`** in `pre_deploy` or `cli`) | [kv/namespaces.md](/reference/kv/namespaces) |

---

## Related

- [deployment-sequence.md](/reference/deployment-sequence) — `deployment_priority`, demands, `deployment_seq`, and `deployment_order`
- [cli/hooks.md](/reference/cli/hooks) — hook events and patterns
- [cli/build.md](/reference/cli/build) · [cli/deploy.md](/reference/cli/deploy)
- [resources-and-placement.md](/reference/resources-and-placement)
- [guides/hooks-tutorial.md](/guides/hooks-tutorial)
