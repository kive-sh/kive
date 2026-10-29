# This is free and unencumbered software released into the public domain.
# Anyone is free to copy, modify, publish, use, compile, sell, or distribute
# this software for any purpose. See the LICENSE file (The Unlicense).

# Kive — public build helpers.
# SQLite requires CGO. Documentation is at https://kive.sh.

CGO_ENABLED ?= 1
export CGO_ENABLED

BINARY   ?= kive
GIT_HASH ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo dev)
VERSION  ?= $(shell git describe --tags --exact-match 2>/dev/null || echo dev)
BUILD_LDFLAGS ?= -X kive/buildinfo.GitHash=$(GIT_HASH) -X kive/buildinfo.Version=$(VERSION)

.PHONY: all build clean help

all: build

help:
	@echo "Usage: make <target>"
	@echo ""
	@echo "  build   Build $(BINARY) (CLI + edit/push/server)"
	@echo "  clean   Remove $(BINARY)"
	@echo ""
	@echo "Variables: BINARY, CGO_ENABLED, VERSION, GIT_HASH"

build:
	CGO_ENABLED=1 go build -ldflags "$(BUILD_LDFLAGS)" -o $(BINARY) .

clean:
	rm -f $(BINARY)
