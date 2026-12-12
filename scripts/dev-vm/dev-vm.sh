#!/usr/bin/env bash
# Run Twinbox on macOS: Linux twinboxd + Incus in a Lima VM, web UI in your
# browser at http://localhost:7780.
#
#   scripts/dev-vm/dev-vm.sh up      create/start the VM, build, (re)start twinboxd
#   scripts/dev-vm/dev-vm.sh sync    rebuild after code changes and restart twinboxd
#   scripts/dev-vm/dev-vm.sh shell   shell in the VM (run `twinbox ...` there)
#   scripts/dev-vm/dev-vm.sh stop | delete | logs
#
# Needs Lima (brew install lima) and Node 22+ on the Mac for the UI build.
# Identity: the UI identifies you by the VM account that owns the connection.
# Lima forwards localhost:7780 through its guest agent, which runs as root, so
# the first admin (named after your Mac account) is bootstrapped as uid 0. In
# the VM, `sudo twinbox ...` is then the same user.
set -euo pipefail
cd "$(dirname "$0")/../.."
REPO=$PWD
VM=${TWINBOX_VM:-twinbox}
BUILD=/var/tmp/twinbox-build
vm() { limactl shell --workdir / "$VM" "$@"; }

build_web() {
  if [ ! -f internal/web/dist/index.html ] || [ -n "${REBUILD_WEB:-}" ] || [ -n "$(find apps/web/src -newer internal/web/dist/index.html -print -quit 2>/dev/null)" ]; then
    echo "==> building the web UI"
    (cd apps/web && npm ci --no-audit --no-fund >/dev/null && npm run build >/dev/null)
    touch internal/web/dist/.gitkeep
  fi
}

create_vm() {
  if limactl list -q 2>/dev/null | grep -qx "$VM"; then return; fi
  echo "==> creating the VM (first run downloads Ubuntu and Incus; a few minutes)"
  local y; y=$(mktemp -t twinbox-lima).yaml
  sed "s#__REPO__#$REPO#g" scripts/dev-vm/twinbox.lima.yaml >"$y"
  limactl create --name "$VM" --tty=false "$y"
  rm -f "$y"
}

start_vm() {
  [ "$(limactl list --format '{{.Status}}' "$VM")" = "Running" ] || limactl start --tty=false "$VM"
}

sync() {
  build_web
  echo "==> building and installing in the VM"
  local user uid=0
  user=$(id -un | tr 'A-Z._' 'a-z--' | sed 's/[^a-z0-9-]//g; s/^[^a-z]*//' | cut -c1-30)
  [ -n "$user" ] || user=admin
  vm sudo env PATH="/usr/local/go/bin:$PATH" bash -euc "
    cd '$REPO'
    make BIN=$BUILD install
    install -d /etc/systemd/system/twinboxd.service.d
    printf '[Service]\nExecStart=\nExecStart=/usr/local/bin/twinboxd --bootstrap-admin %s:%s --web-listen 127.0.0.1:7780\n' '$user' '$uid' \
      >/etc/systemd/system/twinboxd.service.d/dev.conf
    systemctl daemon-reload
    systemctl enable twinboxd >/dev/null 2>&1
    systemctl restart twinboxd
  "
  for _ in $(seq 1 30); do
    code=$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:7780/api/v1/whoami || true)
    [ "$code" = 200 ] && break
    sleep 1
  done
  echo "whoami -> HTTP $code"
  if [ "$code" != 200 ]; then
    curl -s http://127.0.0.1:7780/api/v1/whoami || true
    echo
    echo "twinboxd logs: scripts/dev-vm/dev-vm.sh logs" >&2
    return 1
  fi
  echo "==> ready: open http://localhost:7780"
}

case "${1:-up}" in
  up)     create_vm; start_vm; sync ;;
  sync)   sync ;;
  shell)  shift; limactl shell "$VM" "$@" ;;
  logs)   vm sudo journalctl -u twinboxd -n 100 --no-pager ;;
  stop)   limactl stop "$VM" ;;
  delete) limactl delete -f "$VM" ;;
  *) sed -n 2,12p "$0"; exit 2 ;;
esac
