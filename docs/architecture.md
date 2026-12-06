# Twinbox — System Architecture & Tech Stack

## 1. Architectural Philosophy

Twinbox is built around four deliberate architectural bets (informed by studying Boxes.dev, Paradev, Agnes, and T3 Code):

1. **CoW Full-Environment Cloning over Worktrees:** Instead of sharing one OS and isolating only Git directories, every coding session runs in an **Incus** instance cloned instantaneously from a **btrfs** (or ZFS) snapshot of a user-configured Template, with nested **Docker & Docker Compose** supported inside every clone.
2. **Symmetric Control Boundary (`twinboxd` ↔ `twinbox-agent`):** A tiny, static Go binary (`twinbox-agent`) runs *inside* every Template and Sandbox. It owns local PTYs, ACP harness subprocesses, Git/diff queries, and port discovery. The host daemon (`twinboxd`) manages Incus lifecycle, snapshots, secrets, event-sourced persistence, and client APIs. Clients *only* talk to `twinboxd`.
3. **Event-Sourced ACP Core:** All agent interactions are normalized from ACP JSON-RPC streams into an append-only event log in SQLite on `twinboxd`. UI clients (Web, Desktop, CLI, future Mobile) are thin reactive projections over this event stream—making disconnect/reconnect, multi-device viewing, and Automation run inspection trivial.
4. **Tailscale-Native Remote First:** Rather than building a relay, TLS PKI, and auth service on day one, `twinboxd` leverages Tailscale (`tailscale serve` or embedded `tsnet`) for encrypted, authenticated, zero-port-forwarding access from any laptop or phone.

---

## 2. High-Level Topology

