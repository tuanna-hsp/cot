#!/usr/bin/env bash
# Install the Claude Code and Codex ACP adapters (and Node 22) for all users of
# a Debian/Ubuntu template. Run it as root inside the template, then snapshot:
#
#   twinbox template shell myapp -- bash -c "$(cat scripts/template/install-agents.sh)"
#   twinbox snapshot create myapp --notes "agent adapters"
#
# It installs software only. Never log in to anything in a template.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }

missing=
for c in curl git; do command -v "$c" >/dev/null || missing="$missing $c"; done
if [ -n "$missing" ]; then
  apt-get update -qq
  apt-get install -y -qq ca-certificates $missing >/dev/null
fi

if ! node -e 'process.exit(+process.versions.node.split(".")[0] >= 22 ? 0 : 1)' 2>/dev/null; then
  case "$(uname -m)" in
    aarch64 | arm64) arch=arm64 ;;
    x86_64) arch=x64 ;;
    *) echo "unsupported architecture: $(uname -m)" >&2; exit 1 ;;
  esac
  base=https://nodejs.org/dist/latest-v22.x
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  curl -fsSL "$base/SHASUMS256.txt" -o "$tmp/SHASUMS256.txt"
  file=$(awk '{print $2}' "$tmp/SHASUMS256.txt" | grep -E "^node-v[0-9.]+-linux-$arch\.tar\.gz$")
  echo "installing $file"
  curl -fsSL "$base/$file" -o "$tmp/$file"
  (cd "$tmp" && grep " $file\$" SHASUMS256.txt | sha256sum -c --quiet -)
  tar -xzf "$tmp/$file" -C /usr/local --strip-components=1 --no-same-owner \
    --exclude='*/CHANGELOG.md' --exclude='*/README.md' --exclude='*/LICENSE'
fi

npm install -g --no-audit --no-fund --loglevel=error \
  @agentclientprotocol/claude-agent-acp @agentclientprotocol/codex-acp

for c in node claude-agent-acp codex-acp; do
  command -v "$c" >/dev/null || { echo "$c is not on PATH" >&2; exit 1; }
done
echo "ready: node $(node --version), claude-agent-acp, codex-acp"
