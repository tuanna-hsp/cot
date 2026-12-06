# Twinbox — System Architecture & Tech Stack

## 1. Architectural Philosophy

Twinbox is built around four deliberate architectural bets (informed by studying Boxes.dev, Paradev, Agnes, and T3 Code):

1. **CoW Full-Environment Cloning over Worktrees:** Instead of sharing one OS and isolating only Git directories, every coding session runs in an **Incus** instance cloned instantaneously from a **ZFS/btrfs** snapshot of a user-configured Template.
2. **Symmetric Control Boundary (`twinboxd` ↔ `twinbox-agent`):** A tiny, static Go binary (`twinbox-agent`) runs *inside* every Template and Sandbox. It owns local PTYs, ACP harness subprocesses, Git/diff queries, and port discovery. The host daemon (`twinboxd`) manages Incus lifecycle, snapshots, secrets, event-sourced persistence, and client APIs. Clients *only* talk to `twinboxd`.
3. **Event-Sourced ACP Core:** All agent interactions are normalized from ACP JSON-RPC streams into an append-only event log in SQLite on `twinboxd`. UI clients (Web, Desktop, CLI, future Mobile) are thin reactive projections over this event stream—making disconnect/reconnect, multi-device viewing, and Automation run inspection trivial.
4. **Tailscale-Native Remote First:** Rather than building a relay, TLS PKI, and auth service on day one, `twinboxd` leverages Tailscale (`tailscale serve` or embedded `tsnet`) for encrypted, authenticated, zero-port-forwarding access from any laptop or phone.

---

## 2. High-Level Topology

```mermaid
flowchart TB
    subgraph Clients["Remote Clients (Anywhere over Tailscale)"]
        WEB["Web / PWA Client\n(React + Vite)"]
        DESK["Desktop App\n(Tauri v2)"]
        CLI["twinbox CLI\n(Go)"]
        MOB["Future: Native Mobile\n(Expo / RN)"]
    end

    subgraph Host["Linux Dev Box (Ubuntu/Debian + ZFS/btrfs)"]
        TS["Tailscale Ingress\n(tailscale serve / tsnet)"]

        subgraph Daemon["twinboxd (Go Single Binary)"]
            API["HTTP / WebSocket API\n+ Reverse Proxy (Port Previews)"]
            ORCH["Sandbox & Template\nOrchestrator"]
            SESS["Event-Sourced Session\nManager + SQLite (WAL)"]
            SECR["Secrets & Auth Store\n(v2: Credential Proxy)"]
            EXT["Future Extensions\n(Customize + Automations)"]
        end

        INCUS["Incus Daemon\n(ZFS / btrfs CoW Pool)"]

        subgraph Instances["Incus Instances"]
            TMPL["Template Box: myapp\n(Mutable, Setup via PTY)\n└─ twinbox-agent"]
            SNAP[("Immutable Snapshots\nmyapp@v1, myapp@v2")]
            SBX1["Sandbox Clone #1\nfeat/auth (:3000, PG)\n└─ twinbox-agent\n   ├─ Claude Code (ACP)\n   └─ PTY Shell"]
            SBX2["Sandbox Clone #2\nfix/billing (:3000, PG)\n└─ twinbox-agent\n   ├─ Codex (ACP)\n   └─ PTY Shell"]
        end
    end

    WEB & DESK & CLI & MOB <-->|HTTPS / WSS over Tailnet| TS
    TS <--> API
    API <--> ORCH & SESS & EXT
    ORCH <-->|Incus Go SDK / Unix Socket| INCUS
    INCUS --- TMPL
    TMPL -.->|CoW Snapshot| SNAP
    SNAP -.->|Instant CoW Clone| SBX1 & SBX2
    SESS <-->|Authenticated mTLS / vsock RPC| SBX1 & SBX2
    SECR -.->|Inject Env / Auth| SBX1 & SBX2
```

---

## 3. Core Components Deep Dive

### 3.1 Host Daemon (`twinboxd`) — Go
Single static binary running as a `systemd` service on the Linux dev box.

