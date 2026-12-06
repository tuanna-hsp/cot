# Twinbox — Product & Functional Requirements

## 1. Problem Statement

Developers who rely heavily on AI coding agents today face an awkward tradeoff:

1. **Hosted cloud agents** (Claude Code Web, Codex Cloud, Cursor Cloud Agents, Boxes.dev) run asynchronously and isolate tasks, *but* they suffer from environment drift, painful re-configuration of local services/secrets, vendor lock-in to a single harness, or metered compute costs on someone else's infrastructure.
2. **Local multi-agent orchestrators** (git worktree managers, T3 Code local, Paradev BYOC) match the local environment and use existing AI subscriptions, *but* worktrees only isolate files—parallel agents still collide on ports (`:3000`, `:5432`), local databases, caches, Docker daemons, and host state, and your laptop must stay awake.

**Twinbox's goal:** Combine the exact fidelity of a hand-configured local machine with the clean per-session isolation and remote drivability of cloud sandboxes—running entirely on **your own Linux dev box**.

---

## 2. Core Principles

- **Interactive setup, not YAML-first:** You should be able to SSH/terminal into a Template box, install whatever you want the way you normally work, verify your app runs, and hit *Snapshot*. Declarative scripts are optional helpers, never a prerequisite.
- **Zero instance conflicts:** Every coding session gets its own isolated copy of the environment—its own filesystem, loopback ports, local databases, and background processes.
- **Harness-agnostic, subscription-friendly:** Work seamlessly with any coding agent CLI (Claude Code, Codex, OpenCode, Cursor CLI, Gemini CLI, etc.) using your existing paid subscriptions or API keys.
- **Thread-first remote UX, terminal when needed:** Drive agents through a clean, reflowable, Zed-style multi-harness thread UI (powered by **ACP**) from desktop or phone, while always keeping an interactive terminal one click away.
- **Self-hosted & private by default:** Code, transcripts, and agent logins live on your dev box. Remote access runs over your private **Tailscale** tailnet with zero third-party SaaS dependencies.
- **Built to grow into a personal agent platform:** Clean primitives from v1 so **Customize** (rules, skills, hooks, MCP servers) and **Automations** (scheduled & event-triggered headless runs) slot in without re-architecting.

---

## 3. Core Concepts (Domain Model)

| Concept | Definition |
| --- | --- |
| **Host** | Your always-on Linux dev box (VPS, homelab, dedicated box) running `twinboxd` + Incus, optionally shared by a small team on the same Tailscale tailnet. |
| **User** | A teammate authenticated via Tailscale identity (`Tailscale-User-Login`). Owns their own isolated AI subscription auth vault, Git identity, personal secret overrides, and Sandboxes/Sessions. |
| **Template** | A **team-shared**, persistent, mutable sandbox configured via terminal (repos, runtimes, DBs, Docker images, agent CLIs—no personal credentials mounted). |
| **Snapshot** | A **team-shared**, immutable, versioned copy-on-write capture of a Template (e.g., `myapp@v3`). Any teammate can clone Sandboxes from it. |
| **Sandbox** | A **user-owned**, live, isolated environment cloned from a Snapshot, mounted with *only* that user's AI subscription auth vault and Git identity. Can be paused/stopped (keeping disk) or destroyed. |
| **Session (Thread)** | A persistent, event-sourced conversation with an agent harness inside a Sandbox. Owned by the Sandbox's user (with optional read-only transcript sharing to teammates). |
| **Harness** | An AI coding agent CLI (e.g., `claude`, `codex`, `opencode`, `cursor`) driven via ACP (preferred) or raw PTY fallback. |
| **Profile / Customization** *(v2)* | Portable bundle of rules, skills, hooks, MCP servers, and env templates applied across Templates and Sandboxes. |
| **Automation** *(v2)* | A trigger (cron, webhook, GitHub event, manual) that clones a Sandbox from a Snapshot, executes a prompt/workflow headlessly, and reports/opens a PR. |

---

## 4. Core User Journeys

