---
title: "`kive certs`"
---
<!--
Copyright 2025 Kiruba Sankar Swaminathan. All rights reserved.
This documentation is not open source. It is published at https://kive.sh.
Documentation source is not covered by the public-domain dedication.
-->

Rotate the bucket **TLS signing CA** (`secrets/ca.crt` / `ca.key`) without a trust gap. For CA and leaf lifecycle, expiry checks, and external certs, see [certs.md](/reference/certs). Inspect expiry with **`kive cat certs`** ([certs.md](/reference/certs#inspecting-certificates-kive-cat-certs)).

**`kive certs`** does not rotate a vendor **job-signing** CA (`kive job sign`). It only edits this bucket's **`secrets/`**. It does not run **`kive build`** or **`kive deploy`**, and it does not need a current build (`data/kive`). There is no server API. **`kive push` does not upload CA keys**, so it cannot rotate a bucket hosted on **`kive server`** — run these commands on that server bucket's own `secrets/` directory.

## `rotate-ca`

```bash
kive certs rotate-ca status
kive certs rotate-ca prepare
kive certs rotate-ca activate
kive certs rotate-ca abort
kive certs rotate-ca cleanup [--retire]
```

| Subcommand | Action |
|------------|--------|
| **`status`** | Signer, trust bundle, pending `ca.next.*`, and whether signing CA is expired |
| **`prepare`** | Mint `secrets/ca.next.crt` / `ca.next.key` and append the new public CA to `secrets/ca-trust.crt`; signing pair unchanged |
| **`activate`** | Replace `secrets/ca.crt` / `ca.key` with the pending pair; delete `ca.next.*` |
| **`abort`** | Remove pending `ca.next.*` and undo the trust-bundle append from **`prepare`** |
| **`cleanup`** | Drop expired non-signer CAs from the trust bundle |
| **`cleanup --retire`** | Also drop still-valid old CAs when every **generated** leaf in KV chains to the current signer |

Between **`prepare`** and **`activate`**, run **`kive build`** and **`kive deploy`** so workers trust the new CA before generated leaf certificates change. If the signing CA is **already expired**, **`kive build`** fails until **`activate`** switches the signer — run **`prepare`** and **`activate`** back to back, then build and deploy (brief trust gap possible). If the CA is only **expiring**, build warns and continues — finish rotation before **`NotAfter`**.

Typical sequence:

```bash
kive certs rotate-ca status
kive certs rotate-ca prepare
kive build && kive deploy
kive certs rotate-ca activate
kive build && kive deploy
kive certs rotate-ca cleanup --retire   # when leaves are on the new signer
```

Full phases, hot reload, and troubleshooting: [Rotating the CA](/reference/certs#rotating-the-ca-zero-downtime).

## Related

- **`kive build`** — CA expiry check before leaf generation ([build.md](/reference/cli/build#certificates))
- **`kive cat certs`** — CA and leaf **`status`** / **`days_left`** ([certs.md](/reference/certs#inspecting-certificates-kive-cat-certs))
- **`kive secrets rotate`** — manifest secret flags for the next deploy ([commands.md](/reference/cli/commands#kive-secrets-rotate))