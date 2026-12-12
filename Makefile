# Twinbox build. Binaries are static (CGO_ENABLED=0) so twinbox-agent runs in
# any Template distro.
VERSION ?= $(shell git describe --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
GO ?= go
PREFIX ?= /usr/local

.PHONY: build build-dev test test-dev vet install e2e clean

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/ ./cmd/...

# Dev builds accept X-Twinbox-Dev-User (multi-user testing on one account).
build-dev:
	CGO_ENABLED=0 $(GO) build -tags dev -trimpath -ldflags '$(LDFLAGS)' -o bin/dev/ ./cmd/...

test:
	$(GO) test ./...

test-dev:
	$(GO) test -tags dev ./...

vet:
	$(GO) vet ./... && $(GO) vet -tags dev ./...

install: build
	install -D -m0755 bin/twinboxd $(DESTDIR)$(PREFIX)/bin/twinboxd
	install -D -m0755 bin/twinbox $(DESTDIR)$(PREFIX)/bin/twinbox
	install -D -m0755 bin/twinbox-agent $(DESTDIR)/usr/lib/twinbox/twinbox-agent
	install -D -m0644 scripts/host-setup/twinboxd.service $(DESTDIR)/etc/systemd/system/twinboxd.service

# Milestone 1 validation on a prepared host (needs root and Incus).
e2e: build
	scripts/e2e/m1.sh

clean:
	rm -rf bin