### Journey A: Create & Snapshot a Template ("Setup once")
1. User creates a new Template (choosing a base Linux image + container or KVM VM mode).
2. User opens a terminal into the Template (from Web/Desktop UI or `twinbox shell <template>`).
3. User installs toolchains (`mise`, Node, Go, Python, Postgres, Docker, etc.), clones repos, installs agent CLIs, and verifies the app builds and runs.
4. User runs `twinbox snapshot <template> --label ready` (or clicks **Take Snapshot** in UI).
5. Twinbox captures a versioned CoW snapshot in seconds. Later, the user can keep updating the Template and cutting new snapshots (`v2`, `v3`) without affecting existing Sandboxes.

### Journey B: Spin Up an Isolated Coding Session ("Replicate on demand")
1. From Web/Desktop (or mobile browser PWA), user clicks **New Session**, selects:
   - Template Snapshot (defaults to latest)
   - Repo / base branch (optional startup hook runs `git fetch && git checkout -b <branch>`)
   - Harness + model (e.g., Claude Code, Codex, OpenCode, Cursor CLI)
   - Execution mode (Ask-before-tool vs. Autonomous/YOLO inside sandbox)
2. Within ~1–3 seconds, Twinbox clones a fresh Sandbox from the Snapshot, injects runtime secrets/auth, starts `twinbox-agent`, and launches the selected harness.
3. User sends a prompt and watches structured output live: assistant text, thinking/plans, tool calls, file diffs, and permission requests.
4. Multiple sessions run concurrently—each running `npm run dev` on `:3000` with its own Postgres DB—with zero conflicts.

### Journey C: Inspect, Preview, and Ship
1. User clicks a discovered listening port (e.g., `:3000`) to preview the sandbox's running web app remotely from their laptop/phone through Twinbox's reverse proxy.
2. User opens the **Diff / Git** view to inspect changes, leave follow-up instructions, or drop into an interactive shell inside that Sandbox.
3. User approves/pushes the branch or creates a PR (via `gh` / Git credentials).
4. When finished, user chooses **Stop** (freeze disk, zero CPU/RAM) or **Destroy** (reclaim CoW blocks).

### Journey D: Walk Away & Resume From Another Device
1. User starts a long task on Desktop, closes the laptop lid.
2. Sandbox and harness keep running on the Linux dev box; all ACP events are persisted to the host event log.
3. User opens the Web PWA on their phone over Tailscale, sees full scrollback replayed cleanly at mobile width, approves a pending permission prompt or sends a steering message, and checks the resulting diff.

### Journey E: Onboard a Teammate on the Same Tailnet
1. Host owner adds a teammate's Tailscale login (e.g., `teammate@company.com`) to the dev box allowlist.
2. Teammate opens the Twinbox Web/Desktop URL over Tailscale—automatically authenticated via Tailscale identity—and sets their Git name/email.
3. Teammate clicks **Connect Harnesses** (Claude Code, Codex, OpenCode, Cursor, GitHub) and completes each CLI's login flow through an isolated browser terminal—stored in *their* private host auth vault without needing SSH access to the host.
4. Teammate immediately sees all shared Templates and Snapshots (`myapp@v3`) and clicks **New Session**. Their cloned Sandbox boots with the shared dev environment + shared project secrets, bound exclusively to *their* AI subscriptions and Git identity.

---

## 5. Functional Requirements

### 5.1 Template & Snapshot Management (v1)
- **FR-1.1:** Create, list, start, stop, shell into, and delete Templates backed by Incus. Default mode: unprivileged system container with **nested Docker & `docker compose` enabled out of the box** (`security.nesting=true` on a `btrfs` CoW pool) so every cloned sandbox runs its own isolated Docker daemon, compose stacks, networks, and ports. Optional mode: Incus KVM VM (`--vm`) on KVM-capable Linux hosts for full kernel isolation.
- **FR-1.2:** Create named/versioned immutable Snapshots of a Template via CoW storage (`btrfs` primary, `zfs` supported), capturing toolchains, local services, and pre-pulled Docker images so clones start warm.
- **FR-1.3:** Support an optional per-Template **startup hook** script run when a new Sandbox boots from a Snapshot (e.g., `git pull`, create feature branch, `docker compose up -d`).
- **FR-1.4:** Prevent silent credential baking mistakes: separate **Template disk state** from **Host-Mounted Agent Auth & Injected Runtime Secrets** so credentials are never captured inside Snapshots.

