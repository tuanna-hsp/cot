# Plan: scripted environments, built and cached on each runner

Temporary: delete this file once the work is done and the architecture doc
describes it.

## Model

- An environment is a name, a **setup script**, a **startup script** and a
  **network allowlist**. No image choice, no agent list, no VM option, no
  snapshots, no edit lock, no environment terminal.
- Every build starts from `debian/13` plus what Cot needs (the existing
  `CreateEnvironment` bootstrap: git, the `dev` user, cot-agent, units).
- Build key = sha256(setup script, build format version). Only a change to the
  setup script makes a new build.
- A session start on a runner:
  1. no ready build for the key there: build it (launch the base image, run
     the setup script, stop, snapshot, credential scan);
  2. the build lacks the session's agent, or installed it more than 7 days
     ago: start the build instance, install the agent, stop, snapshot again;
  3. clone the newest snapshot of the build;
  4. clone the repositories;
  5. install skills;
  6. run the startup script (after the repositories, so it can use them);
  7. start the agent.
- A failed build is not cached; the next session tries again.
- A default environment (`default`, empty scripts) always exists.
- No secrets or user credentials reach a build. The startup script still gets
  the session's secrets, as today.

## Phase 1: one runner (done 2026-12-15)

- Migration `0021`: rebuild `environments` (id, name, setup_script,
  setup_timeout, startup_script, startup_timeout, egress_mode, egress_allow,
  created_by, created_at, updated_by, updated_at; maintainers stay),
  new `environment_builds` (id, environment_id, runner_id, key, agents_json,
  status building|ready|failed, driver_ref, snapshot, error, created_at,
  last_used_at), `sandboxes.build_id` instead of `snapshot_id`; drop
  `snapshots`, `environment_locks`. Existing data is not kept.
- Runner: no new methods. One build instance per (environment, runner, key);
  each agent install adds a snapshot to it and drops the older one. Builds
  carry `user.cot.build=<key>`; reconcile marks missing ones gone.
- Service `builds.go`: `ensureBuild` (one at a time per runner and
  environment; waiting sessions share it), cleanup of older builds when a new
  one is ready and on environment delete.
- Sessions: the sandbox row is made in `StartSession`; build and clone happen
  in `begin`, with "Setting up *env*…" notices and the end of the log on
  failure.
- Agent sign-in sandboxes use the default environment's build.
- Automations only check that the environment exists.
- API/CLI/UI: environment pages in Settings (setup script, startup script,
  allowlist, maintainers); New session picks only an environment; the session
  header links to the environment's page before the repository names.
  Removed: image/VM/agent pickers, snapshots, lock, terminal.
- authz: `EnvironmentEdit` for scripts and allowlist (maintainers, admins).
- Audit: `environment.update`, `environment.build`, `environment.build_failed`.

## Phase 2: changing the environment from a session

- `cot-agent` adds a built-in MCP server `cot` to every session:
  `environment_get`, `environment_set_setup_script`,
  `environment_set_startup_script`, `environment_set_allowlist`.
- The set tools are proposals: a card with the diff and Apply / Decline,
  answered like a permission request. Only maintainers and admins can apply;
  others see "Ask a maintainer of *env*" and the agent gets a decline. The
  startup script card warns that it runs in everyone's sessions with their
  secrets.
- On apply: an allowlist change reaches running sandboxes of the environment
  at once (`SetEgress`); a setup script change makes the next session build;
  a startup script change applies on each session's next boot.
- A refused-host notice gets an **Allow *host*** button.

## Phase 3: several runners

Placement and deleting builds with their runner were done in phase 1. Left:
the e2e with a second runner on the same Incus.


- Placement: any online runner the user is allowed on; prefer one whose build
  has the agent, then one with a ready build, then the fewest running
  sandboxes.
- Builds are deleted with their runner.

## Tests

- Service (fake runner): key, reuse, shared concurrent build, agent added once,
  agent refreshed after 7 days, failed build retried, cleanup, placement,
  dirty build, proposals (apply, decline, non-maintainer), allowlist reaching a
  running sandbox, startup script after pause and resume.
- cot-agent: the `cot` MCP tools.
- e2e: script output in the session, no rebuild for a second session, rebuild
  after a script change, agent installed on first use only, header link,
  allowlist proposal applied (bob cannot), Allow host, a build on a second
  runner sharing the same Incus.
