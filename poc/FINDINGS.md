# Twinbox PoC — Findings & Design Suggestions

**Verdict:** the core Milestone 1 bets hold. On a real Incus host, two users'
sandboxes cloned from one credential-scanned snapshot ran the same Docker
Compose stack on the same ports at the same time. Each saw only its own
credentials, and neither could reach the other, the host, or the (simulated)
tailnet. All 35 checks pass (see [`RESULTS.md`](RESULTS.md)).

Getting there exposed **six design details that were wrong or under-specified**
(§2), and a few new suggestions (§3). The docs in `docs/` have been updated to
match.

## Test environment

| | |
| --- | --- |
| Host | Ubuntu 24.04 VM, kernel 6.18, 4 vCPU, 15 GB RAM, no `/dev/kvm`, PID 1 not systemd |
| Incus | 6.0.7 LTS (Zabbly packages); Ubuntu's own 6.0.0 tested first (see §2.1) |
| Storage | btrfs loop pool, 30 GiB |
| Template | Debian 12 (~3 GB): Docker 29 + compose, Postgres 16 + Python web pre-pulled, `gh`, `codex`, `claude` |
| Clone config | `security.idmap.isolated=true`, `limits.cpu=2`, `limits.memory=2GiB`, root `size=10GiB`, port-isolated NIC on an ACL'd sandbox bridge |

Numbers are from this one host. Faster hardware will be faster; treat them as
an order of magnitude.

---

## 1. Confirmed assumptions

| Assumption | Result |
| --- | --- |
| Nested Docker + Compose in unprivileged containers on btrfs | ✅ Docker 29 uses the containerd **overlayfs** snapshotter inside the sandbox, not the btrfs driver, so the "nested btrfs subvolumes in snapshots" worry does not apply. Pre-pulled images are in the snapshot. A clone adds ~8 MiB exclusive data. |
| Same ports in parallel sandboxes | ✅ `:3000` and `:5432` in alice's and bob's sandboxes at once; compose up ≈ 1.2–2.3 s |
| Snapshot of a *running* Template with live Postgres | ✅ freeze ≈ 7 ms, snapshot ≈ 75 ms, unfreeze ≈ 7 ms. Postgres in clones recovered cleanly with the seeded row intact. A pause is enough; stopping the Template isn't needed. |
| Clone → agent reachable < 3 s | ✅ for one clone at a time: across runs p50 = 2.4–2.6 s with outliers up to 3.3 s (n=10 per run). `start` (container + systemd boot) dominates; copy ≈ 0.1 s, generalization ≈ 0.06 s, agent answers almost immediately after start. ⚠️ Not under bursts; see §3.2. |
| Clone generalization | ✅ Empty `/etc/machine-id` plus a first-boot marker pushed *before* first start (the Incus file API works on stopped instances). A oneshot unit regenerates SSH host keys and the Docker engine ID before those services start. All three differ per clone. |
| `security.idmap.isolated` | ✅ Distinct host uid ranges per sandbox. A process with alice's host uid (simulated escape) cannot read any vault. |
| Runner-derived vault paths | ✅ Unit tests reject traversal and absolute paths. Alice's sandbox sees only `codex` and `gh` from her own vault; bob's likewise. |
| `dir_mount_rw` with `shift=true` | ✅ In-sandbox uid 1000 writes land on the host as uid 1000. A second sandbox of the same user sees the refreshed file at once. |
| `copy_in_writeback` fallback | ✅ Files pushed in through the Incus file API (uid translated) and pulled back on demand. The next clone sees the written-back credential. |
| Config-dir variables | ✅ `CODEX_HOME`, `GH_CONFIG_DIR`, `CLAUDE_CONFIG_DIR` are all honoured. With `CLAUDE_CONFIG_DIR`, `.claude.json` is written **inside** the config dir, so the docs' concern about a file outside the directory goes away. |
| `env_token` | ✅ `CLAUDE_CODE_OAUTH_TOKEN` gives `loggedIn: true, authMethod: oauth_token`; `GH_TOKEN` is honoured by `gh`. |
| Network isolation | ✅ alice → bob `:3000` blocked (host → bob works, so it's policy). alice → bridge gateways, host LAN IP and simulated Tailscale IP all blocked. DNS (served by the bridge's dnsmasq) and internet still work. |
| Limits | ✅ `memory.max` = 2 GiB in the sandbox cgroup. `fallocate 11G` fails with *Disk quota exceeded* (btrfs qgroup). A clone is refused when the pool is under the headroom threshold. |
| Offboarding | ✅ Sandboxes deleted, vault removed. |

