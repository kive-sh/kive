#!/usr/bin/env bash
# Sourced by backup-status.sh. Writes ./logs/backup.prom for the metrics socket.
write_backup_prom() {
  mkdir -p ./logs
  if [ "${expected:-0}" -eq 1 ]; then
    if [ -s ./logs/backup.state ]; then
      responsible_since=$(tr -d '[:space:]' < ./logs/backup.state)
    else
      responsible_since=$(date +%s)
    fi
    case "$responsible_since" in
      ''|*[!0-9]*) responsible_since=$(date +%s) ;;
    esac
    printf '%s\n' "$responsible_since" > ./logs/backup.state
  else
    responsible_since=0
    rm -f ./logs/backup.state
  fi
  tmp=$(mktemp ./logs/backup.prom.XXXXXX)
  cat > "$tmp" <<EOF
# HELP kive_backup_expected 1 when this allocation must keep a backup
# TYPE kive_backup_expected gauge
kive_backup_expected ${expected:-0}
# HELP kive_backup_present 1 when a retained backup artifact exists
# TYPE kive_backup_present gauge
kive_backup_present ${present:-0}
# HELP kive_backup_last_success_timestamp_seconds Unix time of the newest retained backup
# TYPE kive_backup_last_success_timestamp_seconds gauge
kive_backup_last_success_timestamp_seconds ${last_success:-0}
# HELP kive_backup_running 1 while the backup unit is active
# TYPE kive_backup_running gauge
kive_backup_running ${running:-0}
# HELP kive_backup_responsible_since_timestamp_seconds Unix time this allocation became responsible
# TYPE kive_backup_responsible_since_timestamp_seconds gauge
kive_backup_responsible_since_timestamp_seconds ${responsible_since}
EOF
  mv "$tmp" ./logs/backup.prom
}

backup_running() {
  running=0
  if [ "$(id -u)" -eq 0 ]; then
    if systemctl is-active --quiet '[[bucket_id]]-[[job_name]]-backup.service'; then
      running=1
    fi
  elif systemctl --user is-active --quiet '[[bucket_id]]-[[job_name]]-backup.service'; then
    running=1
  fi
}
