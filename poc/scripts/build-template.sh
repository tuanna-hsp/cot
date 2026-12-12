#!/usr/bin/env bash
# Builds the PoC Template "myapp": the scripted equivalent of a maintainer
# configuring a Template interactively (Journey A).
#
#   - Debian 12 unprivileged container with nested Docker enabled
#   - Docker CE + compose plugin, a compose project (postgres + web on :3000),
#     images pre-pulled so clones start offline
#   - twinbox-agent installed as a systemd unit
#   - Optional: agent CLIs (gh, codex, claude) to check config-dir env support
#
# Usage: scripts/build-template.sh [template-name] [--with-clis]
set -euo pipefail

TPL="${1:-myapp}"
WITH_CLIS="${2:-}"
HERE="$(cd "$(dirname "$0")/.." && pwd)"

echo "==> building twinbox-agent"
(cd "$HERE" && CGO_ENABLED=0 go build -o bin/twinbox-agent ./cmd/twinbox-agent)

if ! incus info "$TPL" >/dev/null 2>&1; then
  echo "==> launching template $TPL"
  incus launch images:debian/12 "$TPL" \
    -c security.nesting=true \
    -c security.syscalls.intercept.mknod=true \
    -c security.syscalls.intercept.setxattr=true
  sleep 4
fi

# Environment-specific: this test host re-terminates TLS through a proxy, so the
# Template must trust that CA. (A real deployment behind a corporate TLS proxy
# needs the same thing - see poc/FINDINGS.md.)
if [ -f /root/.ccr/ca-bundle.crt ]; then
  incus file push -q /root/.ccr/ca-bundle.crt "$TPL/usr/local/share/ca-certificates/ccr-proxy.crt"
fi

incus exec "$TPL" -- bash -euo pipefail -c '
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq
  apt-get install -y -qq ca-certificates curl git openssh-server >/dev/null
  update-ca-certificates >/dev/null
  if ! command -v docker >/dev/null; then
    install -m0755 -d /etc/apt/keyrings
    curl -fsSL https://download.docker.com/linux/debian/gpg -o /etc/apt/keyrings/docker.asc
    echo "deb [signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/debian bookworm stable" \
      > /etc/apt/sources.list.d/docker.list
    apt-get update -qq
    apt-get install -y -qq docker-ce docker-ce-cli containerd.io docker-compose-plugin >/dev/null
  fi
  # Anonymous Docker Hub pulls are rate limited per public IP; every sandbox on
  # the box shares that IP. Use a pull-through mirror (see poc/FINDINGS.md).
  mkdir -p /etc/docker
  echo "{\"registry-mirrors\": [\"${DOCKER_MIRROR:-https://mirror.gcr.io}\"]}" > /etc/docker/daemon.json
  systemctl restart docker
  id dev >/dev/null 2>&1 || useradd -m -u 1000 -s /bin/bash -G docker dev

  mkdir -p /srv/app
  cat > /srv/app/compose.yml <<EOF
services:
  db:
    image: postgres:16-alpine
    environment: {POSTGRES_PASSWORD: dev}
    ports: ["5432:5432"]
  web:
    image: python:3.12-alpine
    command: python -m http.server 3000
    ports: ["3000:3000"]
EOF
  cd /srv/app && docker compose pull -q
'

echo "==> installing twinbox-agent"
incus file push -q "$HERE/bin/twinbox-agent" "$TPL/usr/local/bin/twinbox-agent.new" --mode 0755
incus exec "$TPL" -- mv /usr/local/bin/twinbox-agent.new /usr/local/bin/twinbox-agent
incus exec "$TPL" -- bash -c 'cat > /etc/systemd/system/twinbox-agent.service <<EOF
[Unit]
Description=Twinbox in-sandbox agent
After=local-fs.target

[Service]
ExecStart=/usr/local/bin/twinbox-agent
Restart=always

[Install]
WantedBy=multi-user.target
EOF
systemctl daemon-reload && systemctl enable twinbox-agent >/dev/null 2>&1 && systemctl restart twinbox-agent'

# Clone generalization (FR-1.6). The runner empties /etc/machine-id and drops
# /etc/twinbox/firstboot into a clone *before* its first start (Incus file API
# works on stopped instances). systemd then generates a fresh machine-id, and
# this unit regenerates SSH host keys and the Docker engine ID before those
# services start.
incus exec "$TPL" -- bash -c 'mkdir -p /etc/twinbox && cat > /etc/systemd/system/twinbox-firstboot.service <<EOF
[Unit]
Description=Twinbox clone generalization
ConditionPathExists=/etc/twinbox/firstboot
DefaultDependencies=no
After=local-fs.target
Before=ssh.service docker.service containerd.service twinbox-agent.service

[Service]
Type=oneshot
ExecStart=/bin/sh -c "rm -f /etc/ssh/ssh_host_*key* && ssh-keygen -A && rm -f /var/lib/docker/engine-id && rm -f /etc/twinbox/firstboot"

[Install]
WantedBy=multi-user.target
EOF
systemctl daemon-reload && systemctl enable twinbox-firstboot >/dev/null 2>&1'

if [ "$WITH_CLIS" = "--with-clis" ]; then
  echo "==> installing agent CLIs (gh, codex, claude)"
  incus exec "$TPL" -- bash -euo pipefail -c '
    export DEBIAN_FRONTEND=noninteractive NODE_EXTRA_CA_CERTS=/etc/ssl/certs/ca-certificates.crt
    apt-get install -y -qq gh >/dev/null
    if ! command -v node >/dev/null || [ "$(node -p "process.versions.node.split(\".\")[0]")" -lt 20 ]; then
      curl -fsSL https://deb.nodesource.com/setup_22.x | bash - >/dev/null
      apt-get install -y -qq nodejs >/dev/null
    fi
    npm install -g --silent @openai/codex @anthropic-ai/claude-code
  '
fi

echo "==> template $TPL ready"
