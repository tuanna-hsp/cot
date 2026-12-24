#!/usr/bin/env bash
# Sessions through the web UI, in a real browser that runs as the Unix user
# alice (the UI knows her by the uid owning the loopback connection). Uses the
# built-in echo agent, so no AI account is needed, and a fake GitHub.
# Covers starting, approving, queueing, the terminal, repositories and pull
# requests, files, previews, pause and resume, skills, MCP servers, automations, secrets, the environment's page and startup script, the web
# guards, and that bob and the admin cannot see alice's sessions.
#
# Usage: sudo e2e/sessions.sh   (see e2e/README.md)
SUITE=sessions
source "$(dirname "$0")/lib/common.sh"

# Sessions use the default environment, which every server has.
ENV_NAME=default

need node python3
[ -e internal/web/dist/index.html ] || { echo "run make web build first" >&2; exit 2; }
install_cot
ensure_users
# The browser runs as alice, so she must find Playwright.
(cd e2e/browser && runuser -u alice -- node -e 'require("playwright")') 2>/dev/null ||
  { echo "Playwright is missing or alice cannot read it: see e2e/README.md" >&2; exit 2; }
fresh_state

# GitHub is faked: the API here, its repositories as bare ones in the build.
GHPORT=7799 GHTOKEN=github_pat_e2e
python3 e2e/lib/fake-github.py "$GHPORT" "$GHTOKEN" &
at_exit "kill $!"
export COT_GITHUB_API="http://127.0.0.1:$GHPORT"

IDLE=30m
start_web() {
  start_cotd --web-listen "$WEB" --idle-timeout "$IDLE"
  for _ in $(seq 1 50); do curl -s -o /dev/null "http://$WEB/" && break; sleep 0.2; done
}
# browse FLOW: runs a browser flow as alice (e2e/browser/flows/FLOW.mjs).
browse() { runuser -u alice -- env HOME=/home/alice node e2e/browser/run.mjs "$1" "http://$WEB" "$ARTIFACTS"; }

section "starting cotd (web UI on http://$WEB)"
fresh_environment
start_web
cot user add alice --unix-uid 2001 --git-name Alice --git-email alice@example.com >/dev/null
cot user add bob --unix-uid 2002 >/dev/null

section "browser as alice: a new server"
if browse environment; then ok "a new server has a default environment"; else bad "a new server has a default environment"; fi

section "environment $ENV_NAME: git, and the fake GitHub's repositories"
{
  proxy_setup
  cat <<'EOS'
set -euo pipefail
apt-get update -qq && apt-get install -y -qq git python3 >/dev/null
su dev -c 'set -e; mkdir -p /home/dev/.hub/acme && cd /home/dev/.hub
git config --global user.name T; git config --global user.email t@example.com; git config --global init.defaultBranch main
git config --global url./home/dev/.hub/.insteadOf https://github.com/
git init -q seed; cd seed; printf "one\ntwo\nthree\n" >README.md; git add .; git commit -qm "First commit"
for r in app web; do git init -q --bare ../acme/$r; git push -q ../acme/$r main; mv ../acme/$r ../acme/$r.git; done
cd /home/dev; rm -rf .hub/seed
git config --global --unset user.name; git config --global --unset user.email'
EOS
} >"$ARTIFACTS/setup.sh"
cot environment set "$ENV_NAME" --setup "$ARTIFACTS/setup.sh" >/dev/null
# Built once here, so that the browser flows do not wait for it.
t0=$(date +%s)
as alice sandbox clone "$ENV_NAME" --name warm >"$ARTIFACTS/build.log" 2>&1 || { cat "$ARTIFACTS/build.log" >&2; exit 1; }
as alice sandbox rm warm >/dev/null
echo "    built in $(( $(date +%s) - t0 ))s"
check "the build is stopped once ready" test "$(incus list '^bld-' -c s -f csv)" = STOPPED

echo "$GHTOKEN" | runuser -u alice -- cot auth set-token gh >/dev/null

