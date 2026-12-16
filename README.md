# Cot

> **Your local dev environment, replicated.**

Cot is a self-hosted sandbox wrapper and remote control plane for AI coding agents that deploys to your own Linux dev box.

Instead of fighting cloud-environment drift or juggling local Git worktrees, port collisions, and shared databases, Cot lets you:

1. **Describe an Environment with a setup script**—toolchains, local databases/services, Docker images. Each machine builds it on a small Debian image the first time a session needs it and keeps the build until the script changes. The agent a session uses is installed when it is first needed. No credentials go into the Environment: each user's subscriptions and API keys are delivered per Sandbox.
2. **Builds are copy-on-write snapshots** (Incus + btrfs, ZFS optional), checked for credentials before any session uses them.
3. **Just start a session.** Cot clones an exact, isolated sandbox for it in under 3 seconds, pauses it when idle, resumes it on your next message and deletes it with the session—each with its own filesystem, ports, services, Git state, and network isolation from sibling sandboxes and the tailnet.
4. **Drive sessions remotely** through a unified multi-harness thread UI (built on the Agent Client Protocol, **ACP**) from a Web/PWA or Desktop app over Tailscale—with native mobile, **Customize** (skills/MCP), and **Automations** designed in from day one.
5. **Share one dev box with teammates on the same tailnet:** Environments and shared project config live once on the box, while each teammate connects their own AI subscriptions and Git identity—delivered only into their own sandboxes through per-harness credential adapters, with centralized authorization and an audit log.
6. **Scale out to a multi-device Runner Pool:** The control plane (`cotd`) is cleanly abstracted from compute (`cot-runner`) behind a pluggable `Runner` interface—shipping as a single embedded binary on day one, while letting you join extra Linux boxes, GPU homelabs, or Mac minis later.

## Documentation

- **[Requirements (`docs/requirements.md`)](docs/requirements.md)** — Vision, user journeys, v1 functional & non-functional requirements, and v2+ roadmap (Runner Pool, Customize & Automations).
- **[Architecture & Tech Stack (`docs/architecture.md`)](docs/architecture.md)** — Control-plane / runner-pool / sandbox-agent topology, Incus CoW lifecycle, credential adapters & authorization, sandbox network isolation, ACP event-sourced session engine, threat model, stack rationale, and phased build plan.

## Planned Stack

| Layer | Technology |
| --- | --- |
| Control plane & CLI (`cotd`, `cot`) | Go (single static binary, ships with embedded local runner by default) |
| Compute node (`cot-runner`) | Go (pluggable drivers: Incus Linux in v1; Tart macOS / GPU / cloud burst later) |
| In-sandbox runtime (`cot-agent`) | Go (static Linux binary: ACP bridge, PTY, Git/diff, port watch) |
| Sandbox isolation & builds | Linux **Incus** (nested-Docker system containers by default, optional KVM VMs) + **btrfs** CoW |
| Local macOS dev & testing | **Lima** Linux dev VM hosting Incus + btrfs (clients run natively on macOS) |
| Persistence | SQLite (WAL mode) — event-sourced session logs & metadata |
| Agent protocol | **ACP** (Agent Client Protocol, JSON-RPC 2.0) + raw PTY fallback |
| Web / PWA client | TypeScript, React, Vite |
| Desktop client | **Tauri v2** wrapping the Web UI |
| Remote networking & identity | **Tailscale `tsnet`** (embedded, `WhoIs` identity) |

## Status

**Milestone 1 — in progress.** A proof of concept validated the core assumptions. The Milestone 1 core engine is implemented as a CLI-first MVP:

