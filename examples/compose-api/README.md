<!--
This is free and unencumbered software released into the public domain.
Anyone is free to copy, modify, publish, use, compile, sell, or distribute
this software for any purpose. See the LICENSE file (The Unlicense).
-->

# Compose API

Docker Compose–backed HTTP service using the same Makefile pattern as `kive job create … --runtime=compose`, with a real image and health check.

## Prerequisites

- Bucket with at least one worker labeled `worker` (see [First deploy](https://kive.sh/start/02-first-deploy/))
- Workers: Docker Engine + Compose plugin (`docker compose version`)

## Install into your bucket

```bash
cp -R examples/compose-api/compose_api workspace/jobs/compose_api
kive build
kive deploy --jobs compose_api
```

## Verify

```bash
kive health_check --jobs compose_api --wait --verbose
kive job status compose_api
```

On the worker, Compose should show the `app` service up. HTTP probe hits `/` on the reserved `compose_api_http_port`.

## Files

| File | Role |
|------|------|
| `job.conf` | Selectors, port reservation, HTTP readiness |
| `Makefile` | `docker compose` lifecycle |
| `docker-compose.yml.tpl` | `hashicorp/http-echo` bound to the reserved port |
| `.dockerignore` | Default ignore list |

Scaffold only (placeholder image): `kive job create myapi --runtime=compose --selectors worker`.
