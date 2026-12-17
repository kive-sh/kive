---
title: kive server
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


Included in `make build`.

Run one local **kive server**: HTTP JSON API plus a simple HTML UI for managing multiple kive buckets. One process owns `--root`. Each bucket catalog is SQLite at `data/kive.db`.

```bash
kive server --root /path/to/server-root --token "$KIVE_SERVE_TOKEN"
# durable settings in <root>/kive.server.conf (block .conf); flags/env override
# optional HTTPS / concurrency / run webhook / ClickHouse — prefer kive.server.conf:
#   addr, tls_cert, tls_key, max_concurrent_ops, webhook_file, clickhouse_dsn_file
# run webhook: KIVE_SERVE_WEBHOOK_URL or webhook_file / --webhook-file (block conf)
# ClickHouse DSN: KIVE_CLICKHOUSE_DSN or clickhouse_dsn_file / --clickhouse-dsn-file
```

Default listen address is **`127.0.0.1:9090`** (loopback). A bearer token is **required** (`--token` or `KIVE_SERVE_TOKEN`; never stored in the conf file). Non-secret process settings load from **`<root>/kive.server.conf`** when present.

Open `http://127.0.0.1:9090/` (or `https://…` when TLS PEMs are set). The UI
prompts for the API token once and exchanges it for a signed, **12-hour**,
`HttpOnly`, `SameSite=Strict` browser session (`kive_server_session`); the bearer
token is not persisted or exposed to JavaScript after login.

```bash
curl -H "Authorization: Bearer $KIVE_SERVE_TOKEN" http://127.0.0.1:9090/api/buckets
```

`--token` / `KIVE_SERVE_TOKEN` is the bootstrap **admin** credential (all buckets, all API scopes). Additional access tokens live in `<server-root>/access-tokens.json` (mode `0600`). Admins create them with `POST /api/tokens`; the response includes the secret once. Optional `expires_at` (RFC3339 UTC) or `expires_in` (seconds) limits how long the bearer secret works; omitted means no expiry until `DELETE`. Expired rows are removed from the file automatically the next time an admin creates a token (they are already rejected for auth). The server log records each create, revoke, and expired purge with `by` set to `bootstrap` or the access token `name`; bearer secrets are never logged. `GET /api/tokens` lists metadata (including `expires_at` when set) but never secrets; `DELETE /api/tokens/{tokenId}` revokes a token. Empty `buckets` on a token means every bucket; otherwise the list is an allowlist. Scopes follow route classes: `read` (observe and catalog reads, including the Connect catalog at `GET /api/buckets/{id}/connect`), `operate` (deploy, run_command, hooks, job control, **app certificate zip** at `GET /api/buckets/{id}/connect/apps/{app}/bundle`, and similar), `source` (push rollback, promotion, and revision APIs), `admin` (server and bucket lifecycle). Browser login with a scoped token mints a session bound to that token id; each request re-reads scopes so revoke and token expiry take effect without waiting for the session cookie to expire. Prefer setting expiry on automation and observe-only API tokens. MCP uses the same scopes per tool (deploy and `run_command` need `operate`, not merely `read`).

Interactive API docs (Swagger UI): `http://127.0.0.1:9090/docs/` (same auth as the API)  
OpenAPI 3 spec: `http://127.0.0.1:9090/openapi.yaml`

Swagger UI and `/openapi.yaml` are served from the binary and work offline.

## MCP

Streamable HTTP MCP is on the same listener at `/mcp`, with the same bearer token as the HTTP API. Clients send `Authorization: Bearer <token>`. Read tools are always registered: `list_buckets`, `get_bucket`, `list_workers`, `get_worker`, `get_health`, `list_runs`, `get_run`, `get_run_logs`, `deploy_history`, `list_runbooks`, `get_runbook`, `cat` (`workers`, `jobs`, `allocations`, `deployments`, `hooks`, `ports`, `kv`, `certs`, `prometheus`), `cat_ports`, `cat_connect`, `bucket_info`, `get_kive_settings`, `get_bucket_settings`, `list_job_resources`, `get_job_resources`, `list_dashboards`, `get_dashboard`, `list_job_files`, `get_job_file`, `list_source_revisions`, `list_promotion_markers`, `get_promotion_marker`, `get_promotion`, `get_deploy_schedule`, `prometheus_status`, `clickhouse_status`, `observe_alerts`, `observe_alert_history`, `observe_alert_analytics`, `clickhouse_logs`, `prometheus_metrics`, `prometheus_query`, and `list_run_command_scripts`. `cat` `kv` stays redacted. `cat` `ports` lists declared ports; `cat_ports` lists listeners. `get_dashboard` and `get_job_file` cap text at 32KB. `prometheus_status` and `clickhouse_status` follow `features.observe`. `get_promotion` and the promotion-marker tools follow `features.promotion`.

