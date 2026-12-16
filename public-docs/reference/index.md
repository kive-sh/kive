---
title: Reference
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


Canonical technical documentation. Lookup by topic — not a tutorial.

**Format:** scope → schemas / flags / tables → **diagrams for complex flows** → examples → errors (CLI pages) → see also.

Reference pages keep full detail (unlike the tutorial). Use diagrams where a pipeline, dependency graph, or decision tree is easier to follow visually than prose alone.

For step-by-step learning, start with the [tutorial](/start/). For workflows, see [Guides](/guides/).

## Configuration and job model

| Document | Topic |
|----------|-------|
| [configuration](/reference/configuration) | `kive.conf`, `kive.server.conf`, `promotion.conf`, `webhook.conf`, `observe.conf`, `bucket.conf`, `vars.conf` |
| [manifest](/reference/manifest) | `job.conf` schema |
| [resources-and-placement](/reference/resources-and-placement) | Memory, CPU bounds vs reservations, selectors, worker capacity |
| [deployment-sequence](/reference/deployment-sequence) | Deployment priority, demands, `deployment_seq`, and `deployment_order` |
| [templates](/reference/templates) | `.tpl` rendering at deploy |
| [certs](/reference/certs) | TLS CA and job certificates; [CLI rotate-ca](/reference/cli/certs) |

## Project

| Document | Topic |
|----------|-------|
| [libraries](/reference/libraries) | Open-source libraries and licenses (credits) |

## KV and hooks

| Document | Topic |
|----------|-------|
| [kv/index](/reference/kv/) | KV index |
| [kv/namespaces](/reference/kv/namespaces) | Keys, layers, examples |
| [kv/persistence](/reference/kv/persistence) | Writes, purge, access rules |
| [hook-api](/reference/hook-api) | Runtime HTTP API, env vars, Python/Bun helpers |

## Observability

| Document | Topic |
|----------|-------|
| [observability/logging](/reference/observability/logging) | Log files, formats, `kive logs show`, terminal output, ClickHouse Logs UI |

## CLI

| Document | Command / topic |
|----------|-----------------|
| [cli/commands](/reference/cli/commands) | Full CLI index |
| [cli/build](/reference/cli/build) | `kive build` |
| [cli/deploy](/reference/cli/deploy) | `kive deploy` |
| [cli/certs](/reference/cli/certs) | `kive certs rotate-ca` |
| [cli/health-check](/reference/cli/health-check) | `kive health_check` |
| [cli/hooks](/reference/cli/hooks) | Hook events, `kive hooks` |
| [cli/job](/reference/cli/job) | `kive job` |
| [cli/run-command](/reference/cli/run-command) | `kive run_command` |
| [cli/worker](/reference/cli/worker) | `kive worker trust`, `kive worker facts`, `kive worker uptime`, `kive worker sysstat` |
| [cli/gc](/reference/cli/gc) | `kive gc` |
| [cli/push](/reference/cli/push) | `kive push` |
| [cli/server](/reference/cli/server) | `kive server` |
| [cli/info](/reference/cli/info) | `kive info`, `kive cat` |
