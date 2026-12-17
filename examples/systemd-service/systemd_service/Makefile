# This is free and unencumbered software released into the public domain.
# Anyone is free to copy, modify, publish, use, compile, sell, or distribute
# this software for any purpose. See the LICENSE file (The Unlicense).

.PHONY: cert-permissions install uninstall start stop restart status logs

JOB_NAME := systemd_service
UNIT ?= kive-$(JOB_NAME).service
UNIT_SRC ?= job.service
HARDEN_SRC ?= job.service.d/harden.conf
EXEC_START ?= $(CURDIR)/bin/$(JOB_NAME)
SERVICE_USER ?= $(shell id -un)
UNIT_DIR ?= /etc/systemd/system
UNIT_PATH = $(UNIT_DIR)/$(UNIT)
DROPIN_DIR = $(UNIT_PATH).d
SYSTEMCTL ?= sudo systemctl
JOURNALCTL ?= sudo journalctl
INSTALL ?= sudo install
REMOVE ?= sudo rm -f
REMOVE_DIR ?= sudo rm -rf
CERT_DIR ?= certs
LOG_TAIL ?= 100
SUBST_SED = sed -e 's|@SERVICE_USER@|$(SERVICE_USER)|g' -e 's|@WORKING_DIRECTORY@|$(CURDIR)|g' -e 's|@EXEC_START@|$(EXEC_START)|g'

cert-permissions:
	@if [ -d "$(CERT_DIR)" ]; then \
		chmod 0755 "$(CERT_DIR)"; \
		find "$(CERT_DIR)" -type f -name '*.key' -exec chmod 0600 {} +; \
		find "$(CERT_DIR)" -type f ! -name '*.key' -exec chmod 0644 {} +; \
	fi

install: cert-permissions
	@test -x "$(EXEC_START)" || { echo "service executable is not runnable: $(EXEC_START)" >&2; exit 1; }
	@test -f "$(UNIT_SRC)" || { echo "unit source is missing: $(UNIT_SRC)" >&2; exit 1; }
	@unit_tmp=$$(mktemp); harden_tmp=$$(mktemp); trap 'rm -f "$$unit_tmp" "$$harden_tmp"' EXIT; \
		$(SUBST_SED) "$(UNIT_SRC)" > "$$unit_tmp"; \
		$(INSTALL) -m 0644 "$$unit_tmp" "$(UNIT_PATH)"; \
		if [ -f "$(HARDEN_SRC)" ]; then \
			$(SUBST_SED) "$(HARDEN_SRC)" > "$$harden_tmp"; \
			$(INSTALL) -d -m 0755 "$(DROPIN_DIR)"; \
			$(INSTALL) -m 0644 "$$harden_tmp" "$(DROPIN_DIR)/harden.conf"; \
		else \
			$(REMOVE_DIR) "$(DROPIN_DIR)"; \
		fi
	$(SYSTEMCTL) daemon-reload

uninstall:
	@$(SYSTEMCTL) disable --now "$(UNIT)" >/dev/null 2>&1 || true
	$(REMOVE) "$(UNIT_PATH)"
	$(REMOVE_DIR) "$(DROPIN_DIR)"
	$(SYSTEMCTL) daemon-reload

start: install
	$(SYSTEMCTL) enable --now "$(UNIT)"

stop:
	$(SYSTEMCTL) stop "$(UNIT)"

restart: install
	@$(SYSTEMCTL) enable "$(UNIT)" >/dev/null
	$(SYSTEMCTL) restart "$(UNIT)"

status:
	$(SYSTEMCTL) status "$(UNIT)" --no-pager -n 0

logs:
	$(JOURNALCTL) -u "$(UNIT)" -n $(LOG_TAIL) --no-pager --output=cat
