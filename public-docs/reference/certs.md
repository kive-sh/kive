---
title: TLS certificates
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->


Kive generates a bucket **certificate authority (CA)** at init and **per-job TLS certificates** at build time. Material is stored in the **KV store**, then copied to workers during **deploy** under each job’s `certs/` directory.

Related: [configuration.md](/reference/configuration) · [build.md](/reference/cli/build#certificates) · [deploy.md](/reference/cli/deploy#staging-and-rsync) · [KV persistence](/reference/kv/persistence)

---

## Overview

```text
kive init
  └── secrets/ca.crt, ca.key          (bucket signing CA, long-lived)
  └── secrets/ca-trust.crt            (trust bundle — append-only PEM chain)

kive build
  └── BuildCerts
        ├── generated leaves: signed with CA
        ├── external leaves: copied from workspace/jobs/<job>/certs/
        └── KV: kive/job/<job>/worker/<ip>/certs/<name>.{crt,key}
        └── KV: kive/worker/certs/ca.crt        (signing CA PEM)
        └── KV: kive/worker/certs/ca-trust.crt  (trust bundle for workers)

kive deploy
  └── tmp/workers/<ip>/jobs/<job>/certs/
        ├── <name>.crt, <name>.key, <name>.pem
        └── ca-trust.crt
  └── rsync → /opt/kive/<bucket_id>/jobs/<job>/certs/
```

| Layer | Location | Purpose |
|-------|----------|---------|
| **Signing CA** | `<bucket>/secrets/ca.crt`, `ca.key` | Signs job leaf certificates (replaced in rotation phase 2) |
| **Trust bundle** | `<bucket>/secrets/ca-trust.crt` | Append-only PEM chain trusted by apps on workers |
| **Build / KV** | `kive/job/<job>/worker/<ip>/certs/*`, `kive/worker/certs/ca-trust.crt` | Canonical PEM storage between build and deploy |
| **Worker disk** | `/opt/kive/<bucket_id>/jobs/<job>/certs/` | What your app/Makefile reads at runtime |

**Generated** certificates are **not** checked into the workspace — declare them in **`job.conf`** and kive creates keys and PEMs. **External** (BYO) certificates live under **`workspace/jobs/<job>/certs/`** and are copied into KV at build (see [External certificates](#external-certificates)).

`<name>.pem` on the worker is the certificate followed by the private key, mode `0600`. `.crt` stays `0644` and `.key` stays `0600`.

`pkcs12(true)` and `jks(true)` also stage `<name>.p12` / `<name>.jks` (mode `0600`) during deploy. Both require `keystore_secret("…")` naming a key in `secrets/job/<job>`; `keystore_alias("…")` defaults to the cert name. StarRocks FE uses `jks(true)` with `ssl_keystore_password`.

---

## Bucket CA (`kive init`)

On first **`kive init`**, kive creates:

| File | Description |
|------|-------------|
| `secrets/ca.crt` | Self-signed signing CA certificate |
| `secrets/ca.key` | CA private key (PKCS#1 RSA) |
| `secrets/ca-trust.crt` | Trust bundle — one or more CA PEMs apps should trust (created from `ca.crt` when missing) |

Defaults:

- **Subject CN** = bucket ID
- **TTL** = 10 years (`10 × 365` days)
- **Key size** = 4096-bit RSA (1024 in test mode)
- **Basic constraints** = CA, path length 0 (signs end-entity certificates only)
- **Key usage** = certificate signing and CRL signing

If only one of `ca.crt` / `ca.key` exists, init fails — both must be present or both absent. Re-running **`kive init`** leaves an existing pair unchanged, including CAs minted before this profile.

Generated leaf certificates (not external PEMs) set extended key usage to TLS server auth and TLS client auth. Key usage stays key encipherment and digital signature. Leaves already in KV keep their current bytes until renewal regenerates them.

On init or upgrade, if `secrets/ca-trust.crt` is missing, kive copies `secrets/ca.crt` into it.

The signing CA PEM is copied into KV at **`kive/worker/certs/ca.crt`** on every build (for signing at build time). The trust bundle is synced to **`kive/worker/certs/ca-trust.crt`** (duplicate PEM blocks are removed on sync). Deploy stages **`ca-trust.crt`** on workers — not `ca.crt`.

### CA expiry: warning vs error

During **`kive build`**, kive reads **`secrets/ca.crt`** and evaluates expiry **before** **`BuildCerts`** runs. **`kive cat certs`** uses the same **`certs_renewal_buffer`** from **`kive.conf`** for the CA **`status`** column.

| CA state | `kive cat certs` `status` | `kive build` |
|----------|----------------------------|---------------|
| **`now` > `NotAfter`** | `expired` | **Fails** — `bucket CA certificate (secrets/ca.crt) expired on <RFC3339>` |
| Within **`certs_renewal_buffer`** days of expiry (and not yet expired) | `expiring` | **Warning** on stderr — build continues |
| Invalid or unreadable PEM | `invalid` | **Warning** on stderr — build continues |
| Outside the renewal window | `ok` | No message |

**Expiring warning** (stderr):

```text
warning: bucket CA certificate (secrets/ca.crt) expires in 5 days on 2026-07-09T12:00:00Z (certs_renewal_buffer=10 days)
```

**Expired error** (build aborts before leaf cert generation):

```text
bucket CA certificate (secrets/ca.crt) expired on 2026-06-01T12:00:00Z
```

**Invalid CA warning**:

```text
warning: bucket CA certificate (secrets/ca.crt) is invalid or unreadable
```

Renewal window (same as leaf certs):

```text
expiring when:  now >= NotAfter - (certs_renewal_buffer days)
expired when:   now > NotAfter
```

When **`certs_renewal_buffer`** is **`0`**, there is no **`expiring`** phase — the CA stays **`ok`** until **`NotAfter`**, then **`kive build`** fails with the expired error. **`kive cat certs`** shows the same transition.

Unlike **leaf** certificates, the bucket CA is **never auto-regenerated** at build time. A warning means **plan rotation** with **`kive certs rotate-ca`** before **`NotAfter`**.

Inspect first:

```bash
kive cat certs                 # scope=ca row shows not_after, days_left, status
kive certs rotate-ca status    # signer, trust bundle, and any pending CA
```

### Rotating the CA (zero-downtime)

**`kive certs rotate-ca`** rotates the bucket TLS signing CA (`secrets/ca.crt` / `ca.key`). It does not rotate a vendor job-signing CA (`kive job sign`). The command only edits the local bucket's `secrets/`. It does not run build or deploy, and there is no server API. **`kive push` does not upload CA keys**, so it cannot rotate a bucket hosted on **`kive server`**. Run the command on that server bucket (its own `secrets/` directory).

Replacing **`secrets/ca.crt`** changes the signing CA hash. The next **`kive build`** regenerates **all** generated job leaf certificates (after the CA expiry check passes). External (`external(true)`) certificates are not re-signed.

The new CA uses the same profile as **`kive init`**: bucket-id common name, 10-year TTL, 4096-bit RSA (1024 in test mode), CA path length 0. **`prepare`** writes **`secrets/ca.next.crt`** (`0644`) and **`secrets/ca.next.key`** (`0600`). The private key stays in `secrets/` and is never copied to KV.

**Phase 1 — trust expansion** (signing CA unchanged):

```bash
kive certs rotate-ca prepare
kive build
kive deploy
```

Workers receive an expanded `ca-trust.crt` (old + new CA). Leaf certs are still signed by the old CA. Do not **`activate`** until that deploy has reached every allocation.

**Phase 2 — signing activation**:

```bash
kive certs rotate-ca activate
kive build    # regenerates generated leaf certs
kive deploy
```

Workers get new leaf certs; trust already includes the new CA. The previous public CA stays in **`secrets/ca-trust.crt`**.

**Abort** before activate:

```bash
kive certs rotate-ca abort
kive build && kive deploy   # only if phase 1 was already deployed
```

**Phase 3 — cleanup** (after the old CA is unused):

```bash
kive certs rotate-ca cleanup            # drop CAs that are already expired
kive certs rotate-ca cleanup --retire   # also drop still-valid old CAs
kive build && kive deploy
```

**`cleanup --retire`** refuses while any generated leaf in KV (`kive/job/<job>/worker/<ip>` `certs/*.crt`) is not signed by the current CA. External leaves are ignored. Run **`kive build`** and **`kive deploy`** first so every allocation is on the new signer.

If the old CA is **already expired**, **`kive build`** fails until the signing pair is replaced, so you cannot build between the phases. Run **`prepare`** and **`activate`** back to back, then build and deploy. Workers that have not updated yet will reject peers that have — a brief trust gap. **`kive certs rotate-ca status`** reports `signing_expired: true` in that case. If the CA is only **expiring**, build prints a warning and still runs — finish both phases before **`NotAfter`**.

Plan a rolling **`kive deploy`** so every allocation picks up the new trust chain. Point applications at **`certs/ca-trust.crt`** (not `ca.crt`).

#### Hot-reload jobs (`restart_policy: "reload"`)

Jobs that can reload TLS without a full restart should use:

```text
  restart_policy("reload");
  restart_globs("certs/*.key");

```

| Rotation phase | Files that change | Deploy action |
|----------------|-------------------|---------------|
| Phase 1 (`prepare`, trust only) | `certs/ca-trust.crt` | **`make reload`** — no `.key` change |
| Phase 2 (`activate`, new leaves) | `certs/tls.crt` + `certs/tls.key` | **`make restart`** — `*.key` matches `restart_globs` |

If your app can hot-reload both cert and key, omit `certs/*.key` from `restart_globs` so all cert-path changes use **reload**.

Example Makefile reload targets:

```makefile
# Prometheus (--web.enable-lifecycle)
reload:
	curl -sf -X POST http://127.0.0.1:$(PROM_PORT)/-/reload

# Generic: re-read ca-trust.crt + leaf certs from disk
reload:
	kill -HUP $$(cat ./data/pid)
```

Jobs with **`restart_policy: "always"`** (default) fully restart on any cert change — no special config needed.

### One-shot CA replacement (downtime acceptable)

For buckets that can tolerate brief trust gaps, skip the deploy between phases:

```bash
kive certs rotate-ca prepare
kive certs rotate-ca activate
kive build
kive deploy    # push new leaf certs + ca-trust.crt to workers
```

---

## Job manifest (`certs`)

Add a **`certs`** map to **`workspace/jobs/<job>/job.conf`**. Each key is a cert **name** (used for filenames and KV keys).

```text
  selectors("worker");
    certs {
    tls {
      pkcs8(false);
      one(false);
      subject {
      common_name("api.internal");
      };
    };
    client {
      pkcs8(true);
      one(true);
      subject {
      common_name("api-cluster");
      organization("Acme Inc");
      organizational_unit("Platform");
      country("US");
      province("CA");
      locality("San Francisco");
      };
    };
    vendor {
      external(true);
    };
  };

```

| Field | Default | Meaning |
|-------|---------|---------|
| `external` | `false` | `true` → BYO PEMs from `jobs/<job>/certs/<name>.{crt,key}` (no CA sign / no auto-renew); cannot combine with `pkcs8`, `one`, or `subject` |
| `subject.common_name` | (required for generated) | X.509 subject CN |
| `subject.organization` | (empty) | X.509 subject O |
| `subject.organizational_unit` | (empty) | X.509 subject OU |
| `subject.country` | (empty) | X.509 subject C |
| `subject.province` | (empty) | X.509 subject ST |
| `subject.locality` | (empty) | X.509 subject L |
| `pkcs8` | `false` | `true` → private key PEM type **`PRIVATE KEY`** (PKCS#8); `false` → **`RSA PRIVATE KEY`** (PKCS#1) |
| `one` | `false` | `true` → **one shared** cert/key pair copied to every allocation; `false` → **per-worker** cert (SANs include that worker’s IP) |
| `pkcs12` | `false` | `true` → also stage `<name>.p12` (mode `0600`) on deploy. Requires `keystore_secret`. |
| `jks` | `false` | `true` → also stage `<name>.jks` (mode `0600`) on deploy. Requires `keystore_secret`. |
| `keystore_secret` | (required with `pkcs12` or `jks`) | Password key in `secrets/job/<job>`. The secret must be non-empty at deploy. |
| `keystore_alias` | cert name | JKS entry alias. |

All `subject.*` fields besides `common_name` are optional — omit any that don't apply and they are left blank on the generated certificate.

### External certificates

Bring your own leaf PEMs when a vendor or public CA already issued them:

1. Declare the name with **`external(true)`** only (no `pkcs8` / `one` / `subject`).
2. Place **`workspace/jobs/<job>/certs/<name>.crt`** and **`<name>.key`** (RSA PEM: `CERTIFICATE` + `RSA PRIVATE KEY` or PKCS#8 `PRIVATE KEY`).
3. **`kive build`** validates the PEMs and writes the **same** bytes to every allocation’s KV namespace (`certs/<name>.{crt,key}`).
4. **`kive deploy`** stages them like generated certs (including `ca-trust.crt`).

| Property | Behavior |
|----------|----------|
| CA signing | **None** — PEMs are copied as-is |
| Auto-renewal | **None** — replace files and rebuild when they expire |
| Per-worker SANs | N/A — one shared pair for all allocations |
| Workspace `certs/` | **Not** part of `job_files` / main job rsync; only the KV cert pipeline deploys them |
| `kive cat certs` | Shows external leaves from KV (status from PEM `NotAfter`) |

Missing or invalid PEMs fail **`kive build`**.

### Per-worker vs shared (`one`)

| `one` | Behavior |
|-------|----------|
| `false` (default) | Each allocation gets its own key pair. Leaf cert **IP SANs**: `127.0.0.1` + that worker’s IP. |
| `true` | One cert is generated (using the first worker in the allocation set) and the **same** `.crt`/`.key` PEMs are written to every worker namespace. SANs include `127.0.0.1` and **all** allocated worker IPs. Use for cluster-wide identities (e.g. mutual TLS where all nodes present the same cert). |

Certs are generated for **all non-removed allocations** (active and disabled). Disabled allocations still receive KV material on build; deploy stages it without starting the process.

### Removing certs

Delete the **`certs`** block from the manifest (or remove a name). The next **`kive build`** purges matching **`certs/*`** keys from affected allocation namespaces.

---

## Bucket configuration (`kive.conf`)

Leaf certificate lifetime and renewal are controlled in **`kive.conf`**:

```text
certs_ttl(60);
certs_renewal_buffer(10);
```

| Field | Default in code | Purpose |
|-------|-----------------|--------|
| `certs_ttl` | `60` (days) if unset or `0` | Validity period for **newly generated** leaf certificates |
| `certs_renewal_buffer` | `10` if unset | Regenerate a stored cert when within this many days of `NotAfter` (`0` = only after expiry) |

### Auto-rotation at build time

Rotation is **not** a background daemon. **`kive build`** checks each stored leaf cert and regenerates when:

1. **Missing** — no `certs/<name>.crt` or `.key` in KV  
2. **CA changed** — `secrets/ca.crt` hash differs from last promoted build  
3. **Manifest changed** — `certs` section hash differs (`build_certs` namespace)  
4. **Expiring soon** — `now >= NotAfter - certs_renewal_buffer` (see below)

If none apply, existing PEMs are **reused** (repeat builds without config changes do not churn certificates).

**Renewal buffer math**

```text
regenerate when:  now >= cert.NotAfter - (certs_renewal_buffer days)
                 (or now >= NotAfter when buffer is 0)
```

| `certs_renewal_buffer` | Effect |
|------------------------|--------|
| `10` | Regenerate when within **10 days** of expiry (recommended for scheduled builds) |
| `0` | Regenerate only **after** `NotAfter` has passed |

If **`certs_renewal_buffer` ≥ `certs_ttl`**, every leaf cert is always in the renewal window (regenerated on each **`kive build`**).

Set both values explicitly in `kive.conf`. Example from [configuration.md](/reference/configuration):

```text
certs_ttl(60);
certs_renewal_buffer(10);
```

### Operational rotation workflow

Schedule regular **`kive build`** (cron/CI). When the renewal buffer triggers, build writes new PEMs to KV. **`kive deploy`** then rsyncs them to workers.

```bash
kive build
kive deploy --dry-run   # optional: see if rollout needed
kive deploy
```

After deploy, apps read updated files from:

```text
/opt/kive/<bucket_id>/jobs/<job>/certs/<name>.crt
/opt/kive/<bucket_id>/jobs/<job>/certs/<name>.key
/opt/kive/<bucket_id>/jobs/<job>/certs/ca-trust.crt
```

Restart or reload the job if it caches TLS material (e.g. **`make restart`** on the next deploy wave, or your own hook).

### Prometheus metrics (optional)

When a **prometheus** job ships `prometheus.yml` or `prometheus.yml.tpl`, **`kive deploy`** (after commit) pushes certificate expiry gauges to Prometheus remote write (`/api/v1/write`). Push runs **only at deploy**, not at **`kive build`**. Failures are **best-effort** — logged, deploy still succeeds. Transient failures (503, other 5xx, network errors) are retried up to 5 times with backoff (2s–15s) because Prometheus may not accept remote write immediately after rollout.

| Metric | Meaning |
|--------|---------|
| `kive_cert_not_after_seconds` | Unix timestamp of certificate `NotAfter` |
| `kive_cert_expiring` | `1` when within `certs_renewal_buffer` of expiry (same window as build renewal) |
| `kive_cert_expired` | `1` when past `NotAfter` |

Labels: `scope` (`ca` or `job`), `job`, `worker`, `cert`, `common_name`, `status`.

**Remote write URL** — auto-discovered from the **prometheus** job in the workspace: the first non-removed allocation IP and **`prometheus_port_http`** are used to reach `https://<worker>:<port>/api/v1/write`. No `kive.conf` setting; if there is no prometheus job with server config or no allocation, push is skipped.

**TLS trust** — kive verifies the Prometheus server certificate with the host system roots plus the local bucket's **`secrets/ca-trust.crt`** bundle. Keep the CA that signs the Prometheus leaf certificate in this bundle; verification still requires the allocation IP to appear in the certificate's IP SANs.

**Authentication** — when **`secrets/job/kive_prometheus`** contains **`admin_username`** and **`admin_password`** (same credentials used for the Prometheus web UI), kive sends HTTP Basic auth on remote write. If neither key exists, push is unauthenticated (legacy). If only one is set, push fails with a log message. Set secrets via **`pre_deploy`** / hooks or inspect with:

```bash
kive cat kv get secrets/job/kive_prometheus admin_username --reveal
kive cat kv get secrets/job/kive_prometheus admin_password --reveal
```

Prometheus must run with **`--web.enable-remote-write-receiver`**. Deploy also writes embedded cert alert rules to **`rules/kive/certs.yaml`** on the prometheus worker. See [prometheus.md](/guides/prometheus#certificate-alerts).

---

## Where certificates live

### KV (after build)

| Namespace | Keys |
|-----------|------|
| `kive/worker` | `certs/ca.crt`, `certs/ca-trust.crt` |
| `kive/job/<job>/worker/<ip>` | `certs/<name>.crt`, `certs/<name>.key` |

Inspect:

```bash
kive cat certs --jobs api
kive cat certs --workers 10.0.0.1
kive cat kv get kive/job/api/worker/10.0.0.1 certs/tls.crt   # raw PEM (truncated in list)
```

Hooks and templates may read PEMs from the allocation namespace (prefer **file paths on the worker** for large certs in production).

### Worker filesystem (after deploy)

During deploy staging, **`updateCerts`** writes:

```text
tmp/workers/<ip>/jobs/<job>/certs/
├── <name>.crt    # mode 0644
├── <name>.key    # mode 0600
├── <name>.p12    # mode 0600, when pkcs12(true)
├── <name>.jks    # mode 0600, when jks(true)
└── ca-trust.crt
```

Deploy creates the worker-side **`certs/`** directory before syncing the job, excludes and protects that directory from the job-tree rsync, then runs a filtered certificate pass. The second pass updates PEM contents with **`--inplace`** and removes obsolete certificate files without replacing the **`certs/`** directory inode, so a live directory bind mount continues to reference the refreshed files. **`BuildJobAllocationVariables`** runs after **`BuildCerts`** so cert sync does not delete allocation metadata keys (`*_allocation_index`, `peer_workers`).

---

## Using certs in your job

### Makefile / application

Point your service at the deploy path (values also available as template fields `.JobPath` and `.BucketPath`):

```makefile
TLS_CERT := $(CURDIR)/certs/tls.crt
TLS_KEY  := $(CURDIR)/certs/tls.key
TLS_CA   := $(CURDIR)/certs/ca-trust.crt
```

`CURDIR` is the job directory on the worker when **`make start`** runs via `runner.py`.

### Templates

Prefer filesystem paths in rendered config:

```json
{
  "tls_cert": "{{ .JobPath }}/certs/tls.crt",
  "tls_key": "{{ .JobPath }}/certs/tls.key",
  "tls_ca": "{{ .JobPath }}/certs/ca-trust.crt"
}
```

See [templates.md](/reference/templates).

### Hooks

Kive stages certificate files for each allocation under the hook working directory:

```text
_hooks/certs/
├── <name>.crt
├── <name>.key
└── ca-trust.crt
```

Hook processes run from `_hooks/`, so use paths such as `certs/ca-trust.crt` and
`certs/tls.crt`. This also applies to the reduced workspace staged for
`liveness` / `readiness` hooks.

The trust bundle is available to hooks under `certs/ca-trust.crt`. For outbound
HTTPS to a bucket worker, prefer the runtime API helper
**`kivewasm.NewClient().HTTPRequest` / `POST /http`**, which trusts KV **`kive/worker` /
`certs/ca-trust.crt`** and restricts the URL host to worker IPs in this bucket —
see [Hook runtime API — Outbound HTTP](/reference/hook-api#outbound-http-post-http). For mutual-TLS protocols or client-certificate requests, pass the staged PEMs to **`TLSExchange` / `POST /tls`** or run remote commands via **`RunSSH` / `POST /ssh`**.

`certs/ca-trust.crt` contains trusted CA certificates; a job certificate such
as `certs/tls.crt` is the allocation's leaf certificate and is not a substitute
for the trust bundle.

Hooks may instead read PEMs from the runtime KV API. The allocation namespace is
`kive/job/<job>/worker/<worker_ip>`.

---

## Examples

### Single service TLS (per worker)

```text
  selectors("worker");
    certs {
    tls {
      subject {
      common_name("api.example.com");
      };
    };
  };

```

Each worker gets a distinct key; cert includes that host’s IP and `127.0.0.1`.

### Shared cluster cert

```text
certs {
  internal {
    one(true);
    pkcs8(true);
    subject {
      common_name("mycluster");
    };
  };
};
```

All allocations share identical PEMs in KV and on disk.

### Stricter renewal

```text
# kive.conf
certs_ttl(90);
certs_renewal_buffer(30);
```

Build regenerates leaf certs in the last 30 days of their 90-day life. Pair with weekly **`kive build && kive deploy`**.

---

## Inspecting certificates (`kive cat certs`)

List the bucket CA and every job leaf cert stored in KV with expiration and renewal status:

```bash
kive cat certs
kive cat certs --jobs api,postgres
kive cat certs --workers 10.0.0.1
```

| Column | Meaning |
|--------|---------|
| `scope` | `ca` (bucket CA in `secrets/`) or `job` (leaf cert in KV) |
| `job` / `worker` | Allocation (blank for CA) |
| `cert` | Cert name from manifest (`tls`, `client`, …) or `ca` |
| `common_name` | X.509 subject CN |
| `not_after` | Certificate expiry (UTC) |
| `days_left` | Whole days until expiry (negative if expired) |
| `days_to_renewal` | Whole days until the renewal window opens (`NotAfter` minus **`certs_renewal_buffer`**; ≤0 means renewal is due). When the buffer is `0`, same as `days_left`. |
| `status` | `ok`, `expiring` (within **`certs_renewal_buffer`** of `NotAfter`), `expired`, or `invalid` |

For the bucket CA (`scope=ca`), **`expiring`** triggers a **`kive build`** stderr warning; **`expired`** fails build. See [CA expiry: warning vs error](#ca-expiry-warning-vs-error).

---

## Troubleshooting

| Symptom | Likely cause |
|---------|----------------|
| **`kive build`** fails: `bucket CA certificate … expired on` | Signing CA is past **`NotAfter`**. Run **`kive certs rotate-ca prepare`** and **`activate`** back to back, then build and deploy — [Rotating the CA](#rotating-the-ca-zero-downtime) |
| **`kive build`** stderr: `warning: bucket CA certificate … expires in` | CA within **`certs_renewal_buffer`** — **`kive certs rotate-ca`** before **`NotAfter`** |
| No `certs/` on worker | Job not deployed, or manifest has no `certs` block |
| Cert unchanged across builds | Still valid and outside renewal buffer; expected |
| All certs regenerated | CA file changed, manifest `certs` edited, or cert entered renewal window |
| Build OK, worker has old cert | Run **`kive deploy`** after build |
| `ErrInvalidManifest` on cert | Invalid `subject` JSON |
| App rejects peer cert | Worker still using old trust bundle — redeploy after CA rotation; check **`kive cat certs`** and **`certs/ca-trust.crt`** on disk |
| Disabled allocation missing certs in KV | Run **`kive build`** — disabled rows still get cert material |

---

## Related

- [configuration.md](/reference/configuration) — `kive.conf` fields
- [build.md](/reference/cli/build) — build pipeline step `BuildCerts`
- [KV persistence](/reference/kv/persistence) — persistence and namespaces
- [disable and drain](/guides/disable-and-drain) — disabled allocations still receive build certs