**Responsibilities:**
- **Incus Driver (`internal/sandbox/incus`):** Uses the official Go client (`github.com/lxc/incus/v6/client`) directly over Incus's local Unix socket (`/var/lib/incus/unix.socket`). Manages:
  - Template creation (system containers by default, KVM VMs via `--vm` flag).
  - CoW Snapshot creation/listing/deletion (`incus snapshot` API).
  - Instant Sandbox cloning (`CopyInstanceSnapshot` on ZFS/btrfs).
  - Lifecycle control (`Start`, `Stop`, `Delete`), resource stats (CPU/RAM/disk), and optional network ACL profiles.
  - Injecting `twinbox-agent` binary + per-sandbox bootstrap config/token into newly cloned instances (via Incus file push or read-only host disk device).
- **Session & Event Store (`internal/session` + `internal/store`):**
  - Persists Templates, Snapshots, Sandboxes, Sessions, and an append-only `session_events` table in **SQLite (WAL mode)**.
  - Assigns monotonically increasing `seq` numbers per session so any client can connect with `?after_seq=N` and get exact gap-free replay + live tail over WebSocket.
- **Sandbox Multiplexer & Port Proxy (`internal/proxy`):**
  - Maintains a persistent multiplexed RPC connection to each running `twinbox-agent`.
  - Exposes sandbox listening ports cleanly over authenticated preview URLs (e.g., `https://twinbox.<tailnet>.ts.net/preview/<sandbox-id>/<port>/` or subdomain routing `https://<port>-<sandbox>.twinbox.<tailnet>.ts.net`).
- **Secrets & Auth Manager (`internal/secrets`):**
  - v1: Encrypts user-defined `.env` / secret bundles at rest (age / NaCl / AES-256-GCM with host master key) and pushes them into `twinbox-agent` in memory on boot (never committed to Template snapshots).
  - v1: Supports controlled credential handoff/mounting for subscription-based CLIs (`~/.claude`, `~/.codex`, `~/.config/opencode`, `gh` auth) so you log in once on the host/vault and every clone inherits working auth.
  - v2: Adds a host-side HTTPS **Credential Injection Proxy** (inspired by Paradev) so sandboxes receive placeholder tokens and real keys never touch sandbox RAM/disk.

### 3.2 In-Sandbox Agent (`twinbox-agent`) — Go
A small, zero-dependency static Go binary injected into every Template and Sandbox (started via systemd inside the instance).

**Why run an agent inside the sandbox instead of shelling out with `incus exec`?**
- Avoids spawning hundreds of short-lived `incus exec` processes.
- Keeps ACP harness subprocesses alive across host daemon restarts.
- Enables real-time port discovery (`/proc/net/tcp`), reliable PTY resize/reconnect, and uniform Git/file inspection inside both containers and VMs.

**Responsibilities:**
- **Harness / ACP Runner (`internal/acp`):**
  - Spawns configured coding agent harnesses in ACP mode (stdio JSON-RPC 2.0):
    - Native ACP: `opencode acp`, custom ACP binaries.
    - Bridged ACP: Claude Code (`@agentclientprotocol/claude-agent-acp` or native stream-json adapter), Codex (`codex app-server` / `@zed-industries/codex-acp`), Cursor CLI (ACP or adapter).
  - Translates raw ACP notifications (`session/update`, `session/request_permission`, tool calls, diffs, plans) into Twinbox's normalized event schema and streams them to `twinboxd`.
  - Handles permission responses (`allow_once`, `allow_session`, `deny`), cancellation (`session/cancel`), and model/mode switching.
- **PTY Manager (`internal/pty`):**
  - Allocates real Linux PTYs (`creack/pty`) with ring-buffer scrollback, terminal resize, and multiple attached viewers (used for Template setup terminals, Sandbox debugging shells, and non-ACP CLI fallback).
- **Workspace & Git Inspector (`internal/git`):**
  - Fast `git status`, `git diff`, branch/commit listing, unpushed-work detection (for safe destroy warnings), and file reading for the UI diff/file viewer.
- **Port Watcher (`internal/ports`):**
  - Polls `/proc/net/tcp{,6}` every ~1–2s to detect newly bound listening ports (e.g., Vite `:5173`, Next.js `:3000`, API `:8080`) and reports them to `twinboxd` for one-click previews.
- **Sandbox Authentication:**
  - On clone boot, `twinboxd` generates a unique ephemeral bearer/mTLS token for that Sandbox. `twinbox-agent` only accepts commands signed with that token and cannot call privileged `twinboxd` host APIs.

### 3.3 Storage & Snapshot Mechanics (Incus + ZFS/btrfs)

