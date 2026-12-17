#!/bin/sh
# Serve ./logs/backup.prom on the systemd accept socket. Stdin is the HTTP request.
set -u
while IFS= read -r line; do
  line=$(printf '%s' "$line" | tr -d '\r')
  [ -z "$line" ] && break
done

tmp=$(mktemp)
if [ -s ./logs/backup.prom ]; then
  cat ./logs/backup.prom > "$tmp"
else
  cat > "$tmp" <<'EOF'
# HELP kive_backup_expected 1 when this allocation must keep a backup
# TYPE kive_backup_expected gauge
kive_backup_expected 0
# HELP kive_backup_present 1 when a retained backup artifact exists
# TYPE kive_backup_present gauge
kive_backup_present 0
# HELP kive_backup_last_success_timestamp_seconds Unix time of the newest retained backup
# TYPE kive_backup_last_success_timestamp_seconds gauge
kive_backup_last_success_timestamp_seconds 0
# HELP kive_backup_running 1 while the backup unit is active
# TYPE kive_backup_running gauge
kive_backup_running 0
# HELP kive_backup_responsible_since_timestamp_seconds Unix time this allocation became responsible
# TYPE kive_backup_responsible_since_timestamp_seconds gauge
kive_backup_responsible_since_timestamp_seconds 0
EOF
fi
# Prometheus exposition is line oriented. A missing trailing newline is valid
# only if we add one; an extra blank line is ignored.
[ -n "$(tail -c 1 "$tmp")" ] && printf '\n' >> "$tmp"
len=$(wc -c < "$tmp" | tr -d ' ')
printf 'HTTP/1.1 200 OK\r\nContent-Type: text/plain; version=0.0.4\r\nContent-Length: %s\r\nConnection: close\r\n\r\n' "$len"
cat "$tmp"
rm -f "$tmp"
