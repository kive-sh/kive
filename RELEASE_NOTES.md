<!--
This is free and unencumbered software released into the public domain.
Anyone is free to copy, modify, publish, use, compile, sell, or distribute
this software for any purpose. See the LICENSE file (The Unlicense).
-->

# Release notes

## v0.18.5

- **Observe dashboards** — dashboard plugins and the UI kit run inside the sandboxed iframe, including styles. Prometheus queries stay on the parent through an allowlisted RPC, the frame follows the parent light and dark theme, and navigation stays inside the bucket.
- **Certificate metrics** — the remote-write push retries when SQLite reports the database is locked, instead of failing the deploy.

## v0.18.4

- **Deploy hooks** — after each job's hooks persist KV, the in-process hook runtime restarts on the renewed catalog transaction. Previously later jobs' hooks hit a committed transaction and `GET /kv` returned `Internal server error`.
- **Run audit** — runs record `initiated_by` (the access token name, `bootstrap`, or `scheduler`) in the run manifest, the API, and the ClickHouse `run_activity` table.
- **Deploy durability** — `applied_hash` is kept until deploy stops disabled allocations, and the batch intent is held through post-batch health checks.
- **Access tokens** — tokens accept an optional expiry, and creating a token purges expired tokens; token create, revoke, and expiry purge are written to the server log with the acting token name (secrets are never logged).
- **Server auth** — the connect certificate bundle requires the operate scope; UI sessions carry token scopes; sandboxed dashboard RPC uses allowlists; auto `observe.conf` prefers the `kive_observe` Prometheus credentials.
- **Server UI** — Overview run rows use a monospace font and align the title, actor, status badge, and timestamp.

## v0.18.3

- **Deploy durability** — deploy-time SQLite uses synchronous FULL with immediate transaction locks; batch intents persist promote, KV, and generation steps so a crashed or interrupted deploy can resume safely.
- **Server tokens** — bootstrap `--token` remains full admin; scoped API tokens with route and MCP checks; session cookies bind to token id; `POST` / `GET` / `DELETE` `/api/tokens` on the control plane.
- **Observe dashboards** — dashboard bundles run in a sandboxed iframe (`allow-scripts` only) and receive kit context over `postMessage` without granting the bundle live `kit.api` access.

## v0.18.2 — first release on kive-sh

First open-source release under the [kive-sh](https://github.com/kive-sh) organization.

- **Engine** — this repository (`kive-sh/kive`): CLI and server only; tests and private tooling stay on `kive-sh-private/kive-go`.
- **Docs** — https://kive-sh.github.io/kive_docs/
- **Kits** — public job archives on `kive-sh/postgres`, `kive-sh/zookeeper`, `kive-sh/kive_server`, and `kive-sh/observable` (GitHub Releases per job).

## What this snapshot contains

Public snapshot of Kive, an agentless PaaS for a fixed Linux SSH fleet.

The CLI and server on a local bucket: `kive init`, `kive build`, `kive deploy`, plus `kive server` and `kive push`. Workers are reached over SSH and rsync. Engine reference markdown ships under `public-docs/reference/`.

`snapshot/` is the push-bundle pack and unpack code.

## Highlights (v0.18.x)

- **CLI** — use **`kive server`** for the ops browser UI (`kive edit` removed).
- **Deploy** — `kive deploy` runs worker setup before the generation bump (same work as **`kive worker setup`** for missing tools and host profile).
- **Workers** — deploy and setup pin SSH host keys only for workers not already in `known_hosts`.
- **Alerts** — `webhook.conf` can subscribe to `alert.firing` and `alert.resolved` via the Observe sampler.

## License

Source code in this snapshot is dedicated to the public domain under [The Unlicense](LICENSE).

## Not in this snapshot

Unit tests, integration tests, and UI automation are not published with the snapshot.

## Install

GitHub Releases for this tag attach prebuilt binaries (`linux` / `darwin`, `amd64` / `arm64`) as `.tar.gz` archives with `.sha256` sidecars. Build from this tree with `make build` when you need a custom revision.