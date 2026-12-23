#!/usr/bin/env bash
# Installs, upgrades or reconfigures Cot on a Debian 12+ or Ubuntu 24.04+ machine.
#
#   curl -fsSL https://github.com/tuanna-hsp/cot/releases/latest/download/install.sh | sudo bash
#
# Pass options after `bash -s --`. Run it again at any time, with or without
# options: it upgrades, keeps every setting you do not name, and changes the
# ones you do. The same options twice change nothing.
#
#   --tailscale-hostname NAME             serve Cot in your tailnet as https://NAME.<tailnet>.ts.net
#   --no-tailscale                        stop serving it in your tailnet
#   --cloud                               run no sandboxes here (no Incus): sessions go to runners
#   --no-cloud                            run sandboxes here again
#   --set NAME[=VALUE]                    set any option of cotd, such as --set public-url=https://cot.example.com
#                                         or --set tailscale-funnel (see: cotd --help)
#   --unset NAME                          remove an option of cotd
#   --pool-size SIZE                      storage for sandboxes, default 30GiB; later runs can grow it
#   --runner --server URL --token TOKEN   make this machine a runner of a Cot elsewhere (again: join anew)
#   --version vX.Y.Z                      a given release instead of the latest
#   --yes                                 ask nothing (without options: only upgrade)
#   --uninstall                           remove the programs; keeps /etc/cot and /var/lib/cot
#
# Without options, in a terminal, it asks what to set up, or whether to change
# the settings of an installed Cot. cotd's options are kept in /etc/cot/cotd.env.
# It also works from an unpacked release archive: sudo ./install.sh
set -euo pipefail

REPO=tuanna-hsp/cot
PREFIX=/usr/local
ENV_FILE=/etc/cot/cotd.env
RUNNER_CONFIG=/etc/cot-runner/runner.json
RUNNER=""
VERSION=latest
POOL_SIZE=""
SERVER=""
TOKEN=""
UNINSTALL=""
YES=""
[ $# -eq 0 ] || YES=1 # options on the command line: ask nothing
EDITS=() # "set NAME[=VALUE]" or "unset NAME", in order

say() { printf '\033[1m==> %s\033[0m\n' "$*"; }
die() { printf 'install.sh: %s\n' "$*" >&2; exit 1; }
need() { if [ -z "${2:-}" ] || [ "${2#--}" != "$2" ]; then die "$1 needs a value"; fi; }

while [ $# -gt 0 ]; do
  case "$1" in
    --runner) RUNNER=1 ;;
    --server) need "$1" "${2:-}"; SERVER="$2"; shift ;;
    --token) need "$1" "${2:-}"; TOKEN="$2"; shift ;;
    --cloud) EDITS+=("set no-local-runner") ;;
    --no-cloud) EDITS+=("unset no-local-runner") ;;
    --tailscale-hostname) need "$1" "${2:-}"; EDITS+=("set tailscale-hostname=$2"); shift ;;
    --no-tailscale) EDITS+=("unset tailscale-hostname" "unset tailscale-funnel") ;;
    --set) need "$1" "${2:-}"; EDITS+=("set ${2#--}"); shift ;;
    --unset) need "$1" "${2:-}"; EDITS+=("unset ${2#--}"); shift ;;
    --pool-size) need "$1" "${2:-}"; POOL_SIZE="$2"; shift ;;
    --version) need "$1" "${2:-}"; VERSION="$2"; shift ;;
    --uninstall) UNINSTALL=1 ;;
    -y|--yes) YES=1 ;;
    -h|--help) sed -n '2,26p' "$0" 2>/dev/null | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) die "unknown option $1 (see the top of this script)" ;;
  esac
  shift
done

[ "$(id -u)" = 0 ] || die "run it as root: curl -fsSL ... | sudo bash"
[ "$(uname -s)" = Linux ] || die "Cot runs on Linux. On a Mac, see https://github.com/$REPO/blob/main/docs/install.md"
# A machine that is only a runner stays one when run again without options.
if [ -z "$RUNNER" ] && ! [ -e "$ENV_FILE" ] && [ -e "$RUNNER_CONFIG" ]; then RUNNER=1; fi

