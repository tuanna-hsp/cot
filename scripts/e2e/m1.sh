#!/usr/bin/env bash
# Milestone 1 validation (architecture §9): two users' sandboxes cloned from
# one Environment run `docker compose up` on the same ports concurrently, with
# their own credentials, unable to reach each other, the host or the tailnet;
# a credential scan blocks a dirty snapshot; offboarding revokes everything.
#
# Needs root on a host prepared with scripts/host-setup/host-setup.sh and
# `make build`. Creates host users alice (2001) and bob (2002) if missing.
# It stops any running cotd and uses its own state in $DATA.
# Usage: sudo scripts/e2e/m1.sh   (TRUST_BUNDLE=/path/ca.pem behind a TLS proxy)
set -euo pipefail
cd "$(dirname "$0")/../.."

ENV_NAME=${ENV_NAME:-e2e}
# A fresh state directory per run (not the production /var/lib/cot).
DATA=${DATA:-/var/lib/cot-e2e}
SOCK=/run/cot/cotd.sock
LOG=${LOG:-/tmp/cotd-e2e.log}
pass=0 fail=0
ok()  { echo "PASS  $*"; pass=$((pass+1)); }
bad() { echo "FAIL  $*"; fail=$((fail+1)); }
check() { local d=$1; shift; if "$@" >/dev/null 2>&1; then ok "$d"; else bad "$d"; fi; }
refuse() { local d=$1; shift; if "$@" >/dev/null 2>&1; then bad "$d"; else ok "$d"; fi; }
# refuse_with DESC PATTERN CMD...: CMD must fail with PATTERN in its output.
refuse_with() {
  local d=$1 p=$2 out; shift 2
  if out=$("$@" 2>&1); then bad "$d (succeeded)"; elif grep -q "$p" <<<"$out"; then ok "$d"; else bad "$d: $out"; fi
}

install -m0755 bin/cot bin/cotd /usr/local/bin/
install -D -m0755 bin/cot-agent /usr/lib/cot/cot-agent

for u in alice:2001 bob:2002; do
  id "${u%%:*}" >/dev/null 2>&1 || useradd -m -u "${u##*:}" "${u%%:*}"
done
as() { local u=$1; shift; runuser -u "$u" -- cot "$@"; }

# The tokens below are made up: without an answer from GitHub, Cot saves them.
export COT_GITHUB_API=http://127.0.0.1:1

echo "==> starting cotd"
pkill -x cotd 2>/dev/null || true
sleep 1
rm -rf "$DATA"
incus delete -f "env-$ENV_NAME" >/dev/null 2>&1 || true
cotd --bootstrap-admin root:0 --data-dir "$DATA" ${TRUST_BUNDLE:+--trust-bundle "$TRUST_BUNDLE"} >"$LOG" 2>&1 &
for _ in $(seq 1 50); do [ -S "$SOCK" ] && break; sleep 0.2; done
cot whoami

echo "==> users"
cot user add alice --unix-uid 2001 --git-name Alice --git-email alice@example.com 2>/dev/null || true
cot user add bob --unix-uid 2002 2>/dev/null || true
check "alice authenticates by uid" as alice whoami
refuse_with "unmapped uid (nobody) is rejected" "not mapped to an active cot user" runuser -u nobody -- cot whoami
refuse_with "member cannot add users" "permission denied: admin only" as alice user add mallory --unix-uid 2003

echo "==> environment $ENV_NAME"
if ! cot environment show "$ENV_NAME" >/dev/null 2>&1; then
  t0=$(date +%s)
  cot environment create "$ENV_NAME" --image debian/12 --agents none
  echo "    created in $(( $(date +%s) - t0 ))s"
  cot environment shell "$ENV_NAME" -- bash -euo pipefail -c '
    export DEBIAN_FRONTEND=noninteractive
    apt-get update -qq && apt-get install -y -qq ca-certificates curl git >/dev/null
    install -m0755 -d /etc/apt/keyrings
    curl -fsSL https://download.docker.com/linux/debian/gpg -o /etc/apt/keyrings/docker.asc
    echo "deb [signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/debian bookworm stable" > /etc/apt/sources.list.d/docker.list
    apt-get update -qq && apt-get install -y -qq docker-ce docker-ce-cli containerd.io docker-compose-plugin >/dev/null
    usermod -aG docker dev
    mkdir -p /srv/app && cat > /srv/app/compose.yml <<EOC
services:
  db:
    image: postgres:16-alpine
    environment: {POSTGRES_PASSWORD: dev}
    ports: ["5432:5432"]
  web:
    image: python:3.12-alpine
    command: python -m http.server 3000
    ports: ["3000:3000"]
EOC
    cd /srv/app && docker compose pull -q
    echo environment-ready' | tail -1
fi
cot environment maintainer add "$ENV_NAME" alice >/dev/null

