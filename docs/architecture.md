# Cot — Architecture Overview

Cot separates user-facing control, compute execution, and in-sandbox agent orchestration into three layers:

```text
Clients (Web UI / Desktop / CLI)
  → cotd (Control Plane: identity, authz, SQLite state, services, runner pool)
    → Runner (embedded local Incus driver, cloud hub, or remote cot-runner)
      → cot-agent (in-sandbox runtime)
        → Coding Agent Harness (ACP over stdio)
```

Clients communicate exclusively with `cotd`. Sandboxes have no network path to `cotd`, the host, the tailnet, or sibling sandboxes.

---

## 1. System Topology

```mermaid
flowchart TB
    subgraph Clients["Clients"]
        WEB["Web UI / PWA<br/>(React + Vite)"]
        DESK["Desktop App<br/>(Tauri v2)"]
        CLI["cot CLI<br/>(Unix socket)"]
    end

    HOOKS["GitHub / Slack<br/>Webhooks"]

    subgraph CP["cotd — Control Plane"]
        LISTEN["Listeners & Identity<br/>(Unix sock, loopback TCP,<br/>tsnet WhoIs, public Google OIDC)"]
        HOOK_EP["/hooks/ Endpoint<br/>(Funnel or reverse proxy)"]
        AUTHZ["authz.Can + Audit Log"]
        SVC["Services (internal/service)<br/>sessions, builds, runners,<br/>secrets, skills, MCP, automations"]
        DB[("SQLite (WAL)<br/>event logs, state, audit")]
        POOL["Runner Pool (internal/runner/pool)"]
    end

    subgraph LOCAL["Local Runner (embedded Incus driver)"]
        BUILD[("Environment Builds<br/>(cached CoW snapshots)")]
        SBX1["User A Sandbox<br/>cot-agent → ACP Harness"]
        SBX2["User B Sandbox<br/>cot-agent → ACP Harness"]
        PROXY["Per-Sandbox Egress Proxy<br/>(allowlist + token injection)"]
    end

    subgraph REMOTE["Remote Runner (cot-runner)"]
        RDRV["Incus Driver<br/>(serves runner.Runner)"]
        RSBX["Sandboxes + Egress Proxy"]
    end

    Clients <-->|"HTTP JSON + SSE + WS PTY"| LISTEN
    HOOKS -->|"signed POST"| HOOK_EP
    LISTEN --> AUTHZ --> SVC
    HOOK_EP -->|"signature check → owner"| SVC
    SVC <--> DB
    SVC --> POOL
    POOL -->|"in-process"| LOCAL
    POOL <-->|"outbound WS + yamux tunnel<br/>(or Tailscale HTTP)"| RDRV
    RDRV --- RSBX
    BUILD -.->|"CoW clone"| SBX1
    BUILD -.->|"CoW clone"| SBX2
    SBX1 -->|"host Unix sock proxy"| PROXY
    SBX2 -->|"host Unix sock proxy"| PROXY
    SBX1 x--x|"port isolation + idmap"| SBX2
```

---

## 2. Core Components

### 2.1 Control Plane (`cmd/cotd`)

`cotd` is a single Go binary that owns all state, authorization, scheduling, and client APIs.

- **Listeners & Caller Identity (`internal/auth`, `internal/tailnet`, `internal/webauth`, `internal/web`):**
  - **Unix socket (`/run/cot/cotd.sock`):** Serves the `cot` CLI; identifies callers via kernel `SO_PEERCRED` uid mapped to a Cot user.
  - **Loopback web listener (`127.0.0.1:7780`):** Serves the embedded React UI and API; identifies callers by the uid owning the connecting local TCP socket (`/proc/net/tcp`). Enforces `Host`, `Origin`, `Sec-Fetch-Site`, `X-Cot-Request`, and strict CSP headers.
  - **Tailscale (`internal/tailnet`):** Optional embedded `tsnet` node (`--tailscale-hostname`) serving HTTPS inside the tailnet and resolving caller identity strictly via `WhoIs`. Tagged nodes and connections from the host's own addresses are rejected on user APIs.
  - **Public listener (`internal/webauth`):** Optional listener behind a TLS reverse proxy (`--public-listen`, `--public-url`) for cloud deployments outside a tailnet. Authenticates callers exclusively via Google OpenID Connect (PKCE) mapped to an admin-configured email and stored in a `__Host-cot_session` cookie; the desktop app uses a browser-confirmed code handoff.
  - **Webhooks (`/hooks/`):** Exposed either via Tailscale Funnel (`--tailscale-funnel`, serving `/hooks/` alone) or a reverse proxy (`--hooks-url` / `--public-listen`). Requests carry no user identity; each hook verifies its GitHub/Slack HMAC signature before acting as the automation's owner.