```
Template ("myapp")                     Snapshot ("myapp@v2")                 Sandbox Clone ("sbx-a1b2")
┌─────────────────────────┐            ┌─────────────────────────┐           ┌─────────────────────────┐
│ Full Linux RootFS       │            │ Read-only CoW Snapshot  │           │ Writable CoW Clone      │
│ - mise / Node / Go / Py │ ──snap──▶  │ (zero extra disk until  │ ──clone─▶ │ (~0 MB initial delta,   │
│ - Postgres / Redis      │            │  blocks diverge)        │           │  boots in ~1–2 sec)     │
│ - Agent CLIs installed  │            │                         │           │ + runtime env/auth      │
│ - Git repo pre-warmed   │            │                         │           │ + startup hook runs     │
└─────────────────────────┘            └─────────────────────────┘           └─────────────────────────┘
```

- **Default mode — Incus System Containers:** Full systemd Linux environment (can run Postgres, Redis, Nginx, Playwright, cron, etc.), sub-2-second boot, tiny RAM overhead (~50–100 MB idle), instant ZFS/btrfs CoW cloning.
- **Optional mode — Incus KVM VMs (`--vm`):** Same Incus API and same `twinbox-agent`! Adds hardware-level kernel isolation (ideal for running untrusted code in full autonomous mode or clean Docker-in-VM without host kernel quirks).
- **Scrubbing on Snapshot:** Before taking a Snapshot, `twinboxd` pauses `twinbox-agent` session state and ensures ephemeral sandbox IDs/tokens are excluded so clones start with a clean identity.

### 3.4 Client Layer (Web PWA + Tauri Desktop + CLI)
- **Web App (`apps/web`) — TypeScript + React + Vite + Tailwind:**
  - Responsive layout: multi-pane workbench on desktop (Sidebar: Templates & Sandboxes | Center: ACP Thread Timeline or PTY Terminal | Right: Diff Viewer / Ports / Files), adaptive single-column mobile PWA layout (thumb-friendly thread view, floating permission approval sheet, diff tabs).
  - Streams events over a single multiplexed WebSocket connection to `twinboxd`.
  - Uses `xterm.js` (with WebGL/canvas renderer) for interactive terminals.
- **Desktop App (`apps/desktop`) — Tauri v2:**
  - Wraps `apps/web` in a lightweight native Rust shell (tiny RAM footprint vs. Electron).
  - Adds native OS notifications (when an agent needs permission or finishes a turn), keyboard shortcuts, and multi-host bookmarking.
- **CLI (`cmd/twinbox`) — Go:**
  - Talks to the exact same `twinboxd` API (locally via Unix socket or remotely over Tailscale).
  - Enables scripting, quick `twinbox shell`, and CI/automation testing.

---

## 4. Data Model & Event-Sourced Protocol

### 4.1 Core SQLite Tables (on `twinboxd`)
- `templates` (`id`, `name`, `instance_type [container|vm]`, `incus_name`, `startup_script`, `default_harness`, `network_policy`, `created_at`)
- `snapshots` (`id`, `template_id`, `label`, `incus_snapshot_name`, `notes`, `created_at`)
- `sandboxes` (`id`, `snapshot_id`, `name`, `incus_name`, `status`, `agent_token_hash`, `idle_timeout_sec`, `last_active_at`, `created_at`)
- `sessions` (`id`, `sandbox_id`, `harness_id`, `provider_session_id`, `model`, `mode`, `status`, `title`, `created_at`)
- `session_events` (`session_id`, `seq`, `ts`, `kind`, `payload_json`) — *append-only log*
- `secret_sets` (`id`, `name`, `encrypted_blob`, `updated_at`)
- *(v2)* `profiles` (rules, skills, hooks, MCP definitions) & `automations` + `automation_runs`

### 4.2 Normalized Session Event Stream (`kind`)
Decoupling the UI from harness-specific formats keeps the UI simple and supports future harnesses cleanly:
- `user.message` — prompt text + attachments
- `agent.delta` — streaming assistant markdown text
- `agent.thought` — reasoning/thinking block
- `agent.plan` — structured step/todo updates
- `tool.start` / `tool.output` / `tool.end` — shell command, file read/edit, MCP call, status
- `permission.requested` / `permission.resolved` — tool approval flow with device/user attribution
- `turn.started` / `turn.completed` / `turn.failed` — lifecycle markers (triggers notifications & idle timers)
- `system.notice` — sandbox boot logs, startup script output, harness errors

