# Twinbox build. Binaries are static (CGO_ENABLED=0) so twinbox-agent runs in
# any Template distro.
VERSION ?= $(shell git describe --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
GO ?= go
PREFIX ?= /usr/local
# Build output directory (the dev VM builds from a read-only mount).
BIN ?= bin

.PHONY: build build-dev web web-dev test test-dev vet install e2e e2e-ui clean

# The web UI is embedded into twinboxd; run `make web` before `make build` to
# include it (without it twinboxd serves a placeholder page).
web:
	cd apps/web && npm ci --no-audit --no-fund && npm run build
	touch internal/web/dist/.gitkeep

# Live-reloading UI against a running twinboxd (http://localhost:5173).
web-dev:
	cd apps/web && npm run dev

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN)/ ./cmd/...

# Dev builds accept X-Twinbox-Dev-User (multi-user testing on one account).
build-dev:
	CGO_ENABLED=0 $(GO) build -tags dev -trimpath -ldflags '$(LDFLAGS)' -o $(BIN)/dev/ ./cmd/...

test:
	$(GO) test ./...

test-dev:
	$(GO) test -tags dev ./...

vet:
	$(GO) vet ./... && $(GO) vet -tags dev ./...

install: build
	install -D -m0755 $(BIN)/twinboxd $(DESTDIR)$(PREFIX)/bin/twinboxd
	install -D -m0755 $(BIN)/twinbox $(DESTDIR)$(PREFIX)/bin/twinbox
	install -D -m0755 $(BIN)/twinbox-agent $(DESTDIR)/usr/lib/twinbox/twinbox-agent
	install -D -m0644 scripts/host-setup/twinboxd.service $(DESTDIR)/etc/systemd/system/twinboxd.service

# Milestone 1 validation on a prepared host (needs root and Incus).
e2e: build
	scripts/e2e/m1.sh

# Milestone 2: agent sessions and the web UI (needs root, Incus, Chromium).
e2e-ui: web build-dev
	scripts/e2e/m2.sh

clean:
	rm -rf bin
