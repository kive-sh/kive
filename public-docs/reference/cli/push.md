---
title: kive push
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


Included in `make build`.

Push a user-owned bucket into an existing `kive server` bucket:

```bash
# push.conf at bucket root (before init when possible):
#   push {
#     server("https://kive.example");
#     bucket_id("k7m2p9");
#   };
kive init
# edit workspace/ and templates/
KIVE_SERVE_TOKEN=... kive push
```

The local `data/kive.db` is a disposable build artifact. **`kive push` always
runs a local catalog build first**, which records catalog metadata, a
bundle-format version, and the producing binary's Git hash. Push then uploads
an uncompressed tar (`application/vnd.kive.bundle+tar`) whose
members are `bundle.json` (bundle version and producer git hash),
`kive.conf`, `workspace/workers.conf`, optional `workspace/bucket.conf`,
`workspace/disabled.conf`, `workspace/bucket.jobs*.conf`, `promotion.conf`,
`webhook.conf`, `observe.conf`, plus the source trees `workspace/jobs/**`,
optional `templates/**`, and optional `workspace/commands/*.sh`. The server
installs those files from the tar. Job, template, and command files are not
catalog blobs. Deploy and the UI read `workspace/jobs/` after install. Local
KV, CA keys, and runtime state are not transferred. Server `secrets/` stays
preserved. **`kive certs rotate-ca`** edits only the local bucket's CA, so a
push does not rotate the server bucket. Run that command on the server bucket
itself. There is no server API for CA rotation.

## Replacement behavior

The target bucket must already exist. Push authoritatively replaces:

- `kive.conf`
- `workspace/`
- `templates/`
- `promotion.conf` when present in the local bucket (optional block conf; omitted means leave
  the server copy unchanged — [bucket promotion](/guides/bucket-promotion/))
- `webhook.conf` when present in the local bucket (optional block conf; one or more
  `webhook { }` blocks; omitted means leave the server copy unchanged; lone empty
  `url` disables notifications for the bucket —
  [run webhooks](/guides/failure-webhooks/))

```text
# promotion.conf
promotion {
  enabled(true);
  source_bucket_id("k7m2p9");
  soak(24);
  soak_unit("hours");
  selection("latest");
};
```

```text
# webhook.conf
webhook {
  url("https://hooks.example/kive/prod");
  events("run.failed");
};
```

```text
# push.conf — local only; target server URL + bucket (not uploaded)
push {
  server("https://kive.example");
  bucket_id("k7m2p9");
};
```

