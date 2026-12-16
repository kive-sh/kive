---
title: "Templates (`.tpl` and `.bt`)"
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


Job files may use template suffixes. Each file has **one** source form per output path:

| Form | Example | When processed |
|------|---------|----------------|
| Plain | `config.json` | copied as-is |
| `.bt` | `config.json.bt` | materialize (deploy/hooks): transpile placeholders, unwrap to plain; stored as `.bt` in `job_files` |
| `.tpl` | `config.json.tpl` | deploy: Go `text/template` render → plain |
| `.tpl.bt` | `config.json.tpl.bt` | materialize → `.tpl`, then deploy render → plain |

When both template types are needed, use **`.tpl.bt`** only — **`.bt.tpl` is invalid**.

### `.bt` placeholders

| Placeholder | Alias | Value |
|-------------|-------|-------|
| `[[job_name]]` | `[[jobname]]` | Job folder name |
| `[[bucket_id]]` | `[[bucketid]]` | Catalog bucket public id (empty when reading workspace without catalog) |
| `[[job_id]]` | `[[jobid]]` | Catalog job public id (empty when reading workspace without catalog) |
| `[[kive_git_hash]]` | `[[kivegithash]]` | Running kive binary git hash (`dev` for plain `go build`) |

Build rejects jobs with conflicting sources for the same output (e.g. `config.json` + `config.json.tpl`, or `config.json.bt` + `config.json.tpl.bt`). **Manifest** supports **`job.conf`** or **`job.conf.bt`** only (no `.tpl`). Build stores job sources **verbatim** in **`job_files`** (including `.bt` placeholders); transpile/unwrap happens when staging from SQLite.

Files ending in **`.tpl`** under **`workspace/jobs/<job>/`** are rendered at **deploy** staging time with Go **`text/template`**. Output drops the `.tpl` suffix (e.g. `config.json.tpl` → `config.json`).