# flag NAME FLAGS: the value of --NAME in FLAGS ("" if it has none).
flag() {
  local name="$1" next="" f
  read -r -a f <<< "$2"
  for t in "${f[@]}"; do
    if [ -n "$next" ]; then printf '%s' "$t"; return; fi
    case "$t" in "--$name") next=1 ;; "--$name="*) printf '%s' "${t#*=}"; return ;; esac
  done
}
has_flag() { [[ " $2 " == *" --$1 "* || " $2 " == *" --$1="* ]]; }
env_flags() {
  [ -e "$ENV_FILE" ] || return 0
  sed -n -e 's/^COT_FLAGS="\(.*\)"[[:space:]]*$/\1/p' -e 's/^COT_FLAGS=\([^"]*\)$/\1/p' "$ENV_FILE" 2>/dev/null | tail -1
}

# Questions go to the terminal: under curl | bash, stdin is this script.
# ask VAR QUESTION [DEFAULT]
ask() {
  local answer
  if [ -n "${3:-}" ]; then printf '%s [%s]: ' "$2" "$3" >/dev/tty; else printf '%s: ' "$2" >/dev/tty; fi
  IFS= read -r answer </dev/tty || answer=""
  answer="${answer#"${answer%%[![:space:]]*}"}"
  answer="${answer%"${answer##*[![:space:]]}"}"
  printf -v "$1" '%s' "${answer:-${3:-}}"
}
yes_no() { # yes_no QUESTION DEFAULT(y|n)
  local a
  ask a "$1 (y/n)" "$2"
  case "$a" in [Yy]*) return 0 ;; *) return 1 ;; esac
}

GOOGLE_SECRET=""
if [ -z "$YES" ] && [ -z "$UNINSTALL" ] && { : </dev/tty; } 2>/dev/null; then
  CUR_FLAGS="$(env_flags)"
  CHANGE=1
  if [ -n "$RUNNER" ]; then
    say "This machine is a runner of $(sed -n 's/.*"server": *"\([^"]*\)".*/\1/p' "$RUNNER_CONFIG"). Upgrading it."
    yes_no "Join another Cot, or join again?" n || CHANGE=""
  elif [ -e "$ENV_FILE" ]; then
    say "Cot is installed with the options: $CUR_FLAGS. Upgrading it."
    yes_no "Change its settings too?" n || CHANGE=""
  fi
  if [ -n "$CHANGE" ]; then
    KIND=1
    has_flag no-local-runner "$CUR_FLAGS" && KIND=3
    if [ -n "$RUNNER" ]; then
      KIND=2
    elif ! [ -e "$ENV_FILE" ]; then
      printf '%s\n' "What will this machine be?" \
        "  1) Cot, running sessions on this machine" \
        "  2) a runner, running sessions for a Cot on another machine" \
        "  3) Cot in a cloud, running sessions only on runners (no Incus here)" >/dev/tty
      ask KIND "Choose" 1
    else
      ask KIND "Run sessions on this machine (1), or only on runners (3)?" "$KIND"
    fi
    case "$KIND" in
      2)
        RUNNER=1
        echo "An admin gets the address and a token from Settings → Runners → Add runner." >/dev/tty
        ask SERVER "Address of Cot, such as https://cot.example.ts.net" "$(sed -n 's/.*"server": *"\([^"]*\)".*/\1/p' "$RUNNER_CONFIG" 2>/dev/null)"
        while [ -z "$TOKEN" ]; do ask TOKEN "Join token"; done
        ;;
      3)
        EDITS+=("set no-local-runner")
        echo "People open Cot at a public https address and sign in with Google. Leave these empty to set them later." >/dev/tty
        ask v "Public address, such as https://cot.example.com" "$(flag public-url "$CUR_FLAGS")"
        if [ -n "$v" ]; then
          EDITS+=("set public-url=$v")
          has_flag public-listen "$CUR_FLAGS" || EDITS+=("set public-listen=127.0.0.1:7781")
        fi
        ask v "Google OAuth client ID" "$(flag google-client-id "$CUR_FLAGS")"
        if [ -n "$v" ]; then
          EDITS+=("set google-client-id=$v")
          printf 'Google client secret (empty: keep the saved one): ' >/dev/tty
          IFS= read -rs GOOGLE_SECRET </dev/tty || GOOGLE_SECRET=""
          echo >/dev/tty
        fi
        ;;
      1)
        EDITS+=("unset no-local-runner")
        ask v "Name in your tailnet, to open Cot from your other devices (empty: none)" "$(flag tailscale-hostname "$CUR_FLAGS")"
        if [ -n "$v" ]; then EDITS+=("set tailscale-hostname=$v"); else EDITS+=("unset tailscale-hostname" "unset tailscale-funnel"); fi
        CUR_POOL="$(incus storage get default size 2>/dev/null || true)"
        ask POOL_SIZE "Storage for sandboxes" "${CUR_POOL:-30GiB}"
        [ "$POOL_SIZE" != "$CUR_POOL" ] || POOL_SIZE=""
        ;;
      *) die "choose 1, 2 or 3" ;;
    esac
  fi
