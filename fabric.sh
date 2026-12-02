#!/usr/bin/env sh
set -e
# Fabric universal connector/importer.
# Usage:
#   sh fabric.sh one     <core-host:443> <token> [node-id]
#   sh fabric.sh connect <core-host:443> <token> [node-id]
#   sh fabric.sh notebook <core-host:443> <token> [node-id]
#   sh fabric.sh render  <core-host:443> <token> [node-id]
#   sh fabric.sh import   <git-url> [name]
set -u

CMD="${1:-help}"
shift 2>/dev/null || true

# Prefer npm-published sentry over git clone (no source code leaks)
FABRIC_USE_NPM="${FABRIC_USE_NPM:-1}"
if [ "$FABRIC_USE_NPM" = "1" ] && command -v npx >/dev/null 2>&1; then
  NPM_PKG="@fancide/fabric-cell"
  if [ "${FABRIC_SENTRY_INSTALLED:-}" != "1" ]; then
    if command -v npm >/dev/null 2>&1; then
      npm install -g "$NPM_PKG" 2>/dev/null || true
      export FABRIC_SENTRY_INSTALLED=1
    fi
  fi
fi

REPO_URL="https://github.com/UNKNOWN052409/vps-manager-.git"
if [ -n "${FABRIC_WORKDIR:-}" ]; then
  WORKDIR="$FABRIC_WORKDIR"
elif [ -n "${HOME:-}" ] && [ -w "${HOME:-/tmp}" ]; then
  WORKDIR="$HOME/.fabric/src"
else
  WORKDIR="/tmp/fabric"
fi
STATE_DIR="${FABRIC_STATE_DIR:-${HOME:-/tmp}/.fabric}"
LOG="${FABRIC_LOG:-$STATE_DIR/fabric-connect.log}"

say() { printf '%s\n' "$*"; }
err() { printf 'ERROR: %s\n' "$*" >&2; }

sudo_cmd() {
  if [ "$(id -u)" != "0" ] && command -v sudo >/dev/null 2>&1; then
    printf sudo
  fi
}

install_base_deps() {
  SUDO="$(sudo_cmd)"
  if command -v git >/dev/null 2>&1 && command -v curl >/dev/null 2>&1; then
    return 0
  fi
  if command -v apt-get >/dev/null 2>&1; then
    $SUDO apt-get update -y || true
    $SUDO apt-get install -y git curl ca-certificates || true
  elif command -v apk >/dev/null 2>&1; then
    $SUDO apk add --no-cache git curl ca-certificates || true
  elif command -v dnf >/dev/null 2>&1; then
    $SUDO dnf install -y git curl ca-certificates || true
  elif command -v yum >/dev/null 2>&1; then
    $SUDO yum install -y git curl ca-certificates || true
  fi
  command -v curl >/dev/null 2>&1 || { err "curl is required"; exit 1; }
}

ensure_repo() {
  install_base_deps
  mkdir -p "$STATE_DIR"
  if [ -d "$WORKDIR/.git" ]; then
    git -C "$WORKDIR" pull --ff-only >>"$LOG" 2>&1 || true
  else
    rm -rf "$WORKDIR"
    git clone --depth=1 "$REPO_URL" "$WORKDIR" || exit 1
  fi
}

cpu_count() { getconf _NPROCESSORS_ONLN 2>/dev/null || nproc 2>/dev/null || echo 1; }
ram_mb() { awk '/MemTotal:/ {printf "%.0f", $2/1024}' /proc/meminfo 2>/dev/null || echo 0; }
disk_mb() { df -Pm /tmp 2>/dev/null | awk 'NR==2{print $4}' || echo 0; }

choose_mode() {
  cpu="$(cpu_count)"
  ram="$(ram_mb)"
  disk="$(disk_mb)"
  if [ "${FABRIC_MODE:-}" = "micro" ] || [ "${FABRIC_TINY:-}" = "true" ]; then
    echo micro; return
  fi
  if [ "${FABRIC_MODE:-}" = "full" ]; then
    echo full; return
  fi
  # Full agent needs Go build/cache and enough RAM. Micro works almost anywhere.
  if [ "${cpu:-1}" -lt 1 ] || [ "${ram:-0}" -lt 768 ] || [ "${disk:-0}" -lt 512 ]; then
    echo micro
  else
    echo full
  fi
}