`cat_ports` lists allocation listener endpoints (`kive cat ports --listeners`): one row per allocation and declared port, with `allocation_id`, `worker_ip`, `job`, `name`, `port`, `protocol`, `exposure`, and `endpoint` (`worker_ip:port`). Optional `jobs` and `workers` filters narrow the rows. An empty catalog returns `listeners: []`. The result is capped at 32KB.

`clickhouse_logs` reads ClickHouse logs for one job. Omit `sql` for the guided `kive.logs` query; `job` is required, and `allocation` is an allocation id or worker IP that narrows the query to that allocation. Optional filters are `from`, `to`, `search`, `preset`, and `max_rows`. Pass `sql` for a single read-only statement; `allocation` is not applied to custom SQL. `prometheus_metrics` lists live metric names for one job (`kive_job` label). `job` is required. Optional `q` is a case-insensitive substring filter. When `truncated` is true, pass `q` to narrow the list. `prometheus_query` runs PromQL for one job. Call `prometheus_metrics` first to discover names. `job` adds a `kive_job` label matcher. `allocation` (an allocation id or worker IP; requires `job`) adds an `instance` matcher for that worker. Omit `query` when `job` is set to check `up{kive_job="..."}`. A query with no `job` stays unscoped. Set `start`, `end`, and `step` together for a range query. These observe tools follow `features.observe`, return `configured: false` when that backend is not set, and cap the result at 32KB. `get_health` and `health_check` also follow `features.observe`.

`build`, `deploy`, `health_check`, `promote`, `cancel_run`, `run_command`, `hooks`, `worker_facts`, `worker_uptime`, `worker_sysstat`, `job_status`, `job_start`, `job_stop`, `job_restart`, `gc`, `source_rollback`, and `delete_promotion_marker` are registered only when MCP actions are enabled (`mcp_actions(true)` in `kive.server.conf`, `KIVE_MCP_ACTIONS`, or `--mcp-actions`). The run tools start the same async runs as the HTTP API and return a `run_id`. `deploy` defaults to `dry_run: true`; a real deploy, `force`, `promote`, `cancel_run`, `run_command`, `hooks`, `job_start`, `job_stop`, `job_restart`, `gc`, `source_rollback`, and `delete_promotion_marker` require `confirm: true`. `job_status`, `job_start`, `job_stop`, and `job_restart` take one job. Set `allocation` to one allocation id or worker IP, or `allocations` to a comma-separated list of worker IPs; omit both to cover every allocation of the job. `job_stop` accepts `forget`. `gc` accepts optional `retain_days` and `force` (remove worker job trees for removed allocations still applied). `source_rollback` accepts optional `revision`. `delete_promotion_marker` deletes one consumer marker and returns an acknowledgement, not a `run_id`. Read worker output with `get_run` and `get_run_logs`.

Do not commit the token. Loopback `http://127.0.0.1:9090/mcp` works for a client on the same machine (Cursor, Claude Code, VS Code). A client that connects from another network needs the HTTPS URL of a non-loopback server.

### Cursor

Project file `.cursor/mcp.json`, or `~/.cursor/mcp.json` for every project. Cursor expands `${env:KIVE_SERVE_TOKEN}` from the environment it was started with.

```json
{
  "mcpServers": {
    "kive": {
      "url": "http://127.0.0.1:9090/mcp",
      "headers": {
        "Authorization": "Bearer ${env:KIVE_SERVE_TOKEN}"
      }
    }
  }
}
```

### Claude

**Claude Code** (same machine). Project file `.mcp.json` (needs approval in an interactive session before it connects) or user file `~/.claude.json`. `type` is required. Claude Code expands `${KIVE_SERVE_TOKEN}` in `.mcp.json`.

```json
{
  "mcpServers": {
    "kive": {
      "type": "http",
      "url": "http://127.0.0.1:9090/mcp",
      "headers": {
        "Authorization": "Bearer ${KIVE_SERVE_TOKEN}"
      }
    }
  }
}
```

```bash
claude mcp add --transport http --scope project kive http://127.0.0.1:9090/mcp \
  --header 'Authorization: Bearer ${KIVE_SERVE_TOKEN}'
```

Single quotes keep the shell from writing the token into the file.

