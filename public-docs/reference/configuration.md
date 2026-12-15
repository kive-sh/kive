---
title: Configuration reference
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


Kive reads configuration from the **bucket root** and **`workspace/`**.

Operator settings use a **block dialect** (syslog-ng-style) with `#` or `//` line comments. The shared parser lives in package `conf`. Edit these files, then run **`kive build`** (and usually **`kive deploy`**) for changes to take effect.

### Block vs call

Every statement is either a **call** or a **block**:

| Kind | Shape | Examples |
|------|--------|----------|
| **Section** (multi-field container, no id) | `name { … }` | `ssh`, `health`, `resources`, `health_check`, `liveness`, `readiness`, `certs`, `demands`, `wait`, `memory`, `ports` |
| **Named instance** | `name <id> { … }` or `name { … }` when identity is implicit | `job api`, `hook hook_ready`, `worker`, port entry `api_http_port { … }` |
| **Setting** | `name(value[, …])` only | `port(22)`, `timeout_seconds(5)`, `path("/")`, `selectors("a","b")`, `port_range(30000, 39999)` |

A trailing `;` after either form is optional (examples keep it). Newlines are style only — statements are separated by the end of `(…)` or `{…}`.

**No nested-call trees.** Multi-field objects are blocks whose bodies are setting calls or nested blocks. Blocks nest only as statements inside other blocks.

**Flat files (call-only by design):** `bucket.conf`, `vars.conf`, `kive.server.conf`.

```text
# setting — leaf values
port_range(30000, 39999);
timeout_seconds(5);

# section — multi-field container
ssh {
  user("agent");
  port(22);
};
resources {
  memory { min("256 mb"); max("1 gb"); };
};

# named instance
hook hook_ready {
  executed_on("cli");
};
job api {
  memory("512 mb");
};
```

Each file’s schema still decides which names are legal; the dialect only defines the two statement shapes. There is **no dual / legacy shape** (no flat `ssh_user(...)` in `kive.conf`, no `resources(...)` call trees in `job.conf`, no bare settings outside a required root section).

**Parse errors** include path, 1-based line/column, a source snippet, and often a hint:

```text
workspace/jobs/api/job.conf:12:5: unexpected call "resources"
hint: use resources { ... };
```

`kive server` also reads **`kive.server.conf`** at the server root (see below).

**Bucket discovery:** if the shell environment variable **`BUCKET_ROOT`** is set, kive uses that absolute path as the bucket. Otherwise it walks from the current working directory upward until it finds **`kive.conf`** or **`data/kive.db`**. Hook scripts also receive a **`BUCKET_ROOT`** environment variable set to the resolved bucket path — that is independent of whether you exported `BUCKET_ROOT` in your shell.