section "web guards"
http_is "alice is identified by her socket's uid" 200 alice "http://$WEB/api/v1/whoami"
http_is "nobody (unmapped uid) is rejected" 401 nobody "http://$WEB/api/v1/whoami"
http_is "foreign Host header is refused (DNS rebinding)" 421 alice -H 'Host: evil.example:7780' "http://$WEB/api/v1/whoami"
http_is "POST without the CSRF header is refused" 403 alice -X POST "http://$WEB/api/v1/sessions" -d '{}'
http_is "cross-origin POST is refused" 403 alice -X POST -H 'X-Cot-Request: 1' -H 'Origin: http://evil.example' "http://$WEB/api/v1/sessions" -d '{}'
http_is "release build ignores the dev identity header" 401 nobody -H 'X-Cot-Dev-User: root' "http://$WEB/api/v1/whoami"

section "skills"
skill() { runuser -u "$1" -- curl -s -o /dev/null -w '%{http_code}' -X PUT -H 'X-Cot-Request: 1' "http://$WEB/api/v1/skills" -d "$2"; }
check "an admin adds skills for everyone" test "$(skill root '{"scope":"global","name":"e2e-release","description":"Cut a release","body":"Tag it."}')$(skill root '{"scope":"global","name":"e2e-review","description":"Review","body":"Shared review."}')" = 200200
check "a member cannot add one for everyone" test "$(skill alice '{"scope":"global","name":"x","description":"x","body":"x"}')" = 403
check "alice adds her own, replacing a shared one" test "$(skill alice '{"scope":"personal","name":"e2e-review","description":"Review my way","body":"Alice review."}')" = 200
check "bob adds his own" test "$(skill bob '{"scope":"personal","name":"e2e-bob","description":"Bob","body":"Bob only."}')" = 200
ZIPDIR=$(mktemp -d)
python3 - "$ZIPDIR/skill.zip" <<'PY'
import sys, zipfile
with zipfile.ZipFile(sys.argv[1], "w") as z:
    z.writestr("e2e-zip/SKILL.md", "---\nname: e2e-zip\ndescription: Say hello\nlicense: MIT\n---\nRun scripts/hello.sh.\n")
    i = zipfile.ZipInfo("e2e-zip/scripts/hello.sh"); i.external_attr = 0o100755 << 16
    z.writestr(i, "#!/bin/sh\necho hello from a skill\n")
PY
printf '{"scope":"personal","archive":"%s"}' "$(base64 -w0 "$ZIPDIR/skill.zip")" >"$ZIPDIR/body.json"
chmod -R a+rX "$ZIPDIR"
check "alice uploads a skill with a script as a zip" test "$(runuser -u alice -- curl -s -o /dev/null -w '%{http_code}' -X PUT -H 'X-Cot-Request: 1' "http://$WEB/api/v1/skills/archive" --data-binary @"$ZIPDIR/body.json")" = 200

section "MCP servers"
mcp() { runuser -u "$1" -- curl -s -o /dev/null -w '%{http_code}' -X PUT -H 'X-Cot-Request: 1' "http://$WEB/api/v1/mcp-servers" -d "$2"; }
check "alice saves a secret for an MCP server" test "$(runuser -u alice -- curl -s -o /dev/null -w '%{http_code}' -X PUT -H 'X-Cot-Request: 1' "http://$WEB/api/v1/secrets" -d '{"scope":"personal","name":"E2E_MCP_KEY","value":"mcp-hunter3"}')" = 200
check "an admin adds MCP servers for everyone" test "$(mcp root '{"scope":"global","name":"e2e-web","type":"http","url":"https://mcp.example/mcp","headers":[{"name":"Authorization","value":"Bearer ${E2E_MCP_KEY}"}]}')$(mcp root '{"scope":"global","name":"e2e-needs","type":"stdio","command":"srv","env":[{"name":"API_KEY","value":"${E2E_NOBODY_HAS}"}]}')" = 200200
check "a member cannot add one for everyone" test "$(mcp alice '{"scope":"global","name":"x","type":"stdio","command":"x"}')" = 403
check "a token cannot be saved in the server itself" test "$(mcp alice '{"scope":"personal","name":"x","type":"http","url":"https://x/mcp","headers":[{"name":"Authorization","value":"Bearer abc123"}]}')" = 400
check "alice adds her own" test "$(mcp alice '{"scope":"personal","name":"e2e-files","type":"stdio","command":"npx","args":["-y","files"],"env":[{"name":"MODE","value":"ro"}]}')" = 200
check "bob adds his own" test "$(mcp bob '{"scope":"personal","name":"e2e-bob","type":"stdio","command":"bob"}')" = 200