**Claude custom connector** (claude.ai, Claude Desktop, Cowork). Customize → Connectors → Add custom connector. The connection comes from Claude's network, so the URL must be HTTPS and reachable from there (`https://kive.example:9090/mcp`), not `127.0.0.1`. Choose **No sign-in**, then under Request headers set `Authorization` to `Bearer <token>` including the word `Bearer` and the space. Header values are stored and not shown again; changing one means removing the connector and adding it again. Request headers are not offered on every plan.

### GitHub Copilot

**VS Code.** Workspace `.vscode/mcp.json` (Command Palette: **MCP: Open Workspace Folder MCP Configuration**) or the user `mcp.json`. The top-level key is `servers`. VS Code prompts for `kive-token` once and stores it; the file can be committed without the secret.

```json
{
  "servers": {
    "kive": {
      "type": "http",
      "url": "http://127.0.0.1:9090/mcp",
      "headers": {
        "Authorization": "Bearer ${input:kive-token}"
      }
    }
  },
  "inputs": [
    {
      "id": "kive-token",
      "type": "promptString",
      "description": "Kive server bearer token",
      "password": true
    }
  ]
}
```

**Copilot CLI and the Agent Host** read `~/.copilot/mcp-config.json` or a workspace `.mcp.json`. That file uses `mcpServers`, and it does not receive servers that use `${input:…}`.

```json
{
  "mcpServers": {
    "kive": {
      "type": "http",
      "url": "http://127.0.0.1:9090/mcp",
      "headers": {
        "Authorization": "Bearer ${env:KIVE_SERVE_TOKEN}"
      }
    }
  }
}
```

**Copilot on GitHub** uses the same `mcpServers` shape in the repository MCP configuration. The URL must be reachable from GitHub. A secret header value is an environment name that starts with `COPILOT_MCP_`, for example `Bearer ${COPILOT_MCP_KIVE_TOKEN}`. `"tools": ["*"]` exposes every tool the server registered, including action tools when `mcp_actions` is on.

## Auth and TLS

| Flag / env / conf key | Behavior |
|------------------------|----------|
| `--token` / `KIVE_SERVE_TOKEN` | Required. **Not** in `kive.server.conf`. API clients send `Authorization: Bearer …`; the UI exchanges it for an HttpOnly `kive_server_session` cookie. |
| `--addr` / `addr` | Default `127.0.0.1:9090`. Non-loopback binds (`0.0.0.0`, `:port`, …) **require** TLS. |
| `--tls-cert` + `--tls-key` / `tls_cert` + `tls_key` | Required together for HTTPS and for any non-loopback listen address. |
| `--max-concurrent-ops` / `max_concurrent_ops` | Max active **exclusive** async bucket operations server-wide. Default **2**. Explicit `0` = unlimited. Further exclusive starts return **503**. Health samples do not count. |
| `--mcp-actions` / `KIVE_MCP_ACTIONS` / `mcp_actions` | Off by default. When set, `/mcp` registers `build`, `deploy`, `health_check`, `promote`, `cancel_run`, `run_command`, `hooks`, `worker_facts`, `worker_uptime`, `worker_sysstat`, `job_status`, `job_start`, `job_stop`, `job_restart`, `gc`, `source_rollback`, and `delete_promotion_marker`. |
| `--webhook-file` / `KIVE_SERVE_WEBHOOK_FILE` / `webhook_file` | Optional. Path to a `0600` block-conf file of server-wide run webhook entries (same format as `webhook.conf`). |
| `KIVE_SERVE_WEBHOOK_URL` | Optional. Direct server-wide run webhook URL (**not** in `kive.server.conf`). Wins over `webhook_file` when both are set. |
| `--clickhouse-dsn` / `KIVE_CLICKHOUSE_DSN` | Optional. Server-wide ClickHouse HTTP URL fallback for the Logs UI (e.g. `http://user:pass@host:8123`). **Not** in `kive.server.conf`. Per-bucket override: root-level `observe.conf` `clickhouse.dsn` in the local Git bucket (empty `dsn` disables). |
| `--clickhouse-dsn-file` / `KIVE_CLICKHOUSE_DSN_FILE` / `clickhouse_dsn_file` | Optional. Path to a `0600` file containing the ClickHouse HTTP DSN. Direct DSN wins when both are set. Prefer a read-only ClickHouse user. |

