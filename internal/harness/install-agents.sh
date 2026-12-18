#!/usr/bin/env bash
# Installs or updates the agent CLIs, and what Cot needs to drive them, for all
# users of a Debian or Ubuntu environment. Its arguments say which: claude,
# codex, cursor, opencode, antigravity. cotd runs it as root.
#
# It installs software only: no login ever belongs in an environment.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
for id in "$@"; do
  case $id in
    claude | codex | cursor | opencode | antigravity) ;;
    *) echo "unknown agent: $id" >&2; exit 1 ;;
  esac
done
wants() { case " $want " in *" $1 "*) ;; *) return 1 ;; esac; }
want="$*"
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
tmp=$(mktemp -d /var/tmp/cot-agents.XXXXXX) # /tmp is in memory
trap 'rm -rf "$tmp"' EXIT

# A new environment may still be waiting for its network. It can get IPv6
# from the bridge, and so answers from DNS, before its IPv4 lease: wait for
# an IPv4 default route too, since the bridge may give no way out over IPv6.
ipv4() { awk '$2 == "00000000" { found = 1 } END { exit !found }' /proc/net/route 2>/dev/null; }
for _ in $(seq 60); do
  ipv4 && getent hosts nodejs.org >/dev/null && break
  sleep 1
done
ipv4 || { echo "this environment got no IPv4 address in a minute; on the machine that runs it, check the DHCP of its Incus bridge (incusbr0)" >&2; exit 1; }
getent hosts nodejs.org >/dev/null || { echo "this environment cannot look up nodejs.org; check DNS on its Incus bridge (incusbr0)" >&2; exit 1; }

missing=
for c in curl git; do command -v "$c" >/dev/null || missing="$missing $c"; done
if [ -n "$missing" ]; then
  command -v apt-get >/dev/null || { echo "this image has no apt-get and lacks:$missing" >&2; exit 1; }
  # IPv4 only: the bridge can hand out IPv6 addresses that lead nowhere, and
  # apt then fails on them rather than trying IPv4.
  apt=(apt-get -o Acquire::Retries=3 -o Acquire::ForceIPv4=true)
  "${apt[@]}" update -qq
  "${apt[@]}" install -y -qq ca-certificates $missing >/dev/null
fi

if ! node -e 'process.exit(+process.versions.node.split(".")[0] >= 22 ? 0 : 1)' 2>/dev/null; then
  case "$(uname -m)" in
    aarch64 | arm64) arch=arm64 ;;
    x86_64) arch=x64 ;;
    *) echo "unsupported architecture: $(uname -m)" >&2; exit 1 ;;
  esac
  base=https://nodejs.org/dist/latest-v22.x
  curl -fsSL --retry 3 "$base/SHASUMS256.txt" -o "$tmp/SHASUMS256.txt"
  file=$(awk '{print $2}' "$tmp/SHASUMS256.txt" | grep -E "^node-v[0-9.]+-linux-$arch\.tar\.gz$")
  echo "installing $file"
  curl -fsSL --retry 3 "$base/$file" -o "$tmp/$file"
  (cd "$tmp" && grep " $file\$" SHASUMS256.txt | sha256sum -c --quiet -)
  tar -xzf "$tmp/$file" -C /usr/local --strip-components=1 --no-same-owner \
    --exclude='*/CHANGELOG.md' --exclude='*/README.md' --exclude='*/LICENSE'
fi

npm=() cmds=(node)
if wants claude; then
  npm+=(@anthropic-ai/claude-code @agentclientprotocol/claude-agent-acp)
  cmds+=(claude claude-agent-acp)
fi
if wants codex; then
  npm+=(@openai/codex @agentclientprotocol/codex-acp)
  cmds+=(codex codex-acp)
fi
if [ ${#npm[@]} -gt 0 ]; then
  echo "installing ${npm[*]}"
  npm install -g --no-audit --no-fund --loglevel=error "${npm[@]}"
  npm cache clean --force >/dev/null 2>&1
fi

# The others are programs listed in the registry of the Agent Client Protocol,
# where their makers publish them. The list has a checksum for most.
if wants cursor || wants opencode || wants antigravity; then
  curl -fsSL --retry 3 https://cdn.agentclientprotocol.com/registry/v1/latest/registry.json -o "$tmp/registry.json"
fi
for agent in cursor opencode antigravity; do
  wants "$agent" || continue
  id=$agent
  [ "$agent" != antigravity ] || id=antigravity-acp # its name in the registry
  node -e '
    const [file, id] = process.argv.slice(1);
    const a = JSON.parse(require("fs").readFileSync(file)).agents.find((a) => a.id === id);
    const b = a?.distribution?.binary?.[process.arch === "arm64" ? "linux-aarch64" : "linux-x86_64"];
    if (!/^https:\/\/\S+\.tar\.gz$/.test(b?.archive ?? "")) throw new Error(`the registry has no Linux program for ${id}`);
    console.log([a.version, b.archive, b.cmd, b.sha256 ?? "-"].join(" "));
  ' "$tmp/registry.json" "$id" >"$tmp/agent"
  read -r version url cmd sum <"$tmp/agent"
  dir=/opt/cot-agents/$id
  if [ "$(cat "$dir/.version" 2>/dev/null)" != "$version" ]; then
    echo "installing $id $version"
    curl -fsSL --retry 3 "$url" -o "$tmp/agent.tar.gz"
    [ "$sum" = - ] || echo "$sum  $tmp/agent.tar.gz" | sha256sum -c --quiet -
    rm -rf "$dir.new"
    mkdir -p "$dir.new"
    tar -xzf "$tmp/agent.tar.gz" -C "$dir.new" --no-same-owner
    rm "$tmp/agent.tar.gz"
    chmod -R a+rX "$dir.new"
    echo "$version" >"$dir.new/.version"
    rm -rf "$dir"
    mv "$dir.new" "$dir"
  fi
  case $agent in
    cursor) ln -sfn "$dir/$cmd" /usr/local/bin/cursor-agent; cmds+=(cursor-agent) ;;
    opencode) ln -sfn "$dir/$cmd" /usr/local/bin/opencode; cmds+=(opencode) ;;
    antigravity)
      cmds+=(agy)
      # agy has no setting for where it keeps its login. In a session, Cot names
      # a directory in the user's vault, and agy's own one becomes a link to it.
      cat >"$tmp/agy" <<EOF
#!/bin/sh
export AGY_CLI_DISABLE_AUTO_UPDATE=true
d=\$HOME/.gemini/antigravity-cli
if [ -n "\${COT_ANTIGRAVITY_DIR:-}" ] && [ ! -L "\$d" ]; then
  mkdir -p "\$HOME/.gemini"
  [ ! -e "\$d" ] || mv "\$d" "\$d.before-cot"
  ln -s "\$COT_ANTIGRAVITY_DIR" "\$d"
fi
exec $dir/$cmd "\$@"
EOF
      install -m0755 "$tmp/agy" /usr/local/bin/agy ;;
  esac
done

for c in "${cmds[@]}"; do
  command -v "$c" >/dev/null || { echo "$c is not on PATH" >&2; exit 1; }
done
echo "the agents are ready"
