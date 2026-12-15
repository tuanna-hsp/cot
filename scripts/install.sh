#!/usr/bin/env bash
# Installs or upgrades Cot on a Debian 12+ or Ubuntu 24.04+ machine.
#
#   curl -fsSL https://github.com/tuanna-hsp/cot/releases/latest/download/install.sh | sudo bash
#
# Pass options after `bash -s --`:
#
#   --runner --server URL --token TOKEN   make this machine a runner of a Cot elsewhere
#   --cloud                               a cotd that runs no sandboxes itself (no Incus)
#   --tailscale-hostname NAME             serve Cot in your tailnet as https://NAME.<tailnet>.ts.net
#   --pool-size SIZE                      storage for sandboxes, default 30GiB (first install only)
#   --version vX.Y.Z                      a given release instead of the latest
#   --uninstall                           remove the programs; keeps /etc/cot and /var/lib/cot
#
# Run it again to upgrade: it keeps /etc/cot/cotd.env and restarts what runs.
# It also works from an unpacked release archive: sudo ./install.sh
set -euo pipefail

REPO=tuanna-hsp/cot
PREFIX=/usr/local
MODE=""
VERSION=latest
POOL_SIZE=30GiB
TS_NAME=""
SERVER=""
TOKEN=""
UNINSTALL=""

say() { printf '\033[1m==> %s\033[0m\n' "$*"; }
die() { printf 'install.sh: %s\n' "$*" >&2; exit 1; }

while [ $# -gt 0 ]; do
  case "$1" in
    --runner) MODE=runner ;;
    --cloud) MODE=cloud ;;
    --server) SERVER="${2:?--server needs the address of Cot}"; shift ;;
    --token) TOKEN="${2:?--token needs the join token}"; shift ;;
    --tailscale-hostname) TS_NAME="${2:?--tailscale-hostname needs a name}"; shift ;;
    --pool-size) POOL_SIZE="${2:?--pool-size needs a size such as 100GiB}"; shift ;;
    --version) VERSION="${2:?--version needs a tag such as v0.1.0}"; shift ;;
    --uninstall) UNINSTALL=1 ;;
    -h|--help) sed -n '2,17p' "$0" 2>/dev/null | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) die "unknown option $1 (see the top of this script)" ;;
  esac
  shift
done

[ "$(id -u)" = 0 ] || die "run it as root: curl -fsSL ... | sudo bash"
# An upgrade keeps what the machine already is.
if [ -z "$MODE" ]; then
  if grep -q '^COT_FLAGS=.*--no-local-runner' /etc/cot/cotd.env 2>/dev/null; then MODE=cloud
  elif ! [ -e /etc/cot/cotd.env ] && [ -e /etc/cot-runner/runner.json ]; then MODE=runner
  else MODE=server; fi
fi
[ "$(uname -s)" = Linux ] || die "Cot runs on Linux. On a Mac, see https://github.com/$REPO/blob/main/docs/deploy.md"
if [ "$MODE" = runner ] && ! [ -e /etc/cot-runner/runner.json ] && { [ -z "$SERVER" ] || [ -z "$TOKEN" ]; }; then
  die "--runner needs --server and --token: an admin gets both from Settings → Runners → Add runner"
fi
HAVE_SYSTEMD=""
[ "$(ps -p 1 -o comm= 2>/dev/null)" = systemd ] && HAVE_SYSTEMD=1

if [ -n "$UNINSTALL" ]; then
  if [ -n "$HAVE_SYSTEMD" ]; then
    systemctl disable --now cotd 2>/dev/null || true
    systemctl disable --now cot-runner 2>/dev/null || true
  fi
  rm -f "$PREFIX/bin/cotd" "$PREFIX/bin/cot" "$PREFIX/bin/cot-runner" /usr/lib/cot/cot-agent \
    /etc/systemd/system/cotd.service /etc/systemd/system/cot-runner.service
  [ -n "$HAVE_SYSTEMD" ] && systemctl daemon-reload
  say "Removed Cot. Its data is still in /var/lib/cot and /etc/cot, and its sandboxes in Incus."
  exit 0
