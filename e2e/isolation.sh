#!/usr/bin/env bash
# Environments, isolation, credentials and offboarding, through the CLI:
# - an environment is built from its setup script once, and rebuilt only when
#   the script changes;
# - two users' sandboxes cloned from its build run `docker compose up`
#   on the same ports at once, each with its own credentials, and cannot
#   reach each other, the host or the tailnet;
# - a build that leaves a login behind is refused;
# - removing a user revokes everything.
#
# Usage: sudo e2e/isolation.sh   (see e2e/README.md)
SUITE=isolation
source "$(dirname "$0")/lib/common.sh"

ENV_NAME=${ENV_NAME:-e2e}

# The tokens below are made up: without an answer from GitHub, Cot saves them.
export COT_GITHUB_API=http://127.0.0.1:1

section "starting cotd"
need
install_cot
ensure_users
fresh_state
fresh_environment
start_cotd
cot whoami

section "users"
cot user add alice --unix-uid 2001 --git-name Alice --git-email alice@example.com 2>/dev/null || true
cot user add bob --unix-uid 2002 2>/dev/null || true
check "alice authenticates by uid" as alice whoami
refuse_with "unmapped uid (nobody) is rejected" "not mapped to an active cot user" runuser -u nobody -- cot whoami
refuse_with "member cannot add users" "permission denied: admin only" as alice user add mallory --unix-uid 2003

section "environment $ENV_NAME"
{
  proxy_setup
  cat <<'EOS'
set -euo pipefail
apt-get update -qq && apt-get install -y -qq ca-certificates curl git >/dev/null
install -m0755 -d /etc/apt/keyrings
curl -fsSL https://download.docker.com/linux/debian/gpg -o /etc/apt/keyrings/docker.asc
echo "deb [signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/debian $(. /etc/os-release; echo $VERSION_CODENAME) stable" > /etc/apt/sources.list.d/docker.list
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
EOS
} >"$ARTIFACTS/setup.sh"
cot environment create "$ENV_NAME" --setup "$ARTIFACTS/setup.sh" >/dev/null
cot environment maintainer add "$ENV_NAME" alice >/dev/null
refuse_with "bob (not a maintainer) cannot change the setup script" "maintainers" as bob environment set "$ENV_NAME" --setup /dev/null
builds() { incus list -c n -f csv | grep -c '^bld-' || true; }
check "nothing is built before a session needs it" test "$(builds)" = 0

section "a build that leaves a login behind"
printf 'mkdir -p /home/dev/.codex && echo "{\\"tokens\\":1}" >/home/dev/.codex/auth.json\n' | cot environment create e2e-dirty --setup - >/dev/null
refuse_with "a session from it is refused, naming the file" "/home/dev/.codex/auth.json" as alice sandbox clone e2e-dirty --name dirty
check "the failed build is deleted" test "$(builds)" = 0
as alice sandbox rm dirty >/dev/null 2>&1 || true
cot environment rm e2e-dirty >/dev/null

section "credentials"
echo ghp_alice_token | as alice auth set-token gh --label alice >/dev/null
echo ghp_bob_token | as bob auth set-token gh >/dev/null

section "clone (alice and bob, same sandbox name)"
for u in alice bob; do
  as "$u" sandbox rm work >/dev/null 2>&1 || true
  t0=$(date +%s%N)
  as "$u" sandbox clone "$ENV_NAME" --name work >"$ARTIFACTS/clone-$u.log" 2>&1 || { cat "$ARTIFACTS/clone-$u.log" >&2; exit 1; }
  echo "    $u clone+agent ready in $(( ($(date +%s%N) - t0) / 1000000 ))ms" # alice's includes the build