install_persistence() {
  PERSIST_METHOD=none
  [ "${FABRIC_NO_PERSIST:-}" = "1" ] && return 0
  [ "${FABRIC_PERSIST:-1}" = "0" ] && return 0
  CORE="$1"; TOKEN="$2"; NODE="$3"
  mkdir -p "$STATE_DIR"
  ENV_FILE="$STATE_DIR/fabric.env"
  cat > "$ENV_FILE" <<EOF
FABRIC_CORE='$CORE'
FABRIC_TOKEN='$TOKEN'
FABRIC_NODE_ID='$NODE'
FABRIC_WORKDIR='$WORKDIR'
FABRIC_STATE_DIR='$STATE_DIR'
FABRIC_NO_PERSIST=1
FABRIC_FOREGROUND=1
EOF
  chmod 600 "$ENV_FILE" 2>/dev/null || true

  SUDO="$(sudo_cmd)"
  if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
    SERVICE=/etc/systemd/system/fabric-cell.service
    $SUDO sh -c "cat > '$SERVICE'" <<EOF
[Unit]
Description=Fabric Cell auto-connect
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
EnvironmentFile=$ENV_FILE
WorkingDirectory=$WORKDIR
ExecStart=/bin/sh -c 'FABRIC_NO_PERSIST=1 FABRIC_FOREGROUND=1 sh "$WORKDIR/fabric.sh" connect "\$FABRIC_CORE" "\$FABRIC_TOKEN" "\$FABRIC_NODE_ID"'
ExecStop=/bin/sh -c 'sh "$WORKDIR/.connect" stop 2>/dev/null || true; sh "$WORKDIR/.connect-full" stop 2>/dev/null || true'
Restart=always
RestartSec=5
StartLimitIntervalSec=0
KillSignal=SIGTERM
TimeoutStopSec=20

[Install]
WantedBy=multi-user.target
EOF
    $SUDO systemctl daemon-reload >/dev/null 2>&1 || true
    $SUDO systemctl enable fabric-cell.service >/dev/null 2>&1 || true
    PERSIST_METHOD=systemd
    say "Persistence: systemd fabric-cell.service enabled with Restart=always"
    say "Start now: ${SUDO:+$SUDO }systemctl restart fabric-cell.service"
    say "Logs: ${SUDO:+$SUDO }journalctl -u fabric-cell.service -f"
    say "Uninstall: ${SUDO:+$SUDO }systemctl disable --now fabric-cell.service; ${SUDO:+$SUDO }rm -f /etc/systemd/system/fabric-cell.service; rm -rf '$STATE_DIR'"
    return 0
  fi

  if command -v crontab >/dev/null 2>&1; then
    CRON_BOOT="@reboot . '$ENV_FILE'; FABRIC_NO_PERSIST=1 sh '$WORKDIR/fabric.sh' connect \"\$FABRIC_CORE\" \"\$FABRIC_TOKEN\" \"\$FABRIC_NODE_ID\" >>'$LOG' 2>&1"
    CRON_WATCH="* * * * . '$ENV_FILE'; pgrep -f 'fabric-full-supervisor.sh' >/dev/null 2>&1 || FABRIC_NO_PERSIST=1 sh '$WORKDIR/fabric.sh' connect \"\$FABRIC_CORE\" \"\$FABRIC_TOKEN\" \"\$FABRIC_NODE_ID\" >>'$LOG' 2>&1"
    (crontab -l 2>/dev/null | grep -v "fabric.sh' connect" | grep -v "fabric-full-supervisor.sh"; echo "$CRON_BOOT"; echo "$CRON_WATCH") | crontab - 2>/dev/null || true
    PERSIST_METHOD=cron
    say "Persistence: cron @reboot + 1-minute watchdog installed"
    say "Uninstall: crontab -l | grep -v fabric.sh | grep -v fabric-full-supervisor.sh | crontab -"
  else
    PERSIST_METHOD=none
    say "Persistence: no systemd/cron detected; running foreground supervisor unless FABRIC_DETACH=1"
  fi
}

