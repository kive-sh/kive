# Staged by kive next to a Makefile that contains "include quadlet.mk".
# Do not check this file into a job. kive build rejects a job-authored copy.
#
# The including Makefile sets PREFIX and JOB before the include.
# A rendered job.kube is installed as $(PREFIX)-$(JOB).kube so the unit is
# $(PREFIX)-$(JOB).service. Any other basename (kive_prometheus.kube) is kept.
# YAML_SRC defaults to kube.yml. Set it before the include for kube.yaml.
# QUADLET_CUSTOM_START=1, set before the include, skips the start recipe.
# START_STAMP_FILES lists mounted files whose content or inode should force a
# restart. START_STAMP_PATH defaults to ./logs/.start.sha. Set START_STAMP_CERTS=1
# to include ./certs. Set START_STAMP_NO_BLOCK=1 for systemctl restart --no-block.
# START_STAMP_FILTER_FILE plus START_STAMP_FILTER_EXCLUDE (ERE) hash that file
# after dropping matching lines (ZooKeeper server.N= membership). Set
# START_STAMP_INODE=0 to hash content only.
# BUILD_IMAGE_TAG, when set before the include, builds that image before start.
# BUILD_IMAGE_FILE defaults to Containerfile; BUILD_IMAGE_NETWORK defaults to host.
# reload-cert (optional): PORT=… CERT=… KEY=… LABEL=… $(MAKE) reload-cert
# after a cert-only reload_globs deploy; stages reload-cert.py when the Makefile
# mentions it.
# reload-signal: SIGNAL=USR2 $(MAKE) reload-signal (HAProxy soft cert reload).
# REQUIRE_FILES lists paths that must exist before start (Makefile preflight).
# COMPOSE_CTR defaults to $(PREFIX)-$(JOB) for podman exec/kill.

ifeq ($(PREFIX),)
$(error quadlet.mk: PREFIX is required)
endif
ifeq ($(JOB),)
$(error quadlet.mk: JOB is required)
endif

# Rootful Podman uses the system generator. A non-root make is rootless
# Podman: user Quadlet, systemctl --user, and keep-id applied at install.
# Rootless make uses sudo -n for nft when metrics ACL is enabled.
QUADLET_UID := $(shell id -u)
ifeq ($(QUADLET_UID),0)
KUBE_DIR := /etc/containers/systemd
UNIT_DIR := /etc/systemd/system
SYSTEMCTL := systemctl
JOURNALCTL := journalctl
AS_ROOT :=
else
KUBE_DIR := $(if $(XDG_CONFIG_HOME),$(XDG_CONFIG_HOME),$(HOME)/.config)/containers/systemd
UNIT_DIR := $(if $(XDG_CONFIG_HOME),$(XDG_CONFIG_HOME),$(HOME)/.config)/systemd/user
SYSTEMCTL := systemctl --user
JOURNALCTL := journalctl --user
export XDG_RUNTIME_DIR := $(if $(XDG_RUNTIME_DIR),$(XDG_RUNTIME_DIR),/run/user/$(QUADLET_UID))
AS_ROOT := $(shell sudo -n true >/dev/null 2>&1 && echo 'sudo -n')
endif

YAML_SRC ?= kube.yml
KUBE_SRC := $(firstword $(wildcard *.kube))
KUBE := $(notdir $(KUBE_SRC))
ifeq ($(KUBE),job.kube)
KUBE := $(JOB).kube
endif
UNIT_FILE := $(PREFIX)-$(KUBE)
KUBE_DST := $(KUBE_DIR)/$(UNIT_FILE)
UNIT := $(UNIT_FILE:.kube=.service)

BUILD_IMAGE_FILE ?= Containerfile
BUILD_IMAGE_NETWORK ?= host
COMPOSE_CTR ?= $(PREFIX)-$(JOB)