done
check "both sandboxes come from one build" test "$(builds)" = 1
sx() { local u=$1; shift; as "$u" sandbox exec work -- "$@"; }
# A sandbox holds a stand-in for its owner's token; the egress proxy adds
# the token on the way to GitHub.
pa=$(sx alice sh -c 'echo $GH_TOKEN'); pb=$(sx bob sh -c 'echo $GH_TOKEN')
case "$pa" in ghp_cotph*) ok "alice's sandbox has a stand-in for her gh token" ;; *) bad "alice's gh token: $pa" ;; esac
case "$pb" in ghp_cotph*) [ "$pb" != "$pa" ] && ok "bob's sandbox has his own stand-in" || bad "bob's stand-in is alice's" ;; *) bad "bob's gh token: $pb" ;; esac
sx alice sh -c 'grep -rqs ghp_alice_token /proc/[0-9]*/environ /home /tmp' && bad "alice's real gh token is in her sandbox" || ok "alice's real gh token is not in her sandbox"
[ "$(sx alice sh -c 'echo $GIT_AUTHOR_EMAIL')" = alice@example.com ] && ok "git identity injected" || bad "git identity"
[ "$(sx alice cat /etc/machine-id)" != "$(sx bob cat /etc/machine-id)" ] && ok "machine-ids differ" || bad "machine-ids differ"
check "dev is uid 1000 in docker group" sx alice sh -c 'id | grep -q "uid=1000(dev).*docker"'

section "codex vault (dir_mount_rw)"
sx alice sh -c 'echo alice-login > $CODEX_HOME/auth.json'
[ "$(cat "$DATA/auth/alice/codex/auth.json" 2>/dev/null)" = alice-login ] && ok "codex login persisted to alice's vault" || bad "codex vault persistence"
refuse "bob's sandbox does not see alice's codex login" sx bob test -e /opt/cot/auth/codex/auth.json

section "concurrent compose on the same ports"
pids=()
for u in alice bob; do sx "$u" sh -c 'cd /srv/app && docker compose up -d --quiet-pull' >/dev/null 2>&1 & pids+=($!); done
wait "${pids[@]}"
sleep 3
check "alice :3000" sx alice curl -fsS -m 5 http://localhost:3000/
check "bob :3000" sx bob curl -fsS -m 5 http://localhost:3000/
check "alice postgres :5432" sx alice sh -c 'cd /srv/app && docker compose exec -T db pg_isready -q'

section "isolation"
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

section "a new setup script is built again"
first=$(incus list -c n -f csv | grep '^bld-')
{ cat "$ARTIFACTS/setup.sh"; echo 'echo two >/etc/e2e-version'; } >"$ARTIFACTS/setup2.sh"
check "a maintainer changes it" as alice environment set "$ENV_NAME" --setup "$ARTIFACTS/setup2.sh"
check "existing sandboxes keep running" sx bob true
as alice sandbox clone "$ENV_NAME" --name second >/dev/null
check "the next session has the new build" as alice sandbox exec second -- grep -qx two /etc/e2e-version
refuse "the old build is deleted" bash -c "incus list -c n -f csv | grep -qx '$first'"
as alice sandbox rm second >/dev/null
check "bob's sandbox from the old build still runs" sx bob curl -fsS -m 5 http://localhost:3000/

section "egress allowlist"
cot environment egress "$ENV_NAME" allowlist deb.debian.org >/dev/null
as alice sandbox clone "$ENV_NAME" --name fenced >/dev/null
fx() { as alice sandbox exec fenced -- "$@"; }
[ "$(fx ls /sys/class/net)" = lo ] && ok "a fenced sandbox has no network card" || bad "a fenced sandbox has no network card"
check "an allowed host answers through the proxy" fx curl -fsS -m 20 -o /dev/null http://deb.debian.org/debian/
refuse "other hosts are refused" fx curl -fsS -m 10 -o /dev/null https://example.com/
[ -n "$host_ip" ] && refuse "the proxy does not reach the host ($host_ip)" fx curl -fsS -m 5 "http://$host_ip:22/"
refuse "without the proxy nothing connects" fx env -u http_proxy -u HTTP_PROXY curl -fsS -m 5 -o /dev/null http://deb.debian.org/
as alice sandbox rm fenced >/dev/null
cot environment egress "$ENV_NAME" open >/dev/null

section "offboarding alice"
alice_ref=$(as alice --json sandbox show work | sed -n 's/.*"driver_ref": "\(.*\)".*/\1/p')
cot user rm alice
refuse "alice's sandbox instance is gone" incus info "$alice_ref"
refuse "alice's vault is wiped" test -e "$DATA/auth/alice"
refuse_with "alice can no longer authenticate" "not mapped" as alice whoami
check "bob is unaffected" sx bob curl -fsS -m 5 http://localhost:3000/

section "audit"
cot audit --limit 200 | awk 'NR>1 {print $3}' | sort | uniq -c | sort -rn | head -20

finish