**HTTP/2:** When TLS is enabled (`--tls-cert`/`--tls-key`), the server negotiates
**HTTP/2 automatically** over ALPN — no flag or code change is required. Browsers
then multiplex all API calls (run polling, logs, observe queries) over a single
connection, so the HTTP/1.1 ~6-connections-per-host limit no longer applies.
Plaintext loopback (`http://127.0.0.1:9090`, the token-only default) stays
**HTTP/1.1**: browsers do not speak cleartext HTTP/2 (h2c). To exercise HTTP/2
locally, run loopback with a self-signed cert:

```bash
# One-time self-signed cert for 127.0.0.1
openssl req -x509 -newkey rsa:2048 -nodes -days 365 \
  -keyout /tmp/kive-dev.key -out /tmp/kive-dev.crt \
  -subj "/CN=127.0.0.1" -addext "subjectAltName=IP:127.0.0.1"

./kive server --root /tmp/kive-server-root --addr 127.0.0.1:9090 \
  --token dev --tls-cert /tmp/kive-dev.crt --tls-key /tmp/kive-dev.key
```

Verify the negotiated protocol with `curl -k --http2 -I https://127.0.0.1:9090/`
(expect a `HTTP/2` status line) or the browser DevTools Network tab **Protocol**
column (`h2`).

## Container

`Containerfile` is Red Hat UBI 9 (`ubi9/go-toolset:1.23` builder, `ubi9/ubi`
runtime) with one **`kive`** binary (CLI + server), plus host tools for deploy
from the container (`bash`, `coreutils`, `git`, `make`,
`ssh`/`ssh-keyscan`/`ssh-keygen`, `openssl`, `python3`, `rsync`, `sqlite`,
`tzdata`). `--root` must be an empty server root
(not a bucket directory). Non-loopback `--addr` (`0.0.0.0:9090`) **requires TLS**.

A published GitHub Release builds this image and pushes
`ghcr.io/kive-sh/kive:<tag>` and `ghcr.io/kive-sh/kive:latest`
(linux/amd64 and linux/arm64).

```bash
podman build -f Containerfile -t kive .
podman run --rm -p 9090:9090 -e KIVE_SERVE_TOKEN \
  -v /var/lib/kive:/var/lib/kive \
  -v /etc/kive/tls:/etc/kive/tls:ro \
  kive \
  server --root /var/lib/kive --addr 0.0.0.0:9090 \
    --tls-cert /etc/kive/tls/cert.pem --tls-key /etc/kive/tls/key.pem
```

**Run webhooks (server only):** When configured, watched `build`, `deploy`, `scheduled_deploy`, `health_check`, `push`, `source_rollback`, and `promote` runs POST JSON for each matching entry (async; per-entry timeout/retry; default event `run.failed`). How-to: [Run webhooks](/guides/failure-webhooks/).

Per-bucket override: root-level `webhook.conf` in the local Git bucket (one or more `webhook { }` blocks; lone empty `url` disables). Settings UI and `GET /api/buckets/{id}/webhook` are read-only. Missing file → server default; omit from a push to leave the server copy unchanged.

```text
# webhook.conf
webhook {
  url("https://hooks.example/kive/prod");
  events("run.failed");
};
```

HTTP POST body (not the conf file); `event` is `run.started`, `run.succeeded`, or `run.failed` (`error` only on failure):

```json
{
  "event": "run.failed",
  "bucket_id": "k7m2p9",
  "op": "deploy",
  "run_id": "…",
  "error": "short failure message"
}
```