fi

# Use the files next to this script when it runs from an unpacked archive,
# otherwise download the archive for this machine.
SRC=""
HERE="$(cd "$(dirname "${BASH_SOURCE[0]:-.}")" 2>/dev/null && pwd)" || HERE=""
if [ -n "$HERE" ] && [ -x "$HERE/bin/cotd" ] && [ -x "$HERE/lib/cot-agent" ]; then
  SRC="$HERE"
else
  case "$(uname -m)" in
    x86_64|amd64) ARCH=amd64 ;;
    aarch64|arm64) ARCH=arm64 ;;
    *) die "no release for $(uname -m); build from source as in the README" ;;
  esac
  command -v curl >/dev/null || { apt-get update -qq && apt-get install -y -qq curl ca-certificates >/dev/null; }
  if [ -n "${COT_RELEASE_URL:-}" ]; then
    URL="$COT_RELEASE_URL" # a mirror, or a local server in tests
  elif [ "$VERSION" = latest ]; then
    URL="https://github.com/$REPO/releases/latest/download"
  else
    URL="https://github.com/$REPO/releases/download/$VERSION"
  fi
  TMP="$(mktemp -d)"
  trap 'rm -rf "$TMP"' EXIT
  say "Downloading Cot ($VERSION, $ARCH)"
  curl -fsSL -o "$TMP/cot_linux_$ARCH.tar.gz" "$URL/cot_linux_$ARCH.tar.gz" ||
    die "could not download $URL/cot_linux_$ARCH.tar.gz; check the version and your network"
  curl -fsSL -o "$TMP/SHA256SUMS" "$URL/SHA256SUMS" || die "could not download $URL/SHA256SUMS"
  (cd "$TMP" && grep " cot_linux_$ARCH.tar.gz\$" SHA256SUMS | sha256sum -c --quiet -) ||
    die "the download does not match its checksum; try again"
  tar -C "$TMP" -xzf "$TMP/cot_linux_$ARCH.tar.gz"
  SRC="$TMP/cot_linux_$ARCH"
fi
NEW_VERSION="$(cat "$SRC/VERSION" 2>/dev/null || echo unknown)"

# Incus, its storage pool and the bridge. A cotd in a cloud needs none of it.
if [ "$MODE" != cloud ]; then
  # In a subshell: os-release sets VERSION too.
  OS="$( . /etc/os-release 2>/dev/null; echo "${ID:-} ${ID_LIKE:-}")"
  case "$OS" in
    *debian*|*ubuntu*) ;;
    *) die "installing Incus needs Debian 12+ or Ubuntu 24.04+; on another distribution, install Incus 6.0.7+ and run cotd by hand" ;;
  esac
  say "Preparing Incus (the first time takes a few minutes)"
  bash "$SRC/host-setup.sh" "$POOL_SIZE"
fi

say "Installing Cot $NEW_VERSION"
RESTART=()
FRESH=""
[ -e /etc/cot/cotd.env ] || FRESH=1
if [ -n "$HAVE_SYSTEMD" ]; then
  for s in cotd cot-runner; do
    systemctl is-active --quiet "$s" 2>/dev/null && RESTART+=("$s")
  done
fi
install -D -m0755 "$SRC/bin/cotd" "$PREFIX/bin/cotd"
install -D -m0755 "$SRC/bin/cot" "$PREFIX/bin/cot"
install -D -m0755 "$SRC/bin/cot-runner" "$PREFIX/bin/cot-runner"
install -D -m0755 "$SRC/lib/cot-agent" /usr/lib/cot/cot-agent
install -D -m0644 "$SRC/systemd/cotd.service" /etc/systemd/system/cotd.service
install -D -m0644 "$SRC/systemd/cot-runner.service" /etc/systemd/system/cot-runner.service

