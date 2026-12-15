# Cot build. Binaries are static (CGO_ENABLED=0) so cot-agent runs in
# any Environment distro.
VERSION ?= $(shell git describe --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
GO ?= go
PREFIX ?= /usr/local
# Build output directory (the dev VM builds from a read-only mount).
BIN ?= bin

.PHONY: build build-dev web web-dev test test-dev vet install dist desktop e2e e2e-isolation e2e-sessions clean

# The web UI is embedded into cotd; run `make web` before `make build` to
# include it (without it cotd serves a placeholder page).
web:
	cd apps/web && npm ci --no-audit --no-fund && npm run build
	touch internal/web/dist/.gitkeep

# Live-reloading UI against a running cotd (http://localhost:5173).
web-dev:
	cd apps/web && npm run dev

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN)/ ./cmd/...

# Dev builds accept X-Cot-Dev-User (multi-user testing on one account).
build-dev:
	CGO_ENABLED=0 $(GO) build -tags dev -trimpath -ldflags '$(LDFLAGS)' -o $(BIN)/dev/ ./cmd/...

test:
	$(GO) test ./...

test-dev:
	$(GO) test -tags dev ./...

vet:
	$(GO) vet ./... && $(GO) vet -tags dev ./...

# Builds nothing, because root often has no Go: run `make web build` first.
install:
	install -D -m0755 $(BIN)/cotd $(DESTDIR)$(PREFIX)/bin/cotd
	install -D -m0755 $(BIN)/cot $(DESTDIR)$(PREFIX)/bin/cot
	install -D -m0755 $(BIN)/cot-agent $(DESTDIR)/usr/lib/cot/cot-agent
	install -D -m0755 $(BIN)/cot-runner $(DESTDIR)$(PREFIX)/bin/cot-runner
	install -D -m0644 scripts/host-setup/cot-runner.service $(DESTDIR)/etc/systemd/system/cot-runner.service
	install -D -m0644 scripts/host-setup/cotd.service $(DESTDIR)/etc/systemd/system/cotd.service
	test -e $(DESTDIR)/etc/cot/cotd.env || { install -D -m0644 scripts/host-setup/cotd.env $(DESTDIR)/etc/cot/cotd.env && \
		sed -i "s/@ADMIN@/$${SUDO_USER:-root}:$${SUDO_UID:-0}/" $(DESTDIR)/etc/cot/cotd.env; }

# A release archive for one architecture, as the release workflow publishes
# it: run `make web` first. scripts/install.sh installs it.
GOARCH ?= $(shell $(GO) env GOARCH)
DIST := dist/cot_linux_$(GOARCH)
dist:
	rm -rf $(DIST) $(DIST).tar.gz
	CGO_ENABLED=0 GOOS=linux GOARCH=$(GOARCH) $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(DIST)/bin/ ./cmd/cotd ./cmd/cot ./cmd/cot-runner
	CGO_ENABLED=0 GOOS=linux GOARCH=$(GOARCH) $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(DIST)/lib/ ./cmd/cot-agent
	install -D -m0644 -t $(DIST)/systemd scripts/host-setup/cotd.service scripts/host-setup/cot-runner.service
	install -m0644 scripts/host-setup/cotd.env $(DIST)/
	install -m0755 scripts/host-setup/host-setup.sh scripts/install.sh $(DIST)/
	echo $(VERSION) > $(DIST)/VERSION
	tar -C dist -czf $(DIST).tar.gz cot_linux_$(GOARCH)

# The desktop app for this computer (needs Rust and Node).
desktop:
	cd apps/desktop && npm ci --no-audit --no-fund && npm run build

# End-to-end suites on a prepared host: see e2e/README.md. They need root.
e2e: e2e-isolation e2e-sessions

e2e-isolation: build
	e2e/isolation.sh

e2e-sessions: web build
	e2e/sessions.sh

clean:
	rm -rf bin dist