### 5.2 Sandbox Lifecycle (v1)
- **FR-2.1:** Clone a Sandbox from any Snapshot in seconds (CoW clone).
- **FR-2.2:** Support Sandbox states: `provisioning`, `running`, `stopped` (disk preserved), `error`, `destroyed`.
- **FR-2.3:** Auto-stop / idle timeout policy (configurable per Sandbox or globally; never interrupts an actively running agent turn).
- **FR-2.4:** Guard against accidental work loss: warn/require confirmation before destroying a Sandbox with unpushed commits or uncommitted changes.
- **FR-2.5:** Dynamic port discovery inside each Sandbox + automatic authenticated reverse-proxy preview URLs reachable from remote clients.

### 5.3 Multi-Harness Agent Runtime & ACP (v1)
- **FR-3.1:** Unified **Harness Registry** supporting ACP-native harnesses and ACP-bridged harnesses (initial targets: **Claude Code**, **Codex**, **OpenCode**, **Cursor CLI**, plus user-registered custom ACP commands).
- **FR-3.2:** Structured **ACP session streaming**: message chunks, reasoning/plans, tool calls & outputs, file edits/diffs, mode/model selection, and interactive permission prompts (`allow once`, `allow session`, `deny`).
- **FR-3.3:** **Event-sourced session history** stored on the host daemon—survives client disconnects, browser reloads, and daemon restarts; supports cursor-based catch-up replay for multiple simultaneous clients.
- **FR-3.4:** **Switch harness mid-sandbox:** Ability to start a new thread with a different harness (e.g., Claude Code → Codex review) inside the *same* Sandbox sharing its filesystem and services.
- **FR-3.5:** **Interactive PTY Terminal** inside any Template or Sandbox (xterm.js in Web/Desktop + CLI attach), usable both for Template setup and as a fallback for non-ACP CLIs.

### 5.4 Secrets, Per-User Subscriptions & Shared Team Isolation (v1 → v2)
- **FR-4.1 (v1) — Per-User Auth Vault:** Maintain a separate host auth directory per user (`/var/lib/twinbox/auth/<user_id>/<harness>`) and **bind-mount only the owning user's scoped auth directories** (`~/.claude`, `~/.codex`, `~/.config/opencode`, `~/.config/gh`) into their Sandboxes via Incus idmapped mounts (`shift=true` / `virtiofs`). Keeps OAuth token refreshes in sync across a user's own clones while guaranteeing:
  - One teammate's Sandbox can **never** mount or read another teammate's AI subscriptions or GitHub tokens.
  - Shared **Templates never mount personal auth vaults**, and Incus snapshots automatically exclude attached host disk devices, so personal credentials can never leak into shared Snapshots.
  - Provide an optional per-harness `copy-on-boot` fallback if any CLI exhibits concurrent lockfile contention.
- **FR-4.2 (v1) — Self-Service Harness Login:** Teammates can authenticate their own AI subscription CLIs and `gh` directly from the Web/Desktop/CLI (via an ephemeral per-user Auth Helper sandbox) without requiring host SSH access.
- **FR-4.3 (v1) — Layered Secrets (Shared + Personal):** Support **shared** encrypted environment variable sets (team/project defaults configured once) merged with optional **per-user** secret/env overrides and per-user Git author identity (`GIT_AUTHOR_NAME` / `GIT_AUTHOR_EMAIL`).
- **FR-4.4 (v1) — Small-Team Identity & Access Control:** Authenticate teammates via Tailscale identity (`Tailscale-User-Login` / `tsnet` WhoIs) against a configurable host allowlist (`admin` and `member` roles). Templates, Snapshots, and shared config are visible to all allowed teammates; live Sandboxes, terminals, and port previews are strictly scoped to their `owner_user_id` (with optional read-only transcript viewing via the host event log).
- **FR-4.5 (v1) — Network Egress Control:** Optional outbound network allowlist / firewall profile per Template (via Incus network ACLs or host egress proxy) so autonomous/YOLO runs can be restricted.
- **FR-4.6 (v2) — Host-Side Credential Injection Proxy:** (Inspired by Paradev) Inject placeholder tokens inside Sandboxes and swap each user's real API keys / GitHub tokens on outbound HTTPS requests so raw secrets never exist on sandbox disks.