section "browser as alice: start an echo session, approval, terminal"
if browse create; then ok "UI flow as alice"; else bad "UI flow as alice"; fi

SID=$(sed -n 's#.*/sessions/##p' "$ARTIFACTS/session-url" 2>/dev/null || true)
section "isolation (session $SID)"
http_is "alice reads her session" 200 alice "http://$WEB/api/v1/sessions/$SID"
http_is "bob cannot read alice's session" 404 bob "http://$WEB/api/v1/sessions/$SID"
http_is "bob cannot stream alice's session" 404 bob "http://$WEB/api/v1/sessions/$SID/events"
http_is "bob cannot prompt alice's session" 404 bob -X POST -H 'X-Cot-Request: 1' "http://$WEB/api/v1/sessions/$SID/prompt" -d '{"text":"hi"}'
http_is "bob cannot rename alice's session" 404 bob -X POST -H 'X-Cot-Request: 1' "http://$WEB/api/v1/sessions/$SID/title" -d '{"title":"x"}'
http_is "bob cannot mark alice's session as seen" 404 bob -X POST -H 'X-Cot-Request: 1' "http://$WEB/api/v1/sessions/$SID/seen"
http_is "bob cannot send alice's waiting messages" 404 bob -X POST -H 'X-Cot-Request: 1' "http://$WEB/api/v1/sessions/$SID/queue/q1/send"
http_is "bob cannot remove alice's waiting messages" 404 bob -X DELETE -H 'X-Cot-Request: 1' "http://$WEB/api/v1/sessions/$SID/queue/q1"
IMG=$(runuser -u alice -- curl -sN --max-time 3 "http://$WEB/api/v1/sessions/$SID/events" | sed -n 's/.*"images": *\["\([^"]*\)".*/\1/p' | head -1 || true) # the stream never ends
http_is "alice sees the image she sent" 200 alice "http://$WEB/api/v1/sessions/$SID/images/${IMG:-none}"
http_is "bob cannot see alice's image" 404 bob "http://$WEB/api/v1/sessions/$SID/images/${IMG:-none}"
http_is "admin cannot read alice's conversation either" 404 root "http://$WEB/api/v1/sessions/$SID"
SBX=$(runuser -u alice -- curl -s "http://$WEB/api/v1/sessions/$SID" | sed -n 's/.*"sandbox": *"\([^"]*\)".*/\1/p')
REF=$(runuser -u alice -- cot --json sandbox show "$SBX" | sed -n 's/.*"driver_ref": *"\([^"]*\)".*/\1/p')
check "agent token is root-only inside the sandbox" test "$(incus exec "$REF" -- stat -c '%U %a' /etc/cot/agent-token)" = "root 600"
check "agent token is not in instance config" bash -c "! incus config show $REF | grep -qi token"
check "agent refuses calls without the token" bash -c "curl -s -o /dev/null -w '%{http_code}' --unix-socket /run/cot/agents/$REF.sock http://agent/v1/sessions | grep -q 401"
harness_owner() {
  # Processes whose command line starts with the echo harness (not this probe).
  incus exec "$REF" -- sh -c 'for d in /proc/[0-9]*; do case "$(tr "\0" " " <"$d/cmdline" 2>/dev/null)" in "/usr/local/bin/cot-agent acp-echo"*) stat -c %U "$d";; esac; done'
}
check "harness runs as dev, not root" test "$(harness_owner | sort -u)" = "dev"
# Only the session's agent gets them: the echo agent reads ~/.agents/skills.
sk() { incus exec "$REF" -- cat "/home/dev/.agents/skills/$1/SKILL.md" 2>/dev/null; }
check "the shared skill is in the sandbox" bash -c "$(declare -f sk); REF=$REF; sk e2e-release | grep -q 'Tag it.'"
check "alice's own skill replaces the shared one" bash -c "$(declare -f sk); REF=$REF; sk e2e-review | grep -q 'Alice review.'"
refuse "bob's skill is not in alice's sandbox" bash -c "$(declare -f sk); REF=$REF; sk e2e-bob | grep -q ."
check "the uploaded skill keeps its front matter" bash -c "$(declare -f sk); REF=$REF; sk e2e-zip | grep -q '^license: MIT'"
check "the uploaded skill's script runs" test "$(incus exec "$REF" -- su dev -c /home/dev/.agents/skills/e2e-zip/scripts/hello.sh)" = "hello from a skill"
refuse "other agents' folders get nothing" incus exec "$REF" -- test -e /home/dev/.claude/skills/e2e-release
check "skills belong to dev" test "$(incus exec "$REF" -- stat -c %U /home/dev/.agents/skills/e2e-zip/scripts/hello.sh)" = dev
# The echo agent records the MCP servers it got: names, and whether each value was filled in.
MCPGOT=$(incus exec "$REF" -- cat /home/dev/.cot-echo/mcp.json 2>/dev/null || true)
check "the agent gets the shared MCP server, with alice's secret filled in" bash -c "printf '%s' '$MCPGOT' | python3 -c 'import json,sys; s={m[\"name\"]: m for m in json.load(sys.stdin)}; assert s[\"e2e-web\"][\"type\"]==\"http\" and s[\"e2e-web\"][\"filled\"][\"Authorization\"]'"
check "the agent gets alice's own MCP server" bash -c "printf '%s' '$MCPGOT' | grep -q '\"e2e-files\"'"
refuse "the agent does not get bob's MCP server" bash -c "printf '%s' '$MCPGOT' | grep -q e2e-bob"
refuse "a server whose secret is missing is left out" bash -c "printf '%s' '$MCPGOT' | grep -q e2e-needs"
check "the session says why a server is left out" bash -c "runuser -u alice -- curl -sN --max-time 3 'http://$WEB/api/v1/sessions/$SID/events' | grep -q E2E_NOBODY_HAS"
check "the MCP secret is not in the daemon's log" bash -c "! grep -q mcp-hunter3 $LOG"

