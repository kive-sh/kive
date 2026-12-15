# This is free and unencumbered software released into the public domain.
# Anyone is free to copy, modify, publish, use, compile, sell, or distribute
# this software for any purpose. See the LICENSE file (The Unlicense).

services:
  app:
    image: hashicorp/http-echo:1.0.0
    restart: unless-stopped
    ports:
      - "{{ get "kive/bucket" "compose_api_http_port" 0 }}:5678"
    command:
      - -text=compose-api-ok
      - -listen=:5678
