# Shared by the e2e suites; source it after setting SUITE. It runs from the
# repository root, checks what the suites need, and cleans up on every exit,
# also when a step fails.
#
# Each suite gets a fresh state directory and its own artifacts directory
# (cotd's log, screenshots, traces): $ARTIFACTS, by default /tmp/cot-e2e/$SUITE.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."

: "${SUITE:?set SUITE before sourcing common.sh}"
DATA=${DATA:-/var/lib/cot-e2e-$SUITE} # not the real /var/lib/cot
ARTIFACTS=${ARTIFACTS:-/tmp/cot-e2e/$SUITE}
LOG=$ARTIFACTS/cotd.log
SOCK=/run/cot/cotd.sock
WEB=127.0.0.1:7780

# ---------------------------------------------------------------------------
# Results

pass=0 fail=0
ok()  { echo "PASS  $*"; pass=$((pass+1)); }
bad() { echo "FAIL  $*"; fail=$((fail+1)); }
# check DESC CMD...: CMD must succeed.
check() { local d=$1; shift; if "$@" >/dev/null 2>&1; then ok "$d"; else bad "$d"; fi; }
# refuse DESC CMD...: CMD must fail.
refuse() { local d=$1; shift; if "$@" >/dev/null 2>&1; then bad "$d"; else ok "$d"; fi; }
# refuse_with DESC PATTERN CMD...: CMD must fail with PATTERN in its output.
refuse_with() {
  local d=$1 p=$2 out; shift 2
  if out=$("$@" 2>&1); then bad "$d (succeeded)"; elif grep -q "$p" <<<"$out"; then ok "$d"; else bad "$d: $out"; fi
}
# http_is DESC CODE USER CURL-ARGS...: curl as USER must get CODE.
http_is() {
  local d=$1 want=$2 u=$3 got; shift 3
  got=$(runuser -u "$u" -- curl -s -o /dev/null -w '%{http_code}' "$@" || true)
  if [ "$got" = "$want" ]; then ok "$d"; else bad "$d (HTTP $got, want $want)"; fi
}
section() { echo "==> $*"; }

# finish prints the summary; the suite's exit code says whether all passed.
finish() {
  echo
  echo "artifacts: $ARTIFACTS"
  echo "$pass passed, $fail failed"
  [ "$fail" -eq 0 ]
}

# ---------------------------------------------------------------------------
# Cleanup: commands registered with at_exit run in reverse order on exit.

_cleanups=()
at_exit() { _cleanups+=("$1"); }
_cleanup() {
  local i
  for ((i=${#_cleanups[@]}-1; i>=0; i--)); do eval "${_cleanups[i]}" >/dev/null 2>&1 || true; done
}
trap _cleanup EXIT

# ---------------------------------------------------------------------------
# Setup

need() {
  [ "$(id -u)" -eq 0 ] || { echo "run the e2e suites as root (sudo)" >&2; exit 2; }
  local c
  for c in incus runuser curl "$@"; do
    command -v "$c" >/dev/null || { echo "missing $c: see e2e/README.md" >&2; exit 2; }
  done
  for c in bin/cot bin/cotd bin/cot-agent; do
    [ -x "$c" ] || { echo "missing $c: run make build" >&2; exit 2; }
  done
}

install_cot() {
  install -m0755 bin/cot bin/cotd /usr/local/bin/
  install -D -m0755 bin/cot-agent /usr/lib/cot/cot-agent
}

# Host users that the suites act as; unix uids map to Cot users.
ensure_users() {
  local u
  for u in alice:2001 bob:2002; do
    id "${u%%:*}" >/dev/null 2>&1 || useradd -m -u "${u##*:}" "${u%%:*}"
  done
}
as() { local u=$1; shift; runuser -u "$u" -- cot "$@"; }

# fresh_state stops any cotd (the suites need its socket) and starts from scratch.
fresh_state() {
  pkill -x cotd 2>/dev/null || true
  sleep 1
  rm -rf "$DATA" "$ARTIFACTS"
  install -d -m0777 "$ARTIFACTS" # browsers run as alice and write here
}

COTD=
# start_cotd ARGS...: starts cotd on the suite's state, waits for its socket.
start_cotd() {
  cotd --bootstrap-admin root:0 --data-dir "$DATA" --test-agent ${TRUST_BUNDLE:+--trust-bundle "$TRUST_BUNDLE"} "$@" >>"$LOG" 2>&1 &
  COTD=$!
  local _
  for _ in $(seq 1 50); do [ -S "$SOCK" ] && break; sleep 0.2; done
  [ -S "$SOCK" ] || { echo "cotd did not start; see $LOG" >&2; exit 1; }
}
stop_cotd() { [ -n "$COTD" ] || return 0; kill "$COTD" 2>/dev/null || true; wait "$COTD" 2>/dev/null || true; COTD=; }
at_exit stop_cotd

# remove_sandboxes deletes every sandbox of alice and bob.
remove_sandboxes() {
  local u s
  for u in alice bob; do
    for s in $(as "$u" --json sandbox ls 2>/dev/null | sed -n 's/.*"name": *"\([^"]*\)".*/\1/p'); do
      as "$u" sandbox rm "$s" >/dev/null 2>&1 || true
    done
  done
}

# remove_builds deletes the environment builds Incus still has. cotd deletes
# those it does not know when it starts, so leftovers of a run never last.
remove_builds() {
  local i
  for i in $(incus list -c n -f csv 2>/dev/null | grep '^bld-'); do incus delete -f "$i" >/dev/null 2>&1 || true; done
}

# fresh_environment: on exit, unless KEEP is set, removes the sandboxes and
# builds of the run.
fresh_environment() {
  remove_builds
  [ -n "${KEEP:-}" ] || { at_exit remove_builds; at_exit remove_sandboxes; }
}

# proxy_setup prints the first lines of a setup script. On a host whose only
# way out is an HTTP proxy, set E2E_PROXY to a URL the build can reach (e.g.
# http://10.77.0.1:3128). The build then uses it for apt (over HTTPS, as such
# proxies often only tunnel) and for Docker pulls. Sandboxes cannot reach the
# host, so they never get out this way.
proxy_setup() {
  echo 'for i in $(seq 30); do getent hosts deb.debian.org >/dev/null && break; sleep 1; done # the network may still come up'
  [ -n "${E2E_PROXY:-}" ] || return 0
  cat <<EOS
export http_proxy=$E2E_PROXY https_proxy=$E2E_PROXY no_proxy=localhost,127.0.0.1
sed -i 's#http://deb.debian.org#https://deb.debian.org#g' /etc/apt/sources.list.d/*.sources /etc/apt/sources.list 2>/dev/null || true
mkdir -p /etc/systemd/system/docker.service.d
printf '[Service]\nEnvironment=HTTPS_PROXY=%s NO_PROXY=localhost,127.0.0.1\n' '$E2E_PROXY' >/etc/systemd/system/docker.service.d/proxy.conf
EOS
}
