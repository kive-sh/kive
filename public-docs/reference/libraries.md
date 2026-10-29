---
title: Open-source libraries
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


The Kive software is dedicated to the public domain under [The Unlicense](https://github.com/kive-sh/kive/blob/main/LICENSE). Documentation is not open source and is not part of that dedication. The software stands on the open-source projects below.

Thank you to their authors and maintainers. **Versions** are pinned in [`go.mod`](https://github.com/kive-sh/kive/blob/main/go.mod). License names here are summaries from each module’s upstream `LICENSE`; treat that file as authoritative.

## Direct dependencies

Kive’s operator settings parser is implemented in-tree as package `conf` (block dialect for `*.conf` settings files).

| Library | Used for | License |
|---------|----------|---------|
| [spf13/cobra](https://github.com/spf13/cobra) | CLI commands and flags | Apache-2.0 |
| [mattn/go-sqlite3](https://github.com/mattn/go-sqlite3) | SQLite catalog (`kive.db`) via CGO | MIT |
| [tetratelabs/wazero](https://github.com/tetratelabs/wazero) | WebAssembly (`wasip1`) runtime for hooks | Apache-2.0 |
| [modelcontextprotocol/go-sdk](https://github.com/modelcontextprotocol/go-sdk) | Server `/mcp` Model Context Protocol endpoint | MIT |
| [microcosm-cc/bluemonday](https://github.com/microcosm-cc/bluemonday) | HTML sanitization | BSD-3-Clause |
| [google/uuid](https://github.com/google/uuid) | Env / run IDs | BSD-3-Clause |
| [gopkg.in/yaml.v3](https://github.com/go-yaml/yaml) | YAML parsing | MIT and Apache-2.0 (dual) |
| [jedib0t/go-pretty/v6](https://github.com/jedib0t/go-pretty) | CLI tables | MIT |
| [yuin/goldmark](https://github.com/yuin/goldmark) | Markdown rendering | MIT |
| [prometheus/prometheus](https://github.com/prometheus/prometheus) | Prometheus config / scrape helpers | Apache-2.0 |
| [pavlo-v-chernykh/keystore-go](https://github.com/pavlo-v-chernykh/keystore-go) | JKS keystores for job certs | MIT |
| [SSLMate/go-pkcs12](https://github.com/SSLMate/go-pkcs12) | PKCS#12 keystores for job certs | BSD-3-Clause |
| [golang.org/x/crypto](https://pkg.go.dev/golang.org/x/crypto) | bcrypt for `secrets` entries | BSD-3-Clause |
| [golang/snappy](https://github.com/golang/snappy) | Snappy compression | BSD-3-Clause |
| [gogo/protobuf](https://github.com/gogo/protobuf) | Protobuf support | BSD-3-Clause |
| [stretchr/testify](https://github.com/stretchr/testify) | Unit tests | MIT |
| [golang.org/x/sys](https://pkg.go.dev/golang.org/x/sys) | Low-level OS APIs | BSD-3-Clause |

## Notable transitive dependencies

Other indirect modules appear in `go.mod`; this page credits direct dependencies.

Full module graph and pinned versions: see `go.mod` / `go.sum` in the repository.
