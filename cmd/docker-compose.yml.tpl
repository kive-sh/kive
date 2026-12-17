# These helpers are operator-owned Compose fields; Kive does not enforce them.
# Kive validates placement reservations but does not translate CPU MHz or
# memory reservations into Compose limits.
# read_only needs tmpfs or volumes for writable paths. cap_add or a
# different user may be required for a given image.
x-harden-helper: &harden-helper
  read_only: true
  security_opt:
    - no-new-privileges:true
  cap_drop:
    - ALL
  tmpfs:
    - /tmp:size=64m,mode=1777
    - /run:size=16m,mode=0755
  pids_limit: 256
  init: true
  user: "65534:65534"

services:
  app:
    <<: *harden-helper
    image: replace-me
    restart: unless-stopped