.PHONY: require-systemd require-files require-unit-active check-user-limits install-unit install-backup-timer remove-backup-units \
	metrics-acl remove-metrics-acl drop-compose \
	start stop restart status reload-cert reload-signal \
	quadlet-before-install quadlet-before-restart quadlet-after-restart \
	quadlet-before-stop quadlet-after-stop

quadlet-before-install::
	@:

quadlet-before-restart::
	@:

quadlet-after-restart::
	@:

quadlet-before-stop::
	@$(MAKE) --no-print-directory remove-backup-units

quadlet-after-stop::
	@$(MAKE) --no-print-directory remove-metrics-acl

require-systemd:
	@test -d /run/systemd/system || { echo "systemd is required to run $(JOB)" >&2; exit 1; }
	@command -v systemctl >/dev/null || { echo "systemctl is required to run $(JOB)" >&2; exit 1; }
	@if [ "$(QUADLET_UID)" != 0 ]; then \
		if [ -z "$(HOME)" ]; then echo "quadlet.mk: HOME is required for rootless Podman" >&2; exit 1; fi; \
		if [ "$(QUADLET_UID)" != 1000 ]; then \
			echo "quadlet.mk: rootless Podman requires uid 1000 (this process is $(QUADLET_UID))" >&2; \
			exit 1; \
		fi; \
		linger=$$(loginctl show-user "$(QUADLET_UID)" -p Linger --value 2>/dev/null || true); \
		if [ "$$linger" != yes ]; then \
			if [ -z "$(AS_ROOT)" ]; then \
				echo "quadlet.mk: rootless Podman requires loginctl enable-linger $(QUADLET_UID) (passwordless sudo is not available)" >&2; \
				exit 1; \
			fi; \
			$(AS_ROOT) loginctl enable-linger "$(QUADLET_UID)" || exit 1; \
			linger=$$(loginctl show-user "$(QUADLET_UID)" -p Linger --value 2>/dev/null || true); \
			if [ "$$linger" != yes ]; then \
				echo "quadlet.mk: linger is still off for uid $(QUADLET_UID)" >&2; \
				exit 1; \
			fi; \
		fi; \
		if [ ! -d "$(XDG_RUNTIME_DIR)" ]; then \
			if [ -z "$(AS_ROOT)" ]; then \
				echo "quadlet.mk: XDG_RUNTIME_DIR $(XDG_RUNTIME_DIR) is missing" >&2; \
				exit 1; \
			fi; \
			$(AS_ROOT) systemctl start "user@$(QUADLET_UID).service" || exit 1; \
		fi; \
		test -d "$(XDG_RUNTIME_DIR)" || { echo "quadlet.mk: XDG_RUNTIME_DIR $(XDG_RUNTIME_DIR) is missing" >&2; exit 1; }; \
	fi

# Start preflight for paths the container or unit needs. Set REQUIRE_FILES before
# the include (space-separated). Kits keep product-specific prep in their own
# fix-* targets and can depend on require-files.
require-files:
	@for f in $(REQUIRE_FILES); do \
		test -e "$$f" || { echo "require-files: missing $$f" >&2; exit 1; }; \
	done

require-unit-active: require-systemd
	@state=$$($(SYSTEMCTL) show -p ActiveState --value "$(UNIT)" 2>/dev/null || true); \
	[ "$$state" = active ] || { echo "require-unit-active: $(UNIT) is not active ($${state:-missing})" >&2; exit 1; }