---

## 2. Corrections to the design

### 2.1 Incus version: require upstream LTS ≥ 6.0.7, not the distro's 6.0.0
Ubuntu 24.04's `incus 6.0.0` reports `idmapped_mounts: true`, but its own
idmap probe fails on this kernel. Three things follow:
- `shift=true` vault mounts are refused ("idmapping abilities are required but aren't supported on system").
- Every isolated clone falls back to a **full chown remap of the rootfs**: start went from ~0.2 s to ~2.9–3.4 s for a 3 GB Template.
- 6.0.0 rejects `security.acls` on instance NICs.

Incus 6.0.7 LTS from the Zabbly repository fixes all three on the same kernel.

**Suggestion:** pin Incus ≥ 6.0.7 LTS (Zabbly) in `scripts/host-setup` and
`scripts/dev-vm`. Add a runner **preflight** that tries a real idmapped
mount instead of trusting `kernel_features`, and refuses to run isolated
sandboxes (or switches to `copy_in_writeback` *with a visible warning*)
when the probe fails.

### 2.2 Templates must be stored unshifted
A Template created while idmapped mounts were unavailable keeps a shifted
rootfs on disk (`/etc/passwd` owned by host uid 1000000). Every isolated clone
of it then pays the full remap, even on a capable daemon. After recreating the
Template under 6.0.7, the rootfs was stored unshifted (uid 0) and clones
dropped to the numbers in §1.

**Suggestion:** at snapshot time, check that the Template rootfs is unshifted
(owner of `rootfs/etc/passwd` is 0). If not, warn and offer to rebuild.

### 2.3 Credentials can't be mounted under `/run`
The design mounted credentials at `/run/twinbox/auth/<harness>`. In system
containers, systemd mounts a fresh tmpfs on `/run` during boot, which hides
the Incus disk device: the directory is simply empty.

**Fix (applied in docs):** mount at `/opt/twinbox/auth/<harness>`, never
under `/run` or `/tmp`.

### 2.4 The credential scan can't `Exec` into a paused Template
Incus refuses exec into a frozen instance ("Instance is frozen"), so
"pause → scan via Exec → snapshot" can't work. Scanning before the pause
leaves a race.

**Fix (applied in docs):** freeze → snapshot → unfreeze, then scan the
**immutable snapshot rootfs on the runner host**
(`…/containers-snapshots/<template>/<snapshot>/rootfs`). Delete the snapshot
if anything is found, and only then record it as published. This removes the
race and costs ~nothing.

### 2.5 Vault ownership
The architecture said vaults are "owned by the owning user's mapped range".
With `shift=true` idmapped mounts it's the opposite: vault files are owned by
the **unshifted** in-sandbox uid (1000) on the host, whatever each sandbox's
isolated range is. Isolation comes from three things:
- a `0700 root` parent directory, which a process with an escaped, shifted uid can't traverse (verified);
- the runner mounting only `<owner>/<harness>`;
- per-sandbox idmaps.

**Fix (applied in docs).**

### 2.6 Agent transport: Unix socket via an Incus proxy device, not mTLS over the bridge
The PoC publishes the agent's **loopback-only** port as a host Unix socket
with an Incus `proxy` device (`bind=host`, `mode=0600`). Benefits:
- The sandbox needs **no** route to the host at all, so the ACL denies every host address with no exception. That's simpler and stricter than "deny host except the agent endpoint".
- No per-sandbox certificates for the runner ↔ agent hop: filesystem permissions authenticate the runner, and only the runner can open the socket.
- No dependency on sandbox IP or DHCP.

For KVM VMs (not testable here, since there was no `/dev/kvm`), use vsock as
Incus does for its own agent. Keep the agent protocol transport-agnostic.