if [ "$MODE" != runner ] && ! [ -e /etc/cot/cotd.env ]; then
  # The person who ran sudo becomes the first admin.
  ADMIN_NAME="${SUDO_USER:-root}"
  ADMIN_UID="${SUDO_UID:-0}"
  FLAGS="--bootstrap-admin $ADMIN_NAME:$ADMIN_UID"
  [ -n "$TS_NAME" ] && FLAGS="$FLAGS --tailscale-hostname $TS_NAME"
  [ "$MODE" = cloud ] && FLAGS="$FLAGS --no-local-runner"
  install -D -m0644 "$SRC/cotd.env" /etc/cot/cotd.env
  sed -i "s|^COT_FLAGS=.*|COT_FLAGS=\"$FLAGS\"|" /etc/cot/cotd.env
elif [ -n "$TS_NAME" ] && ! grep -q '^COT_FLAGS=.*--tailscale-hostname' /etc/cot/cotd.env; then
  sed -i "s|^COT_FLAGS=\"\(.*\)\"|COT_FLAGS=\"\1 --tailscale-hostname $TS_NAME\"|" /etc/cot/cotd.env
  RESTART+=(cotd)
fi
if [ "$MODE" = cloud ]; then
  # cotd.service needs Incus by default; a cloud cotd has none.
  sed -i -e '/^Requires=incus.service/d' -e 's/ incus.service//' /etc/systemd/system/cotd.service
fi

if [ -z "$HAVE_SYSTEMD" ]; then
  say "Installed Cot $NEW_VERSION. This machine has no systemd, so start it yourself:"
  if [ "$MODE" = runner ]; then
    echo "  cot-runner join --server $SERVER --token <token> && cot-runner serve"
  else
    echo "  . /etc/cot/cotd.env && cotd \$COT_FLAGS"
  fi
  exit 0
fi
systemctl daemon-reload

if [ "$MODE" = runner ]; then
  if ! [ -e /etc/cot-runner/runner.json ]; then
    say "Joining $SERVER"
    cot-runner join --server "$SERVER" --token "$TOKEN"
  fi
  systemctl enable --now cot-runner
  case " ${RESTART[*]} " in *" cot-runner "*) systemctl restart cot-runner ;; esac
  say "This machine is now a runner of $SERVER. Logs: journalctl -u cot-runner"
  exit 0
fi

systemctl enable --now cotd
case " ${RESTART[*]} " in *" cotd "*) systemctl restart cotd ;; esac
for _ in $(seq 1 30); do [ -S /run/cot/cotd.sock ] && break; sleep 1; done
[ -S /run/cot/cotd.sock ] || die "cotd did not start; see: journalctl -u cotd"

say "Cot $NEW_VERSION is running"
[ -z "$FRESH" ] && [ -z "$TS_NAME" ] && exit 0
if [ "$MODE" = cloud ]; then
  cat <<EOF
Next, put a TLS proxy and Google sign-in in front of it, then add runners:
  https://github.com/$REPO/blob/main/docs/deploy.md#run-cot-in-a-cloud-with-runners-at-home
EOF
elif [ -n "$TS_NAME" ]; then
  cat <<EOF
Approve the device in Tailscale: open the link in
  journalctl -u cotd | grep -m1 login.tailscale.com
then open https://$TS_NAME.<your tailnet>.ts.net and follow
  https://github.com/$REPO/blob/main/docs/deploy.md#3-say-who-you-are
EOF
else
  cat <<EOF
Open http://localhost:7780 on this machine, or from your computer through
  ssh -L 7780:localhost:7780 $(hostname)
To use it from anywhere in your tailnet, run this again with --tailscale-hostname cot.
Options: /etc/cot/cotd.env (then: systemctl restart cotd)
EOF
fi
