<!--
This is free and unencumbered software released into the public domain.
Anyone is free to copy, modify, publish, use, compile, sell, or distribute
this software for any purpose. See the LICENSE file (The Unlicense).
-->

# systemd service

Unit install via Makefile — same pattern as `kive job create … --runtime=systemd`. Edit `job.service` and the optional `job.service.d/harden.conf` drop-in, then `make start` substitutes worker paths and installs them. A small shell script under `bin/` is the process systemd supervises.

## Prerequisites

- Bucket with at least one worker labeled `worker`
- Workers: `systemd`, and passwordless `sudo` for `systemctl` / `install` / `rm` (or override `SYSTEMCTL`, `INSTALL`, `REMOVE`, `REMOVE_DIR` in the Makefile)

## Install into your bucket

```bash
cp -R examples/systemd-service/systemd_service workspace/jobs/systemd_service
chmod +x workspace/jobs/systemd_service/bin/systemd_service
kive build
kive deploy --jobs systemd_service
```

## Verify

```bash
kive job status systemd_service
```

On the worker: `systemctl status kive-systemd_service.service` should be active. The script writes `data/status` under the job directory.

## Files

| File | Role |
|------|------|
| `job.conf` | Selectors and light resource reservation |
| `Makefile` | Installs `job.service` plus harden drop-in, `daemon-reload`, enable/start, `logs` |
| `job.service` | Editable unit (`@SERVICE_USER@` / paths substituted at install) |
| `job.service.d/harden.conf` | Separate harden drop-in (`ProtectSystem`, `NoNewPrivileges`, …) |
| `bin/systemd_service` | `ExecStart` process (must be executable) |

Scaffold only: `kive job create mysvc --runtime=systemd --selectors worker` (then add `bin/<job>`).