Related: [build.md](/reference/cli/build) · [Project files (tutorial)](/start/04-project-files) · [commands.md](/reference/cli/commands#kive-init) · [server.md](/reference/cli/server)

---

## Prerequisites (CLI host and workers)

| Where | Required tools |
|-------|----------------|
| **CLI host** | `kive` (built with `CGO_ENABLED=1`), `bash`, `ssh`, `ssh-keyscan`, `rsync`, `python3`. Hooks are wasip1 modules and need no interpreter. `python3` runs deploy `runner.py`. |
| **Workers** | `python3`, `make`, `rsync`, `bash`, `timeout`; `sudo` when `ssh.use_sudo(true)` |

SSH: private key in **`secrets/<ssh.key>`** (filename only; mode **`0600`**) authorized for **`ssh.user`** on every worker. The client uses publickey-only auth and modern OpenSSH algorithms. Pin each worker host key with **`kive worker trust`** (stores **`data/.ssh/known_hosts`**). See [Prepare a worker](/guides/prepare-worker), [First deploy (tutorial)](/start/02-first-deploy), and [worker.md](/reference/cli/worker#kive-worker-trust).

**SSH MITM protection:** kive verifies worker identity against **`data/.ssh/known_hosts`**. Run **`kive worker trust`** from a trusted network when adding hosts. After a worker reinstall, re-trust with **`kive worker trust -w <ip> --force`** only after verifying the new key out-of-band. **`data/`** is in the default **`.gitignore`**, so **`known_hosts`** stays bucket-local; do not commit it unless your team intentionally shares pins.

---

## `kive.server.conf` (server root)

Durable, non-secret settings for **`kive server`**. Path: **`<server-root>/kive.server.conf`**. Missing file = built-in defaults. The server does not create this file automatically.

```text
addr("127.0.0.1:9090");
# tls_cert("/etc/kive/cert.pem");
# tls_key("/etc/kive/key.pem");
# max_concurrent_ops(2);
# webhook_file("/etc/kive/failure-webhook.url");
# clickhouse_dsn_file("/etc/kive/clickhouse.dsn");
# mcp_actions(false);
```

| Field | Default | Purpose |
|-------|---------|---------|
| `addr` | `127.0.0.1:9090` | Listen address. Non-loopback requires TLS. |
| `tls_cert` / `tls_key` | _(empty)_ | PEM paths for HTTPS (required together; required off-loopback). |
| `max_concurrent_ops` | `2` | Max active async bucket operations server-wide. Default **2** when unset. Explicit `0` = unlimited. At capacity, new starts return **503**; the promotion scheduler skips and retries next tick. |
| `webhook_file` | _(empty)_ | Path to a `0600` block-conf file of server-wide run webhook entries (same format as `webhook.conf`). |
| `clickhouse_dsn_file` | _(empty)_ | Path to a `0600` file whose contents are the ClickHouse HTTP DSN for the Logs UI. |
| `mcp_actions` | `false` | Register MCP action tools (`build`, `deploy`, `health_check`, `promote`, `cancel_run`, `run_command`, `hooks`, worker facts, uptime, sysstat, `job_status`, `job_start`, `job_stop`, `job_restart`, `gc`, `source_rollback`, `delete_promotion_marker`) at `/mcp`. Read tools stay available when this is false. |

**Not in this file:** bearer token (`--token` / `KIVE_SERVE_TOKEN`), webhook URL itself (`KIVE_SERVE_WEBHOOK_URL`), ClickHouse DSN itself (`KIVE_CLICKHOUSE_DSN` / `--clickhouse-dsn`), server root (`--root` / `KIVE_SERVE_ROOT` locate the conf), and probe source IPs for `metrics_acl` (`KIVE_PROBE_SOURCE_IPS` / `--probe-source-ip`).

**Precedence:** built-in default → `kive.server.conf` → env (e.g. `KIVE_SERVE_WEBHOOK_FILE`, `KIVE_SERVE_WEBHOOK_URL`, `KIVE_CLICKHOUSE_DSN_FILE`, `KIVE_CLICKHOUSE_DSN`, `KIVE_MCP_ACTIONS`, `KIVE_PROBE_SOURCE_IPS`) → explicit CLI flag.

### Probe source IPs (`KIVE_PROBE_SOURCE_IPS`)

Health checks and Observe reach worker ports protected by `metrics_acl`. On each `kive build`, kive writes `kive/bucket` `probe_source_ips` with the IPv4 addresses this host would use to reach workers (route-local source per worker). Deploy merges that key into `METRICS_ALLOW_IPS`.

| Value | Meaning |
|-------|---------|
| _(unset)_ | Auto-detect from worker routes on each build |
| comma-separated IPv4 | Fixed allow-list (use behind NAT, multi-homed hosts, or when several operators run `kive build` from different laptops) |
| `off` | Do not add computed probe sources (operator extras via `metrics_acl_extra_ips` still apply) |

`kive server --probe-source-ip` sets `KIVE_PROBE_SOURCE_IPS` before worker children start so server-triggered builds use the same override. After a source IP change, run **`kive build`** then **`kive deploy`** (only `*-acl.env` changes apply nft rules without a job restart).

See [server.md](/reference/cli/server).

---

## `promotion.conf`, `webhook.conf`, `observe.conf`, and `push.conf` (bucket root)

Optional **block conf** files at the Git bucket root. `promotion.conf`, `webhook.conf`, and `observe.conf` install with **`kive push`** (omit a file to leave the server copy unchanged). `push.conf` is **local-only** (CLI reads it for the target server URL and bucket id; it is not uploaded). Settings UI is read-only for promotion/webhook. Not used on a CLI-host-only bucket for promotion/webhook. `promotion` / `observe` / `push` each require exactly one root section block; `webhook.conf` allows one or more `webhook { }` blocks.

### `promotion.conf`

How-to: [Bucket promotion](/guides/bucket-promotion/). Reference: [server — Bucket layer promotion](/reference/cli/server/#bucket-layer-promotion).

```text
# Allow (default): after soak, auto-promote only inside windows. Force skips windows.
promotion {
  enabled(true);
  source_bucket_id("k7m2p9");
  soak(24);
  soak_unit("hours");
  selection("latest");
  schedule {
    timezone("America/New_York");
    window {
      recurrence("weekly");
      days("sat", "sun");
      start("00:00");
      end("23:59");
    };
  };
};
```

```text
# Layered: allow weekends + freeze Saturdays (soak → allow → freeze).
promotion {
  enabled(true);
  source_bucket_id("k7m2p9");
  soak(24);
  soak_unit("hours");
  selection("latest");
  schedule {
    timezone("America/New_York");
    window {
      recurrence("weekly");
      days("sat", "sun");
      start("00:00");
      end("23:59");
    };
  };
  freeze {
    enabled(true);
    reason("Saturday change freeze");
    schedule {
      timezone("America/New_York");
      window {
        recurrence("weekly");
        days("sat");
        start("00:00");
        end("23:59");
      };
    };
  };
};
```

| Setting | Purpose |
|---------|---------|
| `enabled` | Scheduler considers this bucket |
| `source_bucket_id` | Upstream server bucket id (6-char `[0-9a-z]`) |
| `soak` / `soak_unit` | Bake time (`minutes`, `hours`, or `days`) — always first |
| `selection` | `latest` or `fifo` |
| `step_delay` / `step_delay_unit` | Optional FIFO cooldown after each local promote ends (`minutes`, `hours`, or `days`; omit/`0` = none) |
| `schedule` | Optional allow windows (`timezone` + `window { … }`; omit `timezone` to inherit from `kive.conf`) |
| `freeze` | Optional layered freeze: `enabled`, `reason`, nested `schedule { timezone; window… }` (omit windows = always on; omit `timezone` to inherit from `kive.conf`) |

### `webhook.conf`

How-to: [Run webhooks](/guides/failure-webhooks/). Server-wide default: `KIVE_SERVE_WEBHOOK_URL` or `webhook_file` above.

```text
# webhook.conf — bucket root (push-only); one or more blocks
webhook {
  url("https://hooks.example/pagerduty");
  timeout("10s");
  retry(3);
};
webhook {
  url("https://hooks.example/slack");
  events("run.started", "run.succeeded", "run.failed");
};
```

| Setting | Default | Notes |
|---------|---------|-------|
| `url("…")` | required | Empty only as the sole block (disable) |
| `timeout("5s")` | `5s` | Go duration; max `60s` |
| `retry(n)` | `0` | Extra attempts; max `10`; 1s delay between attempts |
| `events("…", …)` | `run.failed` | `run.started`, `run.succeeded`, `run.failed`, `alert.firing`, and/or `alert.resolved` |

Empty `url` disables notifications for that bucket (server default ignored):

```text
# webhook.conf
webhook {
  url("");
};
```

Resolution on a watched run: bucket `webhook.conf` (if present) → server-wide default → no-op. Matching entries are POSTed in parallel. The HTTP POST body to the receiver is JSON; the conf file itself is not JSON.

### `observe.conf`

ClickHouse HTTP DSN for the server **Logs** UI and optional Prometheus base URL for the **Alerts** UI. Prefer a **read-only** ClickHouse user. Server-wide ClickHouse fallback: `KIVE_CLICKHOUSE_DSN` / `--clickhouse-dsn` or `clickhouse_dsn_file` above. When `prometheus.url` is omitted, Alerts use the allocated Prometheus job URL when available. The Observe, Alerts, and Health product surfaces (Dashboards, Logs, Alerts, Health) are gated by **`features.observe`** in **`kive.conf`** (default **off**; set `observe(true)` to show those tabs/nav). When the flag is off, observe and health APIs return **404**.

When `observe.conf` is **absent** on server start, after a successful deploy, after a push that omits the file, or on the next Observe API request (Alerts, Dashboards, Logs) if it is still missing, the server auto-writes one if `features.observe` is enabled and `kive/bucket` `active_jobs` lists `kive_prometheus` and/or the ClickHouse store job with resolvable URLs. Each side is optional: prometheus-only writes `prometheus.url`; ClickHouse-only writes `clickhouse.dsn`; both write both blocks. Prometheus uses the allocated job URL plus optional `secrets/job/kive_prometheus` admin credentials. ClickHouse uses the dedicated **`kive_clickhouse`** job (`kive_clickhouse_port_https` + `secrets/job/kive_clickhouse/clickhouse_password`). `kive_node_agent` pushes logs directly to that store. DSN format is `https://default:…@worker:port`. When the file already exists with `prometheus.url` but no `clickhouse` block, a resolved ClickHouse DSN is merged in on the next auto-write trigger. An existing `clickhouse.dsn` (including explicit empty `dsn("")`) is never overwritten. A listed job whose URL cannot be resolved is omitted; if nothing resolves, the server logs and does nothing.

```text
# observe.conf — bucket root (push-only; may also be auto-created)
observe {
  clickhouse {
    dsn("http://ro_user:pass@clickhouse.example:8123");
  };
  prometheus {
    url("https://prometheus:secret@10.0.0.9:9090");
    tls_skip_verify(false);
  };
};
```

Empty `clickhouse.dsn` disables ClickHouse for that bucket (server default ignored). Empty `prometheus.url` disables live Alerts (no allocation fallback). `prometheus.tls_skip_verify(true)` skips TLS certificate verification for live Alerts (temporary; prefer a trusted bucket CA + IP SANs):

```text
# observe.conf
observe {
  clickhouse {
    dsn("");
  };
  prometheus {
    url("");
  };
};
```

Resolution for Logs queries: bucket `observe.conf` `clickhouse.dsn` (if set) → server-wide default → not configured. HTTPS ClickHouse DSNs trust the bucket CA (`secrets/ca-trust.crt`, then `secrets/ca.crt`) the same way Alerts trusts it for Prometheus. When the DSN targets a deployed **`kive_clickhouse`** worker (`https://<worker>:<kive_clickhouse_port_https>`), the server also presents that worker's `certs/server.crt` and `certs/server.key` from KV (required when ClickHouse uses `verificationMode=strict`). Other HTTPS DSNs use the CA only. Omit the file from a push to leave the server copy unchanged.

### `push.conf`

Local CLI only — target server URL and bucket for `kive push` / `push revisions` / `push rollback`. There is no server URL argument or `--bucket` flag.

```text
# push.conf — bucket root (not uploaded)
push {
  server("https://kive.example");
  bucket_id("k7m2p9");
};
```

| Setting | Purpose |
|---------|---------|
| `server` | Absolute `http(s)` server base URL (required when the file exists) |
| `bucket_id` | Existing server bucket id (6-char `[0-9a-z]`; required when the file exists) |

When `push.conf` is present, **`kive init`** on a new bucket uses `bucket_id` for `data/kive.db`, and **`kive build`** fails if the catalog id differs. Prefer adding `push.conf` before the first init so `kive info` matches the server target. To realign after a mismatch, either edit `push.conf` to match the catalog or remove **`data/`** (catalog and SSH host pins — **`secrets/`** and **`logs/`** stay), then `kive init`, `kive worker trust`, and `kive build`. See [CLI and server workflows](/guides/cli-and-server-workflows/).

---

## `kive.conf` (bucket root)

SSH, deploy, health, logging, certificate renewal, and port range settings. Created on first **`kive init`**; not overwritten on later inits. Settings are grouped into named section blocks; ungrouped top-level settings are leaf calls only (`port_range`, `certs_ttl`, `certs_renewal_buffer`, `jobs_profile`, `timezone`).

```text
timezone("UTC")
ssh {
  use_sudo(false)
  user("agent")
  key("worker.key")
  port(22)
  # strict_host_key_checking("yes");
}

# Cap parallel SSH/rsync during fleet-wide deploy sync (job trees via syncWorkers
# and final metadata sync). Separate from per-job max_concurrent_restarts/starts/stops.
# deploy {
#   max_concurrent_syncs(16);
#   schedule {
#     window {
#       recurrence("weekly");
#       days("mon", "tue", "wed", "thu", "fri");
#       start("02:00");
#       end("04:00");
#     };
#   };
# };

# Vendor-side signing CA basename under secrets/ (no extension):
# job_signer {
#   ca("database-vendor");
#   ca_trust("database-vendor", "another-vendor");
# };

# Optional product surfaces:
# features {
#   promotion(true);   # default off
#   observe(true);     # default off; set true to show Dashboards, Logs, Alerts
# };

# Inclusive pool for kive-assigned (portname()) job ports:
port_range(30000, 39999)
certs_ttl(60)
certs_renewal_buffer(10)
# jobs_profile("prod");

# health {
#   wait_seconds(180);
# };

log_config {
  # format("kv");
  # run_retention_count(100);
  # run_retention_days(30);
}
```

| Block / field | Default | Purpose |
|---------------|---------|---------|
| `ssh.user` | `agent` | Remote user for deploy, job control, and `run_command` |
| `ssh.key` | `worker.key` | Private key **filename** under **`secrets/`** (must be mode `0600`) |
| `ssh.port` | `22` | SSH port for worker connections and worker health checks |
| `ssh.use_sudo` | `false` | `true` selects rootful Podman and prefixes remote rsync with `sudo`; omitted uses the same default. After a successful deploy (**generation** &gt; 0), **`kive build`** rejects a change to this value (stored in **`kive/bucket`** `use_sudo`). While generation is **0**, builds may still change it. Rootful and rootless Podman cannot share one bucket. |
| `ssh.strict_host_key_checking` | `"yes"` | OpenSSH host key policy: **`yes`** (verify pinned keys), **`accept-new`**, or **`no`**. Use **`yes`** with **`kive worker trust`**. Setting **`no`** disables MITM protection; kive prints a loud warning when this value is loaded. |
| `health.wait_seconds` | `180` | When waiting (`--wait` / deploy gates), fallback retry budget (one attempt per second) for jobs with health hooks but no manifest `health_check.wait`. `0` = single attempt. Does not retry the catalog worker SSH dial. Manifest probes that omit outer `wait` use **60** attempts at **2s**. Kind-local `wait` still wins. See [health-check.md](/reference/cli/health-check). |
| `health.poll_interval_seconds` | `60` | When `kive server` is running, minimum seconds between scheduled **background samples** that feed the Health tab strips. Omitted uses the default **60**; set an explicit **`0`** to disable (Today / 7d / 30d stay dim until you **Run now**). Server enforces a floor of 60s. Samples do not block deploy. See [health-check.md](/reference/cli/health-check). |
| `deploy.max_concurrent_syncs` | `16` | Max parallel SSH/rsync workers during fleet-wide deploy sync (`syncWorkers` job trees and final metadata sync). Must be `>= 1`. Also hard-caps per-job start/stop/upgrade batch parallelism when `max_concurrent_starts` / `stops` are `0` (all) or set higher than this ceiling. |
| `deploy.schedule` | omitted | Optional automatic **build then deploy** while `kive server` is running. Same window dialect as promotion (`window { … }` repeated; any match is open). Omit `timezone` inside `schedule` to inherit `timezone()`. Each separate opening fires once: a gap between windows starts a new opening, and windows that stay continuously open count as one. If the bucket is busy or the server is at run capacity, the opening is retried on a later tick. A build or deploy that starts and then fails waits for the next opening. Manual Build, Deploy, and `kive push --server-deploy` stay immediate. |
| `log_config.format` | `kv` | Bucket log encoding: **`kv`**, **`json`**, or **`jsonl`** (JSON lines) |
| `log_config.run_retention_count` | `100` | Max **`logs/runs/<run_id>/`** directories to keep (newest by mtime). `0` = no count limit. |
| `log_config.run_retention_days` | `30` | Delete **`logs/runs/<run_id>/`** directories older than N days (by mtime). `0` = no age limit. Set **both** to `0` to disable run-log cleanup. |
| `job_signer.ca` | _(empty)_ | Vendor-side basename for `secrets/<name>.crt` and `<name>.key`, used by `kive job sign` and `generate-ca-cert`. |
| `job_signer.ca_trust` | `[]` | Operator-side list of trusted public signing CA basenames under `secrets/`. Multiple vendors are supported. |
| `port_range` | `30000,39999` | Inclusive `port_range(min,max)` pool for kive-assigned (`portname()`) job ports only; fixed manifest ports are not limited to this range. Set only in **`kive.conf`**. |
| `certs_ttl` | `60` | Days until generated **leaf** certificates expire (`0` treated as `60`). Set only in **`kive.conf`**. |
| `certs_renewal_buffer` | `10` | **Leaf:** regenerate when within this many days of `NotAfter` (`0` = only after expiry). **CA:** same window for **`expiring`** status in **`kive cat certs`** and stderr **warning** on **`kive build`** — CA is never auto-renewed; an **expired** CA **fails** build. |
| `jobs_profile` | `""` (omitted when empty) | Basename token for **`bucket.jobs.<profile>.conf`** (empty → **`bucket.jobs.conf`**); must match `[A-Za-z0-9][A-Za-z0-9._-]*`. Set only in **`kive.conf`**. |
| `timezone` | `UTC` | Bucket default IANA timezone for promotion, hook, and deploy schedules. Schedule-local `timezone(...)` overrides when set. |
| `features.promotion` | `false` (block omitted) | When **`true`**, enables the Promotion UI, promotion/marker APIs, and auto-promote scheduler. Requires **`promotion.conf`** for soak/source/schedule. See [Bucket promotion](/guides/bucket-promotion/). |
| `features.observe` | `false` (block omitted or unset) | When **`true`**, shows Logs, Dashboards, Alerts, and Health, serves observe and health APIs, runs scheduled health polls, and auto-provisions `observe.conf`. Default **off**. |

**`kv_retain_days`** lives in **`workspace/bucket.conf`**. Certs, jobs profile, and the port pool are configured in **`kive.conf`**. Full TLS guide: [certs.md](/reference/certs).

**Removed:** `iptables(...)` is no longer a setting. Delete the line from **`kive.conf`** and **`workspace/bucket.conf`**. Host firewalling uses per-job **`metrics_acl`** and **`host_acl`** (nftables). Workers that already applied rules keep the `KIVE_<id>` chain until you remove it: `iptables -D INPUT -j KIVE_<id>; iptables -F KIVE_<id>; iptables -X KIVE_<id>`.

Path on disk: **`<bucket>/kive.conf`** (written mode **`0600`**). Worker key path used at runtime: **`secrets/<ssh.key>`** (basename only; path traversal rejected).

### Bucket directory permissions

Treat the bucket as sensitive operator state:

| Path | Expectation |
|------|-------------|
| Bucket root | Readable only by the operator user/group that runs `kive` |
| `kive.conf` | Mode **`0600`** (kive writes this mode on create/PATCH) |
| `secrets/` | Directory not world-readable; key files (`worker.key`, `kv.key`, `ca.key`) mode **`0600`** |
| `data/kive.db` | Catalog may contain encrypted secret ciphertext; restrict like other secrets |

Do not share a bucket directory with untrusted local users.

### Job signing purpose and trust

Job signing records which trusted vendor supplied a job and detects changes to its source files before Kive catalogs them. The bucket operator is trusted and already controls the files, trust configuration, secrets, build flags, and Kive binary. Signing is therefore a provenance reminder and change detector, not a mechanism for restricting that operator.

Vendor setup:

```text
job_signer {
  ca("database-vendor");
};
```

```bash
kive job sign generate-ca-cert
kive job sign database_job
```

The first command creates a 10-year RSA signing CA at `secrets/database-vendor.crt` and `secrets/database-vendor.key`. Back up the `0600` private key securely and distribute only the public `.crt`. Signing writes `workspace/jobs/database_job/.kive-job.crt`; its validity ends with the signing CA, so rotate the CA and re-sign jobs before expiry.

The operator copies the vendor public certificate to `secrets/` and configures one or more trusted vendors:

```text
job_signer {
  ca_trust("database-vendor", "analytics-vendor");
};
```

Job signing is informational and never blocks `kive build`. Unsigned jobs are recorded as `unsigned`; malformed, untrusted, expired, or content-mismatched signatures are recorded as `invalid`. Re-sign a changed job to restore validated vendor provenance.

The signature covers sorted relative paths and exact bytes for all deployable regular source files, excluding `.kive-job.crt` and the dependency/cache trees Kive already skips. Symlinks and special files are rejected. It protects the exact source snapshot stored in `job_files`; Kive’s later trusted `.bt`/`.tpl` rendering and runtime-created state are outside the signature.

`kive cat jobs` and **Workspace → Jobs** show `signed`, `unsigned`, or `invalid` for the last successful build. Structured build logs record every job, its status, and its validated vendor when available. A compromised signing key, modified trust store, or modified Kive binary is outside this feature’s security boundary.

---

## `workspace/bucket.conf`

Bucket-wide free-form settings and **`kv_retain_days`** (block `.conf`). Created on **`kive init`** with defaults:

```text
kv_retain_days(7);
my_setting("value");
```

| Key | Default | Purpose |
|-----|---------|---------|
| `kv_retain_days` | `7` | Days to retain deleted/stale **`key_value`** history before purge on **`kive build`** and **`kive gc`**. `0` = purge eligible rows immediately. Override for a single GC run with **`kive gc --retain-days N`**. |
| Other keys | — | Copied to KV namespace **`vars/bucket`** at build. Operational key `kv_retain_days` is **not** synced to KV. Build also injects the resolved **`port_range`** from **`kive.conf`** into **`vars/bucket`**. |

**Value types:** free-form vars are **quoted strings**. `kv_retain_days` is an integer.

Certs, jobs profile, and the port pool live in **`kive.conf`** (see above). Those keys in **`bucket.conf`** are an error. Job manifests declare ports as **`{}`** (assign from pool) or a **fixed integer** (any port number). See [build.md](/reference/cli/build#workspace-bucket-conf).

---

## Job memory and CPU: manifest bounds vs bucket overrides

Memory and CPU are configured in **two places**; **`jobs_profile`** in **`kive.conf`** picks which override file applies to the current environment.

The MHz `cpu` fields are only for Kive bounds and aggregate worker-capacity validation. They do not configure a Docker runtime limit.

| Layer | File | Role |
|-------|------|------|
| **Bounds** | `workspace/jobs/<job>/job.conf` → `resources.memory` / `resources.cpu` | **Min** and **max** the job is allowed to use (checked into git with the job) |
| **Reservation** | `workspace/bucket.jobs.conf` or `workspace/bucket.jobs.<selector>.conf` | **Actual** memory/CPU for this bucket/environment — must be **within** manifest min/max |
| **Environment pick** | `kive.conf` → `jobs_profile` | Chooses which `bucket.jobs*.conf` file build reads |

Example manifest bounds:

```text
resources {
  memory { min("256 mb"); max("2 gb"); };
  cpu { min("500 mhz"); max("2000 mhz"); };
};
```

Example reservation for job `api` in the current environment:

```text
job api {
    memory("512 mb");
    cpu("1500 mhz");
};
```

Build stores the reservation as **`current_memory_mb`** / **`current_cpu_mhz`** and validates:

```text
manifest min ≤ bucket.jobs value ≤ manifest max
```

Worker capacity in **`workers.conf`** must cover the sum of reservations on each host.

---

## `workspace/bucket.jobs.conf`

Created empty by **`kive init`**. Per-job `job <name> { ... }` blocks. **`memory`** and **`cpu`** set validation reservations. Other keys are copied to KV only.

**Values:** All keys use **quoted string** values (same rule as **`bucket.conf`**).

```text
job api {
    memory("512 mb");
    cpu("1500 mhz");
    role("leader");
    my_setting("staging-only");
};
```

**`role`** selects which **`min_allocations_count`** role rule in `job.conf` applies on deploy. It is copied to KV with the other keys.

### Jobs profile (`jobs_profile`)

Set **`jobs_profile`** in **`kive.conf`** to switch environments without editing job manifests. Build loads **one** override file:

| `jobs_profile` in `kive.conf` | Override file read |
|--------------------------------|--------------------|
| `""` (default) | `workspace/bucket.jobs.conf` |
| `"prod"` | `workspace/bucket.jobs.prod.conf` |
| `"staging"` | `workspace/bucket.jobs.staging.conf` |

Pattern: **`bucket.jobs.<profile>.conf`** where `<profile>` is a **basename token** matching `[A-Za-z0-9][A-Za-z0-9._-]*` (not a path). Values with `/`, `\`, `..`, or other separators are rejected.

Conf files are size-capped by the parser (1 MiB source, nesting/statement limits) so hostile workspace content cannot turn parsing into a DoS.

Example layout:

```text
workspace/
├── bucket.conf                # kv_retain_days, free-form vars, …
├── bucket.jobs.conf           # default / dev reservations
├── bucket.jobs.staging.conf   # used when jobs_profile = "staging"
└── bucket.jobs.prod.conf      # used when jobs_profile = "prod"
```

Change **`jobs_profile`**, then **`kive build`**. Manifest min/max stay the same; only the active reservation file changes.

Overrides are written to **`vars/bucket/job/<job>`** at build. Only **`memory`** and **`cpu`** affect reservations and worker capacity validation. **`role`** is read on deploy when the manifest uses a **`min_allocations_count`** role block.

Full guide (validation, placement labels, examples): [resources-and-placement.md](/reference/resources-and-placement).

---

## `workspace/jobs/<job>/vars.conf` (optional)

Per-job application config checked in with the job. At **`kive build`**, keys are synced into KV namespace **`vars/bucket/job/<job>`** (merged with the active `bucket.jobs*.conf` block for that job).

**Path:** `workspace/jobs/<job>/vars.conf` — missing file is fine (no job-local vars).

### Format

Flat **setting calls** only — no blocks, no nested calls. Each statement is `name(value);`. Values are usually **quoted strings**; bare numbers and booleans are accepted and stored as their string form (`42`, `true` / `false`).

```text
# workspace/jobs/api/vars.conf
cluster_name("prod-east");
feature_flags("tls,v2");
replicas_hint("3");
log_level("info");
```

Invalid shapes (blocks, multi-arg calls, nested calls) fail parse with **`invalid vars.conf`**.

### Merge with `bucket.jobs*.conf`

Build merges two sources into the same namespace:

| Source | Role |
|--------|------|
| `workspace/jobs/<job>/vars.conf` | Defaults / app config shipped with the job |
| Active `bucket.jobs*.conf` → `job <name> { ... }` | Bucket/environment overrides |

**`bucket.jobs*.conf` wins** on key conflict. Rebuild **replaces** the namespace from the merged result: keys removed from both sources are deleted from KV. Hook-written keys in **`vars/job/<job>`** are untouched.

```text
# vars.conf
log_level("info");
region("us-east");

# bucket.jobs.prod.conf
job api {
  memory("512 mb");
  cpu("1500 mhz");
  log_level("warn");   # overrides vars.conf
};
```

After build for job `api`:

| Key | Value | Notes |
|-----|-------|-------|
| `log_level` | `warn` | From `bucket.jobs` |
| `region` | `us-east` | From `vars.conf` |
| `memory` / `cpu` | … | Also drive **`kive/job/api`** reservations |

`memory` / `cpu` in `bucket.jobs*.conf` are special (reservations). Other keys — from either file — are KV-only.

### When to use which

| I want… | Put it in… |
|---------|------------|
| Stable app config in git with the job | `vars.conf` |
| Env-specific override (staging vs prod) | `bucket.jobs*.conf` (+ `jobs_profile`) |
| Value written by a hook at runtime | `vars/job/<job>` (not `vars.conf`) |
| Secret | hooks → `secrets/job/<job>` — **never** `vars.conf` |

### Consume in templates and inspect

```text
{{ get "vars/bucket/job/api" "cluster_name" 0 }}
{{ getOptional "vars/bucket/job/api" "feature_flags" 0 }}
```

```bash
kive build
kive cat kv get vars/bucket/job/api cluster_name
kive cat kv --jobs api
```

Related: [KV namespaces](/reference/kv/namespaces) · [templates](/reference/templates) · [bucket.jobs.conf](#workspacebucket-jobs-conf) above.

---

## `workspace/apps.conf` (optional)

Created empty by **`kive init`**. Lists application client certificates for hosts **outside** the worker fleet (operator laptop, CI runner, etc.). Each block is signed during **`kive build`** and stored in KV under **`kive/app/<name>`**.

```text
app cli {
  pkcs8(true);
};
```

| Key | Purpose |
|-----|---------|
| **`pkcs8(true)`** | Emit PKCS#8 private key material (default when omitted is implementation-defined; set explicitly when your client requires PKCS#8) |

Use **`kive cat connect --app <name>`** to render connect snippets from job manifests with certificate filenames filled in. See [project files — Application clients](/start/04-project-files#application-clients-workspaceappsconf).

---

## `workspace/disabled.conf` (optional)

Drain or pause workloads without removing workspace files. Always follow edits with **`kive build`**.

```text
disabled {
  job api { };
  job vault { allocations("10.0.0.2"); };
  workers("10.0.0.3");
};
```

| Key | Effect |
|-----|--------|
| **`job <name> { }`** (empty body) | Disable every allocation for that job |
| **`job <name> { allocations(...); }`** | Disable only those worker IPs for that job |
| **`workers`** | Disable every job on those worker IPs |

Full guide: [disable and drain](/guides/disable-and-drain).

---

## `workspace/workers.conf`

Worker catalog — hosts, labels, capacity, tags. See [Placement (tutorial)](/start/07-placement) and [build.md](/reference/cli/build#workspace-workers-conf).

```text
worker {
  host("10.0.0.1");
  hostname("worker-a.example.com");
  labels("worker", "gpu");
  memory("4096 mb");
  cpu("2000 mhz");
  tags {
    zone("a");
  };
  position(0);
};
```

| Field | Purpose |
|-------|---------|
| **`host`** | Worker IP or hostname (required, unique) |
| **`hostname`** | Optional display name |
| **`labels`** | Placement labels; **`worker`** is always added automatically at build |
| **`memory`** / **`cpu`** | Capacity strings (`"4096 mb"`, `"2 ghz"`) — required when the worker hosts allocated jobs |
| **`tags`** | Arbitrary key/value → KV `kive/worker/<ip>/tags/<key>` (for example **`zone`**) |
| **`position`** | Optional rollout hint; omitted entries use array order |

To fill **`memory`** and **`cpu`** from live hosts, run **`kive worker facts --generate-workers > workspace/workers.conf`**, then **`kive build`**. Default **`worker facts`** output also shows attached disk usage (print-only; not stored in `workers.conf`) — see [worker.md](/reference/cli/worker).

---

## `workspace/jobs/<job>/job.conf`

Job definition — selectors, resources, hooks, certs, health. Canonical reference: [manifest.md](/reference/manifest).

---

## Schema after a kive binary upgrade

The CLI checks the `schema_version` stamp on every command (except **`init`** and **`version`**) and refuses to run when `data/kive.db` is not at this binary’s `LatestSchemaVersion`.

`kive init` creates the current schema. A database stamped with any other version is rejected. Remove `data/kive.db` and run **`kive init`** again (workspace and secrets can stay), then **`kive build`**.

```bash
kive init
kive build
```

Commands other than init print `incompatible schema; remove data/kive.db and run kive init`.
