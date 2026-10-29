<!--
This is free and unencumbered software released into the public domain.
Anyone is free to copy, modify, publish, use, compile, sell, or distribute
this software for any purpose. See the LICENSE file (The Unlicense).
-->

# Release notes

Public snapshot of Kive, an agentless PaaS for a fixed Linux SSH fleet.

## What this snapshot contains

The CLI and server on a local bucket: `kive init`, `kive build`, `kive deploy`, plus `kive server`, `kive edit`, and `kive push`. Workers are reached over SSH and rsync. Documentation is published at https://kive.sh. Engine reference markdown ships under `public-docs/reference/`.

`snapshot/` is the push-bundle pack and unpack code.

## Changes since v0.15.0

- **UI** — the server and `kive edit` sidebars show the running release and a short git hash. Tab rows stay on one line and scroll the selected tab into view. Breadcrumbs appear only on a job page.
- **Hooks** — an SSH request can set `quiet` so remote stdout and stderr stay on the response and are left out of the hook log.

## Changes since v0.14.0

- **Buckets** — `kive init` and an omitted `ssh.use_sudo` default to rootless Podman (`use_sudo(false)`). After a successful deploy, `kive build` rejects a change to that value. A job `host_root` block requires a rootful bucket when the requirement applies; build fails otherwise.
- **Workers** — `kive worker setup` always runs as root and installs missing `python3`, `make`, `rsync`, and `podman`, enables `podman.service` and `podman.socket`, creates `/opt/kive` owned by `ssh.user`, and writes the host profile. `kive deploy` only checks that those tools exist.
- **Logs** — a removed job stays in the Logs job and allocation filters, marked removed, until `kive gc` drops its allocation. Connect listing skips a job whose `job.conf` is already gone so a leftover allocation public id does not fail the catalog.

## Changes since v0.13.0

- **Logs** — an HTTPS ClickHouse DSN aimed at a deployed `kive_clickhouse` worker presents that worker's `certs/server.crt` and `certs/server.key` from KV. ClickHouse with `verificationMode=strict` accepts the query. Other HTTPS DSNs still use the bucket CA only. A worker that has not written its certificate yet still reports that ClickHouse is starting.

## Changes since v0.12.1

- **Deploy** — a job `upgrade_after` block rolls that job immediately after another job on an existing install, without changing `deployment_seq`. A first install keeps demand order. `--jobs` adds the upstream job when it still needs a rollout. Kits that use it set `min_kive_version("0.13.0")`.
- **Deploy** — `kive deploy` runs worker setup before the generation bump, installing missing tools and applying the host profile from `kive.conf` `host_profile`. `overcommit_memory("unmanaged")` leaves overcommit alone so several buckets can share a worker. `kive worker setup` does the same work without a deploy. A job `host_profile` block only checks the worker.

## License

Source code in this snapshot is dedicated to the public domain under [The Unlicense](LICENSE).

## Not in this snapshot

Unit tests, integration tests, and UI automation are not published with the snapshot.

## Install

GitHub Releases for the published tag attach prebuilt binaries (`linux` / `darwin`, `amd64` / `arm64`) as `.tar.gz` archives plus `SHA256SUMS`. Build from this tree with `make build` when you need a custom revision.