fi
if [ -n "$RUNNER" ]; then
  [ "${#EDITS[@]}" = 0 ] || die "a runner has no options of cotd; leave out --runner to change Cot itself"
  if { [ -n "$SERVER" ] || [ -n "$TOKEN" ] || ! [ -e "$RUNNER_CONFIG" ]; } && { [ -z "$SERVER" ] || [ -z "$TOKEN" ]; }; then
    die "--runner needs --server and --token: an admin gets both from Settings → Runners → Add runner"
  fi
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

# cotd's options: what is installed (or, the first time, the person who ran
# sudo as the first admin), with this run's changes applied.
FRESH=""
OLD_FLAGS=""
if [ -e "$ENV_FILE" ]; then
  OLD_FLAGS="$(env_flags)"
elif [ -z "$RUNNER" ]; then
  FRESH=1
  OLD_FLAGS="--bootstrap-admin ${SUDO_USER:-root}:${SUDO_UID:-0}"
fi
COTD_HELP="$("$SRC/bin/cotd" -h 2>&1 || true)"

# without NAME FLAGS...: the flags with every --NAME (and its value) taken out.
without() {
  local name="$1" out=() skip=""
  shift
  for t in "$@"; do
    if [ -n "$skip" ]; then
      skip=""
      [ "${t#-}" = "$t" ] && continue # the value of --NAME
    fi
    case "$t" in
      "--$name"|"-$name") skip=1; continue ;;
      "--$name="*|"-$name="*) continue ;;
    esac
    out+=("$t")
  done
  printf '%s ' "${out[@]}"
}

read -r -a FLAGS <<< "$OLD_FLAGS"
for e in "${EDITS[@]}"; do
  op="${e%% *}"
  arg="${e#* }"
  name="${arg%%=*}"
  # Unknown names would stop cotd from starting; old ones can still be removed.
  [ "$op" = unset ] || grep -qE -- "^ +-$name( |\$)" <<< "$COTD_HELP" || die "cotd has no option --$name (see: cotd --help)"
  read -r -a FLAGS <<< "$(without "$name" "${FLAGS[@]}")"
  if [ "$op" = set ]; then
    if [ "$arg" = "$name" ]; then
      FLAGS+=("--$name")
    else
      value="${arg#*=}"
      case "$value" in *[[:space:]\"\\]*|"") die "the value of --$name may not be empty or contain spaces, quotes or backslashes" ;; esac
      FLAGS+=("--$name" "$value")
    fi
  fi
done
NEW_FLAGS="${FLAGS[*]}"
CLOUD=""
has_flag no-local-runner "$NEW_FLAGS" && CLOUD=1

# Incus, its storage pool and the bridge. A cotd in a cloud needs none of it.
if [ -z "$CLOUD" ]; then
  # In a subshell: os-release sets VERSION too.
  OS="$( . /etc/os-release 2>/dev/null; echo "${ID:-} ${ID_LIKE:-}")"
  case "$OS" in
    *debian*|*ubuntu*) ;;
    *) die "installing Incus needs Debian 12+ or Ubuntu 24.04+; on another distribution, install Incus 6.0.7+ and run cotd by hand" ;;
  esac
  POOL_EXISTED=""
  command -v incus >/dev/null && incus storage show default >/dev/null 2>&1 && POOL_EXISTED=1
  [ -n "$POOL_EXISTED" ] || say "Preparing Incus (the first time takes a few minutes)"
  bash "$SRC/host-setup.sh" "${POOL_SIZE:-30GiB}" >/dev/null
  if [ -n "$POOL_EXISTED" ] && [ -n "$POOL_SIZE" ]; then
    say "Resizing the storage pool to $POOL_SIZE"
    incus storage set default size="$POOL_SIZE" || die "could not resize the storage pool; it can grow but not shrink"
  fi
fi