### 4.3 API Transport (`twinboxd` ↔ Clients)
- **REST / JSON HTTP API** (or ConnectRPC/OpenAPI with generated TypeScript types) for CRUD: templates, snapshots, sandboxes, sessions, git diffs, file trees, secrets.
- **WebSocket** (`/api/v1/ws`) for:
  - Session event subscriptions (`subscribe { session_id, after_seq }`)
  - Live sandbox status & discovered ports updates
  - Interactive PTY binary frames (`/api/v1/pty/:id/ws`)
- **HTTP Reverse Proxy** (`/preview/:sandboxId/:port/*`) for live web app previews running inside Sandboxes (supporting HTTP + WebSockets for HMR like Vite/Next.js).

---

## 5. Designing Now for Future Extensions (Customize & Automations)

Even though **Customize** and **Automations** are v2 features, two small design choices in v1 make them almost effortless to add later:

1. **Mountable Customization Overlay (`/etc/twinbox/overlay`):**
   - On Sandbox boot, `twinboxd` can project a versioned bundle of **Rules, Skills, Hooks, and MCP configs** into the Sandbox without rebuilding the Snapshot—and run a lightweight adapter that maps them to each harness's expected paths (e.g., `CLAUDE.md`, `AGENTS.md`, MCP config JSON).
2. **Headless Session API = Automation Engine:**
   - Because `twinboxd` owns the entire lifecycle (`CloneFromSnapshot` → `StartSession` → `SendPrompt` → `WaitTurnComplete` → `ReadDiff/Push` → `StopOrDestroy`), an **Automation** is just a scheduler/webhook listener calling the exact same internal Go service methods that the UI calls.
   - Because every Automation produces a normal `sandbox` + `session` in SQLite, any human can click into a running or failed Automation from desktop/phone and seamlessly take over the thread.

---

## 6. Tech Stack Summary & Learning Rationale

| Component | Choice | Why This Choice |
| --- | --- | --- |
| **Daemon + Agent + CLI** | **Go 1.24+** | Single static binary deploys cleanly into *any* Linux distro inside Incus (zero Node/Python version conflicts in sandboxes). Native **Incus Go SDK** (`incus/v6/client`), rock-solid concurrency for multiplexing PTYs, ACP stdio streams, and TCP/HTTP reverse proxies. |
| **Sandbox Engine** | **Incus + ZFS (or btrfs)** | Gives both sub-2s full Linux system containers *and* full KVM VMs behind one API, with native CoW snapshots/clones and network ACLs. Far closer to "real local machine" than stateless Docker containers. |
| **Database** | **SQLite (`modernc.org/sqlite` or `mattn/go-sqlite3`)** | Zero external infra; WAL mode handles concurrent event streaming + queries easily for single-host workloads; trivial backups. |
| **API Schema Sharing** | **OpenAPI 3.1 (e.g., Huma or oapi-codegen) → `openapi-typescript`** | Keeps Go backend and TypeScript frontend strictly typed without heavyweight runtime frameworks. |
| **Web / PWA UI** | **TypeScript + React 19 + Vite + Tailwind + Zustand/TanStack Query + xterm.js** | Fast iteration, great mobile PWA support, and clean separation so Tauri Desktop wraps the exact same bundle. |
| **Desktop Wrapper** | **Tauri v2** | Lightweight native wrapper around `apps/web` with native notifications, tray/shortcuts, and low memory overhead. |
| **Networking** | **Tailscale (`tailscale serve` initially; optional `tsnet` later)** | Instant HTTPS + identity auth across laptop and phone with zero firewall/port-forwarding or relay ops in v1. |

---

## 7. Proposed Monorepo Layout