# Present backup units are part of the job. A job without backup.service skips
# this. backup-failed.service is copied when the job ships one.
install-backup-timer: require-systemd
	@if [ ! -f ./backup.service ] || [ ! -f ./backup.timer ]; then exit 0; fi; \
	test -f ./backup.sh && test -f ./backup-status.sh && test -f ./backup-status.service && test -f ./backup-status.timer && test -f ./backup-prom.sh || { echo "missing backup.sh, backup-status, or backup-prom" >&2; exit 1; }; \
	test -f ./backup-metrics.sh && test -f ./backup-metrics.socket && test -f ./backup-metrics@.service || { echo "missing backup-metrics.sh, socket, or service" >&2; exit 1; }; \
	for t in $(UNIT_DIR)/*-$(JOB)-backup.timer; do \
		[ -e "$$t" ] || continue; \
		base=$$(basename "$$t" .timer); \
		[ "$$base" = "$(PREFIX)-$(JOB)-backup" ] && continue; \
		oldprefix=$${base%-$(JOB)-backup}; \
		if [ -d /opt/kive/$$oldprefix/jobs/$(JOB) ]; then continue; fi; \
		echo "install-backup-timer: dropping stale $$base.timer" >&2; \
		$(SYSTEMCTL) disable --now "$$base.timer" >/dev/null 2>&1 || true; \
		rm -f "$$t" "$(UNIT_DIR)/$$base.service" "$(UNIT_DIR)/$$base-failed.service"; \
	done; \
	mkdir -p "$(UNIT_DIR)"; \
	cp ./backup.service $(UNIT_DIR)/$(PREFIX)-$(JOB)-backup.service; \
	cp ./backup.timer $(UNIT_DIR)/$(PREFIX)-$(JOB)-backup.timer; \
	cp ./backup-status.service $(UNIT_DIR)/$(PREFIX)-$(JOB)-backup-status.service; \
	cp ./backup-status.timer $(UNIT_DIR)/$(PREFIX)-$(JOB)-backup-status.timer; \
	cp ./backup-metrics.socket $(UNIT_DIR)/$(PREFIX)-$(JOB)-backup-metrics.socket; \
	cp ./backup-metrics@.service $(UNIT_DIR)/$(PREFIX)-$(JOB)-backup-metrics@.service; \
	if [ -f ./backup-failed.service ]; then cp ./backup-failed.service $(UNIT_DIR)/$(PREFIX)-$(JOB)-backup-failed.service; fi; \
	$(SYSTEMCTL) daemon-reload; \
	$(SYSTEMCTL) enable --now $(PREFIX)-$(JOB)-backup.timer; \
	$(SYSTEMCTL) enable --now $(PREFIX)-$(JOB)-backup-status.timer; \
	$(SYSTEMCTL) enable --now $(PREFIX)-$(JOB)-backup-metrics.socket

remove-backup-units:
	@$(SYSTEMCTL) disable --now $(PREFIX)-$(JOB)-backup.timer >/dev/null 2>&1 || true
	@$(SYSTEMCTL) stop $(PREFIX)-$(JOB)-backup.service >/dev/null 2>&1 || true
	@$(SYSTEMCTL) stop $(PREFIX)-$(JOB)-backup-failed.service >/dev/null 2>&1 || true
	@$(SYSTEMCTL) disable --now $(PREFIX)-$(JOB)-backup-status.timer >/dev/null 2>&1 || true
	@$(SYSTEMCTL) stop $(PREFIX)-$(JOB)-backup-status.service >/dev/null 2>&1 || true
	@$(SYSTEMCTL) disable --now $(PREFIX)-$(JOB)-backup-metrics.socket >/dev/null 2>&1 || true
	@rm -f $(UNIT_DIR)/$(PREFIX)-$(JOB)-backup.timer $(UNIT_DIR)/$(PREFIX)-$(JOB)-backup.service \
		$(UNIT_DIR)/$(PREFIX)-$(JOB)-backup-failed.service \
		$(UNIT_DIR)/$(PREFIX)-$(JOB)-backup-status.timer $(UNIT_DIR)/$(PREFIX)-$(JOB)-backup-status.service \
		$(UNIT_DIR)/$(PREFIX)-$(JOB)-backup-metrics.socket $(UNIT_DIR)/$(PREFIX)-$(JOB)-backup-metrics@.service

ifneq ($(wildcard backup.sh),)
.PHONY: backup
backup: require-systemd
	./backup.sh
endif

# Each *-acl.env is sourced in its own environment. METRICS_ACL_TABLE and
# METRICS_PORTS must both be set or that file is skipped. A job without the
# script or without any acl env does nothing.
metrics-acl:
	@if [ ! -f ./metrics-acl.sh ]; then exit 0; fi; \
	for env in *-acl.env; do \
		[ -f "$$env" ] || continue; \
		METRICS_ACL_TABLE=; METRICS_PORTS=; METRICS_ALLOW_IPS=; \
		set -a; . "./$$env"; set +a; \
		if [ -n "$$METRICS_ACL_TABLE" ] && [ -n "$$METRICS_PORTS" ]; then \
			$(AS_ROOT) env METRICS_ACL_TABLE="$$METRICS_ACL_TABLE" METRICS_PORTS="$$METRICS_PORTS" METRICS_ALLOW_IPS="$$METRICS_ALLOW_IPS" ./metrics-acl.sh; \
		fi; \
	done

remove-metrics-acl:
	@if ! command -v nft >/dev/null 2>&1 && ! $(AS_ROOT) sh -c 'command -v nft' >/dev/null 2>&1; then exit 0; fi; \
	for env in *-acl.env; do \
		[ -f "$$env" ] || continue; \
		METRICS_ACL_TABLE=; \
		set -a; . "./$$env"; set +a; \
		if [ -n "$$METRICS_ACL_TABLE" ]; then \
			$(AS_ROOT) nft delete table inet "$$METRICS_ACL_TABLE" >/dev/null 2>&1 || true; \
		fi; \
	done

# Leftover Compose containers keep the pod name and block the Quadlet unit.
drop-compose:
	@if command -v docker >/dev/null 2>&1; then \
		docker rm -f $(PREFIX)-$(JOB) $(PREFIX)-$(JOB)-exporter >/dev/null 2>&1 || true; \
		if [ -f docker-compose.yml ]; then docker compose down --remove-orphans -t 5 >/dev/null 2>&1 || true; fi; \
	fi


# The user manager clamps a rootless unit's Limit* to its own hard caps and
# crun then fails setrlimit on every start. limits.d does not reach it.
check-user-limits:
	@if [ "$(QUADLET_UID)" = 0 ] || [ -z "$(KUBE_SRC)" ]; then exit 0; fi; \
	pid=$$(systemctl show -p MainPID --value "user@$(QUADLET_UID).service" 2>/dev/null || true); \
	if [ -z "$$pid" ] || [ "$$pid" = 0 ] || [ ! -r "/proc/$$pid/limits" ]; then exit 0; fi; \
	low=""; \
	want=$$(sed -n 's/^LimitNOFILE=//p' "$(KUBE_SRC)" | head -1); \
	have=$$(awk '/^Max open files/{print $$5}' "/proc/$$pid/limits"); \
	if [ -n "$$want" ] && [ "$$have" != unlimited ] && [ "$$have" -lt "$$want" ]; then low="$$low LimitNOFILE=$$want(have $$have)"; fi; \
	want=$$(sed -n 's/^LimitNPROC=//p' "$(KUBE_SRC)" | head -1); \
	have=$$(awk '/^Max processes/{print $$4}' "/proc/$$pid/limits"); \
	if [ -n "$$want" ] && [ "$$have" != unlimited ] && [ "$$have" -lt "$$want" ]; then low="$$low LimitNPROC=$$want(have $$have)"; fi; \
	if grep -q '^LimitMEMLOCK=infinity$$' "$(KUBE_SRC)"; then \
		have=$$(awk '/^Max locked memory/{print $$5}' "/proc/$$pid/limits"); \
		if [ "$$have" != unlimited ]; then low="$$low LimitMEMLOCK=infinity(have $$have)"; fi; \
	fi; \
	if [ -n "$$low" ]; then \
		echo "quadlet.mk: user@$(QUADLET_UID).service hard limits are too low:$$low" >&2; \
		echo "quadlet.mk: install /etc/systemd/system/user@.service.d/99-kive-limits.conf, then systemctl daemon-reload and systemctl restart user@$(QUADLET_UID).service" >&2; \
		exit 1; \
	fi

install-unit: require-systemd check-user-limits quadlet-before-install install-backup-timer metrics-acl drop-compose
	@test -n "$(KUBE_SRC)" || { echo "missing rendered *.kube" >&2; exit 1; }
	@test -f "$(YAML_SRC)" || { echo "missing rendered $(YAML_SRC)" >&2; exit 1; }
	mkdir -p "$(KUBE_DIR)"
	@for kube in $(KUBE_DIR)/*-$(KUBE) $(KUBE_DIR)/$(KUBE); do \
		[ -e "$$kube" ] || continue; \
		[ "$$kube" = "$(KUBE_DST)" ] && continue; \
		yaml=$$(sed -n 's/^Yaml=//p' "$$kube" | head -1); \
		if [ -n "$$yaml" ] && [ -f "$$yaml" ]; then continue; fi; \
		oldunit=$$(basename "$$kube" .kube).service; \
		echo "install-unit: dropping stale $$oldunit (missing $${yaml:-Yaml})" >&2; \
		$(SYSTEMCTL) stop "$$oldunit" || true; \
		rm -f "$$kube"; \
	done
	rm -f "$(UNIT_DIR)/$(UNIT)"
	cp "$(KUBE_SRC)" "$(KUBE_DST)"
	@if [ "$(QUADLET_UID)" != 0 ]; then \
		if ! grep -q '^UserNS=keep-id$$' "$(KUBE_DST)"; then \
			sed -i '/^\[Kube\]/a UserNS=keep-id' "$(KUBE_DST)"; \
		fi; \
		sed -i 's/^WantedBy=multi-user.target$$/WantedBy=default.target/' "$(KUBE_DST)"; \
	fi
	$(SYSTEMCTL) daemon-reload

# localhost/ images are not pulled by deploy. Set BUILD_IMAGE_TAG before the
# include so start builds the image first (Jenkins).
ifneq ($(strip $(BUILD_IMAGE_TAG)),)
.PHONY: build-image
build-image:
	@command -v podman >/dev/null || { echo "build-image: podman is required" >&2; exit 1; }; \
	test -f ./$(BUILD_IMAGE_FILE) || { echo "build-image: missing ./$(BUILD_IMAGE_FILE)" >&2; exit 1; }; \
	podman build --network=$(BUILD_IMAGE_NETWORK) -t $(BUILD_IMAGE_TAG) -f ./$(BUILD_IMAGE_FILE) .
start: build-image
endif

# Always restart: deploy rsync can replace ./data or ./certs under a
# running container, leaving mounts on deleted inodes (`…//deleted`).
# START_STAMP_FILES skips that restart when the unit is active and the stamp
# of those mounts (content + inode) is unchanged.
START_STAMP_PATH ?= ./logs/.start.sha
START_STAMP_INODE ?= 1
START_STAMP_SKIP_MSG ?= mounts unchanged
ifneq ($(QUADLET_CUSTOM_START),1)
ifneq ($(strip $(START_STAMP_FILES)$(START_STAMP_FILTER_FILE)),)
start: install-unit
	@set -e; \
	unit="$(UNIT)"; \
	stamp="$(START_STAMP_PATH)"; \
	mkdir -p "$$(dirname "$$stamp")"; \
	active=$$($(SYSTEMCTL) is-active "$$unit" 2>/dev/null || true); \
	sum=$$( { \
	  if [ -n "$(START_STAMP_FILTER_FILE)" ]; then \
	    if [ -n "$(START_STAMP_FILTER_EXCLUDE)" ]; then \
	      grep -v -E '$(START_STAMP_FILTER_EXCLUDE)' "$(START_STAMP_FILTER_FILE)" || true; \
	    else \
	      cat "$(START_STAMP_FILTER_FILE)"; \
	    fi; \
	  fi; \
	  if [ -n "$(START_STAMP_FILES)" ]; then \
	    sha256sum $(START_STAMP_FILES); \
	  fi; \
	  if [ "$(START_STAMP_CERTS)" = 1 ]; then \
	    find ./certs -type f -print | sort | xargs -r sha256sum; \
	  fi; \
	  if [ "$(START_STAMP_INODE)" = 1 ] && [ -n "$(START_STAMP_FILES)" ]; then \
	    stat -c '%n %d:%i' $(START_STAMP_FILES); \
	  fi; \
	  if [ "$(START_STAMP_INODE)" = 1 ] && [ "$(START_STAMP_CERTS)" = 1 ]; then \
	    find ./certs -type f -print | sort | xargs -r stat -c '%n %d:%i'; \
	  fi; \
	} | sha256sum | awk '{print $$1}' ); \
	old=$$(cat "$$stamp" 2>/dev/null || true); \
	if [ "$$active" = "active" ] && [ "$$sum" = "$$old" ]; then \
	  echo "start: $$unit active and $(START_STAMP_SKIP_MSG); skipped restart"; \
	  exit 0; \
	fi; \
	$(MAKE) --no-print-directory quadlet-before-restart; \
	if [ "$(START_STAMP_NO_BLOCK)" = 1 ]; then \
	  $(SYSTEMCTL) restart --no-block "$$unit" || { $(JOURNALCTL) -u "$$unit" -n 80 --no-pager >&2; exit 1; }; \
	else \
	  $(SYSTEMCTL) restart "$$unit" || { $(JOURNALCTL) -u "$$unit" -n 80 --no-pager >&2; exit 1; }; \
	fi; \
	$(MAKE) --no-print-directory quadlet-after-restart; \
	printf '%s\n' "$$sum" > "$$stamp"
else
start: install-unit
	@$(MAKE) --no-print-directory quadlet-before-restart
	$(SYSTEMCTL) restart "$(UNIT)" || { $(JOURNALCTL) -u "$(UNIT)" -n 80 --no-pager >&2; exit 1; }
	@$(MAKE) --no-print-directory quadlet-after-restart
endif
endif

# Kive deletes this directory right after stop on job removal, so stop must
# leave nothing behind and must fail if the unit does not stop.
stop: require-systemd
	@$(MAKE) --no-print-directory quadlet-before-stop
	@case "$$($(SYSTEMCTL) show -p ActiveState --value "$(UNIT)")" in \
		inactive|"") ;; \
		*) $(SYSTEMCTL) stop "$(UNIT)" ;; \
	esac
	@rm -f "$(KUBE_DST)"
	@$(SYSTEMCTL) daemon-reload
	@$(SYSTEMCTL) reset-failed "$(UNIT)" >/dev/null 2>&1 || true
	@$(MAKE) --no-print-directory quadlet-after-stop

restart: start

# Cert-only soft reload probe. Kits set PORT (required) and optional CERT/KEY/LABEL
# after product-specific prep (chown, in-container copy). Deploy stages
# reload-cert.py when the job Makefile mentions it.
reload-cert: require-unit-active
	@command -v python3 >/dev/null || { echo "reload-cert: python3 is required" >&2; exit 1; }; \
	test -n "$(PORT)" || { echo "reload-cert: PORT is required" >&2; exit 1; }; \
	cert="$(if $(CERT),$(CERT),certs/server.crt)"; \
	key="$(if $(KEY),$(KEY),certs/server.key)"; \
	label="$(if $(LABEL),$(LABEL),$(JOB))"; \
	test -f "$$cert" || { echo "reload-cert: missing $$cert" >&2; exit 1; }; \
	test -f "$$key" || { echo "reload-cert: missing $$key" >&2; exit 1; }; \
	test -f ./reload-cert.py || { echo "reload-cert: missing ./reload-cert.py (deploy stages it when Makefile mentions reload-cert.py)" >&2; exit 1; }; \
	PORT="$(PORT)" CERT="$$cert" KEY="$$key" LABEL="$$label" SSLREQUEST="$(SSLREQUEST)" python3 ./reload-cert.py

# Soft reload via a podman signal (HAProxy SIGUSR2). SIGNAL is required.
reload-signal: require-unit-active
	@command -v podman >/dev/null || { echo "reload-signal: podman is required" >&2; exit 1; }; \
	test -n "$(SIGNAL)" || { echo "reload-signal: SIGNAL is required (e.g. USR2)" >&2; exit 1; }; \
	podman kill --signal "$(SIGNAL)" "$(COMPOSE_CTR)" \
		|| { echo "reload-signal: failed to signal $(COMPOSE_CTR)" >&2; exit 1; }; \
	sleep 1; \
	state=$$($(SYSTEMCTL) show -p ActiveState --value "$(UNIT)" 2>/dev/null || true); \
	[ "$$state" = active ] || { echo "reload-signal: $(UNIT) left active state ($${state:-missing})" >&2; exit 1; }; \
	echo "reload-signal: $(COMPOSE_CTR) received $(SIGNAL)"

# One-line summary. systemctl status dumps cgroup argv and journal lines,
# and exits 3/4 when inactive or removed. kive job status must stay
# readable and succeed after make stop removes the quadlet.
status: require-systemd
	@test -n "$(KUBE_SRC)" || { echo "missing rendered *.kube" >&2; exit 1; }
	@load=$$($(SYSTEMCTL) show -p LoadState --value "$(UNIT)" 2>/dev/null || true); \
	if [ "$$load" = "not-found" ] || [ -z "$$load" ]; then \
		echo "inactive (not installed)"; \
		exit 0; \
	fi; \
	show=$$($(SYSTEMCTL) show -p ActiveState -p SubState -p ActiveEnterTimestamp -p InactiveEnterTimestamp -p MainPID -p MemoryCurrent -p CPUUsageNSec -p NRestarts -p Result -- "$(UNIT)"); \
	field() { printf '%s\n' "$$show" | sed -n "s/^$$1=//p"; }; \
	active=$$(field ActiveState); sub=$$(field SubState); \
	since=$$(field ActiveEnterTimestamp); \
	if [ -z "$$since" ]; then since=$$(field InactiveEnterTimestamp); fi; \
	pid=$$(field MainPID); mem=$$(field MemoryCurrent); cpu=$$(field CPUUsageNSec); \
	restarts=$$(field NRestarts); result=$$(field Result); \
	line="$$active ($$sub)"; \
	if [ -n "$$since" ]; then line="$$line  since $$since"; fi; \
	if [ -n "$$pid" ] && [ "$$pid" != 0 ]; then line="$$line  pid $$pid"; fi; \
	if [ -n "$$mem" ] && [ "$$mem" != "[not set]" ]; then \
		mem_h=$$(awk -v n="$$mem" 'BEGIN { if (n>=1073741824) printf "%.1f GB", n/1073741824; else if (n>=1048576) printf "%.1f MB", n/1048576; else if (n>=1024) printf "%.1f KB", n/1024; else printf "%d B", n }'); \
		line="$$line  memory $$mem_h"; \
	fi; \
	if [ -n "$$cpu" ] && [ "$$cpu" != "[not set]" ]; then \
		cpu_h=$$(awk -v n="$$cpu" 'BEGIN { s=n/1e9; if (s<1) printf "%.0f ms", s*1000; else if (s<60) printf "%.1f s", s; else if (s<3600) printf "%.1f m", s/60; else printf "%.1f h", s/3600 }'); \
		line="$$line  cpu $$cpu_h"; \
	fi; \
	if [ -n "$$restarts" ] && [ "$$restarts" != 0 ]; then line="$$line  restarts $$restarts"; fi; \
	if [ -n "$$result" ] && [ "$$result" != success ]; then line="$$line  result $$result"; fi; \
	printf '%s\n' "$$line"