section "previews"
preview() { runuser -u "$1" -- curl -s -X POST -H 'X-Cot-Request: 1' "http://$WEB/api/v1/sessions/$SID/preview" -d '{"port":3000}'; }
incus file push -q e2e/lib/preview-app.py "$REF/tmp/preview-app.py"
incus exec "$REF" --user 1000 -- sh -c 'setsid python3 /tmp/preview-app.py >/tmp/preview-app.log 2>&1 </dev/null &'
if browse preview; then ok "a web app and its API on another port work in the panel"; else bad "a web app and its API on another port work in the panel"; fi
PORT=$(preview alice | sed -n 's/.*"port": *\([0-9]*\).*/\1/p')
http_is "alice opens the app" 200 alice "http://127.0.0.1:$PORT/"
http_is "bob cannot open alice's app" 404 bob "http://127.0.0.1:$PORT/"
http_is "an admin cannot open it either" 404 root "http://127.0.0.1:$PORT/"
http_is "nobody (unmapped uid) is rejected" 401 nobody "http://127.0.0.1:$PORT/"
check "bob cannot lend alice's app a port" bash -c "$(declare -f preview); WEB=$WEB SID=$SID; preview bob | grep -q not_found"
http_is "bob cannot list the ports of alice's session" 404 bob "http://$WEB/api/v1/sessions/$SID/ports"
http_is "a preview refuses a foreign Host header" 421 alice -H 'Host: evil.example' "http://127.0.0.1:$PORT/"
http_is "a preview refuses another preview's requests" 403 alice -X POST -H 'Origin: http://127.0.0.1:1' "http://127.0.0.1:$PORT/"
http_is "Cot refuses a preview's requests" 403 alice -H 'Sec-Fetch-Site: same-site' "http://$WEB/api/v1/whoami"
http_is "the agent's own port cannot be previewed" 502 alice "http://127.0.0.1:$PORT/__cot/port/7701/healthz"

