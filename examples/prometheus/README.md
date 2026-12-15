<!--
This is free and unencumbered software released into the public domain.
Anyone is free to copy, modify, publish, use, compile, sell, or distribute
this software for any purpose. See the LICENSE file (The Unlicense).
-->

# Prometheus + node_exporter

Two Compose jobs: **node_exporter** publishes host metrics and a `_prometheus/` scrape/alert pack; **kive_prometheus** is the server job that assembles scrape configs and rules at deploy.

## Prerequisites

- Bucket with at least one worker labeled `worker`
- Workers: Docker Engine + Compose plugin

## Install into your bucket

```bash
cp -R examples/prometheus/node_exporter workspace/jobs/node_exporter
cp -R examples/prometheus/kive_prometheus workspace/jobs/kive_prometheus
kive build
kive deploy --jobs node_exporter,kive_prometheus
```

Deploy both in one pass so allocation ports exist when Prometheus config is rendered. If you deploy Prometheus alone first, redeploy it after `node_exporter` is allocated.

## Verify

```bash
kive health_check --jobs node_exporter,kive_prometheus --wait --verbose
kive cat prometheus
kive job run node_exporter --target test
kive job run kive_prometheus --target test
```

Open the Prometheus UI on the worker at the reserved `kive_prometheus_http_port` and confirm a `node_exporter` target is **up**.

## Memory budget

The kive_prometheus job pins Compose `mem_limit` to the kive reservation `$M` (`kive/job/kive_prometheus/memory`, default **512 MB** = manifest min). `GOMEMLIMIT` is 80% of `$M` so Go GC runs before the cgroup OOM killer; `--storage.tsdb.retention.size` is half of `$M` to cap mmap RSS. Query and scrape caps (`query.max-samples`, `sample_limit`, `body_size_limit`) bound PromQL and a runaway target.

| Knob | At default `$M=512` |
|------|---------------------|
| `mem_limit` | 512m |
| `GOMEMLIMIT` | 409MiB (must stay below `mem_limit`) |
| `retention.size` | 256MB |
| `query.max-samples` | 2,560,000 |

If the container is OOM-killed, confirm `$M` covers the head block plus queries. To raise RAM, increase `resources.memory.max` in `job.conf`, set `job kive_prometheus { memory("…"); }` in `bucket.jobs.conf`, then `kive build && kive deploy --jobs kive_prometheus`.

## Layout

```text
examples/prometheus/
├── node_exporter/
│   ├── job.conf
│   ├── Makefile
│   ├── config.env.tpl
│   ├── docker-compose.yml.tpl
│   └── _prometheus/
│       ├── scrape.yaml
│       └── alerts/alerts.yaml
└── kive_prometheus/
    ├── job.conf
    ├── Makefile
    ├── config.env.tpl
    ├── docker-compose.yml.tpl
    └── prometheus.yml.tpl
```

Walkthrough: [kive.sh](https://kive.sh/).