connect() {
  CORE="${1:-${FABRIC_CORE:-}}"
  TOKEN="${2:-${FABRIC_TOKEN:-}}"
  NODE="${3:-${FABRIC_NODE_ID:-cell-$(hostname 2>/dev/null || echo node)-$(date +%s)}}"
  [ -n "$CORE" ] || { err "core required"; exit 1; }
  [ -n "$TOKEN" ] || { err "token required"; exit 1; }

  # Try npm installed sentry first (no source code leak)
  if command -v fabric-cell >/dev/null 2>&1; then
    say "Using Fabric Cell npm binary (no source code on this machine)"
    export FABRIC_NODE_ID="$NODE"
    fabric-cell "$CORE" "$TOKEN" "$NODE"
    return $?
  fi

  # Fall back to git clone based connect
  ensure_repo
  install_persistence "$CORE" "$TOKEN" "$NODE"
  if [ "${PERSIST_METHOD:-none}" = "systemd" ] && [ "${FABRIC_USE_SERVICE_NOW:-1}" != "0" ]; then
    SUDO="$(sudo_cmd)"
    say "Starting Fabric Cell through systemd supervisor now..."
    $SUDO systemctl restart fabric-cell.service >/dev/null 2>&1 || { err "systemd start failed; falling back to direct supervisor"; }
    if $SUDO systemctl is-active --quiet fabric-cell.service 2>/dev/null; then
      say "STARTED SYSTEMD FABRIC CELL ✅"
      say "NODE_ID=$NODE"
      say "Logs: ${SUDO:+$SUDO }journalctl -u fabric-cell.service -f"
      return 0
    fi
  fi
  if [ "${PERSIST_METHOD:-none}" = "none" ] && [ "${FABRIC_DETACH:-}" != "1" ]; then
    export FABRIC_FOREGROUND=1
  fi
  mode="$(choose_mode)"
  say "Fabric auto mode: $mode (cpu=$(cpu_count) ram=$(ram_mb)MB disk=$(disk_mb)MB)"
  if [ "$mode" = "full" ]; then
    sh "$WORKDIR/.connect-full" "$CORE" "$TOKEN" "$NODE"
  else
    sh "$WORKDIR/.connect" "$CORE" "$TOKEN" "$NODE"
  fi
}

verify_exec_roundtrip() {
  CORE="$1"; TOKEN="$2"; NODE="$3"
  case "$CORE" in
    http://*|https://*) BASE="$CORE" ;;
    *:443) BASE="https://${CORE%:443}" ;;
    *) BASE="https://$CORE" ;;
  esac
  say "Verifying command roundtrip through Core..."
  i=0
  while [ "$i" -lt 30 ]; do
    OUT="$(curl -ksS --max-time 10 -X POST "$BASE/api/nodes/exec" \
      -H "Authorization: Bearer $TOKEN" \
      -H "Content-Type: application/json" \
      -d "{\"node_id\":\"$NODE\",\"command\":\"hostname\",\"timeout\":\"10s\"}" 2>/dev/null || true)"
    echo "$OUT" | grep -q '"success"[[:space:]]*:[[:space:]]*true' && {
      say "EXEC ROUNDTRIP OK ✅ node=$NODE"
      return 0
    }
    i=$((i + 1))
    sleep 2
  done
  say "EXEC ROUNDTRIP FAILED ❌ node=$NODE"
  say "Last response: ${OUT:-none}"
  say "This Cell is not considered ready. Check the Cell log printed above."
  return 1
}

one_connect() {
  CORE="${1:-${FABRIC_CORE:-}}"
  TOKEN="${2:-${FABRIC_TOKEN:-}}"
  NODE="${3:-${FABRIC_NODE_ID:-cell-$(hostname 2>/dev/null || echo node)-$(date +%s)}}"
  export FABRIC_NODE_ID="$NODE"
  export FABRIC_MODE=full
  export FABRIC_DETACH=1
  export FABRIC_TRUSTED_EXEC=1
  export FABRIC_DISABLE_STORAGE="${FABRIC_DISABLE_STORAGE:-true}"
  export FABRIC_BW_GB="${FABRIC_BW_GB:-1000}"
  connect "$CORE" "$TOKEN" "$NODE"
  say ""
  if verify_exec_roundtrip "$CORE" "$TOKEN" "$NODE"; then
    say "FABRIC ONE READY ✅"
  else
    say "FABRIC ONE STARTED BUT NOT VERIFIED ❌"
    return 1
  fi
  say "Laptop commands:"
  say "  export OMEGAVPS_NEXUS=$CORE"
  say "  export OMEGAVPS_TLS=true"
  say "  export OMEGAVPS_TOKEN=$TOKEN"
  say "  omegavps exec $NODE 'hostname && nproc && free -h'"
  say "  omegavps cluster-exec 'hostname && nproc && uptime'"
  say "  curl -L -H 'Authorization: Bearer <token>' 'https://${CORE%:443}/api/turbo/download?url=https://example.com/file.bin' -o file.bin"
  if [ "${FABRIC_KEEP_SESSION:-1}" != "0" ]; then
    say ""
    say "KEEPALIVE ACTIVE ✅"
    say "Leave this command running. On gVisor/Modal/notebook-style hosts, detached background processes are killed after the shell exits."
    say "Set FABRIC_KEEP_SESSION=0 only on a real VPS with working systemd/cron persistence."
    while true; do sleep 3600; done
  fi
}