say "Installing Cot $NEW_VERSION"
RESTART=()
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
if [ -n "$CLOUD" ]; then
  # cotd.service needs Incus by default; a cloud cotd has none.
  sed -i -e '/^Requires=incus.service/d' -e 's/ incus.service//' /etc/systemd/system/cotd.service
fi

if [ -z "$RUNNER" ]; then
  [ -e "$ENV_FILE" ] || install -D -m0644 "$SRC/cotd.env" "$ENV_FILE"
  if [ -n "$FRESH" ] || [ "$NEW_FLAGS" != "$OLD_FLAGS" ]; then
    NEW="$NEW_FLAGS" awk '/^COT_FLAGS=/ { print "COT_FLAGS=\"" ENVIRON["NEW"] "\""; done = 1; next } { print } END { if (!done) print "COT_FLAGS=\"" ENVIRON["NEW"] "\"" }' \
      "$ENV_FILE" > "$ENV_FILE.new" && mv "$ENV_FILE.new" "$ENV_FILE"
  fi
  [ -n "$FRESH" ] || [ "$NEW_FLAGS" = "$OLD_FLAGS" ] || say "cotd's options are now: $NEW_FLAGS"
  if [ -n "$GOOGLE_SECRET" ]; then
    secret_file="$(flag google-client-secret-file "$NEW_FLAGS")"
    printf '%s\n' "$GOOGLE_SECRET" | install -D -m0600 /dev/stdin "${secret_file:-/etc/cot/google-client-secret}"
  fi
fi

if [ -z "$HAVE_SYSTEMD" ]; then
  say "Installed Cot $NEW_VERSION. This machine has no systemd, so start it yourself:"
  if [ -n "$RUNNER" ]; then
    if ! [ -e "$RUNNER_CONFIG" ] || [ -n "$TOKEN" ]; then echo "  cot-runner join --server $SERVER --token <token>"; fi
    echo "  cot-runner serve"
  else
    echo "  . $ENV_FILE && cotd \$COT_FLAGS"
  fi
  exit 0
fi
systemctl daemon-reload

if [ -n "$RUNNER" ]; then
  if [ -n "$TOKEN" ]; then
    say "Joining $SERVER"
    cot-runner join --server "$SERVER" --token "$TOKEN"
    RESTART+=(cot-runner)
  fi
  systemctl enable --now cot-runner
  case " ${RESTART[*]} " in *" cot-runner "*) systemctl restart cot-runner ;; esac
  say "This machine is a runner of $(sed -n 's/.*"server": *"\([^"]*\)".*/\1/p' "$RUNNER_CONFIG"). Logs: journalctl -u cot-runner"
  exit 0
fi

systemctl enable --now cotd
case " ${RESTART[*]} " in *" cotd "*) systemctl restart cotd ;; esac
for _ in $(seq 1 30); do [ -S /run/cot/cotd.sock ] && break; sleep 1; done
[ -S /run/cot/cotd.sock ] || die "cotd did not start; see: journalctl -u cotd"
say "Cot $NEW_VERSION is running"

# Next steps, the first time and when the way to reach Cot changed.
TS_NAME="$(flag tailscale-hostname "$NEW_FLAGS")"
OLD_TS="$(flag tailscale-hostname "$OLD_FLAGS")"
if [ -n "$CLOUD" ]; then
  [ -n "$FRESH" ] || [ "$NEW_FLAGS" != "$OLD_FLAGS" ] || exit 0
  cat <<EOF
For a TLS proxy, Google sign-in and runners, see
  https://github.com/$REPO/blob/main/docs/install.md#run-cot-in-a-cloud-with-runners-at-home
EOF
elif [ -n "$TS_NAME" ] && { [ "$TS_NAME" != "$OLD_TS" ] || [ -n "$FRESH" ]; }; then
  cat <<EOF
Approve the device in Tailscale: open the link in
  journalctl -u cotd | grep -m1 login.tailscale.com
then open https://$TS_NAME.<your tailnet>.ts.net and follow
  https://github.com/$REPO/blob/main/docs/install.md#3-say-who-you-are
EOF
elif [ -n "$FRESH" ]; then
  cat <<EOF
Open http://localhost:7780 on this machine, or from your computer through
  ssh -L 7780:localhost:7780 -L 7801:localhost:7801 $(hostname)
(7801 to 7810 show previews of the web apps in your sessions.)
To use it from anywhere in your tailnet, run this again with --tailscale-hostname cot.
EOF
fi
