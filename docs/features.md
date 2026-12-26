# Cot — Feature Overview

Cot lets you run AI coding agents in isolated Linux sandboxes on your own hardware and work with them from a browser, desktop app, phone, or CLI. This document summarizes what Cot provides today.

## Sessions & Automatic Sandbox Lifecycle

Users work with **sessions**, not containers. Cot manages the sandbox behind each session automatically:

- **One isolated sandbox per session:** Starting a session clones an isolated Incus container (with nested Docker and Docker Compose) from a cached copy-on-write snapshot. Parallel sessions never collide on files, ports, databases, or background services.
- **Multi-repository workspaces:** Pick one or more repositories when starting a session—from the environment, your GitHub account, or any HTTPS URL—each with a base branch. Cot clones missing repositories and puts each on a fresh `cot/...` branch.
- **Auto-pause and resume:** Idle sessions pause automatically (default 30 minutes via `--idle-timeout`), freeing CPU and RAM while keeping disk state. Sending a message, opening the terminal, or opening a file resumes the sandbox and reloads the conversation where the agent supports ACP `session/load`.
- **Per-user running caps:** Each user has a limit on concurrently running sandboxes (default 10). When at the cap, Cot pauses the longest-inactive session automatically to make room.
- **Unsaved work protection:** Deleting a session checks for uncommitted files, unpushed commits, and stashes across its repositories (also recorded at pause) and asks for confirmation before discarding work.

## Multi-Agent Thread UI (ACP)

Cot drives coding agents through the **Agent Client Protocol (ACP)** in one unified conversation interface:

- **Supported agents:**
  - **Claude Code** (`claude-agent-acp`)
  - **Codex** (`codex-acp`)
  - **Cursor** (`cursor-agent acp`)
  - **OpenCode** (`opencode acp`)
  - **Antigravity** (`agy acp`)
  - **Echo** — built-in test agent requiring no AI account
