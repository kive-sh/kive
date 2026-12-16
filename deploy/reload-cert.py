#!/usr/bin/env python3
"""Wait until a local TLS port presents CERT.

Workers do not have the openssl CLI. Python is already there for the kive runner.

PORT is required. CERT defaults to certs/server.crt. KEY, when set, is a client
key for mutual TLS. SSLREQUEST=1 sends the Postgres SSLRequest before the handshake.
LABEL is the name printed in the result.
"""

from __future__ import annotations

import hashlib
import os
import socket
import ssl
import struct
import sys
import time
from pathlib import Path

SSLREQUEST = struct.pack("!II", 8, 80877103)


def peer_cert(port: int, ctx: ssl.SSLContext) -> bytes:
    raw = socket.create_connection(("127.0.0.1", port), 2)
    try:
        if os.environ.get("SSLREQUEST") == "1":
            raw.sendall(SSLREQUEST)
            if raw.recv(1) != b"S":
                raise ConnectionError("server refused SSLRequest")
        with ctx.wrap_socket(raw, server_hostname="127.0.0.1") as ss:
            return ss.getpeercert(True)
    except Exception:
        raw.close()
        raise


def main() -> int:
    port = int(os.environ["PORT"])
    label = os.environ.get("LABEL") or "server"
    cert = os.environ.get("CERT") or "certs/server.crt"
    key = os.environ.get("KEY") or ""
    want = hashlib.sha256(ssl.PEM_cert_to_DER_cert(Path(cert).read_text())).hexdigest()
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
    ctx.check_hostname = False
    ctx.verify_mode = ssl.CERT_REQUIRED
    ctx.load_verify_locations("certs/ca-trust.crt")
    if key:
        ctx.load_cert_chain(cert, key)
    last = "no connection"
    for _ in range(30):
        try:
            got = hashlib.sha256(peer_cert(port, ctx)).hexdigest()
            if got == want:
                print(f"reload: {label} presents the new certificate")
                return 0
            last = "peer certificate differs"
        except OSError as exc:
            last = str(exc)
        time.sleep(1)
    sys.stderr.write(f"reload: {label} certificate does not match {cert} ({last})\n")
    return 1


if __name__ == "__main__":
    raise SystemExit(main())
