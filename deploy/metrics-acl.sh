#!/usr/bin/env bash
# Idempotent nftables allow-list for hostNetwork ports.
# Env: METRICS_ACL_TABLE, METRICS_PORTS (comma), METRICS_ALLOW_IPS (comma).
set -euo pipefail

TABLE="${METRICS_ACL_TABLE:-}"
PORTS="${METRICS_PORTS:-}"
ALLOW="${METRICS_ALLOW_IPS:-}"

if [ "$(id -u)" -ne 0 ]; then
  echo "metrics-acl: skipped (rootless Podman, no passwordless sudo); metrics ports stay open on the host" >&2
  exit 0
fi
if [ -z "${TABLE}" ] || [ -z "${PORTS}" ]; then
  echo "metrics-acl: METRICS_ACL_TABLE and METRICS_PORTS required" >&2
  exit 1
fi
if ! command -v nft >/dev/null 2>&1; then
  echo "metrics-acl: nft not found; skip (install nftables to lock down ${PORTS})" >&2
  exit 0
fi

declare -A seen=()
allow_els=""
IFS=',' read -r -a ips <<< "${ALLOW}"
for ip in "${ips[@]}"; do
  ip="${ip//[[:space:]]/}"
  [ -z "${ip}" ] && continue
  [ -n "${seen[$ip]+x}" ] && continue
  seen[$ip]=1
  if [ -n "${allow_els}" ]; then
    allow_els="${allow_els}, ${ip}"
  else
    allow_els="${ip}"
  fi
done
if [ -z "${allow_els}" ]; then
  allow_els="127.0.0.1"
fi

port_els=""
IFS=',' read -r -a ps <<< "${PORTS}"
for p in "${ps[@]}"; do
  p="${p//[[:space:]]/}"
  [ -z "${p}" ] && continue
  if [ -n "${port_els}" ]; then
    port_els="${port_els}, ${p}"
  else
    port_els="${p}"
  fi
done
if [ -z "${port_els}" ]; then
  echo "metrics-acl: no ports in METRICS_PORTS" >&2
  exit 1
fi

nft delete table inet "${TABLE}" >/dev/null 2>&1 || true
nft -f - <<EOF
table inet ${TABLE} {
  set allow {
    type ipv4_addr
    elements = { ${allow_els} }
  }
  chain input {
    type filter hook input priority 10; policy accept;
    tcp dport { ${port_els} } ip saddr != @allow drop
  }
}
EOF
echo "metrics-acl: table ${TABLE} ports { ${port_els} } allow { ${allow_els} }"
