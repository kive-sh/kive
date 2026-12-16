---
title: Hook runtime API
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


wasip1 `.wasm` modules reach kive through an in-process runtime on the CLI host. For when to use hooks and event names, see [cli/hooks.md](/reference/cli/hooks).

---


## Execution model

```text
Open DB + kv.Initialize
StartRuntimeAPI (in-process session in the kive process)
Resolve worker set for the event (active, allocated, rollout batch, or filtered)
Resolve rollout order (rollout_order KV when valid, else catalog order)
Split workers into batches (max_concurrent_restarts, or max_concurrent_starts for first-start hooks)
For each batch (sequential):
  For each allocation in the batch (parallel within batch):
    Stage tmp/workers/<ip>/jobs/<job>/ from job_files + certs from KV
    Run _hooks/<name>/hook.wasm in-process
    Guest reaches the runtime through kive.call, which dispatches to the session handler
Commit (CLI path) or return error to caller (deploy / health_check)
```

Important details:

- **Where code runs:** the wasip1 guest on the **CLI host**, working directory = the staged `_hooks` tree. Output is logged to structured lines in `logs/<worker_ip>.log` (or `logs/kive.log` for bucket-local). Each line includes timestamp, run id, command phase, and payload. Per-run copies live under `logs/runs/<run_id>/`.
- **Per-allocation context:** one module per allocation; env vars identify worker IP and allocation id even though the module is local.
- **Worker access:** `kivewasm.RunSSH`, `RunMakeTarget`, and `RunRunnerTarget` execute on a worker IP in this bucket. The guest does not read `kive.conf` or the SSH private key. SSH, TCP, and TLS may also target a worker IP whose allocation for this job is removed but not yet garbage-collected. Build rewrites `kive/job/<job>/workers` before `pre_deploy`, and that exception lets a replacement reach the departing member.
- **Staging:** `tmp/workers/<ip>/jobs/<job>/` mirrors deploy layout (files + certs) so scripts can read local copies if needed.
- **Batching:** every hook event uses the same rollout order and batch width rules (see below). Batches run one after another; allocations inside a batch run in parallel.

### Environment variables (hook scripts)

WASM guests receive **only** the variables documented in this section (including per-batch and event-specific rows below). The CLI host environment is **not** inherited: `PATH`, `HOME`, `KIVE_SERVE_TOKEN`, cloud provider credentials, and other operator shell exports are never passed into the module. Use the runtime API or KV for data hooks need.

#### Per allocation

| Variable | Meaning |
|----------|---------|
| `ALLOCATION_ID` | Allocation catalog id (6-char `[0-9a-z]`) |
| `ALLOCATION_IP` | Worker host for this invocation |
| `ALLOCATION_INDEX` | Stable index assigned when this allocation joined (same as `<job>_allocation_index`). Removing an earlier member does not renumber survivors. The job key `allocation_index_by_host` lists `host=index` for every non-removed peer |
| `JOB` | Job name |
| `EVENT` | Event name (`pre_deploy`, `cli`, …) |
| `COMMAND` | Command name |
| `DISABLED` | `0` or `1` — allocation marked disabled in catalog |
| `CURRENT_VERSION` | Running version on this allocation (`0.0.0` before first promote) |
| `NEW_VERSION` | Target version from the current build/deploy plan |
| `BUCKET_ROOT` | Absolute path to the kive bucket on the CLI host |

Target version is job-level KV **`kive/job/<job>/version`** and env **`NEW_VERSION`**. Running vs target for rollout logic lives in the catalog (`hash.applied_version`, `allocations.version`) and template fields **`.CurrentVersion`** / **`.NewVersion`**.

#### Per batch

Every hook invocation also receives batch context for the current wave:

| Variable | Meaning |
|----------|---------|
| `BATCH_ALLOCATIONS` | Comma-separated worker IPs in this batch |
| `BATCH_INDEX` | Zero-based batch index |
| `BATCH_COUNT` | Total batches in this run |
| `DEPLOY_PHASE` | Phase label (`new`, `update`, `stop`, `health_check`, `pre_deploy`, `job_control`, `cli`, …) |
| `ROLLOUT_ORDER` | Full comma-separated order list for this worker set |
| `ROLLOUT_ORDER_SOURCE` | `kv` or `default` |

