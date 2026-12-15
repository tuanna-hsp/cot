# Cot — System Architecture & Tech Stack

## 1. Architectural Philosophy

Cot is built around five deliberate architectural bets (informed by studying Boxes.dev, Paradev, Agnes, and T3 Code):

1. **CoW Full-Environment Cloning over Worktrees:** Instead of sharing one OS and isolating only Git directories, every coding session runs in an isolated sandbox cloned instantaneously from a copy-on-write snapshot of a user-configured Environment—defaulting to **Incus + btrfs** with nested **Docker & Docker Compose** on Linux.
2. **3-Layer Control Boundary (`cotd` ↔ `cot-runner` ↔ `cot-agent`):**
   - **`cotd` (Control Plane):** Owns Tailscale identity, users, authorization, SQLite event logs, shared/personal secrets, scheduling, and client APIs.
   - **`cot-runner` (Compute Pool):** Manages local Environments, Snapshots, Sandboxes, credential delivery, and tunnels sandbox traffic back to `cotd` behind a clean Go `Runner` interface. Ships **embedded inside `cotd`** by default (`--with-local-runner`) so single-box setup stays a single binary, while allowing additional Linux boxes, GPU homelabs, or Mac minis to join as remote runners later.
   - **`cot-agent` (In-Sandbox Runtime):** A tiny static Go binary inside every Environment and Sandbox owning PTYs, ACP harness subprocesses, a durable event outbox, and Git/diff inspection. Clients *only* talk to `cotd`.
3. **Event-Sourced ACP Core:** All agent interactions are normalized from ACP JSON-RPC streams into an append-only event log in SQLite on `cotd`. UI clients (Web, Desktop, CLI, future Mobile) are thin reactive projections over this event stream—making disconnect/reconnect, multi-device viewing, offline runner resilience, and Automation run inspection trivial.
4. **Shared Environments, Private Credentials:** Environments and Snapshots are team-shared and provably credential-free; credentials are delivered per Sandbox, only for its owner, through per-harness **Credential Adapters**, and every access decision goes through one authorization function.
5. **Tailscale-Native Remote First:** Rather than building a relay, TLS PKI, and auth service on day one, `cotd` embeds **`tsnet`** for encrypted, authenticated, zero-port-forwarding access and uses `WhoIs` as the single source of caller identity.

---

## 2. High-Level Topology

```mermaid
flowchart TB
    subgraph Clients["Clients"]
        WEB["Web UI / PWA<br/>(React + Vite)"]
        DESK["Desktop app<br/>(Tauri v2)"]
        CLI["cot CLI<br/>(Go, Unix socket)"]
    end
    HOOKS["GitHub / Slack<br/>webhooks"]

    subgraph CP["cotd: control plane"]
        TS["tsnet + loopback listeners<br/>(WhoIs or uid → user)"]
        FUN["Webhook endpoint /hooks/<br/>(Funnel or --hooks-url)"]
        AUTHZ["authz.Can + audit log"]
        SVC["Use cases (internal/service):<br/>sessions, environments, secrets,<br/>skills, MCP servers"]
        AUTO["Automations<br/>(cron + event triggers)"]
        DB[("SQLite (WAL):<br/>session event log, users,<br/>automations, audit")]
        POOL["Runner pool router<br/>(internal/runner/pool)"]
    end

    subgraph LOCAL["Local runner (in cotd, Incus + btrfs)"]
        ENV["Environment<br/>(setup script, startup script,<br/>network; maintainers)"]
        SNAP[("Build per runner and script<br/>(credential-scanned snapshot)")]
        SBX1["Alice's session sandbox<br/>cot-agent → Claude Code (ACP)"]
        SBX2["Bob's session sandbox<br/>cot-agent → Codex (ACP)"]
        PROXY["Egress proxy<br/>(allowlist + token injection)"]
    end

    subgraph REMOTE["Remote runner (cot-runner)"]
        RR["Same Incus driver<br/>serving runner.Runner"]
        RSBX["Session sandboxes"]
    end

    Clients <-->|"HTTPS + SSE / WebSocket over the tailnet"| TS
    HOOKS -->|"signed POST"| FUN
    TS --> AUTHZ --> SVC
    FUN --> AUTO
    AUTO -->|"StartSession as owner"| SVC
    SVC <--> DB
    SVC --> POOL
    POOL -->|"in process"| LOCAL
    POOL <-->|"tunnel the runner opened (WebSocket + yamux), or HTTP to its tailnet address"| RR
    RR --- RSBX
    ENV -.->|"build when a session needs it: Debian + setup script, scan, snapshot"| SNAP
    SNAP -.->|"CoW clone per session"| SBX1
    SNAP -.->|"CoW clone per session"| SBX2
    SBX1 -->|"internet via proxy"| PROXY
    SBX2 --> PROXY
    SBX1 x--x|"port isolation"| SBX2
```

The runner reaches each `cot-agent` through a host Unix socket (an Incus proxy device), never over the network. Sandboxes cannot reach the host, each other or the tailnet (§3.5).

---

## 3. Core Components Deep Dive

### 3.1 Control Plane (`cotd`) — Go
Single lightweight binary running as a `systemd` service (either co-located on your primary dev box with `--with-local-runner` enabled by default, or standalone on a small VPS coordinating remote runners).

**Responsibilities:**
- **Scheduler & Runner Registry (`internal/scheduler` + `internal/runner`):** *(planned; today `internal/runner/pool` sends each call to the runner that holds the instance, with no label matching or placement — see Milestone 5)*
  - Tracks all registered Runners (the embedded `"local"` runner in v1 plus any remote `cot-runner` nodes later), their advertised capability labels (`os`, `arch`, `driver`, `gpu`, `xcode`), live CPU/RAM/disk capacity, cached snapshot replicas, and which users may schedule onto them.
  - Enforces per-user running-sandbox caps and storage-pool headroom before placing a Sandbox.
  - Selects the best online Runner for a new Sandbox by matching required labels, preferring warm snapshot replicas + user affinity (see Section 3.2), and respecting explicit user runner selection.
  - Routes all Sandbox operations (lifecycle, ACP RPC, PTY streams) exclusively through the `Runner` interface—never talking to Incus directly.
- **Session & Event Store (`internal/session` + `internal/store`):**
  - Persists Users, Runners, Environments, Snapshots, Snapshot Replicas, Sandboxes, Sessions, Auth Connections, the audit log, and an append-only `session_events` table in **SQLite (WAL mode)**.
  - Assigns monotonically increasing `seq` numbers per session so any client can connect with `?after_seq=N` and get exact gap-free replay + live tail over WebSocket.
  - Acknowledges agent outbox batches only after they are committed, so no event is lost across `cotd`, runner, or tunnel restarts.
  - Because transcripts live in `cotd`, session history remains readable even if a Sandbox's Runner goes offline.
- **Identity (`internal/auth`):**
  - Embeds **`tsnet`**; every connection's source address is resolved with `WhoIs` to a Tailscale login and matched against the `users` allowlist. Identity headers from `tailscale serve` are not used or trusted.
  - Requests from **tagged nodes** (no user identity) are rejected on all user APIs, and so are requests from the host's own addresses: all its accounts share the host's Tailscale device, so its owner's login would stand for each of them. They use the loopback listener, where the kernel tells accounts apart. Remote runners authenticate on a separate endpoint with an admin-issued join token plus their Tailscale tag.
  - The CLI may also connect over a local Unix socket (`/run/cot/cotd.sock`), where identity comes from the peer's Unix uid mapped to a configured user.
  - A `--dev-user` / `X-Cot-Dev-User` mode for testing multi-user isolation in the macOS dev VM exists **only in dev builds** and only on loopback.
- **Authorization (`internal/authz`):**
  - A single policy function `authz.Can(user, action, resource) error` is called by every REST handler, WebSocket subscription, and PTY attach; handlers cannot reach the store without passing through it.
  - Policy (mirrors FR-4.4):
    - *Shared across allowed users:* Runner status/labels, Environments (list/read/use), harness catalog.
    - *Environment maintainers + admins:* change its scripts and network access, delete it, manage maintainers. The `default` environment has no maintainers until an admin adds some.
    - *Strictly `owner_user_id`:* Sandboxes, PTYs, live ACP prompt/approval control. **No admin break-glass in v1**—an admin entering another user's Sandbox would gain that user's live credentials.
    - *Opt-in sharing:* Read-only session transcripts shared explicitly by their owner, served from SQLite without any Sandbox access. Admins can read transcripts of offboarded users.
    - *Admins only:* users/roles, shared secret sets, runners and join tokens, quotas, credential-scan overrides.
  - Covered by table-driven tests enumerating every `(role, ownership, action)` cell.
