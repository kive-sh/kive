[Unit]
Description=Kive [[job_name]] backup status

[Service]
Type=oneshot
WorkingDirectory={{ .JobPath }}
ExecStart={{ .JobPath }}/backup-status.sh
Nice=10
