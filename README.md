# Twinbox

> **Your local dev environment, replicated.**

Twinbox is a self-hosted sandbox wrapper and remote control plane for AI coding agents that deploys to your own Linux dev box.

Instead of fighting cloud-environment drift or juggling local Git worktrees, port collisions, and shared databases, Twinbox lets you:

1. **Configure a Template box interactively** over a normal terminal—install any toolchains, local databases/services, and coding agent CLIs (Claude Code, Codex, OpenCode, Cursor CLI, etc.). No credentials go into the Template: each user's subscriptions and API keys are delivered per Sandbox.
2. **Snapshot it** into an immutable golden image using copy-on-write storage (Incus + btrfs, ZFS optional), after an automatic credential scan.
3. **Clone an exact, isolated sandbox** for every coding session in under 3 seconds—each with its own filesystem, ports, services, Git state, and network isolation from sibling sandboxes and the tailnet.
4. **Drive sessions remotely** through a unified multi-harness thread UI (built on the Agent Client Protocol, **ACP**) from a Web/PWA or Desktop app over Tailscale—with native mobile, **Customize** (rules/skills/hooks/MCP), and **Automations** designed in from day one.
5. **Share one dev box with teammates on the same tailnet:** Templates, snapshots, and shared project config live once on the box, while each teammate connects their own AI subscriptions and Git identity—delivered only into their own sandboxes through per-harness credential adapters, with centralized authorization and an audit log.
6. **Scale out to a multi-device Runner Pool:** The control plane (`twinboxd`) is cleanly abstracted from compute (`twinbox-runner`) behind a pluggable `Runner` interface—shipping as a single embedded binary on day one, while letting you join extra Linux boxes, GPU homelabs, or Mac minis later.

## Documentation

- **[Requirements (`docs/requirements.md`)](docs/requirements.md)** — Vision, user journeys, v1 functional & non-functional requirements, and v2+ roadmap (Runner Pool, Customize & Automations).
- **[Architecture & Tech Stack (`docs/architecture.md`)](docs/architecture.md)** — Control-plane / runner-pool / sandbox-agent topology, Incus CoW lifecycle, credential adapters & authorization, sandbox network isolation, ACP event-sourced session engine, threat model, stack rationale, and phased build plan.

## Planned Stack

| Layer | Technology |
| --- | --- |
| Control plane & CLI (`twinboxd`, `twinbox`) | Go (single static binary, ships with embedded local runner by default) |
| Compute node (`twinbox-runner`) | Go (pluggable drivers: Incus Linux in v1; Tart macOS / GPU / cloud burst later) |
| In-sandbox runtime (`twinbox-agent`) | Go (static Linux binary: ACP bridge, PTY, Git/diff, port watch) |
| Sandbox isolation & snapshots | Linux **Incus** (nested-Docker system containers by default, optional KVM VMs) + **btrfs** CoW |
| Local macOS dev & testing | **Lima** Linux dev VM hosting Incus + btrfs (clients run natively on macOS) |
| Persistence | SQLite (WAL mode) — event-sourced session logs & metadata |
| Agent protocol | **ACP** (Agent Client Protocol, JSON-RPC 2.0) + raw PTY fallback |
| Web / PWA client | TypeScript, React, Vite |
| Desktop client | **Tauri v2** wrapping the Web UI |
| Remote networking & identity | **Tailscale `tsnet`** (embedded, `WhoIs` identity) |

## Status

**Phase 0 — Design & Architecture.** Drafting requirements and system design before scaffolding Milestone 1 (Incus template/snapshot/clone CLI with multi-user isolation).