### 5.5 Remote Clients, Local Mac Testing & Networking (v1 → v2)
- **FR-5.1 (v1):** Responsive **Web App (PWA)** served by `twinboxd`, installable on mobile (iOS/Android Safari/Chrome) and desktop browsers, optimized for both widescreen review and one-thumb mobile approvals.
- **FR-5.2 (v1):** **Desktop App (Tauri v2)** wrapping the Web UI with native window chrome, OS notifications, deep links, and fast multi-host switching.
- **FR-5.3 (v1):** **CLI (`twinbox`)** for power users & scripting (`twinbox template`, `twinbox snapshot`, `twinbox new`, `twinbox shell`, `twinbox logs`, `--json` output).
- **FR-5.4 (v1):** Remote access via **Tailscale** (`tailscale serve` or embedded `tsnet`) with Tailscale identity verification and/or device pairing tokens—zero open public ports.
- **FR-5.5 (v1):** **First-class macOS local dev & test harness:** A one-command Lima/OrbStack Linux VM bootstrap (`scripts/dev-vm/`) running the exact same Linux `twinboxd` + Incus + btrfs + nested Docker stack locally on Apple Silicon Macs, so the entire system can be developed and tested end-to-end on macOS before deploying to a remote Linux dev box.
- **FR-5.6 (v2):** Dedicated native mobile app (Expo / React Native) with push notifications (APNs/FCM) + optional self-hosted E2E encrypted relay for non-Tailscale access.

### 5.6 Future Platform Extensions: Customize & Automations (v2+, Designed-In)
The architecture must keep clean extension seams for:

- **Customize (Cursor-inspired):**
  - **Rules & Instructions:** Global and per-Template instruction bundles synced/projected into the right harness conventions (`CLAUDE.md`, `AGENTS.md`, `.cursor/rules`, etc.).
  - **Skills:** Reusable task playbooks mounted into every Sandbox.
  - **MCP Registry:** Manage MCP servers centrally—either running *inside* the Sandbox or running *on the Host* and forwarded into Sandboxes with per-sandbox scoped tokens.
  - **Hooks:** Lifecycle hooks (`on_sandbox_boot`, `pre_tool_use`, `post_turn`, `pre_push`) to enforce formatting, tests, or safety checks across *all* harnesses uniformly.
- **Automations (Cursor-inspired):**
  - **Triggers:** Cron schedules, GitHub webhooks (PR opened, review comment, issue labeled), Slack/webhook triggers, or CLI/API calls.
  - **Headless Execution:** Trigger → clone fresh Sandbox from Snapshot → run prompt with specified Harness + Profile → run verification hooks → push branch / open PR / send summary notification → auto-stop or destroy Sandbox.
  - **Run History & Human Takeover:** Every automation run is just a normal Session + Sandbox, so you can open any running or failed automation in the UI and take over interactively.

---

## 6. Non-Functional Requirements

- **Clone latency:** Cloning a Sandbox from a Snapshot to ready-for-prompt should take **< 3 seconds** (container mode on ZFS/btrfs) and **< 15 seconds** (KVM VM mode).
- **Reliability:** Closing clients or dropping mobile cellular connections must never kill an agent turn or drop output. Reconnecting must deterministically replay missed events from the last cursor.
- **Low operational footprint:** Single Go binary for `twinboxd` + single static Go binary for `twinbox-agent`; embedded SQLite (no external Postgres/Redis required for single-host self-hosting).
- **Observability:** Structured JSON logs, per-sandbox CPU/RAM/disk usage metrics, and full raw ACP protocol trace toggle for debugging harness quirks.
- **Security:** `twinboxd` binds to loopback / Tailscale interface only; sandbox-to-host communication is strictly authenticated per-sandbox and scoped so a compromised sandbox cannot control the host daemon or other sandboxes.

---

## 7. Explicit Non-Goals for v1

To keep v1 focused, shippable, and fun to learn from:
- Multi-tenant public SaaS billing, external OAuth/SSO providers (beyond Tailscale identity), or complex enterprise RBAC—v1 targets a **trusted small team sharing one dev box on a Tailscale tailnet** (with strict per-user credential and sandbox isolation).
- A native macOS virtualization driver (e.g., Tart/Virtualization.framework) in v1—macOS development & testing runs the real Linux `twinboxd` + Incus stack inside a lightweight Lima/OrbStack Linux VM so there is only one sandbox engine to build and maintain.
- Building a custom LLM agent loop from scratch (Twinbox orchestrates existing harnesses via ACP).
- Custom distributed cluster scheduling across multiple hosts (single Linux dev box first; multi-host federation can come later).