```mermaid
flowchart TB
    subgraph Clients["Remote Clients (Teammates over Tailscale)"]
        WEB["Web / PWA Client\n(React + Vite)"]
        DESK["Desktop App\n(Tauri v2)"]
        CLI["twinbox CLI\n(Go)"]
        MOB["Future: Native Mobile\n(Expo / RN)"]
    end

    subgraph Host["Linux Dev Box (or macOS Lima/OrbStack Dev VM) + btrfs"]
        TS["Tailscale Ingress\n(tailscale serve / tsnet\n+ Tailscale-User-Login)"]

        subgraph Daemon["twinboxd (Go Single Binary)"]
            API["HTTP / WebSocket API\n+ Auth Middleware & Port Proxy"]
            ORCH["Sandbox & Template\nOrchestrator"]
            SESS["Event-Sourced Session\nManager + SQLite (WAL)"]
            SECR["Shared Secrets + Per-User\nAuth Vaults (v2: Proxy)"]
            EXT["Future Extensions\n(Customize + Automations)"]
        end

        INCUS["Incus Daemon\n(btrfs CoW Pool + Nested Docker)"]

        subgraph Instances["Incus Instances"]
            TMPL["Shared Template: myapp\n(No personal auth mounted)\n└─ twinbox-agent"]
            SNAP[("Shared Immutable Snapshots\nmyapp@v1, myapp@v2")]
            SBX1["Alice's Sandbox #1\nfeat/auth (:3000, PG)\n+ Alice's Auth Vault\n└─ twinbox-agent (Claude ACP)"]
            SBX2["Bob's Sandbox #2\nfix/billing (:3000, PG)\n+ Bob's Auth Vault\n└─ twinbox-agent (Codex ACP)"]
        end
    end

    WEB & DESK & CLI & MOB <-->|HTTPS / WSS over Tailnet| TS
    TS <--> API
    API <--> ORCH & SESS & EXT
    ORCH <-->|Incus Go SDK / Unix Socket| INCUS
    INCUS --- TMPL
    TMPL -.->|CoW Snapshot| SNAP
    SNAP -.->|Instant CoW Clone| SBX1 & SBX2
    SESS <-->|Authenticated mTLS RPC| SBX1 & SBX2
    SECR -.->|Shared Env + Owner-Only Auth Mount| SBX1 & SBX2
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
- **Identity & Small-Team Auth (`internal/auth`):**
  - Identifies every caller from Tailscale's verified identity headers (`Tailscale-User-Login`, `Tailscale-User-Name`, or `tsnet` `WhoIs`) against a host-configured teammate allowlist (`admin` vs. `member`).
  - For local macOS dev VM testing without Tailscale, supports an explicit loopback-only `--dev-user` / `X-Twinbox-Dev-User` mode so multi-user isolation can be tested locally.
  - **Shared vs. Private Access Rules:**
    - *Shared across allowed teammates:* Templates, Snapshots, shared project Secret Sets, and host harness catalog.
    - *Strictly scoped to `owner_user_id`:* Running/stopped Sandboxes, interactive PTY terminals, live ACP prompt/approval control, and port previews (preventing any teammate from entering a sandbox that holds another teammate's mounted AI OAuth tokens).
    - *Optional safe sharing:* Read-only session transcripts can be shared from `twinboxd`'s SQLite event log without ever granting access to the Sandbox or its credentials.
- **Secrets & Per-User Auth Vault (`internal/secrets`):**
  - **Layered Runtime Env Secrets (v1):** Encrypts **shared** team/project `.env` sets and optional **per-user** overrides at rest (AES-256-GCM / age with host master key). On sandbox boot, `twinboxd` merges `shared → user override` + the owner's Git author identity (`GIT_AUTHOR_NAME`, `GIT_AUTHOR_EMAIL`, `GIT_COMMITTER_*`) and pushes them into `twinbox-agent` in memory—never written into Template snapshots.
  - **Per-User Bind-Mounted Subscription Auth Vault (v1):** Maintains an isolated host directory per user (`/var/lib/twinbox/auth/<user_id>/<harness>`, `chmod 0700`) and mounts **only the sandbox owner's** scoped directories into their Sandboxes via Incus `disk` devices (`shift=true` for unprivileged containers; `virtiofs` for KVM VMs):
    - e.g., `claude` → `~/.claude` (RW so OAuth refresh tokens stay synced across that user's clones), `codex` → `~/.codex` (RW), `opencode` → `~/.config/opencode` (RW), `gh` → `~/.config/gh` (RO by default).
    - **Strict isolation invariants:**
      1. `twinboxd` only ever attaches `/var/lib/twinbox/auth/<sandbox.owner_user_id>/...`—a teammate's Sandbox can never mount another user's vault.
      2. **Shared Templates never mount any user's auth vault**, and Incus snapshots automatically exclude attached host disk devices, guaranteeing personal subscriptions never leak into shared Snapshots.
      3. Optional per-harness `mode: copy-on-boot` fallback if a specific CLI ever hits concurrent lockfile contention across parallel sandboxes of the same user.
  - **Self-Service Harness Login (No Host SSH Needed):** When a teammate runs `twinbox auth login <harness>` (or clicks **Connect** in the Web/Desktop UI), `twinboxd` launches a minimal ephemeral **Auth Helper** container with *only* that user's `/var/lib/twinbox/auth/<user_id>/<harness>` mounted and opens a PTY running the CLI's login flow (e.g., `claude auth login`, `codex login`, `gh auth login`). Once the user completes OAuth in their browser, the helper exits and the saved credentials are immediately available to all of that user's future Sandboxes.
  - **Credential Injection Proxy (v2):** Adds a host-side HTTPS egress proxy (inspired by Paradev) keyed by `sandbox.owner_user_id` so autonomous sandboxes see placeholder tokens and real keys never touch sandbox RAM/disk.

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

### 3.3 Storage, Nested Docker Compose & Snapshot Mechanics (Incus + btrfs)

```
Template ("myapp")                     Snapshot ("myapp@v2")                 Sandbox Clone ("sbx-a1b2")
┌─────────────────────────┐            ┌─────────────────────────┐           ┌─────────────────────────┐
│ Full Linux RootFS       │            │ Read-only CoW Snapshot  │           │ Writable CoW Clone      │
│ - mise / Node / Go / Py │ ──snap──▶  │ (zero extra disk until  │ ──clone─▶ │ (~0 MB initial delta,   │
│ - Docker + Compose      │            │  blocks diverge;        │           │  boots in ~1–2 sec)     │
│ - Pre-pulled images     │            │  excludes bind mounts)  │           │ + auth bind mounts      │
│ - Agent CLIs & repo     │            │                         │           │ + runtime env & hook    │
└─────────────────────────┘            └─────────────────────────┘           └─────────────────────────┘
```

- **Default mode — Incus System Containers with Nested Docker (`btrfs` pool):**
  - Every Template container is provisioned with `security.nesting=true`, `security.syscalls.intercept.mknod=true`, and `security.syscalls.intercept.setxattr=true`.
  - **Why `btrfs` as the primary storage driver (with ZFS optional):**
    1. **Docker Compose works cleanly inside every sandbox:** Each sandbox runs its own isolated Docker daemon, compose networks, volumes, and `:5432`/`:6379`/`:3000` ports without touching host Docker or colliding with sibling sandboxes. (On `btrfs` with modern Linux kernels, Docker's storage driver works cleanly inside unprivileged nested containers, avoiding ZFS's `overlay2` friction.)
    2. **Pre-pulled Docker images are snapshotted:** Pull your `postgres`, `redis`, or app base images once in the Template, take a snapshot, and every cloned Sandbox runs `docker compose up -d` offline/instantly using CoW-shared image layers.
    3. **Works identically on macOS dev VMs and Linux VPSs:** `btrfs` is built directly into the mainline Linux kernel (no out-of-tree DKMS kernel modules like ZFS), so it works seamlessly inside Lima/OrbStack Linux VMs on Apple Silicon Macs *and* on any Ubuntu/Debian VPS.
- **Optional mode — Incus KVM VMs (`--vm`):** Same Incus API and same `twinbox-agent`. Available on KVM-enabled Linux hosts (`/dev/kvm`) when you want hardware-level kernel isolation for untrusted or fully autonomous runs.
- **Scrubbing on Snapshot:** Before taking a Snapshot, `twinboxd` stops/flushes ephemeral `twinbox-agent` runtime state so clones boot with a clean identity, while Incus automatically excludes bind-mounted host auth devices from snapshots.

### 3.4 Local macOS Development & Testing Harness
Because Twinbox's sandbox engine is Linux Incus, testing on macOS should feel effortless without building a separate macOS virtualization backend:

- **Linux Dev VM on macOS (`scripts/dev-vm/`):** A reproducible **Lima** config (plus an **OrbStack** Linux machine option) provisions an Ubuntu ARM64 VM on Apple Silicon with:
  - Incus initialized with a loopback `btrfs` CoW storage pool (e.g., 40 GB sparse file).
  - The local `~/dev/twinbox` repo mounted into the VM via `virtiofs`.
  - Port forwarding for `twinboxd` (e.g., `127.0.0.1:7700`) from the VM to macOS localhost.
- **Fast Mac Dev Loop:**
  - Edit Go + TypeScript code natively in Cursor on macOS.
  - Cross-compile `twinboxd` and `twinbox-agent` for `linux/arm64` in ~1s (or run `go run` directly inside the VM over the shared mount).
  - Run `twinbox` CLI, `apps/web` (`vite dev`), and `apps/desktop` (Tauri) **natively on macOS**, pointing at `http://127.0.0.1:7700` (local dev VM) or your remote Linux box over Tailscale.
  - Because Incus system containers + nested Docker Compose do **not** require nested `/dev/kvm`, the full Template → Snapshot → Clone → `docker compose up` → ACP workflow runs natively at near-bare-metal speed on every Apple Silicon Mac (M1–M4).

