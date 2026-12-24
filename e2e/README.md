# End-to-end tests

These suites run the real `cotd`, Incus sandboxes and, for sessions, a real
browser. They need root and change the host: they stop a running `cotd` and
create the host users `alice` (2001) and `bob` (2002). Run them in the dev VM
or on a test box, never on someone's machine.

| Suite | Checks | Run |
| --- | --- | --- |
| `isolation.sh` | Environments, the credential scan, two users' sandboxes running `docker compose` on the same ports without reaching each other, the host or the tailnet, an egress allowlist, credentials and offboarding, through the CLI | `sudo make e2e-isolation` |
| `sessions.sh` | Sessions through the web UI as `alice`, with the built-in echo agent and a fake GitHub: approvals, the queue, the terminal, repositories and pull requests, files, previews of web apps, pause and resume, secrets and startup scripts, the web guards, and that `bob` and the admin cannot see `alice`'s sessions | `sudo make e2e-sessions` |

`sudo make e2e` runs both.

## Layout

```
e2e/
  isolation.sh, sessions.sh   one suite each: setup, then checks in sections
  lib/common.sh               results, setup, cotd start and stop, cleanup
  lib/fake-github.py          the GitHub API calls that Cot makes
  browser/run.mjs             runs one browser flow: node run.mjs <flow> <url> <artifacts>
  browser/flows/*.mjs         the flows that sessions.sh calls, one per file
  browser/lib.mjs             helpers that several flows use
```

A suite is a list of checks. Each one prints `PASS` or `FAIL`, and the suite
goes on after a failure and ends with a summary; its exit code says whether
everything passed. A failure in the setup ends the suite at once. On every
exit, the suite stops `cotd` and deletes its sandboxes and environment.

## Prerequisites

- A host prepared with `scripts/host-setup/host-setup.sh`. In the dev VM, copy
  the checkout to a writable directory first: the VM mounts it read-only.
- Go, to build: `make build` (and `make web` for the sessions suite).
- For `sessions.sh`: Node 22 or later, and Playwright 1.66 with Chromium that
  the user `alice` can read. Install it here with
  `cd e2e/browser && npm ci && npx playwright install --with-deps chromium`,
  or point `NODE_PATH` and `PLAYWRIGHT_BROWSERS_PATH` at a shared install.

Run `scripts/dev-vm/dev-vm.sh sync` afterwards to restore the normal daemon.

## Settings

| Variable | Default | Meaning |
| --- | --- | --- |
| `ARTIFACTS` | `/tmp/cot-e2e/<suite>` | `cotd.log`, screenshots, and a screenshot and Playwright trace of a failed flow (`npx playwright show-trace trace-<flow>.zip`) |
| `DATA` | `/var/lib/cot-e2e-<suite>` | The suite's own Cot state, deleted at the start |
| `ENV_NAME` | `e2e`, `e2eui` | The environment the suite creates |
| `KEEP` | unset | Set it to keep the environment and sandboxes after the run |
| `TRUST_BUNDLE` | unset | A CA bundle, behind a TLS-intercepting proxy |

## Writing checks

- Name a check by the behaviour it proves: `bob cannot read alice's session`.
- Check denials as well as success: other users get 404, not 403.
- Use `check`, `refuse`, `refuse_with` and `http_is` from `lib/common.sh`, and
  register cleanup with `at_exit`.
- Browser flows find controls by their role and visible text, as a person
  would. Update them when labels change. Add a `data-testid` only where no
  text identifies an element.
- A new flow is a file in `browser/flows` that exports
  `async function ({ page, url, shot, step, ... })`; call it with
  `browse <flow>` in `sessions.sh`.

## Behind an HTTP proxy

The environments need the internet for Debian packages and Docker images. On a
host whose only way out is an HTTP proxy (some cloud VMs), forward a port on
the environment bridge to it and set `E2E_PROXY`:

```bash
socat TCP-LISTEN:3128,bind=10.77.0.1,fork,reuseaddr TCP:127.0.0.1:<proxy-port> &
sudo E2E_PROXY=http://10.77.0.1:3128 make e2e
```

The environment then uses the proxy for apt (switched to HTTPS) and Docker.
Sandboxes cannot reach the host, so they never use it.