**Precedence:** built-in default → `kive.server.conf` → env (where defined) → explicit CLI flag. See [configuration.md](/reference/configuration#kive-server-conf).

`/api/*`, `/openapi.yaml`, and `/docs*` require auth. The session-login endpoint,
login shell (`/`, `/index.html`), and static UI assets (`.js`, `.css`, …) do not.
Unsafe cookie-authenticated requests require a matching same-origin `Origin` and
`X-Kive-CSRF: 1`; bearer-header clients are unaffected. Bearer failures are
limited to 20 per direct peer IP per minute.

Responses include security headers (`Content-Security-Policy`, `X-Content-Type-Options`, `X-Frame-Options`, `Referrer-Policy`; HSTS when TLS is enabled).

## Server root

`--root` (or `KIVE_SERVE_ROOT`) is a directory that **contains** managed buckets. It must **not** itself be a kive bucket (`kive.conf` / `data/kive.db`) or a bucket directory (`bucket.json`). Prefer a fresh empty directory **outside** any Git checkout of kive (for example `/tmp/kive-server-root`). If the path does not exist, the server creates it (`MkdirAll`).

```text
<server-root>/
  kive.server.conf       # optional block .conf: addr, tls_*, max_concurrent_ops, webhook_file
  {bucket_id}/
    bucket.json          # { "project", "name" }
    promotion.conf       # optional; from local Git via kive push
    webhook.conf         # optional; from local Git via kive push (failure webhook override)
    kive.conf
    workspace/
    data/
    …
```

Each `{bucket_id}/` is a full kive bucket. The directory name **must be a 6-character `[0-9a-z]` id** — that id is the bucket id and matches `bucket_id` after init. Other names are rejected on create.

### Bucket layer promotion

**Server only.** Use separate server buckets as environment layers (for example test → uat → prod). How-to: [Bucket promotion](/guides/bucket-promotion/).

Configure each downstream bucket with `features { promotion(true); }` in **`kive.conf`** and a root-level `promotion.conf` in the local Git bucket, then `kive push`. Without the features flag, promotion APIs return **404** and the Promotion nav is hidden. The Promotion UI is read-only for config (force promote and history remain).

```text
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

| Field | Meaning |
|-------|---------|
| `enabled` | Server scheduler considers this bucket |
| `source_bucket_id` | Upstream bucket id (6-char `[0-9a-z]`) |
| `soak` / `soak_unit` | Bake time after a source deploy ends (`minutes`, `hours`, or `days`). |
| `selection` | `latest` (newest eligible) or `fifo` (after a fresh tip pull, oldest not yet applied) |
| `step_delay` / `step_delay_unit` | Optional. With `fifo`, wait this long after each local promote finishes before the next auto-promote (`minutes`, `hours`, or `days`; omit or `0` = no gap). Not enforced for `latest`. |
| `schedule` | Optional allow windows (`timezone` + `window { … }`; omit `timezone` to inherit from `kive.conf`) |
| `freeze` | Optional layered freeze block (`enabled`, `reason`, nested `schedule`) |

**Gates:** soak → allow `schedule` → `freeze` (all optional after soak).

**`schedule`** (optional allow windows):

| Field | Meaning |
|-------|---------|
| `timezone` | IANA timezone; omit to inherit from **`kive.conf`** `timezone` (default **`UTC`**) |
| `window { … }` | One or more; promote auto-allowed if **any** window matches |

**`freeze`** (optional, layered):

| Field | Meaning |
|-------|---------|
| `enabled` | Default true when the block is present |
| `reason` | Optional operator note |
| `schedule { … }` | Optional nested windows. Omit or empty windows = always frozen while enabled |

**Layered example:**

```text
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
```

Each `window` has `recurrence` (`daily` \| `weekly` \| `monthly` \| `yearly`), local `start` / `end` (`HH:MM`; overnight when `end <= start`), and recurrence fields:

- `weekly`: `days` (`mon`…`sun`)
- `monthly` / `yearly`: `monthly_by` `day` (`monthdays` as `1`–`31` and/or `"last"`) or `weekday` (`week`: `first`…`fourth`/`last` + `weekday`)
- `yearly` requires `months` (`1`–`12`); other recurrences may use `months` as an optional filter

When the source has a **succeeded** deploy history entry with **`changed=true`**, the soak has elapsed, and (if configured) an **allow** schedule window is open and any FIFO `step_delay` has elapsed, and a **freeze** is not active, the server copies **`workspace/`** from that entry’s retained **`source_revision`** artifact (the immutable revision recorded when that deploy finished — **not** the source bucket’s current live `workspace/`), then **build and deploy** on the target. The target’s `workspace/workers.conf` and `workspace/disabled.conf` are preserved (source copies are never installed; if the target has none, those files stay absent). `kive.conf`, `templates/`, secrets, and catalog data stay on the target. Runtime cursor/status and promote **history** live in `.kive/promotion-state.json` (`last_source_revision` is the selection cursor; also returned on `GET …/promotion`). A **fresh** pull (empty cursor) picks the tip for both `latest` and `fifo`; afterward `fifo` walks forward one revision at a time. On **successful** promote the target also writes a consumer **marker** on the source (GC pin / success audit). `GET …/promotion` may include `next_eligible_at` when a pending revision is waiting on soak, allow-schedule, or FIFO step delay, or `pull_blocked_reason` (`last_deploy_not_succeeded` or `promote_freeze`) when auto-promote must not pull.

Automatic promotion is **pull-gated on the last deploy**: the scheduler will **not** pull the next source revision unless this bucket has no deploy history or its **newest** deploy history entry **succeeded**. A failed or cancelled newest deploy blocks further auto pulls until a deploy succeeds (or an operator force-promotes). After a promote build/deploy failure that already replaced `workspace/`, the high-water cursor advances so the same source revision is not retried in a loop; force promote can retry it.

The scheduler ticks about once a minute while the server is listening, and also
reloads after a push or source rollback that installs `promotion.conf` (no server
restart). **Force promote** on the Promotion page skips the soak, **allow**-schedule windows, FIFO
`step_delay`, and last-deploy pull gate (`POST …/promote` with `force=true`) and works even when auto-promotion
is disabled — but **not** while a freeze is active (**`409`**, `promote freeze is active`). Bucket create/update reject a `promotion` field — config is push-only.

### Scheduled deploy

Optional `deploy { schedule { … } }` in **`kive.conf`** builds the bucket from `workspace/` and then deploys every job, once per window opening, while the server is listening. The ticker is the same one-minute loop as hook schedules. Repeat `window { … }` when more than one opening is needed; the schedule is open when any window matches. A gap between windows is a new opening. Windows that overlap or sit against each other and stay continuously open count as one. Omit `timezone` inside `schedule` to inherit the bucket `timezone()`.

If the bucket is busy or the server is at run capacity, that tick does not consume the opening. A run that starts and then fails (build or deploy) is not retried until the next opening. The last start is stored in `.kive/deploy-schedule-state.json` so a restart during an open window does not roll out twice. Manual Build, Deploy, and `kive push --server-deploy` are not gated by these windows. `GET /api/buckets/{id}/deploy-schedule` reports whether a window is open, the next opening, and the last automatic run. The Deployments page shows that status. There is no schedule editor in the UI.

### Ownership boundary

The operator's local, Git-managed bucket is authoritative for `kive.conf`,
`workspace/`, `templates/`, and optional `promotion.conf` / `webhook.conf`. Those paths are
read-only through the server API and UI; `kive push` and source rollback are the
only remote source mutations. The source-file API only reads regular files in
`kive.conf`, `workspace/`, and `templates/` and rejects symlinks.

Server owns `bucket.json` (`project` / `name`), `data/` (including
`data/.ssh/known_hosts`), `logs/`, and `secrets/`. Bucket create/update/delete,
SSH-key upload/removal, worker trust, worker setup, build,
deploy, promote (force), probes, job controls (including stop with **`forget`**),
hooks, GC, init/upgrade, run cancellation, and all read-only catalog
views remain available remotely. The source-file API permanently excludes `data/`,
`logs/`, `secrets/`, `.ssh/`, and `tmp/`. Remotely you **cannot** run
`worker facts --generate-workers` (facts/uptime/sysstat probes only); regenerate
`workers.conf` in the local Git bucket and push.

## HTTP timeouts

Fixed server limits (not configurable via flags):

| Timeout | Value | Why |
|---------|-------|-----|
| ReadHeader | 10s | Slowloris / header stall protection |
| Read | 10m | Large push uploads |
| Write | 90s | Response write including run-log long-polls (client `timeout` up to 60s) |
| Idle | 120s | Keep-alive idle connections |
| MaxHeaderBytes | 1 MiB | Oversized request headers |

## API (prefix `/api`)

Full per-endpoint reference: open `/docs/` on a running server instance (or fetch `/openapi.yaml` with the bearer token).

| Area | Endpoints |
|------|-----------|
| Auth | `POST/DELETE /api/auth/session` |
| Buckets | `GET/POST/PUT/DELETE /api/buckets…` |
| Source settings | `GET …/settings/kive`, `…/settings/bucket`, `…/settings/job_resources/{selector}`, `…/files/{path}` (read-only); `GET …/templates`; `GET …/workspace/disabled.conf` |
| Source revisions | `GET …/source/revisions`; `POST …/source/rollback` |
| SSH key | `GET/PUT/DELETE …/secrets/ssh_key` |
| Workers | `GET …/workers`, `GET …/cat/workers` (catalog after build); `POST …/workers/{trust\|facts\|uptime\|sysstat\|setup}`; worker definitions are push-owned (`workers.conf`), catalog via build. **`setup`** installs missing deploy tools and applies the host profile as root (same as **`kive worker setup`** — [worker.md](/reference/cli/worker)) |
| Ship | `POST …/push`, `…/build`, `…/deploy`, `…/gc`, `…/run_command`, `…/hooks` → `{ "run_id" }` (exclusive). `GET …/deploy-schedule` is the read-only automatic deploy window |
| Health sample | `POST …/health_check` → `{ "run_id" }` — background sample for the Health tab; does not take the exclusive slot. Second sample is **409**; exclusive ops cancel an in-flight sample |
| Health status | `GET …/health/status`, `GET …/health/status/{job}`, `GET …/health/status/workers`, `GET …/health/status/workers/{ip}` — banner state, one Workers SSH strip, job uptime strips, and host failure history (see UI **Health** page) |
| Promotion | `GET …/promotion`; `POST …/promote`; `GET …/source/revisions/markers`; `GET`/`DELETE …/markers/{consumerId}` — [guide](/guides/bucket-promotion/) |
| Webhook | `GET …/webhook` (read-only) — [guide](/guides/failure-webhooks/) |
| Runs | `GET …/runs`, `…/runs/{id}`, long-poll `…/runs/{id}/logs?after=&timeout=`, cancel `POST …/runs/{id}/cancel` |
| Catalog | `GET …/info`, `…/cat/{workers\|jobs\|allocations\|deployments\|hooks\|ports\|kv\|certs}` — no `prometheus` resource (CLI-only: `kive cat prometheus`); `GET …/deploy-history` mirrors `kive cat deploy-history` (`jobs`, `limit`) |
| Jobs | files `GET …/jobs/{job}/files…`; `POST …/jobs/{job}/{start\|stop\|restart\|status}` → `{ "run_id" }` (`stop` accepts `forget` query/body; status is async like the other actions — poll the run, not a sync GET) |

Long-running build/deploy/health/gc/hooks/run_command/worker probes/job control: poll run status and long-poll logs.

### Push user-owned content

From a separate user-owned bucket, run local `kive build` and then:

```bash
KIVE_SERVE_TOKEN=... kive push
```

Push replaces `kive.conf` and `workspace/`, replaces `templates/` when the
pushed source has templates, removes `tmp/`,
preserves the bucket database/logs/secrets/SSH state and `.kive/` revisions,
and commits source as one bucket-scoped run. The `kive push` CLI always requests
a server build (query `build=1`); add `deploy=1` / `--server-deploy` to build
then deploy in the same worker. Extraction failure
restores the previous source; build failure keeps the new source as **current**
while **last successful** remains the prior good revision. Operators can inspect
Activity, push a fix, or `kive push rollback` / `POST …/source/rollback`.
Each accepted push retains an immutable revision and writes durable metadata
plus its terminal build result to `logs/runs/<run-id>/kive.log`. On server
startup, kive recovers interrupted push artifacts (orphan upload dirs and
incomplete rollback staging) before accepting new traffic. See
[push.md](/reference/cli/push).

### Exclusivity and cancel

| Rule | Behavior |
|------|----------|
| Per-bucket worker | At most one async worker runs per bucket. A second start for that bucket returns **`409`**. |
| Server-wide cap | At most `max_concurrent_ops` buckets may have an active **exclusive** run (default **2**). Further exclusive starts (including promote) return **`503`**. Health samples are shared and do not count. Unrelated buckets still run in isolated child processes up to the cap. Explicit `0` = unlimited. |
| Promotion | Scheduler and manual promote share the same slots. At capacity the scheduler skips quietly and retries next tick; API promote returns **`503`**. |
| Worker state | Each worker fixes its bucket globals, KV/key, and hook runtime state for its lifetime. Its stdout and stderr are captured in that run's Activity. |
| Per-bucket flock | Each worker inherits and holds `data/kive.lock` (advisory `flock`) through cleanup and forced termination. The CLI acquires the same lock for bucket-scoped commands (`init` / `server` excluded). Same-bucket overlap → CLI error **`bucket busy: another kive operation is in progress`**, or server **`409`**. |
| Cancel | `POST …/runs/{runId}/cancel` signals the worker for graceful cleanup, then force-kills it after a bounded wait. Status remains **`running`** until the worker exits, then becomes **`cancelled`**; an accepted cancel cannot later report success. |
| Run status | `running` · `succeeded` · `failed` · `cancelled` |

Cancellation first asks the isolated worker to stop so queued phases and worker
probes are skipped, retry sleeps end, and local SSH, rsync, hook, and trust
subprocesses can unwind. After the bounded grace period the server force-kills
the worker. Cancelling local transport does not prove that every remote or
detached descendant stopped: a process that daemonized, used `nohup`, or created
a new session may survive transport loss. The inherited bucket lock remains held
through graceful cleanup and forced worker termination.

### Durable run history

Server stores each accepted run under
`<bucket>/logs/runs/<run-id>/` while it is running. `server-run.json` contains status,
timestamps, errors/results, optional `initiated_by` (access token `name` from
`access-tokens.json`, or `bootstrap` for `--token` / `KIVE_SERVE_TOKEN`, or
`scheduler` for timed deploy/health/hook/promotion jobs), and audit entries;
`activity.log` contains the exact Activity output.

When a ClickHouse DSN is configured for the bucket, a completed run is inserted into
`kive.run_activity` (including `InitiatedBy` when set) and that directory is removed. The run list and log APIs then
reload from ClickHouse (run fields at startup, `activity.log` on demand). If ClickHouse
is not configured or the insert fails, the files stay on disk and those APIs read them
as before. The DSN user needs `CREATE` / `INSERT` / `DELETE` on `kive.run_activity`.

If the server stops while a run is active, the next startup marks that retained run
as failed with `server restarted before run completed`; it is never treated as a
still-running operation. Completed history follows
`log_config.run_retention_count` and `log_config.run_retention_days` on remaining
directories and on `kive.run_activity` rows.

### UI

Vanilla HTML/JS embedded in the binary.

**Can (remote):**

- Create / rename / delete buckets; upload or remove the worker SSH private key; worker trust (including force) and worker **Setup** (confirm, then install tools + host profile as root)
- Init / upgrade schema; build, deploy, health_check, gc
- Run command, hooks (`cli`), job start/stop/restart/status (including stop **forget**), worker facts/uptime/sysstat
- Read-only catalog, source files, templates, `disabled.conf`, deployments, Activity with cancel

**Cannot (edit locally + push):**

- Mutate `kive.conf`, `workspace/` (including `workers.conf` and `disabled.conf`), or `templates/`
- Regenerate `workers.conf` via `worker facts --generate-workers`
- Author jobs from templates in the UI (scaffolds stay on the local Git bucket)

UI surfaces:

- Projects / buckets
- Workers (read-only definitions plus facts, uptime, sysstat, trust, and **Setup** actions)
- Read-only source configuration plus server-owned SSH key, init/upgrade, and bucket controls
- Catalog filters
- Run command — shell on workers (`kive run_command`) with workers/labels, concurrency, health check / ignore-failure
- Hooks — run `cli` event hooks (`kive hooks <hook> [job]`) from the catalog; Activity streams output
- Deployments — ship/operate deployed jobs: tabs **Jobs** and **Rollout**
- Jobs — read-only catalog view; templates and source job changes remain in the local Git bucket and arrive through push
- Activity panel — DevTools-style logs, automatic replay of the latest retained run, and **Cancel** for the active run; one Activity stream may be visible, while the UI blocks starts only for that stream's bucket and allows unrelated buckets to run concurrently
- Health — status page at `#/buckets/<id>/health`. Same `features.observe` gate as Observe and Alerts (hides nav, **404** from health APIs, skips scheduled polls).
- Alerts — **Alerts** (firing/pending from Prometheus at `#/buckets/<id>/alerts`; URL from `observe.conf` `prometheus.url` or an allocated Prometheus job), **History** (ClickHouse `kive.alert_history` transitions at `#/buckets/<id>/alerts/history`), **Analytics** (volume, median time to resolve, and up to 100 noisiest alerts with a name filter over 24h / 7d / 30d at `#/buckets/<id>/alerts/analytics`; bars are hourly, every 8 hours, and daily), and **Runbooks** (markdown from `_prometheus/runbooks/` at `#/buckets/<id>/alerts/runbooks`). Same `features.observe` gate as Observe.
- Observe — **Logs** (ClickHouse log explorer at `#/buckets/<id>/observe/logs`; DSN from pushed `observe.conf`, auto-detected from `kive_clickhouse`, or server `--clickhouse-dsn`; `kive_node_agent` pushes logs directly to ClickHouse) and **Dashboards** (`#/buckets/<id>/observe/dashboards`: lists **job-authored dashboard pages** from `_prometheus/dashboards/*.md` (charts, compiled to ES modules) and `*.js` (tables), loads them in-app, and queries Prometheus through `GET /api/buckets/<id>/observe/prometheus` (status), `…/query`, and `…/query_range`). Plugin catalog: `GET /api/buckets/<id>/dashboards` and `…/dashboards/{job}/{slug}`. Logs, Dashboards, and Alerts are off by default. Enable them with `features { observe(true); }` in **`kive.conf`**.
- **API token** control in the top bar

Job **authoring** (manifests/Makefiles), worker definitions, disabled state, and
configuration edits happen in the local Git bucket. The UI can view that source,
but cannot mutate it.