section "automations"
api() { local u=$1; shift; runuser -u "$u" -- curl -s -H 'X-Cot-Request: 1' "$@"; }
AUTO='{"name":"E2E nightly","schedule":"0 3 * * *","timezone":"Asia/Ho_Chi_Minh","enabled":true,"spec":{"environment":"'"$ENV_NAME"'","harness":"echo","mode_id":"yolo","prompt":"automated hello"}}'
AID=$(api alice -X POST "http://$WEB/api/v1/automations" -d "$AUTO" | sed -n 's/.*"id": *"\(a[^"]*\)".*/\1/p' | head -1)
check "alice creates an automation" test -n "$AID"
check "it is due at 03:00 in its time zone" bash -c "api() { runuser -u alice -- curl -s \"\$@\"; }; api http://$WEB/api/v1/automations | grep -q '\"next_run_at\": *\"[0-9-]*T20:00:00Z\"'"
check "a schedule more often than every 5 minutes is refused" test "$(api alice -o /dev/null -w '%{http_code}' -X POST "http://$WEB/api/v1/automations" -d "${AUTO/0 3 \* \* \*/* * * * *}")" = 400
check "bob does not see alice's automation" test "$(api bob "http://$WEB/api/v1/automations")" = "[]"
http_is "bob cannot run alice's automation" 404 bob -X POST -H 'X-Cot-Request: 1' "http://$WEB/api/v1/automations/$AID/run"
http_is "an admin cannot run it either" 404 root -X POST -H 'X-Cot-Request: 1' "http://$WEB/api/v1/automations/$AID/run"
RUN_SID=$(api alice -X POST "http://$WEB/api/v1/automations/$AID/run" | sed -n 's/.*"session_id": *"\([^"]*\)".*/\1/p')
check "running it now starts a session of alice's" test -n "$RUN_SID"
run_done() { for _ in $(seq 1 90); do api alice "http://$WEB/api/v1/sessions/$RUN_SID" | grep -q '"status": *"idle"' && return 0; sleep 2; done; return 1; }
check "the run's agent does the task and finishes" run_done
check "the session is named after the automation" bash -c "runuser -u alice -- curl -s http://$WEB/api/v1/sessions/$RUN_SID | grep -q '\"title\": *\"E2E nightly\"'"
check "the run is listed with its session" bash -c "runuser -u alice -- curl -s http://$WEB/api/v1/automations | grep -q '\"session_id\": *\"$RUN_SID\"'"
http_is "bob cannot read the run's session" 404 bob "http://$WEB/api/v1/sessions/$RUN_SID"
http_is "alice deletes the automation" 200 alice -X DELETE -H 'X-Cot-Request: 1' "http://$WEB/api/v1/automations/$AID"
http_is "its run's session stays" 200 alice "http://$WEB/api/v1/sessions/$RUN_SID"
http_is "alice deletes the run's session" 200 alice -X DELETE -H 'X-Cot-Request: 1' "http://$WEB/api/v1/sessions/$RUN_SID?force=true"

section "restart cotd: history is durable and pumps resume"
stop_cotd
start_web
if browse resume; then ok "session resumes after cotd restart"; else bad "session resumes after cotd restart"; fi