echo "==> credential scan"
cot environment shell "$ENV_NAME" -- sh -c 'mkdir -p /home/dev/.codex && echo "{\"tokens\":1}" > /home/dev/.codex/auth.json' >/dev/null
refuse_with "snapshot with ~/.codex/auth.json is blocked" "/home/dev/.codex/auth.json" cot snapshot create "$ENV_NAME" --label dirty
refuse_with "member cannot override the scan" "admin only" as alice snapshot create "$ENV_NAME" --label dirty --allow-path /home/dev/.codex/auth.json --reason x
cot environment shell "$ENV_NAME" -- rm -rf /home/dev/.codex >/dev/null
refuse_with "bob (not a maintainer) cannot snapshot" "maintainers" as bob snapshot create "$ENV_NAME"
printf 'echo typed\nexit\n' | script -qec "cot environment shell $ENV_NAME" /dev/null >/dev/null 2>&1
check "using the shell leaves no history" cot environment shell "$ENV_NAME" -- test ! -e /root/.bash_history
check "clean snapshot passes and releases the lock" cot snapshot create "$ENV_NAME"
[ -z "$(cot --json environment show "$ENV_NAME" | sed -n 's/.*"lock_holder": "\(.*\)".*/\1/p')" ] && ok "lock released" || bad "lock released"

echo "==> credentials"
echo ghp_alice_token | as alice auth set-token gh --label alice >/dev/null
echo ghp_bob_token | as bob auth set-token gh >/dev/null

echo "==> clone (alice and bob, same sandbox name)"
for u in alice bob; do
  as "$u" sandbox rm work >/dev/null 2>&1 || true
  t0=$(date +%s%N)
  as "$u" sandbox clone "$ENV_NAME" --name work >/dev/null
  echo "    $u clone+agent ready in $(( ($(date +%s%N) - t0) / 1000000 ))ms"
done
sx() { local u=$1; shift; as "$u" sandbox exec work -- "$@"; }
[ "$(sx alice sh -c 'echo $GH_TOKEN')" = ghp_alice_token ] && ok "alice's sandbox has alice's gh token" || bad "alice's gh token"
[ "$(sx bob sh -c 'echo $GH_TOKEN')" = ghp_bob_token ] && ok "bob's sandbox has bob's gh token" || bad "bob's gh token"
[ "$(sx alice sh -c 'echo $GIT_AUTHOR_EMAIL')" = alice@example.com ] && ok "git identity injected" || bad "git identity"
[ "$(sx alice cat /etc/machine-id)" != "$(sx bob cat /etc/machine-id)" ] && ok "machine-ids differ" || bad "machine-ids differ"
check "dev is uid 1000 in docker group" sx alice sh -c 'id | grep -q "uid=1000(dev).*docker"'

echo "==> codex vault (dir_mount_rw)"
sx alice sh -c 'echo alice-login > $CODEX_HOME/auth.json'
[ "$(cat "$DATA/auth/alice/codex/auth.json" 2>/dev/null)" = alice-login ] && ok "codex login persisted to alice's vault" || bad "codex vault persistence"
refuse "bob's sandbox does not see alice's codex login" sx bob test -e /opt/cot/auth/codex/auth.json

echo "==> concurrent compose on the same ports"
pids=()
for u in alice bob; do sx "$u" sh -c 'cd /srv/app && docker compose up -d --quiet-pull' >/dev/null 2>&1 & pids+=($!); done
wait "${pids[@]}"
sleep 3
check "alice :3000" sx alice curl -fsS -m 5 http://localhost:3000/
check "bob :3000" sx bob curl -fsS -m 5 http://localhost:3000/
check "alice postgres :5432" sx alice sh -c 'cd /srv/app && docker compose exec -T db pg_isready -q'

echo "==> isolation"
# eth0 on the sandbox bridge (hostname -I also lists the sandbox's own docker0).
bob_ip=$(sx bob hostname -I | tr ' ' '\n' | grep '^10\.78\.' | head -1)
[ -n "$bob_ip" ] || bad "bob has an address on the sandbox bridge"
refuse "alice cannot reach bob's :3000 ($bob_ip)" sx alice curl -fsS -m 3 "http://$bob_ip:3000/"
refuse "alice cannot reach the sandbox gateway" sx alice curl -fsS -m 3 http://10.78.0.1:22/
host_ip=$(ip -4 route get 1.1.1.1 2>/dev/null | awk '/src/ {for(i=1;i<=NF;i++) if($i=="src") print $(i+1)}')
[ -n "$host_ip" ] && refuse "alice cannot reach the host ($host_ip)" sx alice curl -fsS -m 3 "http://$host_ip:22/"
refuse "alice cannot reach the tailnet (100.100.100.100)" sx alice curl -fsS -m 3 http://100.100.100.100/
refuse "bob cannot exec in alice's sandbox by instance name" as bob sandbox exec "$(as alice --json sandbox show work | sed -n 's/.*"driver_ref": "\(.*\)".*/\1/p')" -- id
check "DNS works" sx alice getent hosts deb.debian.org

echo "==> offboarding alice"
alice_ref=$(as alice --json sandbox show work | sed -n 's/.*"driver_ref": "\(.*\)".*/\1/p')
cot user rm alice
refuse "alice's sandbox instance is gone" incus info "$alice_ref"
refuse "alice's vault is wiped" test -e "$DATA/auth/alice"
refuse_with "alice can no longer authenticate" "not mapped" as alice whoami
check "bob is unaffected" sx bob curl -fsS -m 5 http://localhost:3000/

echo "==> audit"
cot audit --limit 200 | awk 'NR>1 {print $3}' | sort | uniq -c | sort -rn | head -20

echo "==> cleanup"
as bob sandbox rm work
[ -n "${KEEP:-}" ] || { cot environment rm "$ENV_NAME"; pkill -x cotd || true; }
echo
echo "$pass passed, $fail failed"
[ "$fail" -eq 0 ]
