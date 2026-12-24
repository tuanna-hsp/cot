# Cot

> **Your local dev environment, replicated.**

Cot runs AI coding agents in isolated Linux sandboxes on your own machine—or across a pool of machines—and lets you drive them from a web UI, macOS desktop app, or CLI.

Each coding session gets its own copy-on-write container (Incus + btrfs/ZFS, with nested Docker), cloned in seconds from a cached environment build. Sessions stay isolated from each other, the host, and your tailnet, pause automatically when idle, resume on your next message, and keep your credentials private per user.

## Documentation

- **[Install & Deployment (`docs/install.md`)](docs/install.md)** — Linux setup, Tailscale access, macOS desktop app and phone PWA, GitHub/Slack webhooks, remote runners, cloud mode with Google sign-in, and building from source.
- **[Feature Overview (`docs/features.md`)](docs/features.md)** — What Cot does: sessions, supported agents, workbench tools, scripted environments, credentials & secrets, skills, MCP servers, automations, and multi-machine runners.
- **[Architecture (`docs/architecture.md`)](docs/architecture.md)** — High-level overview of components (`cotd`, `cot-runner`, `cot-agent`, clients), data flows, isolation, and tech stack.
- **[End-to-End Tests (`e2e/README.md`)](e2e/README.md)** — Running the CLI isolation and browser session suites.

## Development

### macOS dev VM (Lima)

Sandboxes require Linux, so on macOS `cotd` and Incus run inside a Lima Linux VM while you use the browser UI, desktop app, and editor on your Mac:

```bash
brew install lima                       # plus Node 22+ on the Mac for UI builds
scripts/dev-vm/dev-vm.sh up             # first run downloads Ubuntu and Incus (~10 min)
open http://localhost:7780
```

After code changes, rebuild and restart with `scripts/dev-vm/dev-vm.sh sync`. Other subcommands: `shell`, `logs`, `stop`, `delete`. Inside the VM, run `sudo cot ...` to act as the same admin user as the browser. The checkout is mounted read-only in the VM, so run `gofmt` and `npm` on macOS. Treat the dev VM as a single-user box (Lima's port forward arrives as uid 0).

### Build & tests

```bash
make vet && make test && make test-dev  # Go vet and unit tests (including dev build tag)
cd apps/web && npm run typecheck        # Web UI typecheck
make web-dev                            # Live-reload UI against a running cotd
make desktop                            # Build the macOS Tauri app (needs Rust, Node 22+, Xcode CLT)
```

End-to-end tests require root, Incus, and Chromium (run them inside the dev VM or a dedicated test host, never on a daily machine):

```bash
sudo make e2e-isolation                 # CLI: environments, isolation, credentials, offboarding
sudo make e2e-sessions                  # Browser: sessions, git, files, terminals, secrets
sudo make e2e                           # Both suites
```

### Releases

Push a version tag (or run the Release workflow in GitHub Actions):

```bash
git tag v0.1.0 && git push origin v0.1.0
```

[`.github/workflows/release.yml`](.github/workflows/release.yml) runs tests and publishes Linux `amd64`/`arm64` archives, `install.sh`, `SHA256SUMS`, and the macOS app. Tags with a hyphen (e.g. `v0.2.0-rc.1`) are published as pre-releases. `make web dist` builds a local release archive.

## Repository layout

| Path | What |
| --- | --- |
| `cmd/cotd` | Control plane daemon (with embedded local runner or cloud vault hub) |
| `cmd/cot-runner` | Standalone remote compute runner |
| `cmd/cot-agent` | Static in-sandbox runtime (ACP harness bridge, outbox, echo test agent) |
| `cmd/cot` | CLI client over `cotd`'s Unix socket |
| `internal/service` | Core use cases (sessions, builds, runners, secrets, skills, MCP, automations, hooks, files, git) |
| `internal/api`, `internal/client` | HTTP/JSON API, SSE session stream, WebSocket PTYs, webhooks, and Go client |
| `internal/web` | Guarded web handler serving the embedded React UI |
| `internal/auth`, `internal/tailnet`, `internal/webauth` | Caller identity: Unix socket/TCP uid, embedded `tsnet` WhoIs, Google OIDC sign-in |
| `internal/authz`, `internal/audit` | Centralized authorization policy (`authz.Can`) and append-only audit log |
| `internal/store` | SQLite persistence (WAL mode) and embedded schema migrations |
| `internal/preview` | Shows sessions' web apps on ports of their own: reverse proxy, port leases, cookie renaming |
| `internal/runner` | `Runner` interface, `pool` router, `remote` HTTP/WebSocket+yamux transport, `hub` vault runner, `fake` test runner |
| `internal/driver/incus` | Incus driver (btrfs/ZFS CoW, nested Docker, isolated idmaps, network ACLs, nftables) |
| `internal/egress` | Per-sandbox HTTP/HTTPS egress proxy, allowlists, local CA, and token injection |
| `internal/harness`, `internal/vault`, `internal/seal`, `internal/credscan` | Harness registry & adapters, per-user vault, secret encryption, build credential scanner |
| `internal/acp`, `internal/agentd`, `internal/proto` | ACP JSON-RPC client, `cot-agent` session manager & durable outbox, `cotd`↔`cot-agent` contract |
| `internal/github`, `internal/keycheck`, `internal/cron`, `internal/ident` | GitHub API client, API key verification, cron parser, identifier validation |
| `apps/web` | React + TypeScript + Vite + Tailwind web UI / PWA |
| `apps/desktop` | Tauri v2 macOS desktop shell |
| `scripts/install.sh`, `scripts/host-setup`, `scripts/dev-vm` | Release installer, Linux host bootstrap & systemd units, macOS Lima dev VM |
| `.github/workflows` | CI and release workflows |
| `e2e` | End-to-end test suites (CLI isolation and browser sessions) |