section "repositories: pick, change, commit, push, pull request"
if browse repos; then ok "from picked repositories to a pull request"; else bad "from picked repositories to a pull request"; fi
for p in changes files; do
  http_is "bob cannot read the $p of alice's session" 404 bob "http://$WEB/api/v1/sessions/$SID/$p"
done
http_is "bob cannot open a file of alice's session" 404 bob "http://$WEB/api/v1/sessions/$SID/file?path=echo-1.txt"
http_is "bob cannot save a file in alice's session" 404 bob -X PUT -H 'X-Cot-Request: 1' "http://$WEB/api/v1/sessions/$SID/file" -d '{"path":"echo-1.txt","content":"x","version":""}'
http_is "saving a file needs the CSRF header" 403 alice -X PUT "http://$WEB/api/v1/sessions/$SID/file" -d '{"path":"csrf.txt","content":"x","version":""}'
for a in 'config {"id":"model","value":"large"}'; do
  http_is "bob cannot ${a%% *} in alice's session" 404 bob -X POST -H 'X-Cot-Request: 1' "http://$WEB/api/v1/sessions/$SID/${a%% *}" -d "${a#* }"
done

section "an inactive session is paused, and a message resumes it (up to 2 minutes)"
http_is "bob cannot delete alice's session" 404 bob -X DELETE -H 'X-Cot-Request: 1' "http://$WEB/api/v1/sessions/$SID"
stop_cotd
IDLE=20s
start_web
state() { incus query "/1.0/instances/$REF" | sed -n 's/.*"status": *"\([^"]*\)".*/\1/p'; }
for _ in $(seq 1 60); do [ "$(state)" = Stopped ] && break; sleep 2; done
check "the idle session's sandbox is stopped" test "$(state)" = Stopped
if browse paused; then ok "paused session resumes, then is deleted"; else bad "paused session resumes, then is deleted"; fi
check "deleting the session removed its sandbox" bash -c "! incus info $REF"

section "secrets and the startup script"
write() { local u=$1 m=$2 p=$3; shift 3; runuser -u "$u" -- curl -s -o /dev/null -w '%{http_code}' -X "$m" -H 'X-Cot-Request: 1' "http://$WEB/api/v1/$p" "$@"; }
check "an admin shares a secret" test "$(write root PUT secrets -d '{"scope":"team","name":"E2E_TEAM","value":"team-hunter2"}')" = 200
check "a member cannot share one" test "$(write alice PUT secrets -d '{"scope":"team","name":"X","value":"x"}')" = 403
check "a member cannot change the startup script" test "$(write alice PUT "environments/$ENV_NAME" -d '{"startup_script":"true"}')" = 403
write root PUT "environments/$ENV_NAME/maintainers/alice" >/dev/null
if browse startup; then ok "secret and startup script set in the UI reach a session"; else bad "secret and startup script set in the UI reach a session"; fi
SID=$(sed -n 's#.*/sessions/##p' "$ARTIFACTS/session-url")
SBX=$(runuser -u alice -- curl -s "http://$WEB/api/v1/sessions/$SID" | sed -n 's/.*"sandbox": *"\([^"]*\)".*/\1/p')
REF=$(runuser -u alice -- cot --json sandbox show "$SBX" | sed -n 's/.*"driver_ref": *"\([^"]*\)".*/\1/p')
check "the agent has the shared secret" incus exec "$REF" -- sh -c 'cat /proc/[0-9]*/environ 2>/dev/null | tr "\0" "\n" | grep -qx E2E_TEAM=team-hunter2'
check "secrets are not in instance config" bash -c "! incus config show $REF | grep -q hunter2"
check "secrets are not readable in the database" bash -c "! grep -aq hunter2 $DATA/cot.db*"
check "secrets are not in the daemon's log" bash -c "! grep -q hunter2 $LOG"
for _ in $(seq 1 60); do [ "$(state)" = Stopped ] && break; sleep 2; done
if browse restarted; then ok "the startup script runs again after a pause"; else bad "the startup script runs again after a pause"; fi

finish
