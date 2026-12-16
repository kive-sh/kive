<!--
This is free and unencumbered software released into the public domain.
Anyone is free to copy, modify, publish, use, compile, sell, or distribute
this software for any purpose. See the LICENSE file (The Unlicense).
-->

# Job field rules

Canonical schema: [manifest.md](https://kive.sh/reference/manifest.md). Use this file for the shapes that fail build when written wrong.

## Reservation vs bounds

| Layer | File | Meaning |
|-------|------|---------|
| Bounds | `workspace/jobs/<job>/job.conf` `resources.memory` / `resources.cpu` | Portable `min` / `max`. If `min` is set and `max` omitted, `max` defaults to `min`. Build fails when `min` > `max`. |
| Reservation | Active `workspace/bucket.jobs*.conf` `job <name> { memory(...); cpu(...); }` | What this bucket uses today. Must satisfy `min ≤ reservation ≤ max`. |

`jobs_profile` in `kive.conf` picks the override file (`""` → `bucket.jobs.conf`, `"prod"` → `bucket.jobs.prod.conf`). CPU MHz is scheduling metadata; Kive does not convert it to Compose or Docker limits.

Details: [resources-and-placement.md](https://kive.sh/reference/resources-and-placement.md), [configuration.md](https://kive.sh/reference/configuration.md).

## Ports

Each key must be prefixed with `<job>_` (`database` → `database_port`, `echo_server` → `echo_server_http`).

| Form | Meaning |
|------|---------|
| `portname { }` | Assign from `kive.conf` `port_range`. `protocol` defaults to `tcp`, `exposure` to `cluster`. |
| `portname { port(5432); }` | Fixed number; same defaults. |
| named args | `protocol("http" \| "https" \| "tcp" \| "udp")`, `exposure("cluster" \| "public")`, optional `port(...)`. |

`cluster` is bidirectional among workers; `public` is inbound from outside. These values are catalog metadata. Host firewalling uses per-job `metrics_acl` and `host_acl` (nftables).

Details: [manifest.md](https://kive.sh/reference/manifest.md).

## Health probes

Optional `health_check` block. Liveness runs first; readiness runs only if liveness passes or is absent.

| Field | Rule |
|-------|------|
| `liveness` / `readiness` | Nested `tcp` / `http` / `ssh`; optional per-kind `wait`. |
| `port` | Required for `tcp` / `http`. Must name a key in `resources.ports`. |
| `path` | HTTP path (default `/`; must start with `/`). |
| `expect_status` | HTTP status (default `200`). |
| `scheme` | HTTP default `http`; TCP omit or `tls`/`https`. |
| `send` / `expect` / `expect_re` | TCP only: write payload; substring / regexp match on the reply. |
| `client_cert` | TCP + `scheme("tls")`: job cert name for mTLS. |
| `command` | Required for `ssh` — remote shell over SSH. |
| `timeout_seconds` | Per-probe timeout (optional; shared across kinds). |
| `wait.attempts` / `wait.interval_seconds` | Default retry budget. Kind-local `wait` overrides. Omitted outer `wait` defaults to 60 attempts at 2s. |

Details: [health-check.md](https://kive.sh/reference/cli/health-check.md).

## Certs

Generated leaves are **not** checked into the job tree. Declare them in `job.conf`; build writes PEMs to KV and deploy stages `certs/` on the worker.

| Field | Default | Rule |
|-------|---------|------|
| `external` | `false` | `true` → BYO `workspace/jobs/<job>/certs/<name>.{crt,key}`. Cannot combine with `pkcs8`, `one`, or `subject`. |
| `subject.common_name` | required for generated | X.509 CN. Other `subject.*` fields are optional. |
| `pkcs8` | `false` | `true` → PKCS#8 `PRIVATE KEY`; `false` → PKCS#1 `RSA PRIVATE KEY`. |
| `one` | `false` | `true` → one shared pair on every allocation (SANs include all allocated IPs). `false` → per-worker cert (SANs: `127.0.0.1` + that worker IP). |

Details: [certs.md](https://kive.sh/reference/certs.md).

## Files

Deploy applies `files` after rsync. Each rule needs `uid`, `gid`, `mode`, or `selinux`. `recurse(true)` creates the directory and runs `chown -R`. `mode` applies only to that path. `optional(true)` skips a missing path. `selinux("container_file_t")` labels the path (`chcon -R` when the rule recurses) when SELinux is present. `read(uid)` and `exec(uid)` fail the deploy when that uid cannot read or execute the path. A relative path is under the job directory. A path that starts with `/` is used on the worker as written and cannot contain `..`.

```text
files {
  certs { uid(99); gid(99); recurse(true); };
  cfg { path("haproxy.cfg"); uid(99); gid(99); mode("0640"); };
  worker_key { path("/var/kive/git/assets/worker.key"); uid(1000); gid(1000); mode("0400"); optional(true); };
};
```

## Restart globs

These fields control **upgrades** after rsync. New allocations always `make start`.

| `restart_policy` | Globs | Upgrade action |
|------------------|-------|----------------|
| `always` (default) | optional `reload_globs` | `make restart`, or `make reload` when **every** changed path matches `reload_globs`. |
| `reload` | optional `restart_globs` | `make reload`, or `make restart` when **any** changed path matches `restart_globs`. |
| `never` | none | Rsync and promote only. |

`restart_globs` is valid only with `reload`. `reload_globs` is valid only with `always`. The two glob lists are mutually exclusive. Changes under `_`-prefixed directories (including `_hooks/`) do not trigger restart, reload, or rsync.

Details: [deploy.md](https://kive.sh/reference/cli/deploy.md).

## Hooks

Modules run on the **CLI host**. Name must start with `hook_`. The implementation is `_hooks/<name>/hook.wasm`, with source in that directory, or one shared `_hooks/hook.wasm` that dispatches on `HOOK`. A per-hook module wins over the shared one. A flat `_hooks/<name>.wasm` is not a hook.

Allowed `executed_on` values: `post_build`, `pre_deploy`, `post_deploy`, `job_control`, `liveness`, `readiness`, `cli`, `after_allocation_started`, `after_allocation_stopped`, `after_allocation_restarted`.

Optional `demands { job("upstream"); ... }` orders deploy. `demands.hook` requires `demands.job`. `schedule` requires `cli` in `executed_on`.

Details: [hooks.md](https://kive.sh/reference/cli/hooks.md), [deployment-sequence.md](https://kive.sh/reference/deployment-sequence.md).

## Templates and vars

One source form per output path. `.bt.tpl` is invalid; use `.tpl.bt` when both are needed. Manifest supports `job.conf` or `job.conf.bt` only (no `.tpl`).

| Form | When processed |
|------|----------------|
| plain | copied as-is |
| `.bt` | materialize: `[[job_name]]`, `[[bucket_id]]`, `[[job_id]]`, `[[kive_git_hash]]` |
| `.tpl` | deploy: Go `text/template` |
| `.tpl.bt` | materialize then deploy render |

`vars.conf` is flat `name(value);` calls. Build merges it into `vars/bucket/job/<job>`; the active `bucket.jobs*.conf` job block wins on conflict. Never put secrets in `vars.conf`.

Details: [templates.md](https://kive.sh/reference/templates.md), [namespaces.md](https://kive.sh/reference/kv/namespaces.md).

## Prometheus

Host-local `_prometheus/` (not rsynced). Scrape targets use the port key:

```yaml
- targets:
    - kive:port/node_exporter_metrics_port
```

Details: [prometheus.md](https://kive.sh/guides/prometheus.md).