- `cotd` is the control plane, with an embedded local Incus runner. It provides a SQLite store, `authz.Can` with a full matrix test, an append-only audit log, and preflight checks. Local users are identified by their Unix uid over the API socket.
- Environments are a setup script, a startup script and network access, changed by their maintainers. Builds are cached per machine and setup script, and a build that leaves credentials behind is refused.
- Sandboxes are owned by one user and run in isolated idmaps on a dedicated bridge. That bridge's ACL rejects the host and the tailnet, and NIC port isolation plus an nftables guard block other traffic. Each Sandbox has resource limits and a per-user quota, and is generalized before first boot.
- Per-user credentials are stored in a vault whose paths the runner derives itself. They are delivered as in-memory env tokens (`claude`, `cursor`, `opencode`, `gemini`, `openai`, `gh`) or a mounted config dir (`codex`, `antigravity`).
- Offboarding detaches credentials, destroys the user's Sandboxes and wipes their vault.

- Agent sign-in: **Sign in** in Settings → Credentials (or `cot auth login <agent>`) runs the agent's own login in a temporary sandbox. Claude's token, or the Codex or Antigravity login, goes to your vault, and Cot deletes the sandbox.
- Cot asks GitHub, OpenAI and Google whether a token or key works when you save it, and refuses one they reject. Other credentials are checked by the agent's next turn.

**Milestone 2 — first slice implemented: agent sessions and the web UI.**

- `cot-agent` runs ACP harnesses inside a Sandbox as the `dev` user, normalizes their output into events and keeps them in a durable outbox until `cotd` acknowledges them. Each Sandbox gets its own agent token, written root-only before first boot.
- `cotd` stores every session as an event log in SQLite. A pump per session moves events out of the agent, so history survives daemon restarts and reconnects. The agent ends when its Sandbox stops; the next message restarts both (and resumes the conversation where the harness supports `session/load`).
- The web UI (`apps/web`, embedded in `cotd`) streams threads with tool calls, diffs, plans and permission approvals, switches modes, and opens browser terminals (with resize) into sessions. The terminal of a session opens next to the chat, in the session's repository. Its shell keeps running when you leave the page, until the session pauses or `cotd` restarts. Files opens an editor next to the chat for text files up to 1 MB. It lists what Git does not ignore, and it does not overwrite a file that the agent changed since you opened it. It also covers environments, credentials, users and the audit log.
- Harnesses: `claude` (`claude-agent-acp`), `codex` (`codex-acp`), `cursor` (`cursor-agent acp`), `opencode` (`opencode acp`), `antigravity` (`agy acp`) and a built-in `echo` agent that needs no account, for trying things out.

Every session has its own Sandbox, which Cot creates, pauses after 30 idle minutes (`--idle-timeout`), resumes and deletes. Environments work the same way: they start when you use them and stop when idle. Deleting warns about uncommitted or unpushed Git work.

In a session you can:

