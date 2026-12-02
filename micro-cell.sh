#!/usr/bin/env sh
set -e
# Fabric Micro Cell — ultra-small HTTP polling Cell for reset-prone/tiny providers.
# Transparent/removable: kill this process or remove provider startup command/env.
set -u

CORE="${FABRIC_CORE:-${CORE:-}}"
TOKEN="${FABRIC_TOKEN:-${TOKEN:-}}"
NODE_ID="${FABRIC_NODE_ID:-${NODE_ID:-micro-$(hostname 2>/dev/null || echo node)-$(date +%s)}}"
GROUP="${FABRIC_GROUP:-${GROUP:-default}}"
INTERVAL="${FABRIC_INTERVAL:-3}"
ALLOWLIST="${FABRIC_ALLOWLIST:-uptime,hostname,uname -a,id,pwd,date,df -h,free -m,whoami,true}"

if [ -z "$CORE" ] || [ -z "$TOKEN" ]; then
  echo "FABRIC_CORE and FABRIC_TOKEN are required" >&2
  exit 1
fi

case "$CORE" in
  http://*|https://*) BASE="${CORE%/}" ;;
  *:443) BASE="https://${CORE%/}" ;;
  *) BASE="http://${CORE%/}" ;;
esac

need() {
  command -v "$1" >/dev/null 2>&1 || { echo "missing dependency: $1" >&2; exit 1; }
}
need curl
need sh

json_post() {
  path="$1"
  data="$2"
  curl -fsS --max-time 20 -H 'Content-Type: application/json' -d "$data" "$BASE$path"
}

b64() {
  if base64 --help 2>&1 | grep -q -- '-w'; then
    base64 -w0
  else
    base64 | tr -d '\n'
  fi
}

is_allowed() {
  cmd="$1"
  oldifs="$IFS"
  IFS=','
  for allowed in $ALLOWLIST; do
    [ "$cmd" = "$allowed" ] && { IFS="$oldifs"; return 0; }
  done
  IFS="$oldifs"
  return 1
}

heartbeat() {
  up="$(cut -d. -f1 /proc/uptime 2>/dev/null || echo 0)"
  ram="$(awk '/MemTotal:/ {printf "%.0f", $2/1024}' /proc/meminfo 2>/dev/null || echo 0)"
  dfout="$(df -Pm /tmp 2>/dev/null | awk 'NR==2{print $4" "$2}' || echo '0 0')"
  free_disk="$(echo "$dfout" | awk '{print $1}')"
  total_disk="$(echo "$dfout" | awk '{print $2}')"
  if [ -r /etc/os-release ]; then
    # shellcheck disable=SC1091
    distro="$(. /etc/os-release && echo "${PRETTY_NAME:-linux}")"
  else
    distro="$(uname -s)"
  fi
  arch="$(uname -m 2>/dev/null || echo unknown)"
  json_post /api/micro/heartbeat "{\"node_id\":\"$NODE_ID\",\"token\":\"$TOKEN\",\"group\":\"$GROUP\",\"platform\":\"linux\",\"distro\":\"$distro micro\",\"arch\":\"$arch\",\"uptime\":$up,\"ram_total\":$ram,\"disk_free\":$free_disk,\"disk_total\":$total_disk}" >/dev/null 2>&1 || true
}

send_result() {
  cmd_id="$1"
  success="$2"
  output="$3"
  out_b64="$(printf '%s' "$output" | b64)"
  json_post /api/micro/result "{\"node_id\":\"$NODE_ID\",\"token\":\"$TOKEN\",\"cmd_id\":\"$cmd_id\",\"success\":$success,\"output_b64\":\"$out_b64\"}" >/dev/null 2>&1 || true
}

echo "Fabric Micro Cell starting: $NODE_ID -> $BASE"

while true; do
  heartbeat
  resp="$(json_post /api/micro/poll "{\"node_id\":\"$NODE_ID\",\"token\":\"$TOKEN\"}" 2>/dev/null || true)"
  cmd_id="$(printf '%s' "$resp" | sed -n 's/.*"cmd_id":"\([^"]*\)".*/\1/p')"
  command="$(printf '%s' "$resp" | sed -n 's/.*"command":"\([^"]*\)".*/\1/p')"
  if [ -n "$cmd_id" ] && [ -n "$command" ]; then
    if is_allowed "$command"; then
      output="$(sh -c "$command" 2>&1)"
      code=$?
      if [ "$code" -eq 0 ]; then
        send_result "$cmd_id" true "$output"
      else
        send_result "$cmd_id" false "$output"
      fi
    else
      send_result "$cmd_id" false "micro-cell denied command: $command"
    fi
  fi
  sleep "$INTERVAL"
done
