# Cot

> **Your local dev environment, replicated.**

Cot runs AI coding agents in isolated Linux sandboxes on your own machine—or across a pool of machines—and lets you drive them from a web UI, macOS desktop app, or CLI.

Each coding session gets its own copy-on-write container (Incus + btrfs/ZFS, with nested Docker), cloned in seconds from a cached environment build. Sessions stay isolated from each other, the host, and your tailnet, pause automatically when idle, resume on your next message, and keep your credentials private per user.

## Documentation

- **[Feature Overview (`docs/features.md`)](docs/features.md)** — What Cot does: sessions, supported agents, workbench tools, scripted environments, credentials & secrets, skills, MCP servers, automations, and multi-machine runners.
- **[Architecture (`docs/architecture.md`)](docs/architecture.md)** — High-level overview of components (`cotd`, `cot-runner`, `cot-agent`, clients), data flows, isolation, and tech stack.
- **[Deployment & Remote Access (`docs/deploy.md`)](docs/deploy.md)** — Tailscale setup, macOS app and phone PWA, GitHub/Slack webhooks, remote runners, and running Cot in a cloud with Google sign-in.
- **[End-to-End Tests (`e2e/README.md`)](e2e/README.md)** — Running the CLI isolation and browser session suites.

## Quick Setup (Linux)

On Debian 12+ or Ubuntu 24.04+ (x86-64 or ARM64) with root access:

```bash
curl -fsSL https://github.com/tuanna-hsp/cot/releases/latest/download/install.sh | sudo bash
```

The installer asks a few questions (whether sessions run on this machine, an optional Tailscale hostname, and storage pool size), installs Incus and Cot, makes your account the first admin, and starts `cotd` at `http://localhost:7780`.

### First steps

1. **Open the UI** at `http://localhost:7780` (or tunnel it over SSH with `ssh -L 7780:127.0.0.1:7780 you@host`). On loopback, Cot identifies you by the Unix account that owns the connection—no login page needed. To access it from your Mac or phone over Tailscale, see [docs/deploy.md](docs/deploy.md).
2. **Connect your credentials** in **Settings → Credentials** (or via CLI):

   ```bash
   cot auth login claude    # or codex, antigravity
   ```

   You can also save API keys (Cursor, OpenCode, OpenAI, Gemini) and a fine-grained GitHub token (read/write **Contents** and **Pull requests**; optional read **Checks**). To try Cot without an AI account, pick the built-in **Echo** agent.
3. **Customize an environment (optional).** Every server starts with a `default` environment. Edit its setup/startup scripts or network allowlist in **Settings → Environments**, or with the CLI:

   ```bash
   cot environment create myapp --setup setup.sh --startup startup.sh
   cot environment set myapp --setup -              # read setup script from stdin
   cot environment egress myapp allowlist registry.npmjs.org
   ```

   The setup script runs as root on Debian the first time a session needs that environment on a machine, and the result is cached until the script changes. No secrets or logins belong in the setup script (builds that leave credentials behind are rejected).
4. **Add teammates (optional):**

   ```bash
   cot user add bob --unix-uid 1001                  # local Linux user
   cot user add bob --tailscale-login bob@example.com # over Tailscale
   cot user add bob --email bob@example.com           # cloud mode with Google sign-in
   ```

### Upgrading & installer options

Re-run the install command to upgrade; it preserves `/etc/cot/cotd.env` and asks whether to change settings. For scripted installs or upgrades, pass flags after `bash -s --`:

- `--yes` — upgrade without prompts
- `--tailscale-hostname cot` / `--no-tailscale` — configure Tailscale
- `--pool-size 100GiB` — set or grow the Incus storage pool
- `--runner --server URL --token TOKEN` — join this machine as a remote runner
- `--cloud` — install `cotd` without Incus for cloud control-plane mode
- `--set NAME=VALUE` / `--unset NAME` — change `cotd` options in `/etc/cot/cotd.env`
- `--uninstall` — remove binaries and services (keeps data and sandboxes)

Run `install.sh --help` for the full list. Behind a TLS-intercepting proxy, pass `--trust-bundle /path/ca.pem` to `cotd`.

## Build from Source

Requires Go, Node 22+ (for the embedded web UI), and root on Linux for host setup and install:

```bash
sudo scripts/host-setup/host-setup.sh   # Incus >= 6.0.7 (Zabbly), btrfs pool, nftables
make web build && sudo make install     # installs binaries, systemd units, and /etc/cot/cotd.env
sudo systemctl enable --now cotd
```

## macOS Development (Lima VM)

Sandboxes require Linux, so on macOS `cotd` and Incus run inside a Lima Linux VM while you use the browser UI, desktop app, and editor on your Mac:

```bash
brew install lima                       # plus Node 22+ on the Mac for UI builds
scripts/dev-vm/dev-vm.sh up             # first run downloads Ubuntu and Incus (~10 min)
open http://localhost:7780
```

After code changes, rebuild and restart with `scripts/dev-vm/dev-vm.sh sync`. Other subcommands: `shell`, `logs`, `stop`, `delete`. Inside the VM, run `sudo cot ...` to act as the same admin user as the browser. The checkout is mounted read-only in the VM, so run `gofmt` and `npm` on macOS. Treat the dev VM as a single-user box (Lima's port forward arrives as uid 0).

## Desktop App (macOS)

Download `Cot-macos.zip` from the [releases page](https://github.com/tuanna-hsp/cot/releases) (see [docs/deploy.md](docs/deploy.md#4-open-it-on-your-mac) for first-launch quarantine removal), or build it locally with Rust, Node 22+, and Xcode command-line tools:

```bash
make desktop
```

The app loads the UI directly from your Cot server—server upgrades do not require rebuilding the app—and adds native notifications, Dock unread counts, and a multi-server switcher.

## Testing & Releases

```bash
make vet && make test && make test-dev  # Go vet and unit tests (including dev build tag)
cd apps/web && npm run typecheck        # Web UI typecheck
make web-dev                            # Live-reload UI against a running cotd
```

End-to-end tests require root, Incus, and Chromium (run them inside the dev VM or a dedicated test host, never on a daily machine):

```bash
sudo make e2e-isolation                 # CLI: environments, isolation, credentials, offboarding
sudo make e2e-sessions                  # Browser: sessions, git, files, terminals, secrets
sudo make e2e                           # Both suites
```

To publish a release, push a version tag (or run the Release workflow in GitHub Actions):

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