- **Pick repositories** when you start: several at once, from the environment, your GitHub account or an https URL, each with a base branch. Cot clones what is missing and puts each one on a new `cot/...` branch.
- **Choose the model, effort and mode** at the start or at any time, also while the session is paused. The choices survive restarts. The agent itself says what it offers, so the first session with an agent starts with its defaults.
- **Keep writing while the agent works.** Messages wait in a queue, which you can edit, and are sent one by one as turns finish. "Stop and send" interrupts the agent. Stop holds the rest of the queue back.
- **Attach images**: paste, drop or pick them.
- **See the context usage** and compact the conversation.
- **See your plan limits** (Claude's 5-hour and weekly limits, Codex rate limits) when the agent reports them: on the Credentials page, and next to the composer, always shown during a session.
- **Review the changes** per repository, comment on lines and send the comments to the agent, then have the agent commit, push and open a pull request with the button above the message box. Cot tells the agent not to commit to the base branch and never to force-push. To enforce it, protect the branch on GitHub.
- **See what finished.** Sessions that finished while you looked elsewhere get a dot and count in the tab's title. The menu under your name turns on browser notifications.
- Type `@` to mention a file and `/` to run one of the agent's commands.

Environments, secrets and skills set up what every session needs:

- **Tokens stay outside sessions.** A session gets a stand-in for your Claude, OpenCode, Gemini, OpenAI and GitHub tokens. Cot's proxy on the box puts the real token into requests to that service only. For that, every session trusts a certificate authority of its machine, kept in `/var/lib/cot/egress-ca`, and sends its traffic through the proxy.
- **Network access.** Maintainers can limit an environment's sessions to an allowlist of hosts (Settings → Environments → Network, or `cot environment egress <name> allowlist <host>...`). The hosts of the agents and GitHub are always allowed. Programs then connect through a proxy that Cot sets in `https_proxy`; a blocked host shows a notice in the session. Changes reach new sessions, and paused ones when they resume.
- **Other machines.** Admins add more Linux machines in the tailnet as runners (Settings → Runners, or `cot runner add`). An environment stays on the machine it was made on, with its sessions. Invitations that no machine has used yet are listed there, and an admin can cancel them. See [deploy.md](docs/deploy.md#add-another-machine).
- **Startup script.** Maintainers give an environment a Bash script (Settings → Environments). It runs in the session's repository before the agent starts, in new sessions and again after a pause. `$COT_FIRST_START` is 1 in a new session. If it fails or exceeds its time limit, the session shows the end of the output and goes on. The full output is in `/tmp/cot-startup.log` in the session.
- **Secrets** are environment variables for sessions (Settings → Secrets): your own, shared by an admin with everyone, or shared by an environment's maintainers with its sessions (Environments → Secrets). Yours win over an environment's, and an environment's over everyone's. Cot encrypts them with `/etc/cot/secrets.key` (`--secrets-key`) and never shows a value again. Agents can read them, so share only what an agent may use. For an API key, choose **A stand-in**, and list the hosts it is for. Sessions then never see the key: Cot puts it into HTTPS requests to those hosts only.
- **Skills** are playbooks that agents load when a task calls for one (Settings → Skills): your own, or shared by an admin with everyone. Yours replace a shared one with the same name. Write one in the form, or upload a `.zip` of a skill folder: its `SKILL.md` and the scripts, references and templates beside it (up to 10 MB, 500 files). Each time a session's agent starts, Cot writes them where that agent looks, and removes the ones that were deleted: `~/.claude/skills` for Claude Code, `skills` in Codex's folder, `~/.agents/skills` for Cursor and OpenCode. Only the session's agent gets them, since some agents also read the others' folders. Each repository's own `AGENTS.md` or `CLAUDE.md` is still where its instructions belong.
- **MCP servers** give agents tools from other services (Settings → MCP servers): your own, or shared by an admin with everyone. A server is a command that the agent runs inside the session (stdio) or a URL (HTTP); paste the JSON from a server's README to fill in the form. Tokens are not stored with the server: write `${NAME}` in an environment variable or header, such as `Authorization: Bearer ${GH_TOKEN}`, and each user's own secret or credential is filled in inside the sandbox when the agent starts. A server whose secret is missing, or that the agent cannot use, is left out with a notice in the session.
- **Automations** start a session on a schedule, with a task as its first message (Automations in the sidebar): every hour, every day, on weekdays, every week, or any cron expression, in your time zone, at most every 5 minutes. Each run is a normal session of yours, started as you with your credentials, so it shows up in your list and you can take over. If the agent asks for permission, the run waits for you, and the next one is skipped until it is done; choose a mode that does not ask to let runs finish on their own. **Run now** starts one at once. A run that was due while cotd was not running is skipped, not started late. An automation can also start on a GitHub event (pull request, issue, comment, review, push, failed workflow run) or a Slack mention or slash command, through a URL that GitHub or Slack posts to; see [the deployment guide](docs/deploy.md#start-automations-from-github-or-slack).

Cot runs on one box. People reach it there, with `ssh -L`, or [through Tailscale](docs/deploy.md), in a browser, the [desktop app](#desktop-app) or [on a phone](docs/deploy.md#5-open-it-on-your-phone), where it installs to the home screen. More CLI commands and offboarding extras are deferred.

## Install

On a Debian 12+ or Ubuntu 24.04+ machine (x86-64 or ARM):

```bash
curl -fsSL https://github.com/tuanna-hsp/cot/releases/latest/download/install.sh | sudo bash
```

It asks a few questions (whether sessions run on this machine, a name in your tailnet, the storage size), installs Incus and Cot, makes you the first admin, and starts Cot at http://localhost:7780. Then:

```bash
cot auth login claude                          # your own credentials, kept in your vault
cot environment set default --setup setup.sh   # optional: toolchains, Docker images... (no logins!)
```

To use it from your other computers through Tailscale, see [Run Cot on a Linux box and use it from your Mac](docs/deploy.md).

Run the same command again to upgrade; it asks whether to change the settings too. Options instead of questions, for scripts: add `-s --` after `bash`, then for example `--tailscale-hostname cot`, `--no-tailscale`, `--pool-size 100GiB`, `--set NAME=VALUE` or `--unset NAME` for any option of `cotd`, or `--yes` to only upgrade. A rerun changes only what you name. `install.sh --help` lists them all. The Mac app is `Cot-macos.zip` on the [releases page](https://github.com/tuanna-hsp/cot/releases).

### From source

```bash
sudo scripts/host-setup/host-setup.sh        # Incus >= 6.0.7 (Zabbly), btrfs pool, nftables
make web build && sudo make install          # you become the first admin; options are in /etc/cot/cotd.env
sudo systemctl enable --now cotd
```

### Releases

Push a tag, or run the Release workflow in the Actions tab with a version:

```bash
git tag v0.1.0 && git push origin v0.1.0
```

[`.github/workflows/release.yml`](.github/workflows/release.yml) tests, then publishes `cot_linux_amd64.tar.gz`, `cot_linux_arm64.tar.gz`, `install.sh` and `SHA256SUMS`, and adds the Mac app when it is built. A tag with a dash, such as `v0.2.0-rc.1`, is a pre-release, which `latest` skips. `make web dist` builds an archive locally; unpacked, `sudo ./install.sh` installs it without a download.

### macOS (Lima VM)

Sandboxes need Linux, so on a Mac `cotd` and Incus run in a Lima VM and you use the UI in your browser:

```bash
brew install lima            # plus Node 22+ for the UI build
scripts/dev-vm/dev-vm.sh up  # first run downloads Ubuntu and Incus (~10 min)
open http://localhost:7780
```

After code changes run `scripts/dev-vm/dev-vm.sh sync`. Other commands: `shell`, `logs`, `stop`, `delete`. Inside the VM use `sudo cot ...`; you are the same admin user as in the browser. The UI is signed in as the uid that owns the connection, and Lima's port forward arrives as root, so the first admin is mapped to uid 0. Anything else running as root in that VM would act as that admin too, so treat the VM as a single-user dev box.

### Desktop app

`make desktop` builds a small Mac app (Tauri, in `apps/desktop`) that opens the UI of a Cot server in its own window. It needs Rust, Node 22 and Xcode's command line tools. The app adds system notifications, a count on its Dock icon, a list of servers, and menu items for the command palette (⌘K) and Settings (⌘,). The UI comes from the server, so an upgrade of `cotd` needs no new app. On a Mac the window has no separate title bar: the session's header sits beside the window buttons and moves the window. A server's pages can show notifications and move the window, and nothing else on your computer, and links to other sites open in your browser. The app is not signed by Apple, so build it on the Mac that uses it.

### Web UI

`cotd` serves the UI on `http://127.0.0.1:7780` (`--web-listen`). It identifies you by the Unix account that owns the browser's connection, the same way as the CLI, so there is no login page. From another machine, use [Tailscale](docs/deploy.md), or tunnel it with `ssh -L 7780:127.0.0.1:7780 you@host` and open `http://localhost:7780`. Use `--web-host name:port` if you reach it under another host name. The UI follows your system's light or dark setting; change it in the menu under your name.

Most actions have a key. **⌘K** (Ctrl+K elsewhere) opens a command palette for every action on the page, sessions and Settings; **?** lists the shortcuts, and so does Settings → General. Hovering over a button shows its key. The side panels open and close with **⌘⇧G** (Changes), **⌘⇧E** (Files) and **Ctrl+`** (Terminal), also from inside the terminal, **⌘/** chooses the model, and **⌘B** (Ctrl+B) shows or hides the sidebar.

Build the UI into the binary with `make web build` (needs Node 22). To try a session without an AI account, pick the **Echo** agent.

Every server has an environment called **default**. Change its scripts, or make more environments, in Settings → Environments or with `cot environment`:

```bash
cot environment create myapp --setup setup.sh --startup startup.sh
cot environment set myapp --setup -              # a new setup script, from stdin
cot environment egress myapp allowlist registry.npmjs.org
```

The **setup script** runs as root on Debian (`--base-image` of `cotd`) when a session first needs the environment on a machine. The result is kept until the script changes, so later sessions start in seconds; a change is built by the next session. Secrets are not available to it, and a build that leaves a login behind is refused. The **startup script** runs in every session, after its repositories are cloned and before the agent starts, with the session's secrets. The agent a session uses is installed in the build the first time, and again when that install is a week old. A session's header links to its environment's settings.

Then connect your credentials in Settings → Credentials:

| Agent | How to connect |
| --- | --- |
| Claude Code | **Sign in**, or a token from `claude setup-token` |
| Codex | **Sign in** with ChatGPT, or an OpenAI API key |
| Cursor | An API key from the Cursor dashboard |
| OpenCode | Nothing for its free models; an OpenCode API key, or another provider's key in Settings → Secrets |
| Antigravity | **Sign in** with Google, or a Gemini API key |

**Sign in** opens a terminal that runs the agent's own login in a temporary sandbox: open the link, sign in, and paste the code back if it asks for one. It needs an environment that has the agent, and stops after 10 minutes. For GitHub, create a fine-grained token with read and write access to Contents and Pull requests. Read access to Checks is optional and shows the check results of your pull requests.

To add a teammate, an admin runs `cot user add bob --unix-uid 1001` (or `--tailscale-login bob@example.com`, or `--email bob@example.com` for Google sign-in on a Cot in a cloud). Bob then uses his own `cot` against the same socket. Behind a TLS-intercepting proxy, start `cotd` with `--trust-bundle /path/ca.pem`.

The end-to-end suites are in [`e2e/`](e2e/README.md). `sudo make e2e-isolation` checks environments, isolation between two users' sandboxes, credentials and offboarding through the CLI. `sudo make e2e-sessions` drives sessions through the web UI in a real browser. `sudo make e2e` runs both.

## Repository layout

| Path | What |
| --- | --- |
| `cmd/cotd`, `cmd/cot`, `cmd/cot-agent` | Daemon, CLI, in-sandbox agent |
| `internal/github` | The GitHub API calls: repositories, branches, pull requests |
| `internal/acp`, `internal/agentd`, `internal/proto` | ACP JSON-RPC, the agent's session runtime and outbox, the cotd↔agent contract |
| `internal/web`, `apps/web` | Guarded web handler with the embedded UI, and the React UI source |
| `internal/tailnet` | Cot as a device in a tailnet, and who its callers are |
| `internal/seal` | Encryption of saved secrets |
| `apps/desktop` | The desktop app (Tauri) |
| `internal/runner`, `internal/driver/incus` | Runner interface and the Incus driver |
| `internal/service`, `internal/api`, `internal/client` | Use cases (authz + audit), HTTP API over the Unix socket, client |
| `internal/authz`, `internal/auth`, `internal/audit` | Policy, caller identity, audit log |
| `internal/store` | SQLite schema and queries |
| `internal/vault`, `internal/credscan`, `internal/harness` | Credential vault, build scanner, harness registry |
| `scripts/install.sh` | The installer that releases publish |
| `scripts/host-setup` | Host bootstrap (Incus), systemd units |
| `.github/workflows` | CI, and releases on a version tag |
| `e2e` | End-to-end suites: isolation (CLI) and sessions (browser) |
