# Cot — Product & Functional Requirements

## 1. Problem Statement

Developers who rely heavily on AI coding agents today face an awkward tradeoff:

1. **Hosted cloud agents** (Claude Code Web, Codex Cloud, Cursor Cloud Agents, Boxes.dev) run asynchronously and isolate tasks, *but* they suffer from environment drift, painful re-configuration of local services/secrets, vendor lock-in to a single harness, or metered compute costs on someone else's infrastructure.
2. **Local multi-agent orchestrators** (git worktree managers, T3 Code local, Paradev BYOC) match the local environment and use existing AI subscriptions, *but* worktrees only isolate files—parallel agents still collide on ports (`:3000`, `:5432`), local databases, caches, Docker daemons, and host state, and your laptop must stay awake.

**Cot's goal:** Combine the exact fidelity of a hand-configured local machine with the clean per-session isolation and remote drivability of cloud sandboxes—running entirely on **your own Linux dev box**, shared safely by a small team.

---

## 2. Core Principles

- **Interactive setup, not YAML-first:** You should be able to open a terminal into an Environment, install whatever you want the way you normally work, verify your app runs, and hit *Snapshot*. Declarative scripts are optional helpers, never a prerequisite. *(Changed 2026-12-15: an Environment is a setup script, a startup script and network access, which each runner builds and caches until the script changes, so that environments work the same on every runner. Agents are installed when a session first needs them. Changing the scripts from a session's chat is planned.)*
- **Zero instance conflicts:** Every coding session gets its own isolated copy of the environment—its own filesystem, loopback ports, local databases, and background processes.
- **Sessions, not sandboxes:** Users start sessions. Cot creates, pauses, resumes and deletes the Sandbox behind each one; nobody has to manage Sandboxes.
- **Harness-agnostic, subscription-friendly:** Work seamlessly with any coding agent CLI (Claude Code, Codex, OpenCode, Cursor CLI, Gemini CLI, etc.) using each user's own paid subscriptions or API keys.
- **Shared environments, private credentials:** Environments and Snapshots are shared by the team; AI subscriptions, Git tokens, Sandboxes, and terminals belong strictly to one user.
- **Thread-first remote UX, terminal when needed:** Drive agents through a clean, reflowable, Zed-style multi-harness thread UI (powered by **ACP**) from desktop or phone, while always keeping an interactive terminal one click away.
- **Self-hosted & private by default:** Code, transcripts, and agent logins live on your dev box. Remote access runs over your private **Tailscale** tailnet with zero third-party SaaS dependencies.
- **Honest security model:** Document what an autonomous agent *can* reach (see [Architecture §8 Threat Model](architecture.md#8-security--threat-model)) rather than claiming absolute isolation.
- **Built to grow into a personal agent platform:** Clean primitives from v1 so **Customize** (skills, MCP servers) and **Automations** (scheduled & event-triggered headless runs) slot in without re-architecting.

---

### Current focus (decided 2026-12-12, updated 2026-12-14)

Everything works on a **single box**, used on it or from another computer through Tailscale ([guide](deploy.md)). Startup hooks, secrets, the desktop app, Tailscale access and phone use (Journey D, the installable PWA of FR-5.1) are built. So is a second shape (built 2026-12-15): `cotd` in a cloud, such as on EC2, outside any tailnet, behind a TLS proxy (`--public-listen`, `--public-url`), with Google sign-in for people whose verified email an admin set on their user, and no sandboxes of its own (`--no-local-runner`). Runners connect out to it over one WebSocket, and it keeps the users' logins sealed and hands them to runners as on a single box. The desktop app signs in through the system browser, confirmed with a code. Still deferred, without being dropped from the design:

- Further CLI work (FR-5.3); the existing admin and setup commands stay
- Further offboarding work (FR-4.7): grace period and retained transcripts
- The Auth Helper's own image and egress limits for sign-in (the sign-in works without them)
- Default resource limits per environment (the per-user running cap stays)
- Op handles and `op_id` idempotency for retried requests; Runner calls stay synchronous
- KVM VM mode for sandboxes (FR-1.1); every sandbox is a container
- The warm pool of pre-started sandboxes (Clone latency, §6)
- Observability (§6): usage figures per sandbox, storage pool alerts and the raw ACP trace
- Deep links in the desktop app, and opening the session from a notification (FR-5.2)
- User-registered custom ACP commands (FR-3.1); the built-in agents stay
- Backup and recovery tooling (§6); `deploy.md` notes what to copy
- Automations beyond cron schedules, manual runs and GitHub and Slack triggers (§5.6): generic webhook and API triggers, and the follow-through after a run (verification, push or PR, summary, stopping the sandbox). Each run stays a normal session that its owner finishes

---

## 3. Core Concepts (Domain Model)

| Concept | Definition |
| --- | --- |
| **Control Plane (`cotd`)** | The single lightweight server owning Tailscale identity (`tsnet`), users, authorization, SQLite event logs, shared/personal secrets, scheduling, and client APIs. Ships with an **embedded local Runner** by default for single-box simplicity. |
| **Runner (`cot-runner`)** | A compute node (Linux VPS, homelab GPU box, spare Mac mini) that joins the control plane outbound over Tailscale, advertises capability labels (`linux`, `amd64`, `gpu`, `macos`), and runs local Environments/Snapshots/Sandboxes via a pluggable driver (Incus in v1; Tart/cloud later). |
| **User** | A teammate identified by Tailscale identity (`tsnet` WhoIs → login) and present on the host allowlist with a role (`admin` or `member`). Owns their own auth vault, Git identity, personal secret overrides, and Sandboxes/Sessions. |
| **Environment** | A **team-shared**, persistent, mutable sandbox configured via terminal on an origin Runner (repos, runtimes, DBs, Docker images, agent CLIs—no personal credentials). Edited only by its **maintainers** (or admins), one editor at a time via an **edit lock**. |
| **Snapshot** | A **team-shared**, immutable, versioned copy-on-write capture of a stopped/paused Environment (e.g., `myapp@v3`), taken only after a credential scan passes. Optionally replicated lazily to other compatible Runners. *(Replaced 2026-12-15 by **builds**: a runner's cached result of an Environment's setup script, scanned for credentials, which users never see.)* |
| **Sandbox** | The private environment behind **one Session**, managed by Cot and not shown in the UI. A **user-owned**, live, isolated environment cloned from a Snapshot on a chosen Runner, given *only* its owner's credentials, network-isolated from sibling Sandboxes and the tailnet. Affinity-bound to that Runner until destroyed. |
| **Session (Thread)** | What users work with: a persistent, event-sourced conversation with an agent harness, in its own Sandbox that lives and dies with it. Owned by the Sandbox's user (with optional, explicit read-only transcript sharing); history remains readable in `cotd` even if the Runner goes offline. |
| **Harness** | An AI coding agent CLI (e.g., `claude`, `codex`, `opencode`, `cursor`) driven via ACP (preferred) or raw PTY fallback, described in the Harness Registry together with its **Credential Adapter**. |
| **Credential Adapter** | Per-harness spec describing how a user's credentials are obtained (login command), delivered into a Sandbox (`env_token`, `dir_mount_rw`, or `copy_in_writeback`), where the CLI is pointed (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`, `GH_CONFIG_DIR`, …), and how health is checked (status command). |
| **Auth Connection** | The record that a given user has connected a given harness: strategy, account label, health status (`ok`/`expired`/`error`), and last verification time. |
| **Profile / Customization** *(v2)* | Portable bundle of rules, skills, hooks, MCP servers, and env templates applied across Environments and Sandboxes. |
| **Automation** *(v2)* | A trigger (cron, webhook, GitHub event, manual) that clones a Sandbox from a Snapshot, executes a prompt/workflow headlessly, and reports/opens a PR. |

---

## 4. Core User Journeys

### Journey A: Create & Snapshot an Environment ("Setup once")

*(Changed 2026-12-15: a maintainer writes the setup script in Settings → Environments, or with `cot environment create/set --setup`. The next session on each runner builds it; later sessions reuse the build until the script changes. Every server has a `default` environment. There is no shell into an environment, no edit lock and no snapshot command.)*
1. A maintainer (or admin) creates a new Environment (choosing a base Linux image + container or KVM VM mode).
2. They acquire the Environment's **edit lock** and open a terminal into it (from Web/Desktop UI or `cot environment shell <environment>`).
3. They install toolchains (`mise`, Node, Go, Python, Postgres, Docker, etc.), clone repos over HTTPS, install agent CLIs, and verify the app builds and runs. They do **not** log in to any agent CLI or `gh` here—credentials come from each user's vault.
4. They run `cot snapshot <environment> --label ready` (or click **Take Snapshot** in UI).
5. Cot pauses/stops the Environment, runs a **credential scan** (refusing the snapshot and listing offending paths if, e.g., `~/.claude/.credentials.json`, `~/.codex/auth.json`, `~/.config/gh/hosts.yml`, `~/.ssh/id_*`, `~/.docker/config.json`, `.git-credentials`, or shell history are found), then captures a versioned CoW snapshot and releases the edit lock. The Environment can keep evolving into new snapshots (`v2`, `v3`) without affecting existing Sandboxes.

### Journey B: Spin Up an Isolated Coding Session ("Replicate on demand")
1. From Web/Desktop (or mobile browser PWA), user clicks **New Session**, selects:
   - Environment Snapshot (defaults to latest)
   - Repo / base branch (optional startup hook runs `git fetch && git checkout -b <branch>`)
   - Harness + model (only harnesses with a healthy Auth Connection for this user are enabled; expired ones show **Reconnect**)
   - Execution mode (Ask-before-tool vs. Autonomous/YOLO inside sandbox)
2. Cot clones a fresh Sandbox from the Snapshot (agent reachable in **< 3 seconds**, excluding user startup hooks), regenerates its machine identity, applies resource limits and network isolation, delivers the owner's credentials and merged secrets, and launches the selected harness.
3. User sends a prompt and watches structured output live: assistant text, thinking/plans, tool calls, file diffs, and permission requests.
4. Multiple sessions—across multiple users—run concurrently, each running `npm run dev` on `:3000` with its own Postgres DB, with zero conflicts.

### Journey C: Inspect and Ship
1. User opens the **Diff / Git** view to inspect changes, leave follow-up instructions, or drop into an interactive shell inside that Sandbox (e.g., to `curl localhost:3000` or run tests).
2. User approves/pushes the branch or creates a PR using *their own* GitHub credentials (via `gh` / Git credential helper).
3. When finished, the user just leaves: an inactive session pauses by itself (zero CPU/RAM) and resumes on the next message. **Delete** removes the conversation and its files, with a warning if work is not pushed.

### Journey D: Walk Away & Resume From Another Device
1. User starts a long task on Desktop, closes the laptop lid.
2. Sandbox and harness keep running on the Linux dev box; all ACP events are durably buffered by `cot-agent` and persisted to the host event log.
3. User opens the Web PWA on their phone over Tailscale, sees full scrollback replayed cleanly at mobile width, approves a pending permission prompt or sends a steering message, and checks the resulting diff.

### Journey E: Onboard a Teammate on the Same Tailnet
1. An admin adds a teammate's Tailscale login (e.g., `teammate@company.com`) to the allowlist with role `member`.
2. Teammate opens the Cot Web/Desktop URL over Tailscale—automatically identified via `tsnet` WhoIs—and sets their Git name/email.
3. Teammate clicks **Connect Harnesses** (Claude Code, Codex, OpenCode, Cursor, GitHub). For each, Cot starts a short-lived, network-restricted **Auth Helper** and runs the CLI's login flow (device-code where available) in a browser terminal; on exit, it verifies the login with the harness's status command and records a healthy Auth Connection—no host SSH needed.
4. Teammate immediately sees all shared Environments and Snapshots (`myapp@v3`) and clicks **New Session**. Their Sandbox boots with the shared dev environment + shared project secrets, bound exclusively to *their* AI subscriptions and Git identity.

### Journey F: Offboard a Teammate
1. An admin removes a user from the allowlist.
2. Cot immediately revokes their access, stops their Sandboxes (destroying them after a grace period), wipes their auth vault and Auth Connections, and prompts the admin to reassign Environment maintainership.
3. Their session transcripts remain read-only for admins; every step is recorded in the audit log.

### Journey G: Scale Out With a Multi-Device Runner Pool *(v1.5 / v2)*
1. Team outgrows one dev box—or wants GPU tasks on a homelab PC and iOS builds on a Mac mini.
2. Admin issues a runner join token; the owner runs `cot-runner join --server https://cot.<tailnet>.ts.net --token … --labels linux,amd64,gpu` on the new box. The runner (a tagged Tailscale node) connects outbound (no inbound ports needed) and appears in the pool with its available CPU/RAM/disk and the set of users allowed to schedule onto it.
3. When starting a Session or Automation, Cot schedules the Sandbox onto an online Runner matching the Environment's labels and the user's runner allowance (preferring warm snapshot replicas and free capacity), or lets the user pick a specific Runner explicitly.
4. If a spare device sleeps or disconnects, its Sandboxes show as `unreachable` while all past session history stays readable in the UI; once it reconnects, the Sandboxes resume cleanly.

---

## 5. Functional Requirements

### 5.1 Environment & Snapshot Management (v1)
- **FR-1.1:** Create, list, start, stop, shell into, and delete Environments backed by Incus. Default mode: unprivileged system container with **nested Docker & `docker compose` enabled out of the box** (`security.nesting=true` on a `btrfs` CoW pool) so every cloned sandbox runs its own isolated Docker daemon, compose stacks, networks, and ports. Optional mode: Incus KVM VM (`--vm`) on KVM-capable Linux hosts for full kernel isolation.
- **FR-1.2:** Create named/versioned immutable Snapshots of an Environment via CoW storage (`btrfs` primary, `zfs` supported), capturing toolchains, local services, and pre-pulled Docker images so clones start warm. Snapshots are always taken with the Environment **stopped or paused** so databases and Docker state are consistent.
- **FR-1.3:** Support an optional per-Environment **startup hook** script run when a new Sandbox boots from a Snapshot (e.g., `git pull`, create feature branch, `docker compose up -d`). The hook runs as the sandbox's dev user after credentials and secrets are delivered, has a configurable timeout (default 5 min), keeps its output in a log file in the Sandbox, and a failure shows the end of the output in the thread rather than destroying the Sandbox. It runs again when a paused Sandbox starts, because services do not survive a pause; `COT_FIRST_START` tells the two apart.
- **FR-1.4 — Credential-Free Snapshots:** Credentials are never delivered into Environments, and every snapshot is preceded by a **credential scan** of well-known credential paths (agent CLI auth files, `gh` hosts, SSH private keys, Docker auth, `.git-credentials`, shell history). A failing scan blocks the snapshot and lists the offending paths; admins may override per-path with an audited justification.
- *(2026-12-15: FR-1.2 to FR-1.5 now apply to builds. A build is snapshotted stopped, scanned like a snapshot, and refused without override when it holds credentials. Maintainers and admins change an environment's scripts and network access; there is no edit lock.)*
- **FR-1.5 — Environment Governance:** Each Environment has a list of **maintainers**. Only maintainers and admins may shell into, modify, snapshot, or delete it. Editing requires an exclusive **edit lock** (with holder, acquired-at, and admin break-lock); only the lock holder may snapshot.
- **FR-1.6 — Clone Generalization:** Before first boot of every Sandbox, regenerate `/etc/machine-id`, SSH host keys, Docker engine ID, and `cot-agent` identity/token so clones never share identity.
- **FR-1.7 — Trust Bundle & Registry Mirror:** Admins can configure a CA trust bundle (for TLS-intercepting proxies) and a container registry mirror. Both are applied to Environments and Sandboxes automatically, so many sandboxes behind one public IP don't hit anonymous registry rate limits.

### 5.2 Sandbox Lifecycle (v1)
- **FR-2.0 — One Sandbox per Session:** Starting a session takes an environment, an agent and an optional first message. Cot clones a Sandbox from the latest Snapshot for that session alone; sessions never share files, ports or processes. The UI has no Sandbox management.
- **FR-2.1:** Clone a Sandbox from any Snapshot in seconds (CoW clone).
- **FR-2.2:** Support Sandbox states: `provisioning`, `running`, `stopping`, `stopped` (disk preserved), `unreachable` (runner offline), `error`, `destroyed`.
- **FR-2.3 — Automatic pause and resume:** A session without activity for the idle timeout (default 30 min, `--idle-timeout`) is paused: its Sandbox stops and keeps its disk. The next message, or opening its terminal, resumes it. A session is never paused while a turn runs, while it waits for an approval, or while a terminal is open. The shell of a closed terminal keeps running until the session pauses. Background processes do not survive a pause.
- **FR-2.4:** Guard against accidental work loss: deleting a session with uncommitted files, unpushed commits or stashes in a Git repository under the home directory needs explicit confirmation that lists them. If the check is not possible, say so and ask. The state is recorded at pause, so paused sessions are covered too.
- **FR-2.5 — Resource Limits & Quotas:** Every Sandbox gets default CPU, memory, and disk limits (overridable per Environment within admin-set bounds). Each user has a cap on concurrently running Sandboxes; at the cap, the longest-inactive session is paused to make room, and only if all are busy is a new one refused. The host reserves headroom on the storage pool and refuses new clones (with a clear error) before the pool fills.
- **FR-2.6 — Network Isolation (mandatory):** Sandboxes cannot reach each other, the host's own addresses (including its Tailscale IP), or any tailnet address (`100.64.0.0/10`, `fd7a:115c:a1e0::/48`). Sandboxes have no network path to the host at all: the runner reaches `cot-agent` through a host-side Unix socket (containers) or vsock (VMs). General internet egress is allowed unless an egress profile (FR-4.5) restricts it.

### 5.3 Multi-Harness Agent Runtime & ACP (v1)
- **FR-3.1:** Unified **Harness Registry** supporting ACP-native harnesses and ACP-bridged harnesses (initial targets: **Claude Code**, **Codex**, **OpenCode**, **Cursor CLI**, **Antigravity**, plus user-registered custom ACP commands). Each entry includes its Credential Adapter (FR-4.1) and whether it supports ACP session resume (`session/load`).
- **FR-3.2:** Structured **ACP session streaming**: message chunks, reasoning/plans, tool calls & outputs, file edits/diffs, mode/model selection, and interactive permission prompts (`allow once`, `allow session`, `deny`).
- **FR-3.3:** **Event-sourced session history** stored on the host daemon—survives client disconnects, browser reloads, daemon restarts, and runner/tunnel interruptions. `cot-agent` keeps a **durable, sequence-numbered outbox** and only drops events once `cotd` acknowledges them; clients use cursor-based catch-up replay.
- **FR-3.4:** *(Removed 2026-12-12: it conflicts with FR-2.0.)* Starting a second harness inside an existing Sandbox is not supported. To have another agent review work, push a branch and start a new session.
- **FR-3.5:** **Interactive PTY Terminal** inside any Environment (maintainers only) or Sandbox (owner only) (xterm.js in Web/Desktop + CLI attach), usable both for Environment setup and as a fallback for non-ACP CLIs.
- **FR-3.6 — Session Resume After Stop:** When a stopped Sandbox restarts, sessions on harnesses that support `session/load` resume their conversation; others start a new provider session in the same thread with a visible `system.notice`.

### 5.4 Identity, Authorization & Per-User Credentials (v1 → v2)
- **FR-4.1 (v1) — Per-User Auth Vault & Credential Adapters:** Maintain a separate host vault per user (`/var/lib/cot/auth/<user_id>/<harness>`, owned by that user's isolated uid range, `0700`). Each harness declares a Credential Adapter that picks one delivery strategy:
  - `env_token` *(preferred)*: long-lived token (e.g., `GH_TOKEN`, a CLI-issued long-lived OAuth token, or an API key) injected into the harness's environment in memory—no mounts, no refresh races.
  - `dir_mount_rw`: the user's vault directory is mounted at a neutral path (`/opt/cot/auth/<harness>`) and the CLI is pointed at it via its config-dir variable (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`, `GH_CONFIG_DIR`, …) so the Environment's own `$HOME` dotfiles are never shadowed and OAuth refreshes stay shared across the user's clones.
  - `copy_in_writeback`: credentials are copied in at boot and written back to the vault (newest-wins) on stop—for CLIs that misbehave with concurrently shared files.

  The supported strategy per harness is validated in the Milestone 1 spike, not assumed. Invariants:
  - A Sandbox only ever receives credentials of its `owner_user_id`; the **runner derives the vault path itself** and never accepts a path from the caller.
  - Environments and Auth Helpers never receive any vault other than (for the helper) the one being logged in.
- **FR-4.2 (v1) — Self-Service Harness Login:** Users connect their own harness and `gh` credentials from Web/Desktop/CLI via an ephemeral **Auth Helper**: a minimal dedicated image (not an Environment), mounting only `vault/<user>/<harness>`, egress restricted to that provider's login domains, with a 10-minute TTL, destroyed on exit. Device-code flows are preferred. After exit, Cot runs the adapter's status command and records an **Auth Connection** (`ok`/`expired`/`error`, account label, `last_verified_at`). Connections are re-verified periodically and before session start; the UI surfaces **Reconnect** on expiry.
- **FR-4.3 (v1) — Layered Secrets (Shared + Personal):** Support **shared** encrypted environment variable sets (scoped to the team or to specific Environments; admin-managed) merged with optional **per-user** overrides and per-user Git author/committer identity. Secrets are delivered to `cot-agent` in memory at boot and never written into Environments or Snapshots. *(Updated 2026-12-14: an Environment's maintainers manage its secrets, and a secret can be a **network secret** bound to hosts. Sessions then get a placeholder, and the egress proxy puts the value into HTTPS requests to those hosts only (FR-4.9).)*
- **FR-4.4 (v1) — Identity & Authorization:**
  - Every request is identified via embedded **`tsnet` WhoIs** on its source address, mapped to an allowlisted user. Tagged (non-user) Tailscale nodes are rejected on user APIs; Runners authenticate separately (join token + tag). A loopback-only `--dev-user` mode exists only in dev builds.
  - All access decisions go through one policy function (`authz.Can(user, action, resource)`) applied to every REST handler, WebSocket subscription, and PTY attach, per this matrix:

    | Resource / Action | member | admin |
    | --- | --- | --- |
    | Environments & Snapshots: list, read, clone | ✅ | ✅ |
    | Environment: shell, edit, snapshot, delete | maintainers only | ✅ |
    | Own Sandbox: lifecycle, PTY, session control | ✅ | ✅ |
    | Another user's Sandbox / PTY / session control | ❌ | ❌ (no break-glass in v1) |
    | Session transcript (read-only) | owner, or explicitly shared | owner, explicitly shared, or offboarded user's |
    | Shared secret sets: write | ❌ | ✅ |
    | Users, roles, runners, quotas | ❌ | ✅ |
  - The authorization matrix is covered by table-driven tests.
- **FR-4.5 (v1) — Network Egress Profiles:** Optional outbound allowlist per Environment so autonomous/YOLO runs can be restricted to, e.g., package registries and Git hosts. The hosts of the agents and GitHub are always allowed. A restricted Sandbox has no network card: programs connect through an HTTP proxy on its loopback that the runner serves for that Sandbox alone, so the allowlist is by host name rather than by address. The proxy never connects to the host, the tailnet, the host's LAN or other Sandboxes, even for an allowed name. A blocked host shows a notice in the session. Changes reach new sessions, and paused ones when they resume. (Isolation from siblings/tailnet is always on—see FR-2.6.)
- **FR-4.6 (v1) — Per-User Git Access:** Environments ship a generic credential helper (`git config --system credential.helper '!gh auth git-credential'`) that resolves to the sandbox owner's `gh` credentials; author/committer identity comes from injected env. Git over HTTPS only in v1 (no SSH keys in Sandboxes).
- **FR-4.7 (v1) — Offboarding:** Removing a user revokes access immediately (credential devices are hot-detached from their running Sandboxes), stops their Sandboxes (destroyed after a configurable grace period), wipes their vault and Auth Connections, and requires reassignment of Environments they solely maintain.
- **FR-4.8 (v1) — Audit Log:** Record security-relevant events (logins, user/role changes, Environment edit locks and snapshots, credential-scan overrides, auth connections, offboarding, runner joins) in an append-only audit log visible to admins.
- **FR-4.9 (v2) — Host-Side Credential Injection Proxy:** *(Built 2026-12-14 for agent tokens sent in a header or query: Claude Code, OpenCode, Gemini and OpenAI keys, GitHub. Not for directory logins or Cursor's key.)* (Inspired by Paradev) Inject placeholder tokens inside Sandboxes and swap each user's real API keys / GitHub tokens on outbound HTTPS requests so raw secrets never exist in sandbox memory or disk.

### 5.5 Remote Clients, Local Mac Testing & Networking (v1 → v2)
- **FR-5.1 (v1):** Responsive **Web App (PWA)** served by `cotd`, installable on mobile (iOS/Android Safari/Chrome) and desktop browsers, optimized for both widescreen review and one-thumb mobile approvals.
- **FR-5.2 (v1):** **Desktop App (Tauri v2)** wrapping the Web UI with native window chrome, OS notifications and fast multi-host switching. Deep links, and opening the session from a notification, are still open.
- **FR-5.3 (v1):** **CLI (`cot`)** for power users & scripting (`cot environment`, `cot snapshot`, `cot new`, `cot shell`, `cot auth`, `cot logs`, `--json` output).
- **FR-5.4 (v1):** Remote access via embedded **Tailscale `tsnet`** with WhoIs identity verification—zero open public ports, `cotd` not reachable from Sandboxes.
- **FR-5.5 (v1):** **First-class macOS local dev & test harness:** A one-command **Lima** Linux VM bootstrap (`scripts/dev-vm/`) running the exact same Linux `cotd` + Incus + btrfs + nested Docker stack locally on Apple Silicon Macs, so the entire system (including multi-user isolation via `--dev-user`) can be developed and tested end-to-end on macOS. (OrbStack is unverified for nested Incus and is not a supported path until proven.)
- **FR-5.6 (v2):** Dedicated native mobile app (Expo / React Native) with push notifications (APNs/FCM) + optional self-hosted E2E encrypted relay for non-Tailscale access.

### 5.6 Future Platform Extensions: Runner Pool, Customize & Automations (Designed-In)
The architecture must keep clean extension seams from v1 for:

- **Multi-Device Runner Pool:**
  - **Runner Abstraction (v1 seam):** `cotd` talks to all sandboxes exclusively through an explicit `Runner` interface (shipping with an embedded local Incus runner in v1 so single-box setup remains zero-config).
  - *(Built 2026-12-14: remote Linux runners that join with an admin's one-time token, have a per-runner user allowlist, and are picked when an environment is made. Label scheduling and snapshot replication are not built.)*
  - **Remote Runners & Label Scheduling (v1.5/v2):** Standalone `cot-runner` nodes join outbound over Tailscale with an admin-issued join token, advertise OS/arch/hardware labels (`linux`, `amd64`, `gpu`, `macos`, `xcode`) and live capacity, declare which users may schedule onto them, and tunnel ACP/PTY traffic back to `cotd`.
  - **Snapshot Replication & Pluggable Drivers (v2):** Lazy incremental snapshot sync between compatible Incus runners (over Tailscale or object storage), plus additional drivers such as **Tart** (APFS CoW macOS VMs) or cloud-burst sandboxes.
  - **Cross-Runner Auth & Offline Resilience (v2):** Sync encrypted per-user auth bundles from `cotd` only to runners the user is allowed on (with user-runner affinity to avoid OAuth refresh races, graduating to the Credential Injection Proxy); keep session transcripts readable when a runner goes offline.
- **Customize (Cursor-inspired):**
  - **Skills:** Reusable task playbooks mounted into every Sandbox.
  - **MCP Registry:** Manage MCP servers centrally—either running *inside* the Sandbox or running *on the Host* and forwarded into Sandboxes with per-sandbox scoped tokens.
  - *(Removed 2026-12-14: Rules & Instructions, because each repository's `AGENTS.md` or `CLAUDE.md` covers them, and lifecycle hooks across harnesses. The environment's startup hook (FR-1.3) stays.)*
- **Automations (Cursor-inspired):**
  - **Triggers:** Cron schedules, GitHub webhooks (PR opened, review comment, issue labeled), Slack/webhook triggers, or CLI/API calls.
  - *(Built 2026-12-15: cron schedules, and GitHub and Slack triggers. Each event automation has its own URL under `/hooks/`, which cotd serves to the internet through Tailscale Funnel (`--tailscale-funnel`) or behind a proxy (`--hooks-url`), and nothing else of cotd. GitHub events are checked with the webhook secret and start runs only for collaborators; Slack requests are checked with the app's signing secret, and Cot replies in the thread.)*
  - **Headless Execution:** Trigger → clone fresh Sandbox from Snapshot → run prompt with specified Harness + Profile → run verification hooks → push branch / open PR / send summary notification → auto-stop or destroy Sandbox. Runs authenticate as the Automation's owner (check each provider's terms for unattended use of subscription plans).
  - **Run History & Human Takeover:** Every automation run is just a normal Session + Sandbox, so its owner can open any running or failed automation in the UI and take over interactively.

---

## 6. Non-Functional Requirements

- **Clone latency:** Snapshot → Sandbox with `cot-agent` reachable in **< 3 seconds** (container mode on btrfs) and **< 15 seconds** (KVM VM mode), excluding user startup hooks and harness startup. The PoC measured 2.4–2.6 s p50 for single clones (outliers to 3.3 s) on a 4-vCPU host, rising to ~3.5 s for 8 concurrent clones, so bursts are served from an optional **warm pool** of pre-started, ownerless sandboxes that receive their owner's credentials on claim (~0.1 s).
- **Reliability:** Closing clients, dropping mobile connections, or restarting `cotd`/the runner must never kill an agent turn or lose output. The agent outbox plus client cursors guarantee gap-free, deterministic replay.
- **Fairness on a shared box:** Per-sandbox resource limits and per-user running-sandbox caps prevent one user from exhausting CPU, memory, or the storage pool.
- **Host prerequisites:** Incus ≥ 6.0.7 LTS with working idmapped mounts, checked by a runner preflight at startup. Ubuntu 24.04's own Incus 6.0.0 fails its idmapped-mount probe on recent kernels.
- **Low operational footprint:** Single Go binary for `cotd` + single static Go binary for `cot-agent`; embedded SQLite (no external Postgres/Redis required for single-host self-hosting).
- **Observability:** Structured JSON logs, per-sandbox CPU/RAM/disk usage metrics, storage-pool usage alerts, and full raw ACP protocol trace toggle for debugging harness quirks.
- **Security:** `cotd` listens only on loopback (CLI Unix socket) and its `tsnet` interface, and with `--tailscale-funnel` serves `/hooks/` alone through Funnel; Sandboxes are network-isolated per FR-2.6; sandbox-to-runner communication is authenticated per Sandbox and scoped so a compromised Sandbox cannot control the host daemon or other Sandboxes; each Sandbox runs in its own isolated host uid range (`security.idmap.isolated`).
- **Backup & recovery:** SQLite, user vaults, and the secrets master key are backed up together; the master key is stored separately from the data it encrypts (e.g., systemd credential or TPM-sealed) so disk-level theft of the data alone is insufficient.

---

## 7. Explicit Non-Goals for v1

To keep v1 focused, shippable, and fun to learn from:
- **Port preview / reverse-proxied dev-server URLs.** Users inspect running apps from a Sandbox shell (e.g., `curl`, test runners). A safe preview design (separate origin per preview) may return later.
- Multi-tenant public SaaS billing, external OAuth/SSO providers (beyond Tailscale identity), or complex enterprise RBAC—v1 targets a **trusted small team sharing dev box(es) on a Tailscale tailnet** with the `admin`/`member` + Environment-maintainer model above.
- Admin break-glass access into other users' Sandboxes.
- SSH-key-based Git access inside Sandboxes (HTTPS + `gh` credentials only).
- Promoting a Sandbox into an Environment (would bypass credential-free Environment guarantees).
- Multi-node remote runner networking, cross-host snapshot replication, and non-Linux runner drivers (e.g., macOS Tart) in Milestones 1–4—**however**, the `Runner` interface and runner-aware SQLite schema are built in from Day 1 (with an embedded local Incus runner as default) so adding a multi-device Runner Pool later requires no re-architecture.
- Live migration of running sandboxes between hosts (a Sandbox stays affinity-bound to the Runner where it was created).
- Building a custom LLM agent loop from scratch (Cot orchestrates existing harnesses via ACP).