- **Audit Log (`internal/audit`):** Append-only `audit_events` for logins, user/role changes, Environment edit locks, snapshots and scan overrides, Auth Connection changes, offboarding, and runner joins.
- **Secrets & Credential Adapters (`internal/secrets` + `internal/harness`):**
  - **Layered Runtime Env Secrets:** Encrypts **shared** secret sets (team-wide or scoped to specific Environments, admin-managed) and optional **per-user** overrides at rest (age / AES-256-GCM with a host master key stored outside the data directory—systemd credential or TPM-sealed). On sandbox boot, `cotd` merges `shared → environment-scoped → user override` + the owner's Git identity (`GIT_AUTHOR_*`, `GIT_COMMITTER_*`) and pushes them to `cot-agent` in memory—never into Environments or Snapshots.
  - **Credential Adapter Registry:** Each harness entry declares how credentials are obtained, delivered, and verified:

    ```yaml
    claude:
      config_dir_env: CLAUDE_CONFIG_DIR
      strategy: env_token | dir_mount_rw | copy_in_writeback   # chosen per spike results
      login_cmd: ["claude", "setup-token"]                        # or interactive login
      status_cmd: ["claude", "auth", "status"]
      login_egress: [<provider login domains>]
    codex:
      config_dir_env: CODEX_HOME
      strategy: dir_mount_rw
      ...
    antigravity:
      config_dir_env: COT_ANTIGRAVITY_DIR   # read by Cot's wrapper around agy, which has no such variable
      strategy: dir_mount_rw                # or a Gemini API key
    cursor, opencode:
      strategy: env_token                   # CURSOR_API_KEY, OPENCODE_API_KEY (optional)
    gh:
      config_dir_env: GH_CONFIG_DIR
      strategy: env_token          # GH_TOKEN
      read_only: true
    ```

    | Strategy | Delivery | Refresh behavior | Use when |
    | --- | --- | --- | --- |
    | `env_token` *(preferred)* | Token from vault injected into harness env in memory | None needed (long-lived) | CLI supports a long-lived token or API key |
    | `dir_mount_rw` | Vault dir mounted at `/opt/cot/auth/<harness>` (`shift=true`); CLI pointed at it via `config_dir_env` | Shared live across the user's clones | CLI needs a refreshable OAuth session and tolerates shared files |
    | `copy_in_writeback` | Copied in at boot; newest copy written back to vault on stop | Per-sandbox; last writer wins | CLI corrupts or locks shared credential files |

    Mounting at a neutral path instead of `$HOME/.claude` etc. means Environment-installed dotfiles are never shadowed. The mount point must not be under `/run` or `/tmp`: systemd mounts a fresh tmpfs there at boot, hiding the device. The PoC verified that `CODEX_HOME`, `GH_CONFIG_DIR`, and `CLAUDE_CONFIG_DIR` are honoured (with `CLAUDE_CONFIG_DIR`, `.claude.json` also lives inside the config dir), and that `CLAUDE_CODE_OAUTH_TOKEN` and `GH_TOKEN` work as `env_token`s. Recommended defaults: Claude Code and `gh` → `env_token`; Codex → `env_token` (`OPENAI_API_KEY`) or `dir_mount_rw` for ChatGPT logins (Codex also writes helper binaries and session data into `CODEX_HOME`). See [`poc/FINDINGS.md`](../poc/FINDINGS.md) §3.4.
  - **Auth Connections & Self-Service Login:** `cot auth login <harness>` (or **Sign in** in the UI) starts an **Auth Helper**. Built so far (`internal/service/login.go`): a temporary, managed sandbox cloned from the newest snapshot that has the agent, with the usual isolation and the user's directory credentials; `login_cmd` runs in a PTY for at most 10 minutes; a directory login lands in the mounted vault, and an `env_token` login is read from the terminal output (in memory only) and saved; the sandbox is then deleted. Not built yet: the dedicated image, egress limited to `login_egress`, and `status_cmd` checks. The design:
    - a minimal dedicated image (not an Environment), in the user's isolated uid range;
    - mounting only `vault/<user_id>/<harness>`;
    - egress restricted to the adapter's `login_egress` domains;
    - 10-minute TTL, destroyed on exit;
    - running `login_cmd` in a PTY (device-code flows preferred—they work well from a phone).

    On exit, Cot runs `status_cmd`, records an `auth_connections` row (`ok`/`expired`/`error`, account label, `last_verified_at`), and re-verifies periodically and before each session start so the UI can show **Reconnect** before a turn fails.
  - **Credential Injection Proxy (v2):** A host-side HTTPS egress proxy keyed by `sandbox.owner_user_id` so autonomous sandboxes see placeholder tokens and real keys never touch sandbox memory or disk.
- **Offboarding (`internal/users`):** Removing a user revokes access immediately, stops their Sandboxes (destroyed after a grace period), wipes their vault and Auth Connections through the runner, and blocks completion until Environments they solely maintain are reassigned.

### 3.2 Compute Runner (`cot-runner` & `internal/runner` Seam) — Go
Every compute device (your primary Linux box, a homelab GPU machine, or a future Mac mini) is represented behind one explicit Go interface (`internal/runner.Runner`). Long-running calls return an operation handle that can be polled/streamed for progress and are idempotent on a caller-supplied `op_id`.

```go
type Runner interface {
    Preflight(ctx context.Context) (PreflightReport, error) // Incus version, real idmapped-mount probe, storage driver, firewall
    Capabilities(ctx context.Context) (RunnerInfo, error) // os, arch, driver, labels, live CPU/RAM/disk, pool headroom
    ListInstances(ctx context.Context) ([]InstanceState, error) // reconcile SQLite with reality after crashes

    // Environments & snapshots
    CreateEnvironment(ctx context.Context, req CreateEnvironmentReq) (Op, error)
    Snapshot(ctx context.Context, req SnapshotReq) (Op, error)   // freeze → snapshot → unfreeze → host-side scan → publish/discard
    DeleteSnapshot(ctx context.Context, snapshotRef string) error

    // Sandboxes
    Clone(ctx context.Context, req CloneReq) (Op, error)         // clone → generalize → limits → network policy → credentials
    Start(ctx context.Context, instanceID string) error
    Stop(ctx context.Context, instanceID string) error
    Delete(ctx context.Context, instanceID string) error
    ApplyLimits(ctx context.Context, instanceID string, limits ResourceLimits) error
    ApplyNetworkPolicy(ctx context.Context, instanceID string, policy NetworkPolicy) error

    // Warm pool: pre-started, ownerless sandboxes claimed by a user
    FillWarmPool(ctx context.Context, snapshotRef string, size int) error
    ClaimWarm(ctx context.Context, req ClaimReq) (InstanceRef, error) // attach owner's credentials + secrets, set owner

    // Credentials (runner derives vault paths from owner_user_id itself)
    AttachCredentials(ctx context.Context, instanceID, ownerUserID string, harnesses []string) error // hot-add (~0.1s)
    DetachCredentials(ctx context.Context, instanceID string) error // hot-remove: instant revocation
    StartAuthHelper(ctx context.Context, req AuthHelperReq) (InstanceRef, error)
    WipeUserVault(ctx context.Context, userID string) error

    // Data plane
    Exec(ctx context.Context, instanceID string, req ExecReq) (ExecResult, error) // short admin commands (scan, status_cmd)
    OpenAgentTunnel(ctx context.Context, instanceID string) (net.Conn, error)   // muxed agent RPC + PTY
}
```