- **Authorization & Audit (`internal/authz`, `internal/audit`):**
  - Every use case passes through a single policy function `authz.Can(user, action, resource)`.
  - Environments are readable by all active users and editable by their maintainers or admins. Sandboxes, sessions, terminals, and credentials are strictly owner-only (no admin override; non-owners receive `404`). Global secrets/skills/MCP, users, runners, and the audit log are admin-only.
  - Security-relevant events are written to the append-only `audit_events` table.
- **Service Layer (`internal/service`):**
  - Implements all domain workflows while keeping HTTP handlers in `internal/api` thin: session & workspace lifecycle (`workspaces.go`, `sessions.go`, `messages.go`), environment builds (`builds.go`, `environments.go`), runner management & placement (`runners.go`), secrets/skills/MCP (`secrets.go`, `skills.go`, `mcp.go`), automations & webhooks (`automations.go`, `hooks.go`), Git diff/PR helpers (`changes.go`, `repos.go`), file editing (`files.go`), shared session terminals (`terminals.go`), and agent login flows (`login.go`).
- **Persistence & Encryption (`internal/store`, `internal/seal`):**
  - Embedded SQLite (`modernc.org/sqlite`) in WAL mode with embedded SQL migrations (`internal/store/migrations/`).
  - Stores users, web sessions, runners & pending invites, environments & cached builds, sandboxes, sessions and the agents each has used (`session_agents`), append-only `session_events`, message queues & images, encrypted secrets, skills, MCP servers, automations & hook deliveries, and audit events.
  - Saved secrets (and vault files in cloud hub mode) are authenticated-encrypted with a host key stored outside the data directory (`/etc/cot/secrets.key`).
- **API & Realtime Transport (`internal/api`):**
  - REST/JSON endpoints under `/api/v1/` for CRUD and session actions.
  - **Server-Sent Events (`GET /api/v1/sessions/{id}/events`):** Replays stored `session_events` after `?after=N` (or `Last-Event-ID`) followed by live durable and ephemeral events (streaming deltas, status changes, change totals). It is gzip-compressed when the client accepts it. The web UI keeps the last ten sessions it showed in memory, so switching back to one asks only for newer events.
  - **WebSockets:** Used for interactive browser PTYs (session terminals and temporary agent sign-in terminals), carrying binary PTY I/O and JSON resize frames.

#### Previews

A session's web app is untrusted code that runs in the user's browser, so it must not share an origin with Cot. `internal/preview` gives each app a port of its own next to the web UI (`--preview-ports`, default `7801-7810`), on loopback and in the tailnet, with the same caller identity as the UI. The public listener has none.

- **Path of a request:** the panel's iframe → preview port → `cotd` (Host, Origin and `Sec-Fetch-Site` checks, then the lease's owner) → `DialAgent` → `GET /v1/dial?port=N` of `cot-agent`, which turns the connection into one to the sandbox's loopback. `cot-agent` refuses its own port and the egress proxy's.
- **Leases:** an app keeps its port while it is used. When all are taken, one that nobody has used for a minute goes to the next app; the browser is then told to clear what the last app stored there (`Clear-Site-Data`).
- **Cookies:** browsers share cookies between the ports of a host. The proxy stores each session's as `cot_<session hash>_<name>` and passes an app only its own, never Cot's.
- **`localhost` in the page:** the app sees requests to `localhost:<its port>`. A script that the proxy adds to HTML pages (`preview.js`) sends `fetch`, `XMLHttpRequest`, `WebSocket`, `EventSource` and `sendBeacon` calls to another `localhost` port through `/__cot/port/<port>/`, on the same origin, so CORS does not apply. It also renames cookies in `document.cookie`.
- **What does not work:** `localhost` addresses of another port in links, forms, images and web workers; dev servers that only speak HTTPS; and sign-ins that return to `localhost:<app port>` or refuse to be framed (use **Open in a browser tab** for the latter).
- **Cot's side:** the UI's content security policy allows frames from the preview ports only, the iframe may not navigate the page around it, and the API refuses requests from other ports of its host. Renaming keeps apps from disturbing each other; it does not hide one preview's script-readable cookies from another preview of the same user.