```text
twinbox/
├── cmd/
│   ├── twinboxd/           # Host control-plane daemon
│   ├── twinbox-agent/      # Static binary injected into Incus templates & sandboxes
│   └── twinbox/            # CLI client
├── internal/
│   ├── incus/              # Incus client wrapper (templates, snapshots, CoW clones, ACLs)
│   ├── acp/                # ACP JSON-RPC 2.0 client, harness registry & adapters
│   ├── pty/                # PTY allocation, scrollback ring buffer, WebSocket bridge
│   ├── session/            # Event-sourced session coordinator
│   ├── store/              # SQLite migrations & queries
│   ├── secrets/            # Encrypted secret sets & auth handoff (v2: egress proxy)
│   ├── proxy/              # Sandbox RPC mux & dynamic HTTP/WS port preview proxy
│   ├── api/                # HTTP + WebSocket handlers + OpenAPI spec
│   └── proto/              # Shared RPC contracts (twinboxd <-> twinbox-agent)
├── apps/
│   ├── web/                # React + Vite + Tailwind PWA client
│   └── desktop/            # Tauri v2 desktop wrapper (Phase 4)
├── docs/
│   ├── requirements.md
│   └── architecture.md
└── scripts/                # Host bootstrap (Incus + ZFS setup helper), dev scripts
```

---

## 8. Phased Implementation Roadmap

### Milestone 1 — Core Sandbox Engine (CLI-first MVP)
*Goal: Prove the "your local, replicated" loop on your Linux box in ~1–2 weekends.*
- Bootstrap script / guide for Linux + Incus + ZFS/btrfs.
- `twinboxd` + `twinbox` CLI with Incus Go SDK:
  - `twinbox template create / shell / stop / rm`
  - `twinbox snapshot create / ls / rm`
  - `twinbox sandbox clone / ls / shell / stop / rm`
- Measure clone-to-shell speed (target < 2s) and validate local services (e.g., Postgres + dev server) running concurrently on the same ports in 2 cloned sandboxes.

### Milestone 2 — `twinbox-agent` + ACP Multi-Harness Runtime
*Goal: Drive Claude Code, Codex, and OpenCode inside cloned sandboxes over a unified event-sourced thread.*
- Build `twinbox-agent` static Linux binary + secure host-to-sandbox RPC channel.
- Implement ACP JSON-RPC 2.0 client + Harness Registry (start with **Claude Code** + **OpenCode** + **Codex**).
- Event-sourced SQLite log in `twinboxd` with `after_seq` replay + permission approval round-trip.
- Secrets / CLI auth injection on sandbox boot (keeping snapshots clean).
- Validate end-to-end via CLI (`twinbox chat`).

### Milestone 3 — Web / PWA Remote Control Plane (over Tailscale)
*Goal: Daily-drive Twinbox from your laptop browser and phone.*
- `apps/web` React + Vite PWA:
  - Templates & Snapshots view (with embedded `xterm.js` setup terminal + one-click Snapshot button).
  - Sandboxes & Unified ACP Thread UI (streaming markdown, collapsible tool calls, permission approval bar, model/harness picker).
  - Git diff viewer + discovered-port live preview links.
- Expose securely via `tailscale serve` with HTTPS (enabling PWA install on iOS/Android).

### Milestone 4 — Desktop App (Tauri v2) & Polish
*Goal: Native daily-driver feel.*
- Wrap `apps/web` in Tauri v2 with native notifications (turn completed / permission requested), keyboard shortcuts, and multi-host support.
- Idle auto-stop policies, unpushed-git-work destroy guards, resource usage badges, and optional Incus KVM VM toggle.

### Milestone 5 — Platform Extensions (Customize, Automations, Security Hardening)
*Goal: Cursor-like power features on your own box.*
- **Customize:** Central Rules, Skills, Hooks, and Host/Sandbox MCP registry projected into every Sandbox.
- **Automations:** Cron & GitHub webhook triggers → ephemeral clone → headless ACP run → PR + human takeover.
- **Security Hardening:** Host-side Credential Injection Proxy (Paradev-style placeholders) + per-template Incus network egress allowlists.
- *(Optional)* Native Expo/React Native mobile app + self-hosted encrypted relay.

---

## 9. Open Decisions to Revisit Before Milestone 2

1. **Container vs. VM default:** Start with Incus **system containers** (fastest boot & lowest RAM) and keep KVM VM as a per-template flag, or default to KVM VMs if you heavily use Docker Compose inside every project?
2. **Host-to-sandbox transport:** TCP over Incus's private bridge network (mTLS) works identically for both containers and VMs, whereas `vsock` avoids networking entirely for VMs. Starting with **mTLS over the Incus private bridge** keeps container + VM paths 100% unified.
3. **Auth handoff for subscription CLIs (v1):** Copying/syncing host auth files (`~/.claude`, `~/.codex`) on clone boot vs. bind-mounting a shared auth volume (bind-mount keeps OAuth token refreshes in sync across clones, with minor care for lockfiles).