- **Preflight:** at startup the runner checks Incus ≥ 6.0.7, runs a real idmapped-mount probe on the vault and pool filesystems, and checks the storage driver and firewall backend. A failed probe disables isolated sandboxes, or degrades `dir_mount_rw` to `copy_in_writeback` with a visible admin warning; it never fails silently.
- **Trust bundle:** an admin-managed CA bundle (for TLS-intercepting corporate proxies) is pushed into Environments and clones at create time and installed with `update-ca-certificates`, so registries, package managers and harness CLIs work behind such proxies.
- **Credential delivery is runner-owned:** `CloneReq` carries `owner_user_id` and the harness list—never a filesystem path. The runner computes `/var/lib/cot/auth/<owner_user_id>/<harness>` itself and refuses to attach anything else, so an API-layer bug cannot mount Bob's vault into Alice's Sandbox. A dedicated test attempts exactly that.
- **Embedded Mode (v1 Default):** `cotd --with-local-runner` instantiates the Incus driver directly in-process as the `"local"` runner—zero extra services, zero network hops.
- **Remote Runner Mode (built, see Milestone 5):** An admin invites a runner under Settings → Runners, and `cot-runner join --server https://cot.<tailnet>.ts.net --token …` runs once on the extra machine.
  - **Outbound connection by default:** The runner dials *out* to `cotd` (`/api/v1/runners/connect`) and keeps one WebSocket open with **yamux** streams inside it. `cotd` opens a stream for each call; the runner opens none, so it cannot call `cotd`. Runners behind NAT, or a `cotd` outside their tailnet, need no open port. With `--listen`, the runner instead serves on its Tailscale address and `cotd` dials it.
  - **Per-runner user allowance:** Admins choose which users may use each remote runner. A user's directory logins are carried to a runner only for their own sandboxes there (`Harness.CarryFiles`).
  - **Pluggable Compute Drivers:**
    - `internal/driver/incus` *(v1)*: Official Incus Go SDK (`github.com/lxc/incus/v6/client`) over `/var/lib/incus/unix.socket` — system containers with nested Docker (`btrfs`) + optional KVM VMs (`--vm`).
    - `internal/driver/tart` *(future)*: Native Apple Silicon macOS VMs via Tart (APFS CoW clones) for iOS/Xcode workflows on a Mac mini runner.
    - `internal/driver/cloud` *(future)*: Ephemeral cloud burst drivers (e.g., Hetzner, Daytona, Fly Sprites).
  - **Snapshot Distribution Across Runners:**
    - *Tier 1 (default):* Environments are created on an origin runner and pinned to compatible runners.
    - *Tier 2 (multi-Linux pool):* Lazy incremental `btrfs` snapshot transfer (via Incus's native incremental copy over Tailscale, or an optional S3/R2 cache). First clone on Runner B pulls the snapshot once; subsequent clones are local CoW, and `v3 → v4` transfers only changed blocks. *(Intentionally avoids Incus Raft clustering, which assumes homogeneous, always-online LAN nodes and breaks when spare devices sleep.)*
  - **Live Sandbox Affinity & Offline Resilience:** Running sandboxes are never live-migrated between runners. If a runner disconnects or sleeps, `cotd` marks its sandboxes `unreachable` while keeping full event-sourced session history readable; on reconnect, `ListInstances` reconciles state and the agent outbox flushes any buffered events.

### 3.3 In-Sandbox Agent (`cot-agent`) — Go
A small, zero-dependency static Go binary injected into every Environment and Sandbox (started via systemd inside the instance).

**Why run an agent inside the sandbox instead of shelling out with `incus exec`?**
- Avoids spawning hundreds of short-lived `incus exec` processes.
- Keeps ACP harness subprocesses alive across control-plane or runner restarts.
- Enables reliable PTY resize/reconnect, durable event buffering, and uniform Git/file inspection inside both containers and VMs (and across future non-Incus drivers like Tart).
- Listens on **loopback only** inside the sandbox. The runner reaches it through an Incus `proxy` device that publishes it as a host Unix socket (`/run/cot/agents/<sandbox>.sock`, `bind=host`, `mode=0600`) for containers, or over vsock for KVM VMs. The runner tunnels frames up to `cotd` over `OpenAgentTunnel`. The sandbox therefore needs no network route to the host at all.

**Responsibilities:**
- **Harness / ACP Runner (`internal/acp`):**
  - Spawns configured coding agent harnesses in ACP mode (stdio JSON-RPC 2.0) with the environment produced by their Credential Adapter (config-dir variable, injected tokens, merged secrets):
    - Native ACP: `opencode acp`, custom ACP binaries.
    - Bridged ACP: Claude Code (`@agentclientprotocol/claude-agent-acp` or native stream-json adapter), Codex (`codex app-server` / `@agentclientprotocol/codex-acp`), Cursor CLI (ACP or adapter).
  - Translates raw ACP notifications (`session/update`, `session/request_permission`, tool calls, diffs, plans) into Cot's normalized event schema.
  - Handles permission responses (`allow_once`, `allow_session`, `deny`), cancellation (`session/cancel`), model/mode switching, and `session/load` on restart for harnesses that support it.
- **Durable Outbox (`internal/outbox`):**
  - Every normalized event gets a per-session `seq` and is appended to an on-disk outbox (`/var/lib/cot-agent/outbox`) before being sent upstream.
  - Events are deleted only after `cotd` acknowledges the commit of that `seq`; on reconnect the agent resends from the last acknowledged `seq`.
  - Streaming `agent.delta` chunks are sent live but coalesced into a single `agent.message` event at block/turn end for durable storage.
- **PTY Manager (`internal/pty`):**
  - Allocates real Linux PTYs (`creack/pty`) with ring-buffer scrollback, terminal resize, and multiple attached viewers (used for Environment setup terminals, Sandbox debugging shells, Auth Helper logins, and non-ACP CLI fallback).
- **Workspace & Git Inspector (`internal/git`):**
  - Fast `git status`, `git diff`, branch/commit listing, unpushed-work detection (for safe destroy warnings), and file reading for the UI diff/file viewer.
- **Sandbox Authentication:**
  - The agent has no network-facing listener. Only the runner (root, owner of the `0600` host socket) can reach it, so the runner ↔ agent hop needs no per-sandbox certificates. `cot-agent` cannot call any `cotd` API—it can only stream events and answer RPCs on its own socket.

### 3.4 Storage, Nested Docker Compose & Snapshot Mechanics (Incus + btrfs)

```
Environment ("myapp")                     Snapshot ("myapp@v2")                 Sandbox Clone ("sbx-a1b2")
┌─────────────────────────┐            ┌─────────────────────────┐           ┌─────────────────────────┐
│ Full Linux RootFS       │  pause +   │ Read-only CoW Snapshot  │           │ Writable CoW Clone      │
│ - mise / Node / Go / Py │  cred scan │ (zero extra disk until  │ ──clone─▶ │ (~0 MB initial delta)   │
│ - Docker + Compose      │ ──snap──▶  │  blocks diverge;        │           │ + generalized identity  │
│ - Pre-pulled images     │            │  credential-free)       │           │ + limits + net isolation│
│ - Agent CLIs & repo     │            │                         │           │ + owner's credentials   │
└─────────────────────────┘            └─────────────────────────┘           └─────────────────────────┘
```

- **Default mode — Incus System Containers with Nested Docker (`btrfs` pool):**
  - Every Environment container is provisioned with `security.nesting=true`, `security.syscalls.intercept.mknod=true`, and `security.syscalls.intercept.setxattr=true`.
  - Every Sandbox and Auth Helper runs with **`security.idmap.isolated=true`**, giving it a unique host uid/gid range, so an escape from Alice's container lands as a host uid with no access to Bob's sandboxes.
  - **Vault ownership with idmapped mounts:** vault files are owned on the host by the *unshifted* in-sandbox uid (1000), whatever each sandbox's isolated range; `shift=true` maps them into every sandbox of that user. Isolation comes from the `0700 root` parent (`/var/lib/cot/auth`), which shifted/escaped uids cannot traverse, plus the runner mounting only `<owner>/<harness>`. (Verified in the PoC.)
  - **Host requirements:** working idmapped mounts and Incus **≥ 6.0.7 LTS** (Zabbly packages). Ubuntu 24.04's packaged 6.0.0 failed its idmap probe on a 6.18 kernel, which refuses `shift=true` mounts and makes every isolated clone chown-remap the whole rootfs (+~3 s). The runner runs a real idmapped-mount **preflight** at startup instead of trusting Incus' `kernel_features` flag. Environments must be stored *unshifted* on disk (created on a capable host), or every isolated clone pays the remap.
  - **Why `btrfs` as the primary storage driver (with ZFS optional):**
    1. **Docker Compose works inside every sandbox:** Each sandbox runs its own isolated Docker daemon, compose networks, volumes, and `:5432`/`:6379`/`:3000` ports without touching host Docker or colliding with sibling sandboxes.
    2. **Pre-pulled Docker images are snapshotted:** Pull your `postgres`, `redis`, or app base images once in the Environment, take a snapshot, and every cloned Sandbox runs `docker compose up -d` offline/instantly using CoW-shared image layers.
    3. **Works identically on macOS dev VMs and Linux VPSs:** `btrfs` is in the mainline kernel (no out-of-tree DKMS modules like ZFS), so it works inside a Lima Linux VM on Apple Silicon *and* on any Ubuntu/Debian VPS.
    4. **Independent clones:** On btrfs a clone does not depend on its origin snapshot, so old snapshots can be deleted freely. (On ZFS, clones depend on their origin snapshot; `DeleteSnapshot` must refuse or promote.)
  - **Verified in the PoC:** Docker 29 inside the sandbox uses the containerd **overlayfs** snapshotter (not Docker's btrfs driver), so nested btrfs subvolumes don't arise. Pre-pulled images are captured in the snapshot, and a fresh clone adds ~8 MiB of exclusive data.
  - **Registry rate limits:** every sandbox on a box shares one public IP, and anonymous Docker Hub pulls hit HTTP 429 quickly. Environments should configure a registry mirror (`registry-mirrors`), or the runner should provide a pull-through cache reachable through an explicit ACL allow rule.
- **Optional mode — Incus KVM VMs (`--vm`):** Same Incus API and same `cot-agent`. Available on KVM-enabled Linux hosts (`/dev/kvm`) when you want hardware-level kernel isolation for untrusted or fully autonomous runs. `dir_mount_rw` credentials use `virtiofs` here.
- **Builds (2026-12-15).** An Environment is no longer an instance that people edit in a shell. It is a setup script (run as root), a startup script (run in each session) and network access. `internal/service/builds.go` turns it into a **build** per runner: the first session that needs the environment on a runner creates a `bld-…` instance from the base image (`cotd --base-image`, default `debian/13`) with `cot-agent`, runs the setup script there under its time limit (no secrets), stops it and snapshots it (label `s1`). The row in `environment_builds` records the runner, the key (sha256 of the script and a format version), the snapshot and the agents installed. Sessions clone that snapshot. A changed script gives a new key, so the next session builds again and the old build is deleted; there is no background rebuild. The agent a session uses is installed into the build when it is missing or a week old (next snapshot label, old snapshot deleted). One lock per (runner, environment) covers building and cloning, so sessions that wait for the same build share it. A failed build is deleted, its output shown in the session, and the next session tries again. On start, Reconcile deletes builds whose instance is gone and instances that no build knows.
- **Snapshot procedure (`Runner.Snapshot`):**
  1. The build is stopped.
  2. Stop/flush `cot-agent` runtime state (outbox, tokens).
  3. **Freeze** the Environment (`incus pause`; ~10 ms), take the CoW snapshot (~80 ms), and **unfreeze** it. A frozen snapshot is crash-consistent; the PoC's Postgres recovered cleanly in every clone, so stopping is optional per Environment.
  4. Run the **credential scan on the runner host against the immutable snapshot rootfs** (`…/containers-snapshots/<environment>/<snapshot>/rootfs`): `.claude/.credentials.json`, `.codex/auth.json`, `.config/gh/hosts.yml` with tokens, `.ssh/id_*`, `.docker/config.json` with auths, `.git-credentials`, `.netrc`, `.npmrc` tokens, cloud CLI credentials, shell history files, plus any patterns added by admins. Exec-based scanning is not possible (Incus refuses exec into a frozen instance), and scanning the snapshot itself removes the scan/snapshot race.
  5. On a hit, delete the snapshot and return the list of paths; the build fails and is deleted. There is no override.
- **Clone generalization (before first boot):** the runner uses the Incus file API on the *stopped* clone to empty `/etc/machine-id` (systemd mints a new one) and drop a `/etc/cot/firstboot` marker. A oneshot unit shipped in Environments regenerates SSH host keys and Docker's engine ID before those services start. Verified unique per clone in the PoC (~60 ms).
- **Warm pool (for bursts):** one clone reaches its agent in ~2.4–2.6 s p50 on a 4-vCPU host (outliers to 3.3 s), but 8 concurrent clones took ~3.5 s. The runner can keep N pre-started, **ownerless** sandboxes per hot snapshot. Claiming one hot-adds the owner's credential devices (measured 0.12 s), sets `user.cot.owner`, and pushes secrets. Unclaimed sandboxes never held credentials. Hot-removing devices (0.1 s) also gives instant credential revocation on offboarding.
- **Resource limits:** Each Sandbox gets `limits.cpu`, `limits.memory`, and a root disk quota from Environment defaults bounded by admin policy. The runner refuses new clones when the storage pool's free space falls below a reserved headroom (default 15%) and alerts admins—btrfs pools that hit 100% are painful to recover.

### 3.5 Sandbox Networking & Isolation

All Sandboxes and Auth Helpers attach to a **dedicated sandbox bridge** (`twbxbr0`) that carries the Incus network ACL, with NIC port isolation on every sandbox NIC. Environments stay on the normal `incusbr0` so maintainers keep ordinary access while editing. (Network-level ACLs work on every Incus 6.0.x; NIC-level `security.acls` is rejected by 6.0.0.) The bridge's own DHCP/DNS keeps working while all host addresses are denied.

| Flow | Default |
| --- | --- |
| Sandbox → another Sandbox on the same bridge | **Denied** (`security.port_isolation=true`) |
| Sandbox → host addresses (bridge gateways, LAN IP, Tailscale IP) | **Denied**, no exceptions (the agent is reached via a host Unix socket, not the network). The ACL's address list is refreshed on netlink address changes, backed by a static nftables input rule dropping non-DHCP/DNS traffic from `twbxbr0` |
| Sandbox → tailnet (`100.64.0.0/10`, `fd7a:115c:a1e0::/48`) | **Denied** (prevents acting with the dev box's tailnet identity) |
| Sandbox → internet | Allowed, or restricted to an Environment egress allowlist (FR-4.5; see below) |
| Auth Helper → internet | Only the adapter's `login_egress` domains |
| Clients → Sandbox | Never direct; only through `cotd` → runner → agent tunnel |

Because `cotd` listens only on its `tsnet` interface, loopback and a local Unix socket, Sandboxes have no path to the control plane at all.

**Egress allowlists (FR-4.5, `internal/egress`).** An environment is `open` (the default) or `allowlist`. A Sandbox of an allowlisted environment gets an `eth0` of type `none` instead of its network card, and an Incus proxy device with `bind=instance` that listens on `127.0.0.1:3128` inside it and connects to `/run/cot/egress/<sandbox>.sock` on the runner host. The runner serves an HTTP proxy (CONNECT and plain HTTP) on that socket for that Sandbox alone, so it knows the caller without trusting it. It allows a host when the environment's allowlist or an agent's `Harness.Egress` names it (`example.com` exactly, `*.example.com` below it), resolves the name itself and connects only to addresses outside the tailnet, every network of the host (its LAN and the bridges included), loopback, link-local and multicast. `sandboxEnv` sets `http_proxy`, `https_proxy` and `no_proxy` (and the upper-case names) from the policy the Sandbox last started with (`sandboxes.egress`); the policy is also kept in the instance's `user.cot.egress`, from which cotd serves the proxies of running Sandboxes after a restart. A refused host becomes a `system.notice` in the Sandbox's sessions, at most once per host every 10 minutes. The environment's current policy is applied each time a Sandbox starts. Docker containers inside a restricted Sandbox have no way out, and tools that ignore the proxy variables cannot connect. Every Sandbox has the proxy device and the variables. An open one also keeps its network card, so the proxy is there for the credential injection below.

**Credential injection (FR-4.9, `egress.Secret`).** For harnesses with `Inject` (Claude Code, OpenCode, the Gemini and OpenAI keys, GitHub), `sandboxEnv` puts a placeholder in the token variable instead of the token. The placeholder keeps the token's prefix, such as `sk-ant-oat01-` or `github_pat_`, and is an HMAC of the Sandbox and the token under a key derived from the secrets key, so it stays the same across restarts. It hands the runner (`Runner.SetSecrets`) the placeholder, the token and the harness's `Egress` hosts. The runner keeps them in memory only, never in instance config. cotd sets them again at startup and when a remote runner comes back or restarts (its event stream starts with a `hello` that names the run). For a CONNECT to one of those hosts, the proxy terminates TLS with a certificate from the runner's own CA (`<data dir>/egress-ca`). Each Sandbox trusts that CA: `StartSandbox` installs it with `update-ca-certificates`, and `NODE_EXTRA_CA_CERTS` covers Node and Bun. The proxy swaps placeholders in the headers (Basic auth decoded too) and the query string, never in bodies, forces the Host header to the CONNECT host, and takes the token back out of response headers. It speaks HTTP/2 and HTTP/1.1 and streams answers. Other hosts get a plain tunnel, so a placeholder sent anywhere else is useless, and so is one sent past the proxy. Cursor gets its key as before, because its CLI does not send it in a header. Directory logins (Codex, Antigravity) are files that the CLIs refresh themselves, so they stay in the Sandbox.

**Network secrets.** Any secret (personal, for everyone, or for one environment) may name hosts (`secrets.hosts`, normalized like an allowlist). `sandboxEnv` then puts a placeholder in its variable and hands the proxy the value for those hosts, exactly as for agent tokens. The usual precedence holds, and a personal plain secret replaces an environment's network secret of the same name. An environment's maintainers manage its secrets (`EnvironmentEdit`), since they already control its startup script. A network secret does not widen an allowlist: in a restricted environment its hosts must be on the list too. A host that echoes requests back in a body would return the value; only bind secrets to the service they belong to.

### 3.6 Local macOS Development & Testing Harness
Because Cot's sandbox engine is Linux Incus, testing on macOS should feel effortless without building a separate macOS virtualization backend:

- **Linux Dev VM on macOS (`scripts/dev-vm/`):** A reproducible **Lima** config provisions an Ubuntu ARM64 VM on Apple Silicon with:
  - Incus initialized with a loopback `btrfs` CoW storage pool (e.g., 40 GB sparse file).
  - The local `~/dev/cot` repo mounted into the VM via `virtiofs`.
  - Port forwarding for `cotd` (`127.0.0.1:7780`) from the VM to macOS localhost. The checkout is mounted read-only, so `gofmt` and `npm` run on the Mac.
  - *(OrbStack machines are not a supported path until nested Incus is verified to work there.)*
- **Fast Mac Dev Loop:**
  - Edit Go + TypeScript code natively on macOS.
  - Cross-compile `cotd` and `cot-agent` for `linux/arm64` in ~1s (or run `go run` directly inside the VM over the shared mount).
  - Run `cot` CLI, `apps/web` (`vite dev`), and `apps/desktop` (Tauri) **natively on macOS**, pointing at `http://127.0.0.1:7780` (local dev VM, dev build with `--dev-user` for multi-user testing) or your remote Linux box over Tailscale.
  - Because Incus system containers + nested Docker Compose do **not** require nested `/dev/kvm`, the full Environment → Snapshot → Clone → `docker compose up` → ACP workflow runs at near-native speed on Apple Silicon Macs.

### 3.7 Client Layer (Web PWA + Tauri Desktop + CLI)
- **Web App (`apps/web`) — TypeScript + React + Vite + Tailwind:**
  - Responsive layout: multi-pane workbench on desktop (Sidebar: Environments & Sandboxes | Center: ACP Thread Timeline or PTY Terminal | Right: Diff Viewer / Files), adaptive single-column mobile PWA layout (thumb-friendly thread view, floating permission approval sheet, diff tabs).
  - Settings: **Connections** (per-harness Auth Connection status with Connect/Reconnect), Git identity, personal secret overrides; admin pages for users, roles, Environment maintainers, shared secrets, quotas, and the audit log.
  - Streams events over a single multiplexed WebSocket connection to `cotd`.
  - Uses `xterm.js` (with WebGL/canvas renderer) for interactive terminals.
- **Desktop App (`apps/desktop`) — Tauri v2:**
  - Wraps `apps/web` in a lightweight native Rust shell (tiny RAM footprint vs. Electron).
  - Adds native OS notifications (when an agent needs permission or finishes a turn), keyboard shortcuts, and multi-host bookmarking.
  - Loads the UI from the chosen server and treats it as a web site: its pages may call `notify` and the two window commands behind `data-tauri-drag-region` (move and zoom). On macOS the title bar is an overlay: the app marks the page with `data-titlebar="overlay"`, and the UI moves its corner buttons (sidebar toggle, search) clear of the window buttons; the session header, which is part of the page, is the title bar. The menu's Command Palette and Settings items take ⌘K and ⌘, before the page sees them, so the app passes them on as a `cot:command` event; the page only listens. Choosing a server is a local page with its own permissions. Plain HTTP is allowed only to this computer and tailnet addresses.
- **CLI (`cmd/cot`) — Go:**
  - Talks to the exact same `cotd` API (locally via Unix socket or remotely over Tailscale).
  - Enables scripting, quick `cot shell`, `cot auth login/status`, and CI/automation testing.

---

## 4. Data Model & Event-Sourced Protocol

### 4.1 Core SQLite Tables (on `cotd`)
- `users` (`id`, `tailscale_login`, `display_name`, `git_name`, `git_email`, `role [admin|member]`, `status [active|offboarding|removed]`, `max_running_sandboxes`, `created_at`)
- `runners` (`id`, `name`, `mode [embedded|remote]`, `driver [incus|tart|...]`, `os`, `arch`, `labels_json`, `allowed_user_ids_json`, `status [online|draining|offline]`, `capacity_json`, `last_seen_at`, `created_at`)
- `environments` (`id`, `name`, `setup_script`, `setup_timeout_sec`, `startup_script`, `startup_timeout_sec`, `egress_mode`, `egress_allow_json`, `created_by`, `created_at`, `updated_by`, `updated_at`)
- `environment_maintainers` (`environment_id`, `user_id`)
- `environment_builds` (`id`, `environment_id`, `runner_id`, `key`, `status [building|ready]`, `driver_ref`, `snapshot`, `agents_json`, `created_at`, `last_used_at`)
- `sandboxes` (`id`, `environment_id`, `build_id`, `runner_id`, `owner_user_id`, `name`, `driver_ref`, `status [provisioning|running|stopping|stopped|unreachable|error|destroyed]`, `limits_json`, `idle_timeout_sec`, `last_active_at`, `created_at`)
- `sessions` (`id`, `sandbox_id`, `owner_user_id`, `harness_id`, `provider_session_id`, `model`, `mode`, `status [active|waiting_permission|idle|ended|error]`, `title`, `shared_read_only`, `created_at`)
- `session_events` (`session_id`, `seq`, `ts`, `actor_user_id`, `kind`, `payload_json`) — *append-only log*
- `auth_connections` (`user_id`, `harness_id`, `strategy`, `status [ok|expired|error]`, `account_label`, `last_verified_at`, `updated_at`)
- `secret_sets` (`id`, `name`, `scope [shared|environment|user]`, `environment_id`, `owner_user_id`, `encrypted_blob`, `updated_at`)
- `audit_events` (`id`, `ts`, `actor_user_id`, `action`, `resource_type`, `resource_id`, `details_json`) — *append-only*
- `skills` (global or one user's; `SKILL.md` plus a tar of its files) and `mcp_servers` (global or one user's; values name secrets as `${NAME}`)
- `automations` + `automation_runs` (scoped to `owner_user_id` so runs use the owner's own credentials), `hook_secrets` and `hook_deliveries` for GitHub and Slack triggers

Harness definitions and Credential Adapters live in a versioned registry file shipped with `cotd` (plus admin-registered custom entries), not in per-user tables.

- `session_repos` (`session_id`, `position`, `path`, `picked`, `url`, `base_branch`, `base_sha`, `ready`) — the repositories of a session and the commit its changes start from
- `harness_options` (`user_id`, `harness_id`, `config_json`, `modes_json`) — what a harness last offered a user, for the new-session form

- `session_queue` (`id`, `session_id`, `position`, `text`, `images_json`) — user messages that the agent has not been given yet
- `session_images` (`id`, `session_id`, `mime_type`, `data`) — images of messages; events only carry their ids

**Messages.** An idle agent gets a message at once. While a turn runs (or the session is set up), messages wait in `session_queue`; the end of a turn sends the next one, under the workspace lock. After a turn that was stopped or failed the queue waits for the user. "Send now" cancels the turn and sends that message next. When nothing is left to send, the session is marked `unread` until its owner opens it.

**Git in sessions.** Starting a session returns at once; cloning, branching and starting the agent follow in the background and can be stopped and retried. All Git commands run inside the Sandbox as `dev`, so a repository's hooks and configuration never run on the host. `GH_TOKEN` reaches Git through a credential helper that is set in the process environment and scoped to `github.com`; it is not written to disk. `cotd` itself only calls the GitHub API (repositories, branches, pull requests). The diff covers everything since the base, including uncommitted and untracked files, and uses a scratch index so that looking at it does not change the repository.

**Agent updates.** The runner replaces `cot-agent` in a stopped Sandbox when its hash differs from the installed one, so older Sandboxes and Snapshots get new agent features on their next start.

### 4.2 Normalized Session Event Stream (`kind`)
Decoupling the UI from harness-specific formats keeps the UI simple and supports future harnesses cleanly:
- `user.message` — prompt text + image ids
- `agent.delta` — streaming assistant text (live only; not stored individually)
- `agent.message` — coalesced assistant text block (durable)
- `agent.thought` — reasoning/thinking block
- `agent.plan` — structured step/todo updates
- `tool.start` / `tool.output` / `tool.end` — shell command, file read/edit, MCP call, status
- `file.diff` — file edit with unified diff
- `permission.requested` / `permission.resolved` — tool approval flow with device/user attribution
- `session.mode_changed` / `session.model_changed` — mode and model switches
- `turn.started` / `turn.completed` / `turn.failed` — lifecycle markers (trigger notifications & idle timers)
- `system.notice` — sandbox boot logs, startup hook output, auth/connection warnings, harness errors, resume notices

### 4.3 API Transport (`cotd` ↔ Clients)
- **REST / JSON HTTP API** (OpenAPI with generated TypeScript types) for CRUD: environments, snapshots, sandboxes, sessions, git diffs, file trees, secrets, auth connections, users, audit log.
- **WebSocket** (`/api/v1/ws`) for:
  - Session event subscriptions (`subscribe { session_id, after_seq }`) — each subscription is checked by `authz.Can`
  - Live sandbox status and auth connection updates
  - Interactive PTY binary frames (`/api/v1/pty/:id/ws`)

Port preview / HTTP reverse proxying into Sandboxes is intentionally **not** part of v1 (see Requirements §7).

---

## 5. Customize & Automations

Both are built on the session machinery rather than beside it (status in Milestone 6):

1. **Skills and MCP servers at session start, not in the Snapshot:**
   - Each time a session's agent starts, `cotd` writes the global and personal skills into that agent's own skills directory (`Harness.SkillsDir`) and passes the MCP servers in ACP `session/new` / `session/load`. Nothing is baked into a Snapshot, so a change applies to the next start. Repository rules stay in each repository's `AGENTS.md` or `CLAUDE.md`.
2. **An Automation is a session started for its owner:**
   - A cron schedule, or a signed GitHub or Slack event at `/hooks/<hook_id>`, calls the same `StartSession` that the UI calls, as the Automation's owner and through the same `authz.Can` checks.
   - Every run is a normal session with its own Sandbox, so its owner sees it in their list and can take over the thread, approve a request, or stop it. Pushing, opening a PR and stopping the Sandbox after a run are not automated yet.

---

## 6. Tech Stack Summary & Learning Rationale

| Component | Choice | Why This Choice |
| --- | --- | --- |
| **Daemon + Agent + CLI** | **Go 1.25+** (required by the Incus Go SDK) | Single static binary deploys cleanly into *any* Linux distro inside Incus (zero Node/Python version conflicts in sandboxes). Native **Incus Go SDK** (`incus/v6/client`), embedded **`tsnet`**, rock-solid concurrency for multiplexing PTYs and ACP stdio streams. |
| **Sandbox Engine** | **Incus ≥ 6.0.7 LTS (Zabbly packages) + btrfs (ZFS optional)** | Nested-Docker system containers (works on Linux VPS *and* macOS Lima dev VMs with no nested KVM or ZFS kernel modules) *and* optional KVM VMs behind one API, with instant CoW snapshots/clones, isolated idmaps, and network ACLs. |
| **Database** | **SQLite (`modernc.org/sqlite` or `mattn/go-sqlite3`)** | Zero external infra; WAL mode handles concurrent event streaming + queries easily for single-host workloads; trivial backups. |
| **Secrets at rest** | **age / AES-256-GCM, master key via systemd credentials or TPM** | Keeps the key off the data disk so a copied DB or vault backup alone is useless. |
| **API Schema Sharing** | **OpenAPI 3.1 (e.g., Huma or oapi-codegen) → `openapi-typescript`** | Keeps Go backend and TypeScript frontend strictly typed without heavyweight runtime frameworks. |
| **Web / PWA UI** | **TypeScript + React 19 + Vite + Tailwind + Zustand/TanStack Query + xterm.js** | Fast iteration, great mobile PWA support, and clean separation so Tauri Desktop wraps the exact same bundle. |
| **Desktop Wrapper** | **Tauri v2** | Lightweight native wrapper around `apps/web` with native notifications, tray/shortcuts, and low memory overhead. |
| **Networking & Identity** | **Tailscale `tsnet` (embedded)** | Instant HTTPS + `WhoIs` identity for every caller across laptop and phone, tag-based runner identity, zero firewall/port-forwarding or relay ops in v1. |

---

## 7. Repository Layout

```text
cot/
├── cmd/
│   ├── cotd/           # Control plane daemon (with the embedded local runner)
│   ├── cot-runner/     # Remote runner: join once, then serve runner.Runner
│   ├── cot-agent/      # Static binary inside environments & sandboxes
│   └── cot/            # CLI client (Unix socket)
├── internal/
│   ├── auth/ tailnet/      # Caller identity: tsnet WhoIs, Unix uid, dev-user (dev builds only)
│   ├── authz/ audit/       # authz.Can policy + matrix tests, append-only audit log
│   ├── service/            # Use cases: sessions, environments, secrets, skills, MCP, automations, runners
│   ├── api/ client/        # HTTP API (and its client), hooks endpoint
│   ├── web/                # Guarded web handler with the embedded UI
│   ├── store/              # SQLite migrations & queries
│   ├── runner/             # Runner interface; pool (routing), remote (HTTP + tunnel), fake (tests)
│   ├── driver/incus/       # Incus driver: btrfs CoW, nested Docker, idmap isolation, ACLs
│   ├── egress/             # Per-sandbox egress proxy, allowlists, credential injection
│   ├── harness/            # Harness registry & Credential Adapters
│   ├── vault/ seal/        # Per-user credential vault, encryption of saved secrets
│   ├── credscan/           # Pre-snapshot credential scanner
│   ├── acp/ agentd/        # ACP JSON-RPC client; cot-agent's session runtime and outbox
│   ├── proto/              # cotd <-> cot-agent contract
│   ├── cron/               # Five-field cron schedules for automations
│   ├── github/ keycheck/   # GitHub API calls; checks of saved API keys
│   └── ident/              # Validation of client-supplied identifiers
├── apps/
│   ├── web/                # React + Vite + Tailwind PWA
│   └── desktop/            # Tauri v2 desktop app
├── e2e/                    # isolation.sh (CLI) and sessions.sh (browser) suites
├── docs/                   # requirements, architecture, deploy
└── scripts/
    ├── dev-vm/             # Lima VM for macOS development (Incus + btrfs)
    └── host-setup/         # Linux box bootstrap (Incus + btrfs + Tailscale)
```

---

## 8. Security & Threat Model

**Trust assumptions (v1):** a small team of trusted, allowlisted teammates on one tailnet; the host and its admins are trusted; *agents and the code they write are not*—they may be prompt-injected, especially in Autonomous/YOLO mode.

| Threat | v1 mitigation | Residual risk / later fix |
| --- | --- | --- |
| Agent reads its owner's tokens and exfiltrates them | Credentials limited to the owner and the harnesses they use; `env_token` preferred; egress allowlists; the credential injection proxy (§3.5) keeps injectable tokens out of the Sandbox | A Sandbox still holds directory logins (Codex, Antigravity), Cursor's key and the shared secrets it receives, and can use any token through its own hosts while it runs. |
| Sandbox reaches a teammate's Sandbox | NIC port isolation; owner-only `authz` for PTY/ACP | — |
| Sandbox reaches tailnet devices or the control plane | Tailnet ranges and host addresses dropped; `cotd` only on `tsnet` + Unix socket | — |
| Container escape reaches another user's files | `security.idmap.isolated` per Sandbox; vault owned by owner's uid range; KVM mode for stronger isolation | Kernel-level escape in container mode remains possible; use `--vm` for high-risk work. |
| API bug mounts the wrong vault | Runner derives vault path from `owner_user_id`; regression test | — |
| Credentials baked into a shared Snapshot | No credentials in Environments; pre-snapshot credential scan; audited overrides | Unknown credential formats can slip past the scan; patterns are extensible. |
| Malicious/compromised Environment edit backdoors everyone's Sandboxes | Maintainer-only editing, edit lock, audit log of snapshots | Maintainers are trusted; review Environment changes like code. |
| Spoofed identity | `tsnet` WhoIs only; tagged nodes rejected; dev-user only in dev builds on loopback | — |
| Spoofed identity on the public listener | Only a sign-in cookie counts there; Google's ID token comes straight from its token endpoint, with state, nonce and PKCE, and its verified email must be one an admin set; the desktop handoff needs a code the person confirms in their browser | Google account compromise |
| Stolen disk / backup | Secrets and vaults encrypted with a master key stored off the data disk | Live-host compromise exposes everything (host is trusted). |
| Departed teammate keeps access | Offboarding revokes, stops, wipes vault; audit trail | Users should also revoke tokens at each provider. |
| Remote runner (later) receives everyone's credentials | Per-runner user allowance; only allowed users' bundles synced | — |

---

## 9. Phased Implementation Roadmap

### Milestone 1 — Core Engine, Multi-User Isolation & Spikes (CLI-first MVP)
*Goal: Prove the "your local, replicated" loop for two users on one box, with isolation enforced from day one.*

> **Status:** the core engine is implemented. That covers the store, `authz.Can`, the audit log, Unix-socket identity, the Incus driver with preflight, isolation and limits, environments with locks, scanned snapshots, sandboxes, the per-user vault with `env_token` and `dir_mount_rw` adapters, offboarding, the CLI, `scripts/host-setup/` and the `e2e/isolation.sh` suite. Deferred (Requirements, "Current focus"):
>
> - the Auth Helper's own image and login egress limits (the sign-in itself works: see §3.1)
> - per-environment default limits
> - Op handles and `op_id` idempotency; Runner calls are synchronous for now
- `scripts/dev-vm/` Lima Linux VM with Incus + btrfs + nested Docker verified on macOS.
- `internal/runner.Runner` interface + runner-aware SQLite schema, backed by the **embedded local Incus driver**.
- Identity & authorization: `tsnet` WhoIs (+ Unix socket, + dev-user in dev builds), `users` table, `authz.Can` with matrix tests, audit log.
- Runner preflight (Incus ≥ 6.0.7, real idmapped-mount probe), `scripts/host-setup/`.
- Isolation: `security.idmap.isolated`, dedicated sandbox bridge with ACL + NIC port isolation, host nftables input guard, tailnet/host-deny ACLs, resource limits and per-user caps, storage headroom checks.
- Agent transport: loopback-only `cot-agent` reached through an Incus proxy-device Unix socket.
- Environment defaults: trust bundle, registry mirror, first-boot generalization unit.
- Environments: maintainers, edit lock, pause → credential scan → snapshot, clone generalization.
- Credentials: per-user vault, runner-derived paths, Credential Adapter registry, `cot auth login/status <harness>` via Auth Helper (CLI PTY), `auth_connections`.
- CLI: `cot environment create / shell / lock / stop / rm`, `cot snapshot create / ls / rm`, `cot sandbox clone / ls / shell / stop / rm`, `cot auth login / status`, `cot user add / rm`.
- **Spikes:** ✅ done in a proof of concept, since removed from the repository (it is in the Git history). Remaining: real OAuth refresh races with real accounts, KVM/vsock, Lima on Apple Silicon.
- Validation: two users' sandboxes running `docker compose up` on the same ports (`:3000`, `:5432`) concurrently, unable to reach each other, the tailnet, or each other's credentials.

### Milestone 2 — `cot-agent` + ACP Multi-Harness Runtime
*Goal: Drive Claude Code, Codex, and OpenCode inside cloned sandboxes over a unified event-sourced thread.*

> **Status:** first slice implemented and validated by `e2e/sessions.sh`:
>
> - the agent runs ACP harnesses as `dev`, with a durable JSONL outbox (seq/ack, compaction, recovery after an agent restart);
> - the agent HTTP API needs a per-sandbox token. The token is pushed root-only before first boot and kept out of instance config, which the guest can read via `/dev/incus`. Known limit: `dev` is effectively root through Docker, so the token only keeps other sandboxes and host processes out, not the sandbox's own user;
> - `cotd` runs one pump per session, with the event log in SQLite, `after` replay over SSE and coalesced deltas (ephemeral deltas, durable messages);
> - permission round-trip, mode switching, and restart-on-prompt with `session/load` where supported;
> - built-in `echo` harness;
> - the web UI over a loopback listener. Identity comes from the uid that owns the connecting socket (`/proc/net/tcp`); the listener checks Host, Origin and Sec-Fetch-Site and requires a custom header on writes.
>
> Agent calls use plain HTTP over the proxy-device socket rather than a multiplexed tunnel.
>
> **Session-first (2026-12-12):** a session owns its Sandbox (`sandboxes.managed`). `internal/service/workspaces.go` holds the lifecycle:
>
> - start: clone, then create the session, then send the first message; a failure removes the Sandbox;
> - pause: a one-minute timer stops Sandboxes whose sessions are idle past `--idle-timeout` and environments that nobody used for as long, and the running cap pauses the longest-inactive one;
> - terminal: `cotd` keeps one shell per session with its latest output, shared by all viewers, and hangs it up on a pause or restart;
> - resume: a message or a terminal starts the Sandbox again, and the harness reloads its conversation with `session/load`;
> - delete: the session goes with its Sandbox, guarded by a Git check that is also stored at pause (`sandboxes.work_json`).
>
> A lock per Sandbox serializes these. Saving a new token restarts that harness's idle agents.
>
> Saved credentials are checked where that costs nothing: GitHub tokens and OpenAI and Gemini keys when they are saved and on "Check again" (`internal/keycheck`), and every agent's credential by the result of its next turn. `status_cmd` is not run, since it would need a sandbox. `cot chat` is deferred (see Requirements, "Current focus").
- `cot-agent` static Linux binary + `Runner.OpenAgentTunnel` multiplexed RPC channel over the host Unix socket (containers) / vsock (VMs).
- ACP JSON-RPC 2.0 client + Harness Registry (start with **Claude Code** + **OpenCode** + **Codex**), wired to Credential Adapters.
- Durable agent outbox with seq/ack; event-sourced SQLite log with `after_seq` replay, delta coalescing, and permission approval round-trip.
- Layered secrets (shared → environment → personal) & per-user Git (credential helper + author env).
- Auth Connection re-verification before session start; `session/load` resume after Stop.
- Validate end-to-end via CLI (`cot chat`).

### Milestone 3 — Web / PWA Remote Control Plane (over Tailscale)
*Goal: Daily-drive Cot from your laptop browser and phone, together with teammates.*
- `apps/web` React + Vite PWA:
  - Environments & Snapshots view (embedded `xterm.js` setup terminal, edit lock indicator, one-click Snapshot with scan results).
  - Sandboxes & Unified ACP Thread UI (streaming markdown, collapsible tool calls, permission approval bar, model/harness picker).
  - Git diff viewer and Sandbox shell.
  - **Connections** page with browser-terminal Auth Helper (Connect/Reconnect).
  - Admin pages: users & roles, Environment maintainers, shared secrets, quotas, audit log, offboarding.
- Served over `tsnet` HTTPS with WhoIs identity.

> **Status:** built, phone included. The UI is an installable PWA (`manifest.webmanifest`, icons, `theme-color`). Its service worker (`sw.js`) caches nothing but an offline page, which says to check Tailscale; everything else comes from the network, so an installed app never runs stale code. Browsers register it only on HTTPS, which `tsnet` provides, and on localhost. Under the `md` breakpoint the sidebar becomes its own screen.

### Milestone 4 — Desktop App (Tauri v2) & Polish
*Goal: Native daily-driver feel.*

> **Status:** the desktop app with several servers, notifications (a finished turn, an approval, a credential that stopped working), keyboard shortcuts with a command palette, each agent's plan limits (Claude's 5-hour and weekly limits, Codex rate limits) taken from the agent's ACP `quota/status` reports and shown on Credentials and next to the composer, the running count in Settings and per-user caps on the Users page. Egress allowlists are built (§3.5). Still open: VM environments.
- Wrap `apps/web` in Tauri v2 with native notifications (turn completed / permission requested / connection expired), keyboard shortcuts, and multi-host support.
- Resource usage badges and quota UI, optional Incus KVM VM toggle, Environment egress profiles.

### Milestone 5 — Multi-Device Runner Pool (`cot-runner`)
*Goal: Add extra Linux boxes, GPU homelabs, or Mac minis behind the same control plane.*

> **Status (2026-12-14):** remote Linux runners are built, more simply than planned below. An admin invites a runner by name (`runner_joins` keeps the sha256 of a one-time token for an hour). Settings → Runners lists the invitations that are still valid, and an admin can cancel one (`runner.invite_cancel` in the audit log). `cot-runner join` sends the token; cotd answers with a secret and keeps it sealed in `runners.secret`. `cot-runner serve` runs the same Incus driver and serves `runner.Runner` over HTTP: `/v1/call/<Method>` with JSON arguments, `/v1/attach` and `/v1/agent` as upgraded raw streams, and `/v1/events` for egress denials (`internal/runner/remote`). By default the runner connects out to cotd at `/api/v1/runners/connect` with its ID and secret, checked before the WebSocket is accepted, and keeps that one connection open with yamux streams inside it (keep-alive every 20 s, reconnect with backoff). cotd opens a stream for each call and the runner serves the same API on it; the runner opens no streams, so it cannot call cotd. Removing a runner closes its tunnel. `join` refuses plain http outside the tailnet and this machine. A runner joined with `--listen` serves on its Tailscale address instead, and cotd dials it through its tsnet node. `internal/runner/pool` routes each call by the instance's runner (`sandboxes.runner_id`, `environments.origin_runner_id`). It carries a user's directory login files (`Harness.CarryFiles`) to the runner before a sandbox starts, and back after it stops if they changed. Token logins travel in the sandbox environment as before. An environment, its snapshots and its sessions stay on the runner where it was made. There is no scheduler, replication or label matching. Each runner has a user allowlist. cotd checks every runner each 30 s, and Reconcile leaves alone the rows of runners that are offline. Instances carry `user.cot.runner`, and each bridge has its own nftables table, so two runners can share one Incus. Not built: snapshot sync, Tart, and capacity-aware placement.
- Standalone `cot-runner` joining `cotd` with a join token, then connecting out (WebSocket + yamux) or serving on its tailnet address.
- Label-based scheduler (capability matching, per-runner user allowance, warm-replica preference, user-runner affinity, capacity reporting) + Runner Pool status UI.
- Lazy incremental `btrfs`/Incus snapshot sync between compatible Linux runners + `SyncUserAuth` for allowed users only.
- Optional second driver: **Tart** (`internal/driver/tart`) for native macOS Apple Silicon VMs on a Mac mini runner.

### Milestone 6 — Platform Extensions (Customize, Automations, Security Hardening)
*Goal: Cursor-like power features across your runner pool.*

> **Status:** skills are built: global ones that admins manage and each user's own, stored in `skills` and written as `<name>/SKILL.md`, with any files that an uploaded zip brought beside it (kept as a tar in the row), into the skills directory of the session's agent (`Harness.SkillsDir`) whenever it starts, with a `.cot-skills` list so that deleted ones go and the environment's own stay. Rules are dropped: each repository's `AGENTS.md` or `CLAUDE.md` covers them. MCP servers are built too: global and personal ones in `mcp_servers`, passed in ACP `session/new` and `session/load` (`proto.StartSessionReq.MCPServers`). Their env and header values name secrets as `${NAME}`, which `cot-agent` fills in from the session's in-memory environment, so no secret is stored with a server and a shared server uses each user's own token. MCP servers on the host, forwarded into sandboxes, are not built. Automations are built for cron schedules: `automations` holds each one's schedule, time zone and session spec, and cotd starts the due ones at the start of each minute through `StartSession` as their owner, claiming each run first so that it starts once (`automation_runs` records it). Runs late because cotd was not running are skipped; a run whose last session still works or waits for its owner is skipped too. GitHub and Slack triggers are built too: an event automation has a random `hook_id`, and GitHub or Slack posts to `/hooks/<hook_id>`, which needs no user. The request's signature, made with a secret sealed in `hook_secrets`, is the proof. `hook_deliveries` keeps delivery IDs so a retry starts nothing, and a hook starts at most 20 runs an hour. The event's text follows the task in the run's first message. cotd serves `/hooks/` alone to the internet through Tailscale Funnel on port 8443, or a proxy forwards it (`--hooks-url`). Agent hooks are dropped. Other automation triggers and the follow-through after a run are deferred. Egress allowlists are built (§3.5), and so are remote runners (Milestone 5) and credential injection for agent tokens (§3.5). So are network secrets, which bind any secret to hosts in the same way, and phone use (Milestone 3).
- **Customize:** Central Skills and Host/Sandbox MCP registry projected into every Sandbox.
- **Automations:** Cron, GitHub and Slack triggers → session as the owner → headless ACP run → human takeover (PR and cleanup after a run: not built).
- **Security Hardening:** Centralized **Credential Injection Proxy** (placeholder tokens, eliminating OAuth refresh races and keeping raw keys out of sandboxes).
- *(Optional)* Native Expo/React Native mobile app + self-hosted encrypted relay; revisit safe port preview on a separate origin.

---

## 10. Key Architectural Decisions (ADRs)

1. **Nested-Docker Incus Containers on `btrfs` as default (KVM VM optional):** Enables `docker compose` inside every sandbox, captures pre-pulled Docker images in CoW snapshots, boots fast, and runs identically on bare-metal/VPS Linux *and* inside a macOS Lima dev VM without needing nested `/dev/kvm` or ZFS kernel modules. KVM VMs remain a `--vm` flag on KVM-capable Linux hosts.
2. **Per-Harness Credential Adapters over Home-Directory Mounts:** Credentials are delivered by strategy (`env_token` preferred, `dir_mount_rw` at a neutral path via config-dir variables, or `copy_in_writeback`) chosen per harness from spike results. Avoids shadowing Environment dotfiles, sidesteps files outside config dirs, and minimizes OAuth refresh races.
3. **Runner-Derived Vault Paths & Isolated Idmaps:** The runner computes vault paths from `owner_user_id` and gives every Sandbox its own host uid range, so neither an API bug nor a container escape crosses user boundaries.
4. **Runner-to-Sandbox Transport without a Network Path:** The agent listens on sandbox loopback only. Containers expose it as a `0600` host Unix socket through an Incus proxy device; KVM VMs use vsock. Sandboxes have no route to any host address, no per-sandbox certificates are needed, and the protocol stays transport-agnostic. *(Replaces the earlier mTLS-over-`incusbr0` design after the PoC.)*
5. **`tsnet` WhoIs as the Only Identity Source:** One embedded listener gives HTTPS, per-request user identity, and tag-based runner identity; avoids trusting forwarded headers and keeps the control plane unreachable from Sandboxes.
6. **Centralized Authorization (`authz.Can`) with Owner-Only Sandboxes:** Environments/Snapshots are shared, Environment editing is limited to maintainers with an edit lock, and Sandboxes/PTYs/sessions are owner-only with no admin break-glass in v1, because entering a Sandbox means holding its owner's live credentials.
7. **Credential-Free Snapshots by Scan, Not Convention:** Every snapshot is preceded by a pause and a credential scan; overrides are explicit and audited.
8. **Durable Agent Outbox:** Events are persisted in the Sandbox until `cotd` acknowledges them, making "never lose output" hold across daemon, runner, and tunnel restarts.
9. **No Port Preview in v1:** Serving agent-written web apps from the control plane's origin would let them act as the viewing user. Previews are deferred until they can be served from a separate origin.
10. **One Sandbox per Session, Managed by `cotd`:** Users asked to work with sessions only. Binding each Sandbox to one session gives isolation by default and lets Cot pause, resume and delete it safely. The cost is that two agents cannot share one working copy.
11. **macOS Testing via Local Linux Dev VM:** macOS developers run the real Linux `cotd` + Incus + btrfs stack in a local Lima VM while running the CLI, Web UI, and Tauri Desktop natively. (A native macOS Tart runner driver slots in at Milestone 5 via the `Runner` interface.)
12. **Control Plane / Runner Pool Separation (Embedded by Default):** `cotd` never talks to Incus directly—all compute calls flow through `internal/runner.Runner`, and SQLite tracks `runners`, `snapshot_replicas`, and `sandboxes.runner_id` from Day 1. Single-box deployments run an embedded local runner; extra machines later join as remote `cot-runner` nodes outbound over Tailscale (avoiding brittle Incus Raft clustering and keeping live sandboxes affinity-bound to their runner).