### 2.2 Runner Seam & Compute Layer (`internal/runner`, `cmd/cot-runner`, `internal/driver/incus`)

`cotd` never calls Incus directly. Every compute and vault operation flows through the `runner.Runner` interface (`internal/runner/runner.go`). Callers pass only user IDs and harness IDs—never host filesystem paths—so each runner derives vault locations itself and cannot be tricked into mounting another user's credentials.

- **Runner Pool (`internal/runner/pool`):** Wraps the embedded runner and all connected remote runners behind the same `runner.Runner` interface. Routes each call by looking up which runner owns the instance reference. For remote runners, exports a user's directory-based login files (`Harness.CarryFiles`, e.g., Codex/Antigravity) before a sandbox starts and imports changed files back when it stops.
- **Cloud Hub Runner (`internal/runner/hub`):** When `cotd` runs with `--no-local-runner`, the embedded runner does not require Incus and refuses sandbox operations; it acts solely as an encrypted credential vault (sealed via `internal/seal`) feeding remote runners.
- **Remote Runners (`cmd/cot-runner`, `internal/runner/remote`):**
  - A remote Linux host runs `cot-runner join --server <url> --token <one-time-token>` once to register and obtain a per-runner secret, then runs `cot-runner serve`.
  - By default, the runner dials **outbound** to `cotd` (`/api/v1/runners/connect`) and holds open a WebSocket carrying multiplexed **yamux** streams—requiring no open inbound ports on the runner. `cotd` opens streams to invoke runner methods; the runner cannot call `cotd` APIs. (Optionally, `--listen <tailnet-ip:port>` serves directly on the runner's Tailscale address.)
  - Admins can restrict each runner to a user allowlist. `cotd` health-checks remote runners periodically and reconciles live instances without disturbing rows belonging to temporarily offline runners.
- **Incus Driver (`internal/driver/incus`):**
  - Manages unprivileged Incus system containers on a **btrfs** (or **ZFS**) copy-on-write storage pool with nested Docker (`security.nesting=true`, syscall interception for `mknod`/`setxattr`).
  - Runs startup preflight checks (Incus version, real idmapped-mount probe, storage driver, firewall backend) and enforces storage pool free-space headroom (`--min-free`, default 15%) and per-sandbox CPU/memory/disk limits.
  - Every sandbox runs with `security.idmap.isolated=true` (unique host uid/gid range).
  - Pre-boot clone generalization clears `/etc/machine-id` and drops a first-boot marker so a oneshot unit regenerates SSH host keys and Docker engine IDs per clone.
  - Build snapshots are frozen/stopped, snapshotted, and scanned on the host against the immutable snapshot rootfs (`internal/credscan`) before any session can clone them.

### 2.3 In-Sandbox Agent (`cmd/cot-agent`, `internal/agentd`, `internal/acp`, `internal/proto`)

`cot-agent` is a static Go binary (`CGO_ENABLED=0`) installed into every build and updated automatically in stopped sandboxes whenever the host binary's hash changes.

- **Network-free transport:** Listens only on loopback (`127.0.0.1:7701`) inside the sandbox. The Incus driver attaches a host-bound proxy device publishing it as a `0600` Unix socket on the runner host. All endpoints except `/healthz` and `/v1/tool` require a per-sandbox bearer token written root-only to `/etc/cot/agent-token` before first boot (never stored in Incus instance config).
- **ACP Harness Runtime (`internal/agentd`, `internal/acp`):**
  - Spawns the requested coding agent CLI (defined in `internal/harness`) as the unprivileged `dev` user, speaking ACP JSON-RPC 2.0 over stdio.
  - Passes runtime environment variables, credentials, and MCP server definitions (expanding `${NAME}` placeholders from the in-memory environment) directly on session start.
  - Adds Cot's own MCP server, `cot-agent mcp`, when cotd sends the session's environment. It reaches `/v1/tool/environment` with a random token of that session, which only reads the environment and asks for a change as a `permission.requested` event. cotd applies the change stored with that event when the owner picks Apply, as the owner, so `authz.Can` decides and the audit log records it (`environment.agent_change`).
  - Translates ACP notifications into normalized `proto.Event` records (`user.message`, `agent.message`, `agent.thought`, `agent.plan`, `tool.start`/`tool.update`, `permission.requested`/`resolved`, `turn.*`, `session.*`, `agent.quota`, `system.notice`).
  - Includes a built-in `cot-agent acp-echo` harness for testing without external AI accounts, which cotd offers only with `--test-agent` (the end-to-end tests pass it).
- **Durable Outbox:** Assigns monotonically increasing sequence numbers to durable events and appends them to an on-disk JSONL outbox under `/var/lib/cot-agent/sessions`. Events are compacted only after `cotd` confirms persistence in SQLite; ephemeral deltas stream live with `seq: 0`.

### 2.4 Network Isolation, Egress Proxy & Credentials (`internal/egress`, `internal/harness`, `internal/vault`)

- **Bridge & Firewall Isolation:**
  - Sandboxes attach to a dedicated bridge (`twbxbr0`) with NIC port isolation (`security.port_isolation=true`), an Incus network ACL blocking all host IPs and Tailscale ranges (`100.64.0.0/10`, `fd7a:115c:a1e0::/48`), and a host `nftables` input guard dropping non-DHCP/DNS traffic from the bridge.
  - On a host that runs Docker, whose FORWARD policy is DROP, `cotd` keeps its own iptables chain `COT-FORWARD`, jumped to from the top of `DOCKER-USER`. It accepts replies, and new IPv4 connections from `twbxbr0` and the environment bridge (`incusbr0`) to public addresses. Private ranges (`10/8`, `172.16/12`, `192.168/16`, `100.64/10`, `169.254/16`, plus `--deny-cidrs`) fall through to Docker's drop, so sandboxes reach neither the LAN nor Docker's networks. The chain is refreshed with the ACL; hosts without Docker are unaffected.
  - Environment build containers use the normal bridge (`incusbr0`) during builds and never hold user credentials.
- **Per-Sandbox Egress Proxy (`internal/egress`):**
  - Every sandbox gets an Incus proxy device listening on `127.0.0.1:3128` inside the container, backed by a dedicated per-sandbox Unix socket on the runner host.
  - **Allowlist mode:** Sandboxes of allowlisted environments receive no network interface (`eth0: none`), forcing all outbound traffic through the proxy. The proxy permits only the environment's allowlist plus the active agents' and GitHub's required hosts, resolves DNS on the host, and refuses private/loopback/host/tailnet/link-local IPs. Blocked hosts emit `system.notice` events into the session.
  - **Placeholder token injection:** For `env_token` harnesses marked `Inject` (Claude, OpenCode, OpenAI, Gemini, GitHub) and user-defined network secrets, `cotd` passes deterministic HMAC placeholders into the sandbox and registers the real secrets in the runner's in-memory proxy map. On `CONNECT` to a matching host, the proxy terminates TLS using the runner's local CA (`/var/lib/cot/egress-ca`, installed into each sandbox's trust store + `NODE_EXTRA_CA_CERTS`), swaps placeholders in headers and query strings, and strips real tokens from response headers. Other hosts get an opaque TCP tunnel.
- **Credential Adapters (`internal/harness`, `internal/vault`):**
  - `env_token` (preferred): Long-lived tokens/API keys stored in the user's vault and injected in memory (or via the egress proxy).
  - `dir_mount_rw`: Vault directory mounted at `/opt/cot/auth/<harness>` with idmapped `shift=true` and wired via config-dir env vars (`CODEX_HOME`, `COT_ANTIGRAVITY_DIR`), falling back to `copy_in_writeback` if idmapped mounts are unavailable.

### 2.5 Clients (`apps/web`, `apps/desktop`, `cmd/cot`)

- **Web UI / PWA (`apps/web`):** Single-page React 19 + TypeScript + Vite + Tailwind CSS application embedded directly into the `cotd` binary (`internal/web`). Uses TanStack Query for state/caching, `xterm.js` for terminals, and CodeMirror 6 for file editing. Ships a minimal PWA manifest and offline-only service worker (no stale asset caching).
- **Desktop App (`apps/desktop`):** Tauri v2 shell for macOS that loads the selected server's Web UI. Treats remote server pages as untrusted web content—exposing only system notifications and window drag/zoom—while providing multi-server management, menu shortcuts, and Dock badge counts.
- **CLI (`cmd/cot`):** Go CLI calling `cotd` over `/run/cot/cotd.sock` for administration, scripting, and local shell access.

---

## 3. Key Data Flows

### Environment Build & Session Startup

1. `StartSession` checks `authz.Can`, verifies the user has connected the chosen harness, frees a running slot if the user is at their cap (pausing the longest-inactive session), and picks an online allowed runner (`placeSandbox`: preferring one with a ready build containing the agent, then a ready build, then the fewest running sandboxes).
2. `StartSession` records the session and sandbox rows immediately and returns; background setup streams progress events to the client:
   - Acquires a per-`(runner, environment)` lock (`withBuild`).
   - Computes `buildKey = sha256(buildFormat + setupScript)`. If no ready build exists on that runner, creates a build container from `--base-image` (`debian/13`), runs the setup script (no secrets), stops, snapshots, and runs the host-side credential scan. Old builds for that environment on the runner are deleted.
   - If the requested agent is missing from the build or older than 7 days, starts the build container, runs `harness.InstallScript`, stops, snapshots, and scans again.
   - CoW-clones the snapshot, generalizes the clone, writes the root-only agent token, applies resource limits and egress policy, starts the sandbox, and registers proxy secrets in memory.
   - Clones requested repositories inside the sandbox as `dev` onto `cot/...` branches, syncs the user's global + personal skills into the agent's skills directory, runs the environment's startup script (with session secrets), and starts the ACP session in `cot-agent`.
3. Any queued initial prompt is delivered once the agent is ready.

### Session Streaming & Persistence

1. `cot-agent` writes each normalized durable event to its local outbox with a monotonic `seq` and streams events over the sandbox Unix socket.
2. `cotd` runs one event pump per active session that appends durable events to `session_events` in SQLite, acknowledges `seq` back to `cot-agent`, and fans events out to subscribed SSE clients.
3. Clients reconnect with `?after=<last_id>` (or `Last-Event-ID`) to receive gap-free catch-up followed by live streaming.
4. On idle timeout (`--idle-timeout`), `cotd` records uncommitted/unpushed Git state, stops the sandbox, and releases compute resources. On the next message or terminal attach, `cotd` restarts the sandbox, re-runs the startup script, and resumes the ACP conversation via `session/load`.

---

## 4. Security Boundaries

| Boundary | Enforcement |
| --- | --- |
| **Client → `cotd`** | Unix socket (`SO_PEERCRED`), loopback TCP uid, `tsnet` `WhoIs` (no tagged nodes, no host-originated tailnet calls), or Google OIDC cookie on `--public-listen`. Previews are checked in the same way, for the owner alone. Web guards enforce `Host`, `Origin`, `Sec-Fetch-Site`, `X-Cot-Request`, and CSP. |
| **User → User** | `authz.Can` enforces strict owner-only access to sandboxes, sessions, terminals, and credentials (`404` for others, including admins). |
| **Sandbox → Sandbox / Host / Tailnet** | Dedicated bridge (`twbxbr0`), NIC port isolation, Incus network ACL + host `nftables` guard, isolated Linux idmaps (`security.idmap.isolated`), and runner-derived vault paths. |
| **Sandbox → Internet & Credentials** | Optional host allowlist (`eth0: none` + per-sandbox proxy); injectable tokens and network secrets replaced by placeholders in sandbox and swapped by the host egress proxy only on allowed hosts. |
| **Environment Builds** | Setup scripts receive no secrets; immutable snapshots are credential-scanned on the host before any session can clone them (no override). |
| **Webhooks (`/hooks/`)** | Only `/hooks/` is exposed publicly; GitHub/Slack signatures verified before processing; delivery deduplication and hourly rate limits; runs execute strictly as the automation owner. |
| **Secrets at Rest** | Secrets, hook secrets, runner secrets, and cloud-hub vault files encrypted with `/etc/cot/secrets.key` stored outside `/var/lib/cot`. |

---

## 5. Tech Stack

| Layer | Technology |
| --- | --- |
| Control plane, CLI, runner, agent | Go (`CGO_ENABLED=0` static binaries) |
| Persistence | SQLite via `modernc.org/sqlite` (WAL mode) |
| Sandboxes & CoW storage | Incus (`github.com/lxc/incus/v6/client`) + btrfs (ZFS optional), nested Docker |
| Tailscale networking | Embedded `tsnet` (`tailscale.com`) |
| Remote runner transport | WebSocket (`github.com/coder/websocket`) + `github.com/hashicorp/yamux` |
| Agent protocol | Agent Client Protocol (ACP, JSON-RPC 2.0 over stdio) |
| Web UI / PWA | TypeScript, React 19, Vite, Tailwind CSS v4, TanStack Query, xterm.js, CodeMirror 6 |
| Desktop app | Tauri v2 (macOS) |
| Local macOS dev environment | Lima Linux VM hosting Incus + btrfs |
