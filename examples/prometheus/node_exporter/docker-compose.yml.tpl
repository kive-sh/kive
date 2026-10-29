# This is free and unencumbered software released into the public domain.
# Anyone is free to copy, modify, publish, use, compile, sell, or distribute
# this software for any purpose. See the LICENSE file (The Unlicense).

services:
  node_exporter:
    image: prom/node-exporter:v1.8.2
    restart: unless-stopped
    ports:
      - "{{ get "kive/bucket" "node_exporter_metrics_port" 0 }}:9100"
    volumes:
      - /proc:/host/proc:ro
      - /sys:/host/sys:ro
      - /:/rootfs:ro
    command:
      - --path.procfs=/host/proc
      - --path.sysfs=/host/sys
      - --path.rootfs=/rootfs
      - --web.listen-address=:9100