`JOB` is set on every script; batch hooks set it again alongside the batch vars above.

#### Event-specific

| Event | Extra variables |
|-------|-----------------|
| Deploy **`job_control`** | `NEW_ALLOCATIONS`, `UPDATED_ALLOCATIONS` |
| **`kive job`** / **`jobcontrol`** **`job_control`** | `TARGET` (`start`, `stop`, `restart`, `reload`, or a Makefile target) |
| **`kive hooks`** / serve **`cli`** | Positional argv after `--` (or serve JSON `args`) — see [cli argv](#cli-argv) |

### CLI argv

When a hook runs via **`kive hooks`** or serve `POST /hooks` (`EVENT=cli`), optional operator arguments are appended to the script command line:

```bash
kive hooks hook_migrate api -- dry-run --force
```

| Runtime | How to read |
|---------|-------------|
| Go guest | `os.Args[1:]` (`os.Args[0]` is the hook name) |

Deploy, build, liveness/readiness, and job_control hooks do **not** receive CLI argv; they use the event-specific environment variables above.

### Batching

Worker order comes from **`rollout_order`** in KV when the list matches the current worker set; otherwise kive uses catalog order. Override order in **`pre_deploy`** or **`cli`** with **`kivewasm.NewClient().PutRolloutOrder(...)`** — see [kv/namespaces.md](/reference/kv/namespaces).

Batch width comes from the job manifest:

| Phase | Manifest field |
|-------|----------------|
| First deploy starts and **`after_allocation_started`** on start | **`max_concurrent_starts`** (`0` = one batch of all new allocations) |
| Everything else (upgrades, hooks, health commands, `cli`, `pre_deploy`, …) | **`max_concurrent_restarts`** (minimum 1) |

| Event | Workers included |
|-------|------------------|
| `pre_deploy`, `post_deploy`, `post_build`, `cli` | All **non-removed** allocations (includes disabled) |
| **`liveness`** / **`readiness`** (commands) | Same set as probes: **active** during deploy gates; **deployed active** (promoted hash) for **`kive health_check`** — disabled allocations are **not** included |
| `after_allocation_started` | Workers in the current Makefile **start** batch |
| `after_allocation_restarted` | Workers in the current Makefile **restart/reload** batch |
| `after_allocation_stopped` | Stopped allocations for the job (grouped and batched per job during reconcile) |
| Deploy **`job_control`** | All **allocated** workers (including disabled) |
| **`jobcontrol`** **`job_control`** | **Active** workers matching `--allocations` filter |

Manifest **health_check probes** (tcp / http / ssh under **`liveness`** / **`readiness`**) and **liveness/readiness commands** share the same worker set: **active** allocations during deploy gates, **deployed active** allocations during **`kive health_check`**, in rollout order with **`max_concurrent_restarts`** batch width. Probes are internal kive checks — they do not run user scripts and do not receive batch env vars. Commands run user scripts on that same set (disabled allocations are skipped).

Within a batch, all allocations (and all probe checks × workers in that batch) run in parallel. The next batch starts only after the current batch succeeds.

Use **`acquire_semaphore`** when parallel allocations must serialize a critical section (migrations, rate-limited APIs). Failures aggregate into a **run error** listing per-worker errors.

For a single batch run (`BATCH_INDEX=0`, `BATCH_COUNT=1`), see [guides/hook-one-shot.md](/guides/hook-one-shot). For run-once logic inside a hook module, use **`kivewasm.IsOneShot()`** — see [hook-one-shot.md#guard-in-the-script](/guides/hook-one-shot#guard-in-the-script).

---

## Runtime HTTP API

Started by **`hooks.StartRuntimeAPI(tx)`** for the lifetime of build/deploy/health_check/hook sessions.
Nested starts push a session stack so an inner stop restores the outer session. Serve runs at most one async worker per bucket and returns `409` only for another start on that bucket; unrelated buckets execute concurrently in isolated child processes. Each worker fixes its bucket globals, KV/key, and hook state for its lifetime, captures stdout/stderr in the run's Activity, and inherits the bucket's `data/kive.lock` flock. The lock excludes same-bucket CLI work and remains held through cleanup or forced worker termination.

| Property | Value |
|----------|--------|
| Dispatch | In-process `http.Handler`. No listen port. |
| Request body | JSON, **`Content-Type: application/json`** |
| Allocation scope | Header **`X-ALLOCATION-ID`** (required on every route; stamped by the host from the hook env) |
| Event scope | Header **`EVENT`** (required; must match the running hook) |
| Command scope | Header **`HOOK`** (required; used by `/demands` and semaphore scoping) |

The host import `kive.call` stamps these headers. Guests send method, path, and body.

### Endpoint summary

| Method | Path | Purpose |
|--------|------|---------|
| GET | `/kv` | Read a key from an allowed namespace (`version` required) |
| GET | `/kv/secret` | Read a secret under **`secrets/job/<current job>`** (`version` required) |
| PUT | `/kv` | Write a non-secret key under **`vars/job/<current job>`** only |
| DELETE | `/kv` | Delete a key under **`vars/job/<current job>`** only |
| PUT | `/kv/secret` | Write encrypted secret under **`secrets/job/<current job>`** |
| DELETE | `/kv/secret` | Delete secret under **`secrets/job/<current job>`** |
| GET | `/kv/keys` | List keys under job-level namespaces |
| GET | `/demands` | List downstream hooks that depend on this job+hook |
| POST | `/semaphore/acquire` | Block until this allocation holds a slot |
| POST | `/semaphore/release` | Release a held slot |
| GET | `/semaphore/status?name=...` | Inspect holders and waiters |

### KV read vs write

| Namespace pattern | GET `/kv` | PUT/DELETE `/kv` | PUT/DELETE `/kv/secret` |
|-------------------|-----------|------------------|-------------------------|
| `kive/bucket`, `kive/worker`, `kive/worker/<ip>`, tags | ✓ | ✗ | ✗ |
| `vars/bucket`, `vars/bucket/job/<job>` | ✓ | ✗ | ✗ |
| `kive/job/<job>/worker/<ip>` | ✓ | ✗ | ✗ |
| `kive/job/<job>` key **`rollout_order`** only | ✓ | ✓ on **`pre_deploy`** or **`cli`** | ✗ |
| `vars/job/<job>` (current job) | ✓ | ✓ | ✗ |
| `secrets/job/<job>` (current job) | ✓ (decrypted) | ✗ | ✓ |
| Upstream demand jobs (`kive/job/*`, `vars/bucket/job/*`, `vars/job/*`, `secrets/job/*`) | ✓ if declared in manifest **`demands`** | ✗ | ✗ |

Writes to other **`kive/*`** keys, **`vars/bucket/*`**, and upstream jobs are rejected. Use **`PutRolloutOrder`** (or PUT `/kv` on `kive/job/<job>` + key `rollout_order`) to override rollout order for one deploy; build resets it on the next **`kive build`**.

**PUT `rollout_order`** body:

```json
{
  "namespace": "kive/job/api",
  "key": "rollout_order",
  "value": "10.0.0.2,10.0.0.1"
}
```

```go
err := kivewasm.NewClient().PutRolloutOrder([]string{"10.0.0.2", "10.0.0.1"})
```

**GET `/kv`** and **GET `/kv/secret`** body. **`version`** is required: `0` is the current value, `-1` is the prior one. A missing `version` is an error. **GET `/kv/secret`** reads `secrets/job/<current job>` and returns plaintext.

```json
{ "namespace": "vars/job/api", "key": "db_url", "version": 0 }
```

Response (200):

```json
{ "namespace": "vars/job/api", "key": "db_url", "value": "postgres://..." }
```

**PUT `/kv`** body (value required; optional **`ttl`** in seconds, `0` = no expiry):

```json
{ "namespace": "vars/job/api", "key": "db_url", "value": "postgres://...", "ttl": 3600 }
```

**PUT `/kv/secret`** body (optional **`ttl`** in seconds):

```json
{ "namespace": "secrets/job/api", "key": "db_password", "value": "plain-text-secret", "ttl": 86400 }
```

Values are encrypted with AES-256-GCM using `secrets/kv.key` before storage in `kive.db`. Expired keys are tombstoned on **`kive build`**; **`kive gc`** purges tombstones per **`--retain-days`** — see [kv/persistence.md](/reference/kv/persistence#key-ttl).

**DELETE** `/kv` and `/kv/secret` use `namespace` and `key` (no `value`, no `version`).

**GET `/kv/keys`** — optional body `{ "namespace": "vars/job/api" }`. Omit `namespace` to list both **`vars/job/<job>`** and **`secrets/job/<job>`** (secret listing returns key names only, never values).

### KV writes during liveness / readiness

**PUT**, **DELETE**, and **`/kv/secret`** writes are **rejected** when the **`EVENT`** header is **`liveness`** or **`readiness`**. Health check scripts must be read-only with respect to KV — use **`pre_deploy`** or **`post_deploy`** to create or update vars and secrets.

### `GET /demands`

Returns hooks whose manifest **`demands`** point at **this job** and **this command name** (reverse dependency lookup). Requires **`demands.hook`** on the downstream side — **job-only** demands ( **`demands { job(...); }`** without `hook`) affect deploy order only and do not appear here. See [deployment-sequence.md](/reference/deployment-sequence#runtime-behavior).

Response (200) — array of:

```json
{
  "job": "api",
  "hook": "hook_migrate",
  "demand_config": { "min_version": "2.0.0" }
}
```

**When to use:** a shared upstream command (e.g. `hook_schema` on `database`) can inspect who depends on it and tailor behavior using `demand_config` (feature flags, schema versions, etc.).

### Semaphores

Coordinate cross-allocation locks inside one hook session. Scoped by **`job` + `EVENT` + name** — the same name under `pre_deploy` and `post_deploy` are independent semaphores.

| Field | Default | Limit |
|-------|---------|-------|
| `capacity` | 1 | 1–64 |
| `timeout_seconds` | 600 | max 3600 |

**POST `/semaphore/acquire`** body:

```json
{ "name": "migration", "capacity": 1, "timeout_seconds": 600 }
```

Response (200):

```json
{
  "name": "migration",
  "allocation_id": "<allocation-id>",
  "capacity": 1,
  "acquired": true
}
```

**POST `/semaphore/release`** body: `{ "name": "migration" }`

**GET `/semaphore/status?name=migration`** response:

```json
{
  "name": "migration",
  "capacity": 1,
  "holders": ["<allocation-id>"],
  "waiting": 0,
  "available": 0
}
```

**When to use semaphores:**

| Pattern | `capacity` | Example |
|---------|------------|---------|
| Single-writer migration | 1 | Only one allocation runs DDL at a time |
| Rolling batch | N | Allow N concurrent restarts against an external API |
| Leader bootstrap | 1 | First acquirer writes shared KV, others read |

Always release the semaphore before the module exits so a failed hook does not hold the lock for the rest of the deploy session.

```go
client := kivewasm.NewClient()
if _, err := client.AcquireSemaphore("migrate", 1, 900); err != nil {
    return err
}
defer client.ReleaseSemaphore("migrate")
```

Semaphores exist only in memory for the current kive process session — they do not survive CLI restart.

### Outbound HTTP (`POST /http`)

Hooks often need HTTPS to a service on the current allocation (health checks, admin APIs). Prefer **`POST /http`** over embedding TLS clients in the hook language — Go performs the request with the bucket CA trust bundle.

**Security (hook-only):**

| Layer | Rule |
|-------|------|
| Process | Served only by the per-session in-process runtime (`StartRuntimeAPI`). **Not** part of the multi-bucket `kive server` HTTP API. |
| Dispatch | Host import `kive.call`. The guest cannot dial the runtime. |
| Identity | Host stamps `X-ALLOCATION-ID`, `EVENT`, and `HOOK`. Allocation must exist. |
| Destination | URL host must be a literal worker IP of any job in this bucket (no DNS). Blocks open-proxy / SSRF use. |
| Size | Request body at most 1 MiB. Response body at most 4 MiB. |
| Redirects | Followed (≤ 5) only while the host stays on that allowlist |
| Methods | `GET`, `HEAD`, `POST`, `PUT`, `PATCH`, `DELETE` |

**Request body:**

```json
{
  "method": "GET",
  "url": "https://192.168.1.195:9090/-/healthy",
  "headers": { "Authorization": "Basic …" },
  "body": "",
  "timeout_seconds": 30,
  "tls": {
    "ca": "bucket",
    "server_name": "prometheus",
    "insecure_skip_verify": false
  }
}
```

| Field | Notes |
|-------|-------|
| `timeout_seconds` | Default 30, max 120 |
| `tls.ca` | `"bucket"` (default) — system roots plus KV `kive/worker` / `certs/ca-trust.crt` |
| `tls.server_name` | Optional TLS hostname / SNI. Omit for IP URLs — kive job certs use **IP SANs** (CN is not used for name verify). Set only when connecting by a DNS name present on the leaf. |
| `tls.insecure_skip_verify` | Escape hatch; skips certificate verification |

**Response (runtime API HTTP 200):**

```json
{
  "status_code": 200,
  "headers": { "Content-Type": ["text/plain"] },
  "body": "…",
  "truncated": false
}
```

Policy failures return **400** / **404**. Upstream dial or TLS failures return **502** with `{"error":"…"}`. Upstream HTTP error statuses (4xx/5xx from the service) are returned inside the JSON `status_code` field with a **200** from the runtime API.

```go
auth := base64.StdEncoding.EncodeToString([]byte(user + ":" + password))
out, err := kivewasm.NewClient().HTTPRequest(
    "GET",
    fmt.Sprintf("https://%s:%d/-/healthy", kivewasm.AllocationIP(), port),
    map[string]string{"Authorization": "Basic " + auth},
    "",
    10,
    &kivewasm.HTTPProxyTLS{CA: "bucket"},
)
```

Omit `ServerName` for IP URLs. Job leaf certificates use IP SANs. The proxy does not send a client certificate. A request that needs `admin.crt` stays on `RunSSH`.

See also [TLS certificates — Hooks](/reference/certs#hooks).

### Worker TLS exchange (`POST /tls`)

WASI preview 1 cannot open sockets. `POST /tls` performs one mutual-TLS write and read for protocols that are not HTTP, such as a ZooKeeper four-letter word. The guest supplies the client certificate, key, and CA (typically the staged `certs/` files). The host dials, verifies the peer chain against that CA, and does not check the certificate hostname.

| Layer | Rule |
|-------|------|
| Destination | Literal IP of a worker of any job in this bucket, or a worker whose allocation for this job is removed but not yet garbage-collected. |
| Port | Must be a port assigned to the job that owns that IP. |
| Payload | One line, at most 16 bytes. |
| Timeout | Default 5 seconds, max 30. |
| Response | At most 256 KiB. |

A completed dial returns HTTP 200 with `{"body":"…"}`. A dial or handshake failure returns HTTP 200 with `{"error":"…"}`. A host, port, or payload the job is not allowed to use returns **400**.

```go
body, err := kivewasm.NewClient().TLSExchange(host, port, "srvr", certPEM, keyPEM, caPEM, 5)
```

The payload is one line with no newline. ZooKeeper `srvr` is the four bytes `srvr`.

### TCP connect (`POST /tcp`)

Connect and close. Same host and port rules as TLS exchange, including a removed-but-not-yet-collected allocation of this job. Default timeout is 3 seconds, maximum 30. A refused connection is HTTP 200 with `{"ok":false,"error":"…"}`. A host or port the job is not allowed to use returns **400**.

```go
out, err := kivewasm.NewClient().TCPConnect(kivewasm.AllocationIP(), port, 3)
```

### SSH (`POST /ssh`)

Run one command on a worker IP in this bucket. The host wraps it as `{sudo -E }timeout <seconds> <command>`, using the bucket SSH key. The guest does not see `kive.conf` or the private key.

| Field | Notes |
|-------|-------|
| `command` | Remote command. Do not add `timeout` or `sudo` yourself. |
| `stdin` | Optional. Passed to the remote command. |
| `timeout_seconds` | Default 300, maximum 86400. This is the remote `timeout` and the call ceiling. |

Stdout and stderr are copied to the hook command log as they arrive. The JSON body returns `exit_code` plus the last 1 MiB of each stream. A non-zero exit is HTTP 200. A dial failure before an exit code is **502**. A host that is not a worker in this bucket, and is not a removed-but-not-yet-collected allocation of this job, is **400**.

`RunMakeTarget` and `RunRunnerTarget` are the same call with the install-root `make` and `runner.py` command lines. The install root is `/opt/kive`.

### Current hook demands (`GET /hook`)

Returns this hook's own manifest `demands` as `{"job":"…","hook":"…"}`. Both fields are empty when the block is absent or commented out. `GET /demands` stays the reverse edge: hooks that demand this hook.

```go
demands, err := kivewasm.NewClient().CurrentHookDemands()
```

---

## Guest SDK

Hooks are wasip1 modules. [`kivewasm`](https://github.com/kive-sh/kive/tree/main/hooks/sdk/go/kivewasm) is the client: allocation env accessors and the runtime API (KV, secrets, rollout order, reverse demands, this hook's demands, semaphores, HTTP proxy, TLS exchange, TCP connect, SSH).

WASI preview 1 has no sockets. The guest calls the host import `kive.call`. Kive dispatches that call to the in-process runtime handler and stamps the allocation headers.

| Accessor | Returns |
|----------|---------|
| `AllocationID()` | `ALLOCATION_ID` |
| `AllocationIP()` | `ALLOCATION_IP` |
| `AllocationIndex()` | `ALLOCATION_INDEX` |
| `JobName()` | `JOB` |
| `HookEvent()` | `EVENT` |
| `HookName()` | `HOOK` |
| `IsAllocationDisabled()` | `DISABLED == "1"` |
| `IsOneShot()` | First allocation of batch 0 |

```bash
cd workspace/jobs/<job>/_hooks/<name>
GOOS=wasip1 GOARCH=wasm go build -o hook.wasm .
```

`kive build` requires `_hooks/<name>/hook.wasm` or the shared `_hooks/hook.wasm`. A flat `_hooks/<name>.wasm` is not a hook. It does not compile the module. An `interpreters` block in `kive.conf` is not accepted.

## KV persistence by context

| Context | When KV writes persist to `kive.db` |
|---------|--------------------------------------|
| **`kive build`** | End of catalog transaction (`PersistToTransaction`). Failure before commit rolls back. |
| **`post_build`** hooks | Separate session transaction at end of hook pass (failures fail build; catalog already committed). |
| **`kive hooks`** | Successful CLI commit. |
| **`kive deploy`** | **`kv.PersistSession()`** after each job's `pre_deploy` and after each **`deployJob`**. |
| **`kive health_check`** | KV writes rejected (read-only). |

KV written in **`pre_deploy`** is persisted to the deploy transaction but is **not applied to template rendering** on the current deploy (plan hashes are computed before `pre_deploy` runs). Use **`post_build`** or build-time vars to write secrets consumed by **`.tpl`** files. Full persistence and purge rules: [kv/persistence.md](/reference/kv/persistence). Namespace keys: [kv/namespaces.md](/reference/kv/namespaces).

---

## HTTP API errors

| HTTP | Message | Typical cause |
|------|---------|---------------|
| 400 | `X-ALLOCATION-ID header is missing` | Raw HTTP call without header |
| 404 | `Invalid allocation ID` | Stale or wrong allocation id |
| 400 | `Both namespace and key are required` | Incomplete JSON body |
| 400 | `Invalid or unauthorized namespace` | Write to read-only namespace, wrong job, or upstream not in demands |
| 404 | `KV get operation failed` | Key does not exist |
| 400 | `KV writes are not allowed during liveness or readiness` | PUT/DELETE during liveness/readiness event |
| 408 | `Timed out waiting for semaphore` | `timeout_seconds` elapsed |
| 409 | `Semaphore acquire or release failed` | Release without hold, or internal conflict |
| 415 | `Content-Type must be application/json` | Missing or wrong content type |
| 400 | `Invalid JSON format` | Malformed request body |

Check **`logs/<worker_ip>.log`** and CLI output when **`--verbose`** is set.

---

## Related

- [cli/hooks.md](/reference/cli/hooks) — events, patterns, checklist
- [kv/namespaces.md](/reference/kv/namespaces) · [kv/persistence.md](/reference/kv/persistence)
- [cli/build.md](/reference/cli/build) · [cli/deploy.md](/reference/cli/deploy)
