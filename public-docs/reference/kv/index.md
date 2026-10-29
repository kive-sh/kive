---
title: KV store
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


Kive configuration and secrets live in an in-memory **KV store** backed by SQLite (`key_value` table). **Build**, **deploy**, **hooks**, and **templates** read and write KV.

| Document | Use when |
|----------|----------|
| [namespaces.md](/reference/kv/namespaces) | Which keys exist, how to set/read them, examples (includes `kive/prometheus` scrape catalog) |
| [persistence.md](/reference/kv/persistence) | When writes commit, purge rules, access control |

Inspect from the CLI:

```bash
kive cat kv
kive cat kv --jobs api --active
kive cat kv get kive/job/api version
kive cat kv get --reveal secrets/job/api db_password
```

Related: [cli/hooks](/reference/cli/hooks) · [templates](/reference/templates) · [cli/build](/reference/cli/build) · [observability/logging](/reference/observability/logging)