- **Structured event stream:** Streams assistant messages, reasoning/thought blocks, plans, tool calls and outputs, unified file diffs, and interactive permission approvals (`Allow` / `Deny`). History is persisted on `cotd`, so reloading a tab, switching devices, or restarting `cotd` never loses output.
- **Model, effort, and mode controls:** Choose or change the agent's model, effort level, and execution mode at session start or at any time (including while paused). Choices persist across restarts. Before your first session with an agent the new session page cannot list its models; it says they load once the session starts.
- **Switch agents mid-session:** Pick another agent you are signed in to beside the composer, between turns. It starts in the same sandbox, so the files and branch are as the last agent left them, installing itself there first if needed. With the next message it gets a summary of the conversation so far: the messages, the steps by name, and the latest plan. Switching back to an earlier agent resumes its own conversation where it can, with a summary of only what it missed.
- **Continue when a limit runs out:** Under "When a limit runs out" on the Credentials page, list agents to continue with, in order, each on its default model or one you choose. When the session's agent reports its plan limit used up, Cot switches the session to the first listed agent that is signed in and not out itself, and sends it the failed message again. A session or automation that would start on a used-up agent starts on the fallback instead. The session stays on the new agent; if no agent is left, the thread shows the agent's own limit error.
- **Message queue:** Keep typing while the agent is busy. Queued messages can be edited or removed and are delivered one by one as turns finish. **Stop and send** interrupts the active turn and sends a message immediately; stopping a turn holds the rest of the queue back.
- **Rich input & telemetry:**
  - Attach images by pasting, dragging, or picking files.
  - Mention workspace files with `@` and invoke agent commands with `/`.
  - View context window usage and compact conversations.
  - See images the agent shows: when a reply points to an image file in the sandbox with Markdown (`![a screenshot](/tmp/shot.png)`), the thread shows it. PNG, JPEG, GIF and WebP up to 10 MB are shown; the file is read each time, so a deleted file shows a note instead, and viewing a paused session resumes it. Cot gives every agent a built-in `cot-show-images` skill that explains this.
  - Track live account plan limits (such as Claude's 5-hour/weekly limits and Codex rate limits) on the Credentials page and beside the composer.
- **Attention & notifications:** Sessions that finish or wait for approval while you are elsewhere show an unread indicator and tab count, with optional browser or native desktop notifications.

## Built-in Workbench

Every session includes side panels alongside the chat thread:

- **Details:** On wide windows, a card beside the chat shows the agent, environment, repositories and branch, with the Git actions, open pull requests and the size of the changes. Hide it with its button in the header; it gives way to an open side panel.
- **Changes (`⌘⇧G`):** Inspect diffs per repository relative to the base branch (including uncommitted and untracked files), leave line comments and send them to the agent, and ask the agent to commit, push, and open a pull request. Cot instructs the agent never to commit directly to the base branch or force-push, and displays GitHub PR and check status. While a session is open, Cot checks its pull requests again every minute, so one merged or closed on GitHub shows without another turn.
- **Files (`⌘⇧E`):** Browse non-ignored repository files and edit text files up to 1 MB in a CodeMirror editor. Saves check content hashes so you never accidentally overwrite a file the agent modified since you opened it.
- **Terminal (``Ctrl+` ``):** Open a full interactive shell (`xterm.js` with resize) inside the session's repository. The shell stays alive when you navigate away and closes only when the session pauses or `cotd` restarts.
- **Preview:** Use a web app that runs in the session, such as a dev server on `localhost:3000`, right beside the chat. Pick one of the open ports or type an address. Hot reload, WebSockets and calls that the page makes to other `localhost` ports of the session (`fetch("http://localhost:8000/…")`) work without changes, and each session keeps its own cookies, so two sessions can be signed in to the same app side by side. It shows only apps of the session, not other sites, and works on the box and in the tailnet, not at a public address (`--public-url`). See [what previews cannot do](architecture.md#previews).
- **Plan:** When the agent asks to approve a plan, it opens beside the chat on wide screens, where it is easier to read than in the approval card. It stays there for the rest of the session and can be copied.

## Scripted Environments

Environments define the baseline software every session starts with—toolchains, databases, Docker images, and network rules—without manual container snowflakes:

- **Setup script:** Runs as root on a Debian base image (`debian/13` by default) the first time a session needs the environment on a machine. Cot caches the result as a copy-on-write snapshot keyed by the script's hash, so subsequent sessions clone in seconds. Changing the setup script triggers a fresh build on the next session.
- **On-demand agent installs:** Coding agent CLIs are installed into an environment build the first time a session requests that agent, and refreshed automatically when an install is more than 7 days old.
- **Credential-free builds:** Setup scripts receive no secrets, and every build snapshot is scanned on the host for stray credentials (agent logins, SSH keys, Git/Docker/cloud tokens, shell history). Builds that leave credentials behind are refused and deleted.
- **Startup script:** Runs inside the session's repository on every new session and after every resume (with `$COT_FIRST_START=1` on first boot) and has access to the session's secrets. Failures show the tail of the output in the thread and save full logs to `/tmp/cot-startup.log`.
- **Governance:** Every server includes a `default` environment. Any user can create environments; only an environment's **maintainers** and **admins** can edit its scripts, network access, secrets, or maintainers, or delete it.
- **Changes proposed by agents:** An agent can read its session's environment and propose a new setup script, startup script or network allowlist through Cot's own MCP server (`get_environment`, `propose_environment_change`). The change shows as an approval card with a diff against the environment as it is now. Nothing changes until you pick **Apply**, and only if you may edit the environment; the agent hears what happened. A new setup script is built when the next session starts.

## Credentials, Secrets & Security

Cot shares environments across a team while strictly isolating each user's credentials and running sandboxes:

- **Per-user credential vault:** Each user connects their own accounts in **Settings → Credentials** (or `cot auth`):
  - **Interactive Sign in** for Claude Code, Codex (ChatGPT), and Antigravity (Google), running the CLI's own login inside a short-lived temporary sandbox.
  - **API keys & tokens** for Claude, Cursor, OpenCode, OpenAI, Gemini, and GitHub. GitHub, OpenAI, and Gemini keys are verified against the provider on save.
- **Host-side token injection:** For supported tokens (Claude Code, OpenCode, OpenAI, Gemini, GitHub), sessions never see the real token—they receive a placeholder that Cot's host egress proxy swaps for the real credential only on outbound HTTPS requests to that provider's hosts. Changing or removing a token restarts the agents of your idle sessions, so their next message uses the new one; a session that is working picks it up when it next starts.
- **Layered Secrets:** Manage encrypted environment variables across three scopes—**personal**, **environment** (maintainer-managed), and **global** (admin-managed)—with precedence `personal > environment > global`. Values are encrypted at rest with `/etc/cot/secrets.key` and never shown again. Any secret can be configured as a **stand-in (network secret)** bound to specific hosts so the real value stays in the egress proxy.
- **Sandbox isolation & egress allowlists:**
  - Every sandbox runs in its own isolated Linux uid/gid range (`security.idmap.isolated`), on a dedicated bridge with NIC port isolation, Incus network ACLs, and an `nftables` guard blocking sibling sandboxes, the host, and the tailnet. On a host that also runs Docker, Cot lets sandboxes past Docker's forward policy to the internet only, not to the LAN or Docker's networks.
  - Maintainers can set an environment's network policy to an **allowlist** of hostnames (agent and GitHub hosts remain allowed). Restricted sandboxes have no network interface and route solely through the per-sandbox proxy; blocked hosts surface as notices in the session.
- **Role-based access & audit log:** Two roles (`admin`, `member`) plus per-environment maintainers, enforced by one centralized policy (`authz.Can`). Sandboxes, sessions, and credentials are strictly owner-only—even admins receive `404` on another user's session. Security-relevant actions write to an append-only audit log. Offboarding a user revokes access, removes their sandboxes, and wipes their vault.

## Customization: Skills & MCP Servers

Customize agent behavior across sessions without rebuilding environments:

- **Skills:** Create personal skills or admin-managed global skills (personal overrides global on name collision) via form or `.zip` upload (`SKILL.md` plus supporting scripts, references, and templates up to 10 MB / 500 files). Cot syncs skills into the active agent's skills directory each time a session starts (`~/.claude/skills`, Codex's `skills`, or `~/.agents/skills`) and cleans up deleted ones. Cot adds its own `cot-show-images` skill unless you have one of that name.
- **MCP Servers:** Configure personal or global **stdio** (command inside the sandbox) or **HTTP** (URL) MCP servers—with JSON paste from a server's README. Secrets are referenced as `${NAME}` in environment variables or headers and interpolated from each user's runtime environment when the agent starts, so shared servers automatically use each user's own tokens.

## Automations

Run unattended coding tasks as regular sessions owned by you:

- **Schedules:** Trigger sessions hourly, daily, on weekdays, weekly, or on any 5-field cron expression in your time zone (up to every 5 minutes), or trigger immediately with **Run now**. Missed runs while `cotd` is down are skipped rather than piled up, and a scheduled run skips if its previous run is still active or waiting for approval.
- **GitHub triggers:** Start runs on pull requests (`opened`, `labeled`), pull request reviews, issues (`opened`, `labeled`), issue/PR comments (with optional phrase matching such as `@cot`), pushes, or failed workflow runs—restricted to repository collaborators and verified via webhook signatures.
- **Slack triggers:** Start runs from `@app` mentions or slash commands (optionally filtered by channel and Slack user), verified via Slack's signing secret, with Cot replying in-thread with a link to the session.
- **Full transparency & takeover:** Every automation run is a normal session in your sidebar using your credentials, so you can watch progress, approve permissions, or take over at any time. Public webhook endpoints expose only `/hooks/`, with delivery deduplication and per-hook rate limits.

## Clients, Deployment & Multi-Machine Runners

- **Web UI & PWA:** Responsive desktop and mobile interface with light/dark themes, keyboard shortcuts (`?` for help), and a command palette (`⌘K` / `Ctrl+K`). Over HTTPS (such as Tailscale), installs to your phone's home screen as a PWA.
- **macOS Desktop App:** Lightweight Tauri v2 wrapper with native notifications, Dock unread count, overlay title bar, keyboard menu integration, and a multi-server switcher.
- **CLI (`cot`):** Scriptable admin and user commands over `cotd`'s Unix socket (`cot environment`, `cot sandbox`, `cot auth`, `cot runner`, `cot user`, `cot audit`, with `--json` output).
- **Flexible deployment:**
  - **Single Linux box:** Access locally on loopback, via `ssh -L`, or privately across devices with embedded Tailscale (`tsnet`).
  - **Cloud control plane (`--no-local-runner`):** Run `cotd` behind a TLS proxy with Google sign-in (`--public-listen`, `--public-url`) and sealed cloud vault storage, while all sandboxes execute on remote runners at home or in another network.
- **Remote Runners (`cot-runner`):** Attach additional Linux machines (e.g., GPU servers or larger dev hosts) using one-time admin join tokens and per-runner user allowlists. Runners connect outbound to `cotd` over a multiplexed WebSocket tunnel (no inbound ports required), build environments on demand, and automatically place new sessions on runners with a warm build or the fewest active sandboxes.
