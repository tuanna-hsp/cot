#!/usr/bin/env bash
# Prepares an Ubuntu 24.04 / Debian 12 host (or Lima VM) for Twinbox:
#   - Incus LTS 6.0.x from the Zabbly repository (Ubuntu's own 6.0.0 package
#     fails idmapped-mount detection on recent kernels - see poc/FINDINGS.md)
#   - btrfs loop-backed storage pool, Template bridge (incusbr0)
#   - starts incusd via systemd when available, otherwise in the background
# twinboxd creates the sandbox bridge (twbxbr0), its ACL and the nftables guard
# at startup. Afterwards: `make install` and
#   systemctl enable --now twinboxd   (edit --bootstrap-admin in the unit first)
#
# Usage: sudo scripts/host-setup/host-setup.sh [pool-size, default 30GiB]
set -euo pipefail

POOL_SIZE="${1:-30GiB}"
export DEBIAN_FRONTEND=noninteractive

apt-get update -qq
apt-get install -y -qq curl ca-certificates btrfs-progs nftables >/dev/null

if ! [ -x /opt/incus/bin/incusd ]; then
  install -m0755 -d /etc/apt/keyrings
  curl -fsSL https://pkgs.zabbly.com/key.asc -o /etc/apt/keyrings/zabbly.asc
  cat > /etc/apt/sources.list.d/zabbly-incus-lts-6.0.sources <<EOF
Enabled: yes
Types: deb
URIs: https://pkgs.zabbly.com/incus/lts-6.0
Suites: $(. /etc/os-release && echo "$VERSION_CODENAME")
Components: main
Architectures: $(dpkg --print-architecture)
Signed-By: /etc/apt/keyrings/zabbly.asc
EOF
  apt-get update -qq
  apt-get install -y -qq incus >/dev/null
fi

getent group incus-admin >/dev/null || groupadd incus-admin
grep -q '^root:' /etc/subuid || echo "root:1000000:1000000000" >> /etc/subuid
grep -q '^root:' /etc/subgid || echo "root:1000000:1000000000" >> /etc/subgid

if ! incus info >/dev/null 2>&1; then
  if [ "$(ps -p 1 -o comm=)" = "systemd" ]; then
    systemctl enable --now incus.socket incus.service
  else
    mkdir -p /var/log/incus
    nohup /opt/incus/lib/systemd/incusd --group incus-admin --logfile /var/log/incus/incusd.log \
      >/var/log/incus/stdout.log 2>&1 &
  fi
  for _ in $(seq 1 30); do incus info >/dev/null 2>&1 && break; sleep 1; done
fi

if ! incus storage show default >/dev/null 2>&1; then
  cat <<EOF | incus admin init --preseed
storage_pools:
- name: default
  driver: btrfs
  config:
    size: ${POOL_SIZE}
networks:
- name: incusbr0
  type: bridge
  config:
    ipv4.address: 10.77.0.1/24
    ipv4.nat: "true"
    ipv6.address: none
profiles:
- name: default
  devices:
    root: {path: /, pool: default, type: disk}
    eth0: {name: eth0, network: incusbr0, type: nic}
EOF
fi

incus version
echo "host ready: now run make install and start twinboxd"
