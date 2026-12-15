[Unit]
Description=Kive [[job_name]] backup metrics

[Service]
ExecStart=/bin/sh {{ .JobPath }}/backup-metrics.sh
WorkingDirectory={{ .JobPath }}
StandardInput=socket
StandardOutput=socket
StandardError=journal
