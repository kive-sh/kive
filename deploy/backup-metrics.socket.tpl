[Unit]
Description=Kive [[job_name]] backup metrics socket

[Socket]
ListenStream={{ get "kive/bucket" "[[job_name]]_port_backup" 0 }}
Accept=yes

[Install]
WantedBy=sockets.target