### 3.5 Client Layer (Web PWA + Tauri Desktop + CLI)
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
- `users` (`id`, `tailscale_login`, `display_name`, `git_name`, `git_email`, `role [admin|member]`, `created_at`)
- `templates` (`id`, `name`, `instance_type [container|vm]`, `incus_name`, `startup_script`, `default_harness`, `network_policy`, `created_by_user_id`, `created_at`)
- `snapshots` (`id`, `template_id`, `label`, `incus_snapshot_name`, `notes`, `created_by_user_id`, `created_at`)
- `sandboxes` (`id`, `snapshot_id`, `owner_user_id`, `name`, `incus_name`, `status`, `agent_token_hash`, `idle_timeout_sec`, `last_active_at`, `created_at`)
- `sessions` (`id`, `sandbox_id`, `owner_user_id`, `harness_id`, `provider_session_id`, `model`, `mode`, `status`, `title`, `created_at`)
- `session_events` (`session_id`, `seq`, `ts`, `actor_user_id`, `kind`, `payload_json`) — *append-only log*
- `secret_sets` (`id`, `name`, `scope [shared|user]`, `owner_user_id`, `encrypted_blob`, `updated_at`)
- *(v2)* `profiles` (shared team & personal rules, skills, hooks, MCP definitions) & `automations` + `automation_runs` (scoped to `owner_user_id` so automated runs bill/authenticate against the creator's own harness vault)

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
| **Sandbox Engine** | **Incus + btrfs (ZFS optional)** | Gives both sub-2s nested-Docker system containers (works on Linux VPS *and* macOS Lima/OrbStack dev VMs with no nested KVM or ZFS kernel modules) *and* optional KVM VMs behind one API, with instant CoW snapshots/clones. |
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
│   ├── auth/               # Tailscale identity middleware, user allowlist & ownership guards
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
└── scripts/
    ├── dev-vm/             # Lima / OrbStack macOS local Linux dev VM (Incus + btrfs)
    └── host-setup/         # Remote Linux dev box bootstrap (Incus + btrfs + Tailscale)
```

---

## 8. Phased Implementation Roadmap

### Milestone 1 — Core Sandbox Engine + Mac Dev Harness (CLI-first MVP)
*Goal: Prove the "your local, replicated" loop locally on macOS (via Lima/OrbStack) and on Linux in ~1–2 weekends.*
- `scripts/dev-vm/` Lima/OrbStack Linux VM setup with Incus + btrfs + nested Docker verified on macOS.
- `twinboxd` + `twinbox` CLI with Incus Go SDK (`internal/incus`):
  - `twinbox template create / shell / stop / rm` (with `security.nesting=true` + Docker support)
  - `twinbox snapshot create / ls / rm`
  - `twinbox sandbox clone / ls / shell / stop / rm`
  - `twinbox auth login <harness>` per-user host vault setup (via ephemeral Auth Helper container) + Incus idmapped (`shift=true`) bind-mounts into sandboxes.
- Benchmark clone-to-shell speed (target < 2s) and validate **two cloned sandboxes (under two different users) running `docker compose up` on the same ports (`:3000`, `:5432`) concurrently** with isolated per-user auth vaults and zero conflicts.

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

## 9. Key Architectural Decisions (ADRs)

1. **Nested-Docker Incus Containers on `btrfs` as default (KVM VM optional):** Enables `docker compose` inside every sandbox, captures pre-pulled Docker images in CoW snapshots, boots in ~1–2s, and runs identically on bare-metal/VPS Linux *and* inside a macOS Lima/OrbStack dev VM without needing nested `/dev/kvm` or ZFS kernel modules. KVM VMs remain a `--vm` flag on KVM-capable Linux hosts.
2. **Scoped Per-User Host Auth Bind-Mounting (`shift=true` / `virtiofs`):** Mounts `/var/lib/twinbox/auth/<user_id>/<harness>` directly into that user's sandboxes so OAuth token refreshes stay in sync across parallel clones and credentials are automatically excluded from Incus snapshots. Includes an optional per-harness `copy-on-boot` fallback if a CLI ever hits lockfile contention.
3. **Unified Host-to-Sandbox Transport (mTLS over Incus Private Bridge):** Using mTLS over Incus's internal bridge network (`incusbr0`) works identically for both system containers and KVM VMs, avoiding separate `vsock` vs. TCP code paths.
4. **macOS Testing via Local Linux Dev VM:** Rather than maintaining a second macOS sandbox driver in v1, macOS developers run the real Linux `twinboxd` + Incus + btrfs stack in a local Lima/OrbStack VM while running `twinbox` CLI, Web UI, and Tauri Desktop natively on macOS.
5. **Shared Dev Box, Isolated Per-User Credentials (Tailscale-Native Multi-User):** Templates, Snapshots, and team env sets are shared across teammates on the same Tailscale tailnet (`Tailscale-User-Login` + host allowlist), while each user owns an isolated `/var/lib/twinbox/auth/<user_id>/` vault (populated via a self-service ephemeral Auth Helper container—no host SSH needed), their own Git author identity, and strictly owner-scoped Sandboxes/terminals/previews. Templates never mount personal auth vaults.