**Fix (applied in docs: ADR 4, §3.3, §3.5).**

---

## 3. New suggestions

### 3.1 Dedicated sandbox bridge + host-level input guard
Sandboxes get their own bridge (`twbxbr0`) carrying the ACL. Templates stay
on `incusbr0`, so maintainers keep normal access while editing.

The ACL lists host addresses explicitly, so it goes stale when the host
gains an address (DHCP renewals, `tailscale up`). Two complementary fixes:
- Refresh the ACL from netlink address events.
- Add a static host nftables rule, `iifname "twbxbr0" ip daddr != <bridge-subnet> … drop` on the input hook, while still allowing DHCP/DNS to the bridge. This blocks host-bound traffic whatever the address list says.

### 3.2 Warm sandbox pool for bursts
A single clone is ~2.4–2.6 s p50 (outliers to 3.3 s), but **8 concurrent clones took 3.45 s** to all
reach their agents on 4 vCPUs. Teams will start sessions in bursts. Mechanism:
- Keep N pre-started, **ownerless** sandboxes per hot snapshot.
- On claim, hot-add the owner's credential devices, set `user.twinbox.owner`, and push secrets.

Hot-adding a shifted vault mount to a running isolated container took
**0.12 s** and worked immediately, writes included. Unclaimed sandboxes never
held credentials, so they're safe to destroy. Hot-remove also works (0.1 s),
which allows **instant credential revocation** on offboarding without
stopping anything.

### 3.3 Registry rate limits
The Template build hit **Docker Hub HTTP 429** (anonymous pull limit). Every
sandbox on the box shares one public IP. Snapshots with pre-pulled images
avoid most pulls, but agents pulling new images will hit the limit quickly.

The PoC uses `registry-mirrors` (mirror.gcr.io) in the Template. A
host-local pull-through cache would be better, but sandboxes can't reach the
host by design. Either run the cache as its own instance with an explicit
ACL allow rule, or document an external mirror.

### 3.4 Credential adapter defaults (from the CLI checks)

| Harness | Recommended default | Why |
| --- | --- | --- |
| Claude Code | `env_token` (`CLAUDE_CODE_OAUTH_TOKEN` from `claude setup-token`) | Verified to log in, with no shared refresh state. Keep `dir_mount_rw` + `CLAUDE_CONFIG_DIR` for interactive OAuth logins. |
| GitHub (`gh`, git) | `env_token` (`GH_TOKEN`) | Verified. No refresh. |
| Codex | `env_token` (`OPENAI_API_KEY`) for API-key users; `dir_mount_rw` + `CODEX_HOME` for ChatGPT logins | Codex writes helper binaries and session data into `CODEX_HOME` and refuses temp paths. A mounted vault therefore collects non-secret state and transcripts, so consider per-sandbox `CODEX_HOME` with only `auth.json` copied in and written back. |

**Still unverified:** real OAuth login flows and refresh-token rotation under
concurrent sandboxes (needs real accounts).

### 3.5 TLS-intercepting proxies
In environments that re-terminate TLS (corporate proxies, and this test
host), Templates need the proxy CA. Add an admin-managed "trust bundle" that
the runner pushes into Templates and clones.

### 3.6 Toolchain
The Incus Go SDK (v6.23) needs **Go 1.25**. Bump the stack from "Go 1.24+".

---

## Not covered / next spikes

| Area | Why not here | Suggested next step |
| --- | --- | --- |
| `tsnet` WhoIs identity, `authz` | No Tailscale on the test host | Small `tsnet` server + two tailnet users |
| ACP harnesses + durable outbox | Milestone 2 scope | Drive `claude-agent-acp` / `codex-acp` through the agent socket |
| KVM VM mode, vsock agent transport | No `/dev/kvm` | Repeat on a KVM-capable host |
| Lima on Apple Silicon | Linux-only test host | Run `scripts/host-setup.sh` inside a Lima Ubuntu VM |
| Real OAuth refresh races | Fake tokens only | Two sandboxes of one user, forced token refresh |
| Auth Helper login flow | Needs real accounts | Device-code login in an egress-restricted helper |
