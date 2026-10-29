<!--
This is free and unencumbered software released into the public domain.
Anyone is free to copy, modify, publish, use, compile, sell, or distribute
this software for any purpose. See the LICENSE file (The Unlicense).
-->

# Kive examples

Minimal job trees you can copy into a bucket’s `workspace/jobs/`. Each stack assumes you already completed [First deploy](https://kive.sh/start/02-first-deploy/) (bucket init, SSH worker, `kive build` / `kive deploy`).

| Stack | Directory | Job name(s) | Worker needs |
|-------|-----------|-------------|--------------|
| Compose API | [`compose-api/`](compose-api/) | `compose_api` | Docker + Compose plugin |
| systemd service | [`systemd-service/`](systemd-service/) | `systemd_service` | Passwordless `sudo` for systemctl/install |
| Prometheus | [`prometheus/`](prometheus/) | `node_exporter`, `prometheus` | Docker + Compose plugin |

Full walkthrough: [kive.sh](https://kive.sh/).

Job folder names must be lowercase with optional underscores (no hyphens). Copy each example’s job directory as shown in its README.