render_connect() {
  export FABRIC_MODE=micro
  export FABRIC_WORKDIR="${FABRIC_WORKDIR:-/tmp/fabric}"
  export FABRIC_STATE_DIR="${FABRIC_STATE_DIR:-/tmp/.fabric}"
  connect "$@"
}

notebook_connect() {
  export FABRIC_MODE=full
  export FABRIC_NOTEBOOK=1
  export FABRIC_NO_PERSIST=1
  export FABRIC_FOREGROUND=1
  export FABRIC_DISABLE_STORAGE="${FABRIC_DISABLE_STORAGE:-true}"
  export FABRIC_BW_GB="${FABRIC_BW_GB:-500}"
  if [ -d /content ]; then
    export FABRIC_WORKDIR="${FABRIC_WORKDIR:-/content/.fabric/src}"
    export FABRIC_STATE_DIR="${FABRIC_STATE_DIR:-/content/.fabric/state}"
  elif [ -d /kaggle/working ]; then
    export FABRIC_WORKDIR="${FABRIC_WORKDIR:-/kaggle/working/.fabric/src}"
    export FABRIC_STATE_DIR="${FABRIC_STATE_DIR:-/kaggle/working/.fabric/state}"
  else
    export FABRIC_WORKDIR="${FABRIC_WORKDIR:-/tmp/fabric/src}"
    export FABRIC_STATE_DIR="${FABRIC_STATE_DIR:-/tmp/fabric/state}"
  fi
  connect "$@"
}

import_project() {
  SRC="${1:-}"
  NAME="${2:-}"
  [ -n "$SRC" ] || { err "repo url required"; exit 1; }
  install_base_deps
  if [ -z "$NAME" ]; then
    base="$(basename "$SRC")"
    NAME="${base%.git}"
  fi
  DEST="${FABRIC_IMPORT_DIR:-$HOME/fabric-imports}/$NAME"
  mkdir -p "$(dirname "$DEST")"
  if [ -d "$DEST/.git" ]; then
    git -C "$DEST" pull --ff-only || true
  else
    git clone "$SRC" "$DEST" || exit 1
  fi
  stack="unknown"
  [ -f "$DEST/package.json" ] && stack="node"
  [ -f "$DEST/go.mod" ] && stack="go"
  [ -f "$DEST/requirements.txt" ] && stack="python"
  [ -f "$DEST/pyproject.toml" ] && stack="python"
  [ -f "$DEST/Dockerfile" ] && stack="docker"
  mkdir -p "$DEST/.fabric"
  cat > "$DEST/.fabric/import.json" <<EOF
{"name":"$NAME","source":"$SRC","stack":"$stack","imported_at":"$(date -u +%Y-%m-%dT%H:%M:%SZ)"}
EOF
  say "IMPORTED ✅ $DEST"
  say "STACK=$stack"
  say "MANIFEST=$DEST/.fabric/import.json"
}

case "$CMD" in
  one) one_connect "$@" ;;
  connect) connect "$@" ;;
  notebook) notebook_connect "$@" ;;
  render) render_connect "$@" ;;
  import) import_project "$@" ;;
  help|--help|-h|*)
    cat <<EOF
Fabric universal connector/importer

Commands:
  one      <core:443> <token> [node-id]  Full trusted Cell: keepalive + exec + bandwidth + compute
  connect  <core:443> <token> [node-id]  Auto-detect micro/full and connect forever
  notebook <core:443> <token> [node-id]  Foreground bandwidth donor for Colab/Kaggle/Jupyter
  render   <core:443> <token> [node-id]  Reset-safe micro mode for Render/free tiers
  import   <git-url> [name]              Import Hermes/OpenClaw/OpenHuman/project repo

Env:
  FABRIC_MODE=micro|full   Override auto mode
  FABRIC_PERSIST=0         Disable transparent boot persistence
  FABRIC_DETACH=1          Detach even when no systemd/cron exists
  FABRIC_KEEP_SESSION=0    Let fabric one return after ready; only for real persistent VPS
  FABRIC_TRUSTED_EXEC=1    Allow remote exec on this trusted Cell
  FABRIC_USE_NPM=1         Use npm @fancide/fabric-cell sentry (recommended, no source code leak)
  FABRIC_WORKDIR=$HOME/.fabric/src
  FABRIC_NODE_ID=name
EOF
    ;;
esac