Full fields: [configuration — promotion.conf / webhook.conf / push.conf](/reference/configuration/#promotionconf-webhookconf-and-pushconf-bucket-root).
It preserves server-owned state:

- `data/`, including the server catalog, identity, KV, deployment history, and `data/.ssh/known_hosts`
- `logs/`
- `secrets/`
- `bucket.json` (`project` / `name` only)
- `.kive/` (immutable source revisions)

`tmp/` is removed, and `templates/` is installed only when the pushed source has
templates. Other non-reserved root entries are removed. Arbitrary
Git-root files and executable modes are not part of the bundle. After a push
installs `promotion.conf`, the running server reloads it without restart.

After the filesystem commit the server always runs a catalog build and streams
Activity logs back to the CLI until the run ends. Add `--server-deploy` to also
deploy in the same push run:

```bash
# server build then deploy in the same push run + stream logs
KIVE_SERVE_TOKEN=... kive push --server-deploy
```

The server catalog build and optional deploy run **on the server** inside the
push worker; they are not a substitute for the local build that **`kive push`**
always runs first to produce the upload bundle.

If extraction fails, the previous source tree is restored. If a requested server
build fails, the new source remains installed as **current** while
**last successful** stays pointed at the prior good revision. Inspect the run in
Activity, then either fix the user-owned bucket and push again, or roll back:

```bash
KIVE_SERVE_TOKEN=... kive push rollback
```

If the server process stops mid-push, the next `kive server` start recovers
orphan upload directories and incomplete rollback staging before accepting traffic.

## Source revisions

Every accepted push retains an immutable revision keyed by the SHA-256 of the
uploaded tar under `.kive/source-revisions/<hash>/bundle.tar`. Optionally attach a human-readable
overall version with `--label` (unique among retained revisions in the bucket):

```bash
KIVE_SERVE_TOKEN=... kive push --label v1.2.3
```

The label travels with the revision through server build, deploy history, and
bucket promotion so the same overall version is visible across environments.
Content identity remains the push hash; the label is a display and tracking alias.
Once set for a content hash, the label is immutable — identical re-pushes may
omit `--label` (keeps the existing value) or repeat the same label, but cannot
change it. An unlabeled revision may still receive a first label on re-push.

The server tracks:

| Pointer | Meaning |
|---|---|
| `current` | Live source tree after the latest commit |
| `last_successful` | Latest revision whose server-side build succeeded |

List them:

```bash
KIVE_SERVE_TOKEN=... kive push revisions
```

`kive push rollback` atomically restores a retained revision (default:
`last_successful`; optional `--revision <hash>`), rebuilds the server catalog,
and writes an audited run. It does not deploy. The server retains revisions
pinned by deploy/promotion history, consumer markers (successful promotes), and
downstream peer promotion references; with **no markers**, it also keeps the
newest **50** revision artifacts. It never prunes `current` or `last_successful`.

If the bucket already has consumer **markers** and **50** distinct promotable
(`succeeded` + `changed`) deploy-history revisions, the server **rejects** further
pushes (**409**) until you promote, delete markers, or GC reduces that set.

## Ownership and operations

Push and source rollback are the only server APIs that change user-owned source
(including optional `promotion.conf` and `webhook.conf`). The UI and remaining API
expose source, promotion, and failure-webhook config as read-only. They still
manage server-owned bucket metadata (`project` / `name` in `bucket.json`), SSH
private keys, `data/.ssh/known_hosts`, catalog/runtime state, and operational actions
such as trust, build, deploy, force promote, health checks, hooks, job control,
snapshots, GC, and init/upgrade.

Worker facts over the server API only reports facts; it cannot generate or update
`workspace/workers.conf`. To refresh worker definitions, run local
`kive worker facts --generate-workers`, commit the result, build, and push.

## Durable push history

Every accepted push is an asynchronous server run. Its live output appears in
Activity, while durable structured history is written to
`logs/runs/<run-id>/kive.log`. The terminal event records the SHA-256 hash of
the exact uploaded bundle, producer build hash, bundle version, current and
last-successful revision pointers, timestamp, build result, and exit status for
success, validation/extraction failure, cancellation, and build failure.
The CLI long-polls Activity logs until the run ends.

## Flags and authentication

| Flag / bucket | Description |
|---|---|
| `push.conf` `server` | Required server base URL (no positional URL or `--server` flag) |
| `push.conf` `bucket_id` | Required existing server bucket id (6-char `[0-9a-z]`; no `--bucket` flag) |
| `--token` / `KIVE_SERVE_TOKEN` | Server bearer token |
| `--timeout` | Total upload and server follow-on timeout; default `30m` |
| `--server-deploy` | After the server build, also deploy (same push worker) and stream logs |
| `--label` | Optional overall version label for this revision; unique among retained revisions when set |
| `--ca-cert` | PEM CA bundle path; merged into the OS trust store for HTTPS to `push.conf` `server` (private or self-signed server certs) |
| `--skip-tls-verify` | Skip TLS certificate verification (insecure; mutually exclusive with `--ca-cert`) |

Subcommands `revisions` and `rollback` also read `server` and `bucket_id` from
`push.conf`. `rollback` accepts optional `--revision <hash>`. They accept the
same `--ca-cert` and `--skip-tls-verify` flags as the main command.

By default TLS uses the operating system trust store. Point `--ca-cert` at the CA
(or server certificate) that signed the server's `--tls-cert`, or use
`--skip-tls-verify` only for ad hoc debugging. Credentials must not be
placed in the server URL. The server rejects incompatible bundle
versions, unsafe paths, excessive entries, oversized
payloads, and pushes attempted while that bucket already has an active run
(`409`). Runs on unrelated buckets do not conflict.

## Build identity

`make build` embeds the current Git hash in the binary. `kive init` and
`kive build` record their binary hashes in the bucket row, and `kive info`
shows the running, initializer, and content-producer hashes. Compatibility is
decided by the bundle-format version and structural validation, not by requiring
client and server Git hashes to be identical.