Walkthrough (syntax + first template): [Tutorial: Go templates (`.tpl`)](/guides/templates-tutorial). Related: [deploy.md](/reference/cli/deploy#staging-and-rsync) · [KV namespaces](/reference/kv/namespaces) · [cli/hooks.md](/reference/cli/hooks)

---

## When rendering runs

During **`kive deploy`**, after job files are copied to `tmp/workers/<ip>/jobs/<job>/` and before rsync to the worker. Each **active allocation** gets its own render pass (per-worker KV and version context).

---

## Template data (dot context)

| Field | Type | Example |
|-------|------|---------|
| `.AllocationID` | string | Allocation catalog id (6-char `[0-9a-z]`) |
| `.Job` | string | Job name |
| `.CurrentVersion` | string | Running version on this allocation |
| `.NewVersion` | string | Target version from build |
| `.CurrentMajorVersion` | int | Major segment of `.CurrentVersion` (`2` for `2.1.0`) |
| `.NewMajorVersion` | int | Major segment of `.NewVersion` |
| `.WorkerIP` | string | Worker host |
| `.WorkerID` | string | Worker catalog id (6-char `[0-9a-z]`) |
| `.BucketID` | string | Bucket public id |
| `.Labels` | `[]string` | Worker labels |
| `.Generation` | int | Bucket deploy generation |
| `.BucketPath` | string | `/opt/kive/<bucket_id>` on worker |
| `.JobPath` | string | `/opt/kive/<bucket_id>/jobs/<job>` |
| `.Rootless` | bool | True when `ssh.use_sudo` is false (rootless Podman) |
| `.SecretDir` | string | Memory-secret directory: `/run/kive-<bucket>-<job>`, or `/run/user/1000/kive-<bucket>-<job>` when `.Rootless` |

Equivalent KV:

```text
{{ getJobWorker "version" }}
{{ get "kive/job/api/worker/10.0.0.1" "version" 0 }}
```

---

## Template functions

| Function | Usage | Notes |
|----------|-------|-------|
| `get` | `{{ get "vars/job/api" "cluster_name" 0 }}` | Namespace must be allowed; **panics** if key missing. Third argument is a relative version: `0` current, `-1` prior |
| `getOptional` | `{{ getOptional "kive/job/clickhouse" "workers" 0 }}` | Same namespace rules and version argument; returns **`""`** if key or namespace entry missing (still panics on disallowed namespace) |
| `getJob` | `{{ getJob "workers" }}` or `{{ getJob "api" "workers" }}` | Shorthand for **`kive/job/<job>`**; one argument uses the rendering job |
| `getJobOptional` | `{{ getJobOptional "rollout_order" }}` | Like **`getJob`** but returns **`""`** when missing |
| `getJobWorker` | `{{ getJobWorker "version" }}` | Shorthand for **`kive/job/<job>/worker/<.WorkerIP>`** on the current allocation |
| `getJobWorkerOptional` | `{{ getJobWorkerOptional "peer_workers" }}` | Like **`getJobWorker`** but returns **`""`** when missing |
| `getWorker` | `{{ getWorker "hostname" }}` | Shorthand for **`kive/worker/<.WorkerIP>`** |
| `getWorkerOptional` | `{{ getWorkerOptional "labels" }}` | Like **`getWorker`** but returns **`""`** when missing |
| `getSecret` | `{{ getSecret "db_password" 0 }}` | Shorthand for `secrets/job/<job>`; panics if missing. `{{ getSecret "db_password" -1 }}` is the value from before the current rotation |
| `keys` | `{{ range keys "vars/job/api" }}...{{ end }}` | List keys in a namespace |
| `split` | `{{ split "a,b" "," }}` | String → slice |
| `trim` | `{{ trim "  host  " }}` | `strings.TrimSpace` |
| `join` | `{{ join .Labels "," }}` | Slice → string |
| `upper` / `lower` | `{{ upper "hello" }}` | Case conversion |
| `add` / `sub` / `mul` / `div` | `{{ add 1 2 }}` | Integer math |
| `min` / `max` | `{{ min 128 (max 4 (div $memMB 64)) }}` | Integer bounds |
| `int` | `{{ int (get "vars/job/postgres" "memory" 0) }}` | Parse string or pass through int |
| `scrapeConfigs` | `{{ scrapeConfigs }}` | Expands catalog scrape jobs at deploy render (live allocations + ports) |
| `ruleFiles` | `{{ ruleFiles }}` | Lists assembled alert rule paths at deploy render (`rules/<job>/<file>.yaml`) |

Missing keys or disallowed namespaces **panic** at render time (deploy fails for that job), except the **optional** getters — **`getOptional`**, **`getJobOptional`**, **`getJobWorkerOptional`**, **`getWorkerOptional`** — which return an empty string when the key (or namespace entry) is missing. Disallowed namespaces still panic.

**Deploy `.tpl` only:** `get`, `getOptional`, `getJob`, `getJobOptional`, `getJobWorker`, `getJobWorkerOptional`, `getWorker`, `getWorkerOptional`, `getSecret`, `scrapeConfigs`, and `ruleFiles` are available on job templates at staging time. Among string/math helpers, **`trim`**, **`min`**, and **`max`** are deploy-only (scrape omits them; see below).

**`_prometheus/scrape.yaml.tpl`** (build time) uses a smaller context and func map. Dot fields: **`.Job`**, **`.CurrentVersion`**, **`.NewVersion`** only — **no** `.WorkerIP`, paths, or other per-allocation fields. Functions: `get`, `getJob`, `getJobOptional`, `getSecret`, `keys`, plus `split`/`upper`/`lower`/`join`, `add`/`sub`/`mul`/`div`, `int`. **Not** available: `getOptional`, worker getters (`getJobWorker`, `getWorker`, and their optional forms), `trim`, `min`/`max`, `scrapeConfigs`, `ruleFiles`. See [prometheus.md](/guides/prometheus).

Go **`text/template`** built-ins are also available: `eq`, `ne`, `lt`, `le`, `gt`, `ge`, `printf`, `and`, `or`, `not`, `len`, `index`, `range`, `if`, `define`, `template`. Syntax walkthrough: [templates-tutorial](/guides/templates-tutorial).

Hook scripts receive the same allocation context via env — see [hook-api.md](/reference/hook-api#environment-variables-hook-scripts) (`ALLOCATION_INDEX`, `CURRENT_VERSION`, `NEW_VERSION`, …).

---

## Example

**`workspace/jobs/api/config.json.tpl`:**

```json
{
  "cluster": "{{ get "vars/bucket/job/api" "cluster_name" 0 }}",
  "version": "{{ .NewVersion }}",
  "target_version": "{{ getJobWorker "version" }}",
  "worker": "{{ .WorkerIP }}",
  "hostname": "{{ getWorker "hostname" }}",
  "listen_port": "{{ get "kive/bucket" "api_http_port" 0 }}"
}
```

Populate **`vars/bucket/job/api`** via **`vars.conf`** or **`bucket.jobs*.conf`**. Use **`vars/job/api`** for hook-written values from **`post_build`**. KV written in **`pre_deploy`** is not applied to template rendering on the current deploy — use **`post_build`** or build-time vars for values consumed by `.tpl` files.

The Compose scaffold merges an operator-owned harden helper (`read_only`, `no-new-privileges`, `cap_drop: ALL`, tmpfs, `pids_limit`, `init`, nobody `user`). Relax those fields when the image cannot use them. Existing MHz `cpu` values are validation-only and must not be copied into Compose CPU fields. The Quadlet scaffold's `kube.yml.tpl` carries the same operator-owned container hardening in the pod spec (`readOnlyRootFilesystem`, dropped capabilities, nobody user, memory `emptyDir` for `/tmp` and `/run`, pids-limit annotation). See [`kive job create`](/reference/cli/job#runtime-scaffolds).

### Memory sizing (postgres-style)

**`workspace/jobs/postgres/postgresql.conf.tpl`:**

```text
{{ define "pgMemUnit" -}}
{{- $mb := int . -}}
{{- if ge $mb 1024 -}}
{{- div $mb 1024 -}}GB
{{- else -}}
{{- $mb -}}MB
{{- end -}}
{{- end }}
{{- $memMB := int (get "vars/job/postgres" "memory" 0) -}}
{{- $sharedMB := div $memMB 4 -}}
{{- $cacheMB := div (mul $memMB 3) 4 -}}
{{- $maintMB := min 2048 (div $memMB 16) -}}
{{- $workMB := min 128 (max 4 (div $memMB 64)) -}}
shared_buffers = {{ template "pgMemUnit" $sharedMB }}
effective_cache_size = {{ template "pgMemUnit" $cacheMB }}
maintenance_work_mem = {{ $maintMB }}MB
work_mem = {{ $workMB }}MB
```

Use **`{{ get (printf "kive/worker/%s" .WorkerIP) "postgres_allocation_index" 0 }}`** for per-worker metadata from build.

---

## Prometheus scrape configs

Jobs with `_prometheus/scrape.yaml` or **`scrape.yaml.tpl`** store unexpanded configs in KV at build. Template scrape files are rendered at build with the scrape func map above (job-level context — not `scrapeConfigs` or `.WorkerIP`). **`{{ scrapeConfigs }}`** expands `kive:port/*` placeholders when the prometheus job is staged.

**`workspace/jobs/kive_prometheus/prometheus.yml.tpl`:**

```yaml
global:
  scrape_interval: 15s

scrape_configs:
  - job_name: prometheus
    sample_limit: 5000
    body_size_limit: 10MB
    static_configs:
      - targets: ['127.0.0.1:9090']
{{ scrapeConfigs }}
```

See [prometheus.md](/guides/prometheus) for `_prometheus/` layout, alerts, runbooks, and dashboards.

---

## Secrets in templates

Use **`getSecret`** for values written by hooks (`PutJobSecret`) and for keys the `secrets` block materializes during build and deploy. Do not commit secrets in the workspace.

```text
password = {{ getSecret "db_password" 0 }}
```

---

## Common errors

| Symptom | Fix |
|---------|-----|
| Template panic: namespace not available | Key is outside allowed namespaces for this job — see [KV persistence](/reference/kv/persistence#who-can-read-which-namespaces) |
| Template panic: key not found | Use **`getOptional`** when upstream job KV may be empty; otherwise run hook that writes KV before deploy, or add **`vars.conf`** / **`bucket.jobs*.conf`** |
| Stale value after hook | Ensure value is written in **`post_build`** or build-time KV; `pre_deploy` runs after staging so its writes do not affect `.tpl` rendering on the same deploy |

Debugging: [debugging-deploy.md](/guides/debugging-deploy#template-kv-errors-during-stage).
