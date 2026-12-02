#!/usr/bin/env bash
# shellcheck disable=SC2015,SC2034,SC1091,SC2012,SC2329
# SC2015: A && B || C pattern used intentionally (chain failure catches)
# SC2034: vars used across functions, shellcheck cross-scope detection is incomplete
# SC1091: sourced env files not present at analysis time
# SC2012: ls | awk pattern for file sizes — acceptable for display output
# SC2329: indirect invocation via eval/function pointers
# ══════════════════════════════════════════════════════════════════════
# Fabric by Fancide — Universal Compute OS
#   ek command jo DUNIYA KE HAR COMPUTER/VPS pe compute fabric banayegi
#
# Usage:
#
#   # Create a mesh (control machine)
#   curl -fsSL ...omegavps.sh | bash -s -- --serve [--domain mesh.example.com] [--cf-token TOKEN]
#
#   # Join a mesh (any VPS/computer)
#   curl -fsSL ...omegavps.sh | bash -s -- join <INVITE_CODE>
#
#   # Install CLI only
#   curl -fsSL ...omegavps.sh | bash -s -- --client
#
#   # 30-day reset recovery (reconnects using saved config)
#   curl -fsSL ...omegavps.sh | bash -s -- --recover
#
# ══════════════════════════════════════════════════════════════════════
set -euo pipefail

# ── Colors ──
RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'; CYAN='\033[0;36m'; BOLD='\033[1m'; NC='\033[0m'
info()  { echo -e "${CYAN}  ⓘ${NC} $1"; }
ok()    { echo -e "${GREEN}  ✓${NC} $1"; }
warn()  { echo -e "${YELLOW}  ⚠${NC} $1"; }
err()   { echo -e "${RED}  ✗${NC} $1"; }
header(){ echo -e "${BOLD}$1${NC}"; }
hr()    { echo -e "${CYAN}  ─────────────────────────────────────────────${NC}"; }

# ── Global Vars ──
MODE="agent"
NEXUS_ADDR=""
AUTH_TOKEN=""
NODE_ID=""
GROUP="default"
ROLE="member"
INVITE_CODE=""
INVITE_EXPIRES="0"
INVITE_SIGNING_KEY=""
RECOVERY_INVITE=""
CLOUDFLARE_DOMAIN=""
CLOUDFLARE_TOKEN=""
FABRIC_TUNNEL_NAME=""
FABRIC_RELAY_URL="${FABRIC_RELAY_URL:-}"
FABRIC_RELAY_SECRET="${FABRIC_RELAY_SECRET:-}"
FABRIC_RELAY_SHORT_ID=""
QUICK_TUNNEL="false"
CORE_ORIGIN_SCHEME="https"
GITHUB_RAW="https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master"
GITHUB_RELEASE="https://github.com/UNKNOWN052409/vps-manager-/releases/latest/download"
LOCAL_INSTALL_DIR="${HOME}/.omegavps"
ROOT_INSTALL_DIR="/opt/omegavps"
INSTALL_DIR="$LOCAL_INSTALL_DIR"

# ══════════════════════════════════════════════════════════════════════
# ENCODING / CRYPTO HELPERS
# ══════════════════════════════════════════════════════════════════════

b64url_encode_stdin() {
  if base64 --help 2>&1 | grep -q -- '-w'; then
    base64 -w0 | tr '+/' '-_' | tr -d '=\n'
  else
    base64 | tr '+/' '-_' | tr -d '=\n'
  fi
}

b64url_decode() {
  local s="$1"
  local pad=$(( (4 - ${#s} % 4) % 4 ))
  s="${s}$(printf '%*s' "$pad" '' | tr ' ' '=')"
  printf '%s' "$s" | tr '_-' '/+' | base64 -d 2>/dev/null
}

hex_encode() {
  # portable hex encode from stdin
  od -A n -t x1 -v | tr -d ' \n'
}

download_verified_release() {
  local asset="$1"
  local dest="$2"
  local tmp_sum tmp_dir tmp_asset

  if ! command -v curl &>/dev/null || ! command -v sha256sum &>/dev/null; then
    return 1
  fi
  tmp_sum="$(mktemp 2>/dev/null || echo /tmp/fabric-sha256sums.$$)"
  tmp_dir="$(mktemp -d 2>/dev/null || echo /tmp/fabric-download.$$)"
  mkdir -p "$tmp_dir"
  tmp_asset="${tmp_dir}/${asset}"

  if ! curl -fsSL -o "$tmp_sum" "${GITHUB_RELEASE}/SHA256SUMS" 2>/dev/null; then
    rm -rf "$tmp_sum" "$tmp_dir"
    return 1
  fi
  if ! grep -E "[[:space:]]${asset}$" "$tmp_sum" > "${tmp_sum}.one"; then
    rm -rf "$tmp_sum" "${tmp_sum}.one" "$tmp_dir"
    return 1
  fi
  if ! curl -fsSL -o "$tmp_asset" "${GITHUB_RELEASE}/${asset}" 2>/dev/null; then
    rm -rf "$tmp_sum" "${tmp_sum}.one" "$tmp_dir"
    return 1
  fi
  (cd "$tmp_dir" && sha256sum -c "${tmp_sum}.one" >/dev/null 2>&1) || {
    rm -rf "$tmp_sum" "${tmp_sum}.one" "$tmp_dir"
    return 1
  }
  mv "$tmp_asset" "$dest"
  rm -rf "$tmp_sum" "${tmp_sum}.one" "$tmp_dir"
  chmod +x "$dest" 2>/dev/null || true
  return 0
}

# ══════════════════════════════════════════════════════════════════════
# INVITE CODE (SIGNED)
# ══════════════════════════════════════════════════════════════════════
# Format: ovps1.base64(payload).base64(hmac-sha256(payload, key))
# Payload: nexus=xxx|group=xxx|role=xxx|expires=unix|uid=random6
# Join token is NOT embedded in the invite. It is redeemed once from Nexus.

make_invite() {
  local nexus="$1"
  local _unused_join_secret="$2" # backward-compatible call-site slot; never embedded
  local group="${3:-default}"
  local role="${4:-member}"
  local expires="${5:-0}"
  local signing_key="${6:-}"
  local uid="${7:-}"
  local payload signature encoded

  if [ -z "$uid" ]; then
    uid="$(date +%s | tail -c 6)$(shuf -i 100-999 -n 1 2>/dev/null || echo $RANDOM)"
  fi
  if [ "$expires" = "0" ]; then
    # Default: 7 days from now
    expires=$(($(date +%s) + 604800))
  fi

  payload="nexus=${nexus}|group=${group}|role=${role}|expires=${expires}|uid=${uid}"

  if [ -z "$signing_key" ]; then
    err "Invite signing key missing"
    exit 1
  fi
  if ! command -v openssl &>/dev/null; then
    err "openssl is required to create signed invites"
    exit 1
  fi
  signature=$(printf '%s' "$payload" | openssl dgst -sha256 -hmac "$signing_key" -binary | b64url_encode_stdin 2>/dev/null || echo "")

  encoded=$(printf '%s' "$payload" | b64url_encode_stdin)

  if [ -z "$signature" ]; then
    err "Could not sign invite"
    exit 1
  fi
  printf 'ovps1.%s.%s' "$encoded" "$signature"
}

verify_invite_hmac() {
  # Returns 0 if valid, 1 if invalid, 2 if expired
  local payload="$1"
  local sig_b64="$2"
  local key="$3"
  local expected_hex computed_hex

  if [ -z "$key" ] || [ -z "$sig_b64" ]; then
    return 1
  fi

  expected_hex=$(b64url_decode "$sig_b64" | od -A n -t x1 -v | tr -d ' \n' 2>/dev/null || echo "")
  if [ -z "$expected_hex" ]; then
    return 1
  fi

  if command -v openssl &>/dev/null; then
    computed_hex=$(printf '%s' "$payload" | openssl dgst -sha256 -hmac "$key" -binary | od -A n -t x1 -v | tr -d ' \n' 2>/dev/null || echo "")
    if [ -z "$computed_hex" ]; then
      return 1
    fi
    if [ "$computed_hex" = "$expected_hex" ]; then
      return 0
    fi
  fi
  return 1
}

parse_invite_payload() {
  local payload="$1"
  local kv key val
  IFS='|' read -ra parts <<< "$payload"
  for kv in "${parts[@]}"; do
    key="${kv%%=*}"
    val="${kv#*=}"
    case "$key" in
      nexus)  NEXUS_ADDR="$val" ;;
      token)
        err "Legacy token-bearing invite rejected"
        exit 1
        ;;
      group)  GROUP="$val" ;;
      role)   ROLE="$val" ;;
      expires)
        INVITE_EXPIRES="$val"
        if [ "$INVITE_EXPIRES" -gt 0 ] && [ "$(date +%s)" -gt "$INVITE_EXPIRES" ]; then
          err "Invite expired!"
          exit 1
        fi
        ;;
      uid)    INVITE_UID="$val" ;;
    esac
  done
}

parse_invite() {
  local raw="$1"
  local encoded payload sig_b64 signing_key

  # Strip URL prefix if present
  raw="${raw#https://*/i/}"
  raw="${raw#http://*/i/}"
  raw="${raw#join }"
  raw="${raw#join}"

  local parts_str sig
  # Split by dots
  IFS='.' read -ra parts <<< "$raw"
  if [ "${#parts[@]}" -lt 2 ] || [ "${parts[0]}" != "ovps1" ]; then
    err "Invalid invite format. Expected: ovps1.<payload>[.<signature>]"
    exit 1
  fi

  encoded="${parts[1]}"
  payload="$(b64url_decode "$encoded" || true)"
  if [ -z "$payload" ]; then
    err "Could not decode invite payload"
    exit 1
  fi

  if [ "${#parts[@]}" -ne 3 ] || [ -z "${parts[2]}" ]; then
    err "Unsigned invites are rejected"
    exit 1
  fi

  parse_invite_payload "$payload"
  NEXUS_ADDR="$(normalize_nexus_addr "$NEXUS_ADDR")"
}

normalize_nexus_addr() {
  local u="$1"
  u="${u#http://}"
  u="${u#https://}"
  u="${u%%/*}"
  if ! echo "$u" | grep -q ':'; then
    u="${u}:443"
  fi
  printf '%s' "$u"
}

nexus_http_base() {
  local addr="$1"
  local hostport="${addr#http://}"
  hostport="${hostport#https://}"
  hostport="${hostport%%/*}"
  if echo "$addr" | grep -q '^http://'; then
    printf 'http://%s' "$hostport"
  elif echo "$addr" | grep -q '^https://'; then
    printf 'https://%s' "$hostport"
  elif echo "$hostport" | grep -Eq ':(80|9090|9091|9092)$'; then
    printf 'http://%s' "$hostport"
  else
    printf 'https://%s' "$hostport"
  fi
}

redeem_invite() {
  if [ -z "${INVITE_CODE:-}" ]; then
    return 0
  fi
  if [ -n "${AUTH_TOKEN:-}" ]; then
    return 0
  fi
  if ! command -v curl &>/dev/null; then
    err "curl is required to redeem invite"
    exit 1
  fi
  local base resp line key val
  base="$(nexus_http_base "$NEXUS_ADDR")"
  info "Redeeming one-time invite with Nexus..."
  resp="$(printf '%s' "$INVITE_CODE" | curl -fsS --connect-timeout 15 --max-time 45 -X POST --data-binary @- "$base/api/invites/redeem")" || {
    err "Invite redemption failed at $base"
    exit 1
  }
  while IFS= read -r line; do
    case "$line" in
      NEXUS_ADDR=*) eval "$line" ;;
      AUTH_TOKEN=*) eval "$line" ;;
      GROUP=*) eval "$line" ;;
      ROLE=*) eval "$line" ;;
      INVITE_UID=*) eval "$line" ;;
      RECOVERY_INVITE=*) eval "$line" ;;
    esac
  done <<< "$resp"
  if [ -z "${AUTH_TOKEN:-}" ]; then
    err "Nexus did not return a join token"
    exit 1
  fi
  NEXUS_ADDR="$(normalize_nexus_addr "$NEXUS_ADDR")"
  ok "Invite redeemed"
}

# ══════════════════════════════════════════════════════════════════════
# CLOUDFLARE NAMED TUNNEL SETUP
# ══════════════════════════════════════════════════════════════════════

setup_cloudflare_tunnel() {
  local tunnel_name="$1"
  local nexus_port="$2"
  local domain="$3"
  local cf_token="$4"

  if ! command -v cloudflared &>/dev/null; then
    warn "cloudflared not installed. Installing..."
    if command -v curl &>/dev/null; then
      curl -fsSL https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-amd64 -o /tmp/cloudflared 2>/dev/null && \
        chmod +x /tmp/cloudflared && install /tmp/cloudflared /usr/local/bin/cloudflared 2>/dev/null && \
        ok "cloudflared installed" || warn "cloudflared install failed"
    fi
  fi

  if ! command -v cloudflared &>/dev/null; then
    warn "Need cloudflared for named tunnel. Install: https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/"
    return 1
  fi

  # Try login if needed — check if already authenticated
  local authed=false
  if [ -n "$cf_token" ]; then
    # Use API token directly
    export TUNNEL_TOKEN="$cf_token"
    authed=true
  elif [ -f "$HOME/.cloudflared/cert.pem" ]; then
    authed=true
  else
    info "Need Cloudflare login for named tunnel..."
    warn "Run 'cloudflared login' in another terminal, then restart --serve"
    warn "Or provide --cf-token <API_TOKEN>"
    return 1
  fi

  # Create named tunnel
  info "Creating Cloudflare tunnel: $tunnel_name"
  local creds_file="${LOCAL_INSTALL_DIR}/cloudflared-${tunnel_name}.json"

  if cloudflared tunnel list 2>/dev/null | grep -q "$tunnel_name"; then
    ok "Tunnel '$tunnel_name' already exists"
  else
    cloudflared tunnel create "$tunnel_name" 2>&1 | grep -v "Warning" || {
      warn "Tunnel create failed. Continuing with existing..."
    }
    # Find creds
    local default_creds="$HOME/.cloudflared/$tunnel_name.json"
    if [ -f "$default_creds" ]; then
      cp "$default_creds" "$creds_file"
    fi
  fi

  # Route DNS if domain provided
  if [ -n "$domain" ]; then
    local zone="${domain#*.}"
    info "Routing $domain → tunnel..."
    cloudflared tunnel route dns "$tunnel_name" "$domain" 2>&1 || \
      warn "DNS route failed. Configure manually: cloudflared tunnel route dns $tunnel_name $domain"
    CLOUDFLARE_DOMAIN="$domain"
  else
    err "Permanent Fabric Link needs --domain <your.domain>."
    err "Cloudflare quick tunnels cannot provide stable URLs. Use --quick-tunnel only for development."
    return 1
  fi

  # Write config for the tunnel. Core is TLS-on by default; cloudflared verifies
  # the public edge cert and skips verification only for the local self-signed origin.
  cat > "${LOCAL_INSTALL_DIR}/config.yml" << CFEOF
tunnel: $tunnel_name
credentials-file: $creds_file
ingress:
  - hostname: $CLOUDFLARE_DOMAIN
    service: ${CORE_ORIGIN_SCHEME:-https}://localhost:$nexus_port
    originRequest:
      noTLSVerify: true
  - service: http_status:404
CFEOF

  ok "Cloudflare tunnel configured: $CLOUDFLARE_DOMAIN"
  return 0
}

fabric_default_tunnel_name() {
  local host
  host="$(hostname 2>/dev/null | tr '[:upper:]' '[:lower:]' | tr -dc 'a-z0-9-' | head -c 20 || echo fabric)"
  [ -n "$host" ] || host="fabric"
  printf 'fabric-%s' "$host"
}

fabric_generate_short_id() {
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex 4
  else
    dd if=/dev/urandom bs=4 count=1 2>/dev/null | od -A n -t x1 -v | tr -d ' \n'
  fi
}

fabric_relay_public_url() {
  local relay="$1" short_id="$2" host scheme
  relay="${relay%/}"
  scheme="${relay%%://*}"
  host="${relay#*://}"
  host="${host%%/*}"
  [ -n "$scheme" ] && [ "$scheme" != "$host" ] || scheme="https"
  printf '%s://r%s.%s' "$scheme" "$short_id" "$host"
}

register_fabric_relay() {
  local relay="$1" short_id="$2" backend_url="$3"
  [ -n "$relay" ] || return 1
  [ -n "$short_id" ] || return 1
  [ -n "$backend_url" ] || return 1
  if [ -n "${FABRIC_RELAY_SECRET:-}" ]; then
    curl -fsSL -X POST "${relay%/}/api/tunnel/register" \
      -H "Content-Type: application/json" \
      -H "Authorization: Bearer ${FABRIC_RELAY_SECRET}" \
      -d "{\"shortId\":\"${short_id}\",\"tunnelUrl\":\"${backend_url}\"}" \
      >/dev/null
  else
    curl -fsSL -X POST "${relay%/}/api/tunnel/register" \
      -H "Content-Type: application/json" \
      -d "{\"shortId\":\"${short_id}\",\"tunnelUrl\":\"${backend_url}\"}" \
      >/dev/null
  fi
}

save_tunnel_profile() {
  mkdir -p "$LOCAL_INSTALL_DIR"
  cat > "${LOCAL_INSTALL_DIR}/tunnel.env" << TUNEOF
FABRIC_TUNNEL_NAME=${FABRIC_TUNNEL_NAME}
FABRIC_RELAY_URL=${FABRIC_RELAY_URL}
FABRIC_RELAY_SECRET=${FABRIC_RELAY_SECRET}
FABRIC_RELAY_SHORT_ID=${FABRIC_RELAY_SHORT_ID}
CLOUDFLARE_DOMAIN=${CLOUDFLARE_DOMAIN}
CORE_ORIGIN_SCHEME=${CORE_ORIGIN_SCHEME}
TUNNEL_TYPE=${TUNNEL_TYPE:-cloudflare-named}
TUNEOF
  chmod 600 "${LOCAL_INSTALL_DIR}/tunnel.env" 2>/dev/null || true
}

load_tunnel_profile() {
  if [ -f "${LOCAL_INSTALL_DIR}/tunnel.env" ]; then
    # shellcheck disable=SC1090
    source "${LOCAL_INSTALL_DIR}/tunnel.env" 2>/dev/null || true
    return 0
  fi
  return 1
}

start_cloudflare_tunnel() {
  local tunnel_name="$1"
  local config_file="${LOCAL_INSTALL_DIR}/config.yml"

  if [ ! -f "$config_file" ]; then
    return 1
  fi

  info "Starting Cloudflare named tunnel: $tunnel_name"
  nohup cloudflared tunnel --config "$config_file" run "$tunnel_name" > "${DATA_DIR}/tunnel.log" 2>&1 &
  local pid=$!
  echo "$pid" > "${DATA_DIR}/tunnel.pid"

  # Wait for it to connect
  sleep 5
  if kill -0 "$pid" 2>/dev/null; then
    ok "Named tunnel started (PID: $pid)"
    return 0
  else
    warn "Named tunnel failed to start"
    return 1
  fi
}

# ══════════════════════════════════════════════════════════════════════
# ARGUMENT PARSING
# ══════════════════════════════════════════════════════════════════════

for arg in "$@"; do
  case "$arg" in
    --serve|--server|--nexus) MODE="serve" ;;
    --client|--cli)           MODE="client" ;;
    --recover|--rejoin)       MODE="recover" ;;
    --domain)                 EXPECT_DOMAIN=true ;;
    --cf-token)               EXPECT_CF_TOKEN=true ;;
    --link|--tunnel-name)     EXPECT_TUNNEL_NAME=true ;;
    --relay-url)              EXPECT_RELAY_URL=true ;;
    --relay-secret)           EXPECT_RELAY_SECRET=true ;;
    --quick-tunnel)           QUICK_TUNNEL="true" ;;
    --help|-h)                MODE="help" ;;
    join|--join)              MODE="agent"; EXPECT_JOIN=true ;;
    *)
      if [ "${EXPECT_DOMAIN:-false}" = true ]; then
        CLOUDFLARE_DOMAIN="$arg"; EXPECT_DOMAIN=false
      elif [ "${EXPECT_CF_TOKEN:-false}" = true ]; then
        CLOUDFLARE_TOKEN="$arg"; EXPECT_CF_TOKEN=false
      elif [ "${EXPECT_TUNNEL_NAME:-false}" = true ]; then
        FABRIC_TUNNEL_NAME="$arg"; EXPECT_TUNNEL_NAME=false
      elif [ "${EXPECT_RELAY_URL:-false}" = true ]; then
        FABRIC_RELAY_URL="$arg"; EXPECT_RELAY_URL=false
      elif [ "${EXPECT_RELAY_SECRET:-false}" = true ]; then
        FABRIC_RELAY_SECRET="$arg"; EXPECT_RELAY_SECRET=false
      elif [ "${EXPECT_JOIN:-false}" = true ]; then
        INVITE_CODE="$arg"; EXPECT_JOIN=false
      elif [ -z "$NEXUS_ADDR" ]; then NEXUS_ADDR="$arg"
      elif [ -z "$AUTH_TOKEN" ]; then AUTH_TOKEN="$arg"
      elif [ -z "$NODE_ID" ]; then NODE_ID="$arg"
      else GROUP="$arg"
      fi
      ;;
  esac
done

# If join invite provided, parse signed claim then redeem once for join token
if [ -n "$INVITE_CODE" ]; then
  parse_invite "$INVITE_CODE"
  redeem_invite
fi

# ══════════════════════════════════════════════════════════════════════
# HELP
# ══════════════════════════════════════════════════════════════════════

if [ "$MODE" = "help" ] || { [ -t 0 ] && [ "$#" -eq 0 ]; }; then
  echo ""
  echo -e "${BOLD}${CYAN}  ╔══════════════════════════════════════════════╗${NC}"
  echo -e "${BOLD}${CYAN}  ║       Fabric by Fancide — Compute OS        ║${NC}"
  echo -e "${BOLD}${CYAN}  ║       Intent → Capability → Execution       ║${NC}"
  echo -e "${BOLD}${CYAN}  ╚══════════════════════════════════════════════╝${NC}"
  echo ""
  echo -e "  ${BOLD}USAGE${NC}"
  echo ""
  echo -e "  ${YELLOW}── CREATE FABRIC CORE ──${NC}"
  echo "    curl -fsSL ...omegavps.sh | bash -s -- --serve --domain core.example.com --link main"
  echo "    curl -fsSL ...omegavps.sh | bash -s -- --serve --quick-tunnel --relay-url https://links.example.com --relay-secret TOKEN"
  echo "    # Same relay shortId reloads from ~/.omegavps/tunnel.env"
  echo ""
  echo -e "  ${YELLOW}── JOIN MESH (any VPS/computer) ──${NC}"
  echo "    curl -fsSL ...omegavps.sh | bash -s -- join <INVITE_CODE>"
  echo ""
  echo -e "  ${YELLOW}── RECOVER (30-day reset VPS) ──${NC}"
  echo "    curl -fsSL ...omegavps.sh | bash -s -- --recover"
  echo ""
  echo -e "  ${YELLOW}── CLI TOOL ONLY ──${NC}"
  echo "    curl -fsSL ...omegavps.sh | bash -s -- --client"
  echo ""
  exit 0
fi

echo ""
echo -e "${CYAN}  ╔════════════════════════════════════╗${NC}"
echo -e "${CYAN}  ║   ◈  Fabric by Fancide  ◈          ║${NC}"
echo -e "${CYAN}  ║   Universal Compute OS v3.0        ║${NC}"
echo -e "${CYAN}  ╚════════════════════════════════════╝${NC}"
echo ""

# ══════════════════════════════════════════════════════════════════════
# MODE: RECOVER — Rejoin using saved config
# ══════════════════════════════════════════════════════════════════════

if [ "$MODE" = "recover" ]; then
  header "  ◈ MODE: RECOVER"
  echo "     Saved config se mesh se reconnect..."
  echo ""

  # Check common config locations
  for dir in "$LOCAL_INSTALL_DIR" "$ROOT_INSTALL_DIR"; do
    if [ -f "$dir/sentry.env" ]; then
      ok "Found saved config in: $dir"
      INSTALL_DIR="$dir"
      BIN_DIR="$dir/bin"
      DATA_DIR="$dir/data"
      break
    fi
  done

  if [ -f "$INSTALL_DIR/sentry.env" ]; then
    source "$INSTALL_DIR/sentry.env" 2>/dev/null || true
    if [ -n "${NEXUS_ADDR:-}" ] && [ -n "${NEXUS_AUTH_TOKEN:-}" ]; then
      info "Reconnecting with saved credentials to: $NEXUS_ADDR"
      exec bash "$0" "$NEXUS_ADDR" "$NEXUS_AUTH_TOKEN" "" ""
    fi
  fi

  if [ -f "$INSTALL_DIR/join.invite" ]; then
    INVITE_CODE=$(cat "$INSTALL_DIR/join.invite" 2>/dev/null || echo "")
    if [ -n "$INVITE_CODE" ]; then
      info "Found recovery invite. Re-joining..."
      exec bash "$0" join "$INVITE_CODE"
    fi
  fi

  err "No saved config found. Run 'join' with invite code first."
  exit 1
fi

# ══════════════════════════════════════════════════════════════════════
# MODE: SERVE — Start Nexus + Public Tunnel
# ══════════════════════════════════════════════════════════════════════

if [ "$MODE" = "serve" ]; then
  header "  ◈ MODE: NEXUS SERVER"
  echo "     Ye machine Fabric control plane ban rahi hai"
  echo ""

  INSTALL_DIR="$LOCAL_INSTALL_DIR"
  BIN_DIR="${INSTALL_DIR}/bin"
  DATA_DIR="${INSTALL_DIR}/data"
  mkdir -p "$BIN_DIR" "$DATA_DIR"

  # Detect OS/Arch
  OS="linux"; ARCH="amd64"
  case "$(uname -s)" in
    Linux*)  OS="linux" ;;
    Darwin*) OS="darwin" ;;
    MINGW*|MSYS*|CYGWIN*) OS="windows" ;;
  esac
  case "$(uname -m)" in
    x86_64|amd64) ARCH="amd64" ;;
    aarch64|arm64) ARCH="arm64" ;;
  esac
  info "Detected: $OS/$ARCH"

  # ── Step 1: Get Nexus binary ──
  NEXUS_BIN="${BIN_DIR}/nexus-server"
  BUILT=false

  if [ ! -f "$NEXUS_BIN" ]; then
    # Download verified release artifact first
    info "Downloading verified Core binary..."
    NEXUS_ASSET="nexus-server-${OS}-${ARCH}"
    download_verified_release "$NEXUS_ASSET" "$NEXUS_BIN" && {
      ok "Downloaded verified Core binary" && BUILT=true
    } || warn "Verified release artifact not available"

    # Build from source
    if [ "$BUILT" = false ] && command -v go &>/dev/null; then
      info "Building Nexus from source..."
      TMP_DIR=$(mktemp -d 2>/dev/null || echo "${DATA_DIR}/build")
      mkdir -p "$TMP_DIR"
      git clone --depth=1 "https://github.com/UNKNOWN052409/vps-manager-.git" "$TMP_DIR/repo" 2>/dev/null && {
        (cd "$TMP_DIR/repo/nexus" && go build -ldflags="-s -w" -o "$NEXUS_BIN" ./cmd/server/) && {
          ok "Nexus built from source: $(ls -lh "$NEXUS_BIN" | awk '{print $5}')"
          BUILT=true
        } || warn "Build failed"
        rm -rf "$TMP_DIR"
      } || warn "Git clone failed"
    fi
  else
    BUILT=true
  fi

  if [ "$BUILT" = false ] || [ ! -f "$NEXUS_BIN" ]; then
    err "Could not get Nexus binary. Install Go: https://go.dev/dl/"
    exit 1
  fi

  # ── Step 2: Generate signing key & token ──
  if ! command -v openssl &>/dev/null; then
    err "openssl is required for production-grade tokens and signed invites"
    exit 1
  fi
  AUTH_TOKEN="${AUTH_TOKEN:-$(openssl rand -hex 32)}"
  INVITE_SIGNING_KEY="${INVITE_SIGNING_KEY:-$(openssl rand -hex 32)}"

  # ── Step 3: Start Nexus ──
  NEXUS_PORT=9092

  # Copy installer to expected location
  if [ -f "${BASH_SOURCE[0]:-}" ]; then
    cp "${BASH_SOURCE[0]}" "${INSTALL_DIR}/omegavps.sh" 2>/dev/null || true
  fi
  if [ ! -s "${INSTALL_DIR}/omegavps.sh" ]; then
    curl -fsSL -o "${INSTALL_DIR}/omegavps.sh" "${GITHUB_RAW}/omegavps.sh" 2>/dev/null || true
  fi
  chmod +x "${INSTALL_DIR}/omegavps.sh" 2>/dev/null || true

  # Kill old nexus if exists
  pkill -f "nexus-server" 2>/dev/null || true

  info "Starting Core on port ${NEXUS_PORT}..."
  unset NEXUS_DISABLE_TLS
  CORE_ORIGIN_SCHEME="https"
  export NEXUS_PORT=${NEXUS_PORT}
  export NEXUS_AUTH_TOKEN="$AUTH_TOKEN"
  export OMEGAVPS_INSTALLER_PATH="${INSTALL_DIR}/omegavps.sh"
  export OMEGAVPS_SIGNING_KEY="$INVITE_SIGNING_KEY"
  nohup "$NEXUS_BIN" > "${DATA_DIR}/nexus.log" 2>&1 &
  NEXUS_PID=$!
  echo "$NEXUS_PID" > "${DATA_DIR}/nexus.pid"
  ok "Nexus started (PID: $NEXUS_PID)"
  sleep 2

  if ! curl -ks "${CORE_ORIGIN_SCHEME}://localhost:${NEXUS_PORT}/health" >/dev/null 2>&1; then
    err "Core failed to start"
    exit 1
  fi
  ok "Core health check passed"

  # ── Step 4: Expose via persistent Fabric Link ──
  TUNNEL_URL=""
  TUNNEL_TYPE=""

  # Reuse saved Fabric Link profile unless caller overrides it.
  if [ -z "$CLOUDFLARE_DOMAIN" ] && [ -z "$FABRIC_TUNNEL_NAME" ] && [ -z "$FABRIC_RELAY_URL" ]; then
    load_tunnel_profile && ok "Loaded saved Fabric Link: ${CLOUDFLARE_DOMAIN:-${FABRIC_RELAY_URL:-unknown}}"
  fi
  if [ -z "$FABRIC_TUNNEL_NAME" ]; then
    FABRIC_TUNNEL_NAME="$(fabric_default_tunnel_name)"
  fi

  # 4a: Persistent Cloudflare named tunnel. This is the production path:
  # same tunnel credentials + same DNS hostname reload on every boot.
  if [ -n "$CLOUDFLARE_DOMAIN" ]; then
    if setup_cloudflare_tunnel "$FABRIC_TUNNEL_NAME" "$NEXUS_PORT" "$CLOUDFLARE_DOMAIN" "$CLOUDFLARE_TOKEN"; then
      save_tunnel_profile
      if start_cloudflare_tunnel "$FABRIC_TUNNEL_NAME"; then
        TUNNEL_URL="https://${CLOUDFLARE_DOMAIN}"
        TUNNEL_TYPE="cloudflare-named"
      fi
    fi
  fi

  # the trycloudflare backend may rotate, but r<shortId>.<relay-domain> stays stable.
  if [ -z "$TUNNEL_URL" ] && [ "$QUICK_TUNNEL" = "true" ] && command -v cloudflared &>/dev/null; then
    if [ -n "$FABRIC_RELAY_URL" ]; then
      info "Creating Fabric Relay Link via quick tunnel..."
    fi
    nohup cloudflared tunnel --url "${CORE_ORIGIN_SCHEME}://localhost:${NEXUS_PORT}" --no-autoupdate --no-tls-verify > "${DATA_DIR}/tunnel.log" 2>&1 &
    TUNNEL_PID=$!
    sleep 10
    DIRECT_TUNNEL_URL=$(grep -Eo 'https://[[:alnum:]-]+\.trycloudflare\.com' "${DATA_DIR}/tunnel.log" 2>/dev/null | head -1 || true)
    if [ -n "$DIRECT_TUNNEL_URL" ] && [ -n "$FABRIC_RELAY_URL" ]; then
      [ -n "$FABRIC_RELAY_SHORT_ID" ] || FABRIC_RELAY_SHORT_ID="$(fabric_generate_short_id)"
      if register_fabric_relay "$FABRIC_RELAY_URL" "$FABRIC_RELAY_SHORT_ID" "$DIRECT_TUNNEL_URL"; then
        TUNNEL_URL="$(fabric_relay_public_url "$FABRIC_RELAY_URL" "$FABRIC_RELAY_SHORT_ID")"
        TUNNEL_TYPE="fabric-relay"
        save_tunnel_profile
        ok "Fabric Relay Link: $TUNNEL_URL"
        info "Current backend: $DIRECT_TUNNEL_URL"
      else
        warn "Relay registration failed; falling back to direct quick tunnel"
        TUNNEL_URL="$DIRECT_TUNNEL_URL"
        TUNNEL_TYPE="trycloudflare"
      fi
    elif [ -n "$DIRECT_TUNNEL_URL" ]; then
      TUNNEL_URL="$DIRECT_TUNNEL_URL"
      TUNNEL_TYPE="trycloudflare"
      ok "trycloudflare tunnel: $TUNNEL_URL"
    fi
  fi

  # 4c: Try ngrok
  if [ -z "$TUNNEL_URL" ] && command -v ngrok &>/dev/null; then
    info "Creating ngrok tunnel..."
    nohup ngrok http "${NEXUS_PORT}" --log=stdout > "${DATA_DIR}/tunnel.log" 2>&1 &
    sleep 4
    TUNNEL_URL=$(curl -s http://localhost:4040/api/tunnels 2>/dev/null | grep -Eo '"public_url":"https://[^"]+' | head -1 | cut -d'"' -f4 || echo "")
    TUNNEL_TYPE="ngrok"
  fi

  if [ -z "$TUNNEL_URL" ]; then
    warn "No public tunnel available."
    TUNNEL_URL="${CORE_ORIGIN_SCHEME}://localhost:${NEXUS_PORT}"
    TUNNEL_TYPE="local"
  fi

  # ── Step 5: Generate invite + save config ──
  PUBLIC_NEXUS_ADDR="$(normalize_nexus_addr "$TUNNEL_URL")"
  INVITE_CODE="$(make_invite "$PUBLIC_NEXUS_ADDR" "" "default" "owner" "0" "$INVITE_SIGNING_KEY")"

  cat > "${INSTALL_DIR}/nexus.env" << ENVEOF
# Fabric Nexus Config
NEXUS_URL=${TUNNEL_URL}
NEXUS_PORT=${NEXUS_PORT}
AUTH_TOKEN=${AUTH_TOKEN}
SIGNING_KEY=${INVITE_SIGNING_KEY}
INVITE_CODE=${INVITE_CODE}
TUNNEL_TYPE=${TUNNEL_TYPE}
FABRIC_TUNNEL_NAME=${FABRIC_TUNNEL_NAME:-}
FABRIC_RELAY_URL=${FABRIC_RELAY_URL:-}
FABRIC_RELAY_SECRET=${FABRIC_RELAY_SECRET:-}
FABRIC_RELAY_SHORT_ID=${FABRIC_RELAY_SHORT_ID:-}
TUNNEL_PID=${TUNNEL_PID:-}
NEXUS_PID=${NEXUS_PID}
CLOUDFLARE_DOMAIN=${CLOUDFLARE_DOMAIN:-}
ENVEOF

  # Also save invite for rejoin.sh
  echo "$INVITE_CODE" > "${INSTALL_DIR}/join.invite"
  cat > "${BIN_DIR}/rejoin.sh" << REJOINEOF
#!/usr/bin/env bash
# Fabric Rejoin — run after reboot or provider reset
curl -fsSL "${GITHUB_RAW}/omegavps.sh" | bash -s -- --recover
REJOINEOF
  chmod +x "${BIN_DIR}/rejoin.sh"

  # ── Step 6: Print result ──
  echo ""
  echo -e "${GREEN}  ╔══════════════════════════════════════════════╗${NC}"
  echo -e "${GREEN}  ║   ✅  MESH CREATED                         ║${NC}"
  echo -e "${GREEN}  ╚══════════════════════════════════════════════╝${NC}"
  echo ""
  echo -e "  ${BOLD}🌐 Public URL:${NC} ${GREEN}${TUNNEL_URL}${NC}"
  echo -e "  ${BOLD}🔗 Fabric Link:${NC} ${CYAN}${FABRIC_TUNNEL_NAME:-${FABRIC_RELAY_SHORT_ID:-local}}${NC}"
  echo -e "  ${BOLD}🔑 Token:${NC}       ${YELLOW}${AUTH_TOKEN}${NC}"
  echo -e "  ${BOLD}🎟 Invite:${NC}      ${INVITE_CODE}"
  echo ""
  hr
  echo ""
  echo -e "  ${BOLD}🚀 REPO-BASED JOIN (recommended):${NC}"
  echo ""
  echo -e "  ${YELLOW}curl -fsSL ${GITHUB_RAW}/omegavps.sh | bash -s -- join '${INVITE_CODE}'${NC}"
  echo ""
  echo -e "  ${BOLD}🧬 REPO-LESS JOIN (served by your Nexus):${NC}"
  echo ""
  echo -e "  ${YELLOW}curl -fsSL ${TUNNEL_URL}/i/${INVITE_CODE} | bash${NC}"
  echo ""
  if [ "$TUNNEL_TYPE" = "cloudflare-named" ]; then
    echo -e "  ${GREEN}✅ Permanent named Fabric Link saved.${NC}"
    echo "    Next restart pe same tunnel/domain reload hoga: ${CLOUDFLARE_DOMAIN}"
    echo ""
  elif [ "$TUNNEL_TYPE" = "fabric-relay" ]; then
    echo "    Public URL same rahega; backend quick tunnel rotate ho to re-register hoga."
    echo "    Short ID: r${FABRIC_RELAY_SHORT_ID}"
    echo ""
  elif [ "$TUNNEL_TYPE" = "trycloudflare" ]; then
    echo -e "  ${YELLOW}⚠️  Raw development quick tunnel hai. URL stable guarantee nahi hota.${NC}"
    echo ""
  else
    echo -e "  ${YELLOW}⚠️  Public tunnel nahi hai. Remote Cells join nahi kar paayenge jab tak domain/link set na ho.${NC}"
    echo "    Permanent link: --domain <your.domain> --link ${FABRIC_TUNNEL_NAME:-fabric-core}"
    echo ""
  fi
  echo -e "  ${BOLD}♻️  30-day reset VPS ke liye (startup command me daalo):${NC}"
  echo ""
  echo -e "  ${YELLOW}curl -fsSL ${GITHUB_RAW}/omegavps.sh | bash -s -- --recover${NC}"
  echo ""
  echo -e "  ${BOLD}📋 Note:${NC} Recovery saved invite se hoga — kuch aur yaad rakhne ki zaroorat nahi."
  echo ""

  # Also start a sentry agent for this machine
  info "Connecting this machine as a sentry node..."
  # Background self-join
  nohup bash "$0" join "$INVITE_CODE" > "${DATA_DIR}/self-join.log" 2>&1 &

  exit 0
fi

# ══════════════════════════════════════════════════════════════════════
# MODE: CLIENT — Install CLI Tool
# ══════════════════════════════════════════════════════════════════════

if [ "$MODE" = "client" ]; then
  header "  ◈ MODE: CLI INSTALL"
  echo "     Fabric CLI — Universal Compute tool install ho raha hai"
  echo ""

  OS="linux"; ARCH="amd64"
  case "$(uname -s)" in
    Linux*)  OS="linux" ;;
    Darwin*) OS="darwin" ;;
    MINGW*|MSYS*|CYGWIN*) OS="windows" ;;
  esac
  case "$(uname -m)" in
    x86_64|amd64) ARCH="amd64" ;;
    aarch64|arm64) ARCH="arm64" ;;
  esac
  info "Detected: $OS/$ARCH"

  CLI_BIN="${BIN_DIR:-${LOCAL_INSTALL_DIR}/bin}/omegavps"
  mkdir -p "$(dirname "$CLI_BIN")"
  BUILT=false

  # Try verified release artifact
  CLI_ASSET="fabric-${OS}-${ARCH}"
  [ "$OS" = "windows" ] && CLI_ASSET="${CLI_ASSET}.exe"
  info "Downloading verified CLI..."
  download_verified_release "$CLI_ASSET" "$CLI_BIN" && {
    ok "CLI downloaded and verified: $(ls -lh "$CLI_BIN" | awk '{print $5}')"
    BUILT=true
  } || warn "Verified CLI release not available, trying source build"

  # Build from source
  if [ "$BUILT" = false ] && command -v git &>/dev/null && command -v go &>/dev/null; then
    info "Building CLI from source..."
    TMP_DIR=$(mktemp -d)
    git clone --depth=1 "https://github.com/UNKNOWN052409/vps-manager-.git" "$TMP_DIR/repo" 2>/dev/null && {
      (cd "$TMP_DIR/repo/client" && go build -ldflags="-s -w" -o "$CLI_BIN" ./cmd/omegavps/) && {
        ok "CLI built: $(ls -lh "$CLI_BIN" | awk '{print $5}')"
        BUILT=true
      }
      rm -rf "$TMP_DIR"
    } || true
  fi

  if [ "$BUILT" = false ]; then
    err "Could not build/download CLI. Install Go: https://go.dev/dl/"
    exit 1
  fi

  # Add to PATH
  BIN_DIR="$(dirname "$CLI_BIN")"
  SHELL_RC="${HOME}/.bashrc"
  [ -n "$ZSH_VERSION" ] && SHELL_RC="${HOME}/.zshrc"
  echo "export PATH=\"\$PATH:${BIN_DIR}\"" >> "$SHELL_RC" 2>/dev/null || true
  export PATH="$PATH:${BIN_DIR}"

  echo ""
  echo -e "${GREEN}  ╔════════════════════════════════════╗${NC}"
  echo -e "${GREEN}  ║   ✅ CLI INSTALLED!                ║${NC}"
  echo -e "${GREEN}  ╚════════════════════════════════════╝${NC}"
  echo ""
  echo -e "  ${BOLD}Use:${NC}"
  echo "    omegavps                       # → TUI (interactive)"
  echo "    omegavps exec <node> '<cmd>'   # → SSH replacement"
  echo "    omegavps ls                    # → List nodes"
  echo "    omegavps shell <node>          # → Interactive shell"
  echo ""

  exit 0
fi

# ══════════════════════════════════════════════════════════════════════
# MODE: AGENT — Connect to existing Nexus
# ══════════════════════════════════════════════════════════════════════

# Resolve Core only from explicit args, signed invite, or saved local config.
# Production mode intentionally does not trust a mutable GitHub URL file.
if [ -z "$NEXUS_ADDR" ]; then
  for dir in "$LOCAL_INSTALL_DIR" "$ROOT_INSTALL_DIR"; do
    if [ -f "$dir/nexus.env" ]; then
      source "$dir/nexus.env" 2>/dev/null || true
      if [ -n "${INVITE_CODE:-}" ]; then
        info "Recovering from saved invite..."
        exec bash "$0" join "$INVITE_CODE"
      fi
    fi
  done

  err "Core address required."
  err "Options:"
  err "  1. Start a Core:"
  err "     curl -fsSL ...omegavps.sh | bash -s -- --serve"
  err "  2. Join with signed invite:"
  err "     curl -fsSL ...omegavps.sh | bash -s -- join <INVITE_CODE>"
  exit 1
fi

# Normalize URL
ORIGINAL_NEXUS_ADDR="$NEXUS_ADDR"
NEXUS_ADDR="$(normalize_nexus_addr "$NEXUS_ADDR")"

header "  ◈ MODE: SENTRY AGENT"
echo "     Computer Fabric se connect ho raha hai"
echo ""

# Auto-generate node ID
if [ -z "$NODE_ID" ]; then
  NODE_ID="$(hostname 2>/dev/null || echo 'node')-$(date +%s | tail -c 5)"
fi

echo -e "  Node:    ${GREEN}${NODE_ID}${NC}"
echo -e "  Group:   ${GREEN}${GROUP}${NC}"
echo -e "  Nexus:   ${GREEN}${NEXUS_ADDR}${NC}"
echo ""

# ── Detect OS & Arch ──
OS="linux"; ARCH="amd64"
case "$(uname -s)" in
  Linux*)  OS="linux" ;;
  Darwin*) OS="darwin" ;;
  MINGW*|MSYS*|CYGWIN*) OS="windows" ;;
  *)       err "Unsupported OS: $(uname -s)"; exit 1 ;;
esac
case "$(uname -m)" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  armv7l)       ARCH="armv7" ;;
  *)            err "Unsupported arch: $(uname -m)"; exit 1 ;;
esac
info "Detected: $OS/$ARCH"

# ── Setup directories ──
if [ -w /opt ]; then
  INSTALL_DIR="$ROOT_INSTALL_DIR"
else
  INSTALL_DIR="$LOCAL_INSTALL_DIR"
fi
BIN_DIR="${INSTALL_DIR}/bin"
DATA_DIR="${INSTALL_DIR}/data"
mkdir -p "$BIN_DIR" "$DATA_DIR"
info "Install dir: $INSTALL_DIR"

# ── Get sentry-agent binary ──
SENTRY_BIN="${BIN_DIR}/sentry-agent"
BUILT=false

# Check existing
if [ -f "$SENTRY_BIN" ] && [ -x "$SENTRY_BIN" ]; then
  info "Using existing binary"
  BUILT=true
fi

# Try verified release artifact
if [ "$BUILT" = false ]; then
  SENTRY_ASSET="sentry-agent-${OS}-${ARCH}"
  [ "$OS" = "windows" ] && SENTRY_ASSET="${SENTRY_ASSET}.exe"
  info "Downloading verified Cell agent..."
  download_verified_release "$SENTRY_ASSET" "$SENTRY_BIN" && {
    ok "Downloaded and verified: $(ls -lh "$SENTRY_BIN" | awk '{print $5}')"
    BUILT=true
  } || warn "Verified Cell agent release not available"
fi

# Try to build from source
if [ "$BUILT" = false ] && command -v git &>/dev/null && command -v go &>/dev/null; then
  info "Building sentry from source..."
  TMP_DIR=$(mktemp -d)
  git clone --depth=1 "https://github.com/UNKNOWN052409/vps-manager-.git" "$TMP_DIR/ovps" 2>/dev/null && {
    (cd "$TMP_DIR/ovps/sentry" && go build -ldflags="-s -w" -o "$SENTRY_BIN" ./cmd/agent/) && {
      ok "Built: $(ls -lh "$SENTRY_BIN" | awk '{print $5}')"
      BUILT=true
    }
    rm -rf "$TMP_DIR"
  } || rm -rf "$TMP_DIR"
fi

if [ "$BUILT" = false ]; then
  err "Could not install verified/buildable Cell agent. Install Go+git or publish release artifacts."
  exit 1
fi

# ── Recovery invite ──
# The original join invite is one-time and already redeemed. Nexus returns a
# fresh unused recovery invite during redemption; store that for provider reset.
if [ -n "${RECOVERY_INVITE:-}" ]; then
  INVITE_CODE="$RECOVERY_INVITE"
else
  INVITE_CODE=""
fi

# ── Write config ──
cat > "${INSTALL_DIR}/sentry.env" << ENVEOF
# Fabric Sentry Config
SENTRY_NODE_ID=${NODE_ID}
SENTRY_GROUP=${GROUP}
NEXUS_ADDR=${NEXUS_ADDR}
NEXUS_AUTH_TOKEN=${AUTH_TOKEN}
# SENTRY_EXEC_WHITELIST intentionally unset: agent uses safe default allowlist.
# Set explicitly only for trusted admin Cells.
SENTRY_OFFERING=type=full
INVITE_CODE=${INVITE_CODE:-}
ENVEOF

# Auto-detect WebSocket scheme
if echo "${ORIGINAL_NEXUS_ADDR:-$NEXUS_ADDR} ${NEXUS_ADDR}" | grep -qiE "(https://|:443|trycloudflare|ngrok|serveo|onrender|fly\.dev|railway)" 2>/dev/null; then
  echo "SENTRY_WS_SCHEME=wss" >> "${INSTALL_DIR}/sentry.env"
fi

# Low-resource VPS/container detection. Tiny mode keeps only the control channel.
TOTAL_RAM=$(free -m 2>/dev/null | awk '/^Mem:/{print $2}' || echo "")
FREE_DISK_MB=$(df -Pm "${INSTALL_DIR}" 2>/dev/null | awk 'NR==2{print $4}' || echo "")
if [ "${FABRIC_TINY:-false}" = "true" ] || \
   { [ -n "$TOTAL_RAM" ] && [ "$TOTAL_RAM" -gt 0 ] && [ "$TOTAL_RAM" -lt 512 ]; } || \
   { [ -n "$FREE_DISK_MB" ] && [ "$FREE_DISK_MB" -gt 0 ] && [ "$FREE_DISK_MB" -lt 64 ]; }; then
  warn "Tiny Cell mode enabled (ram=${TOTAL_RAM:-?}MB disk_free=${FREE_DISK_MB:-?}MB)"
  echo "SENTRY_DISABLE_STORAGE=true" >> "${INSTALL_DIR}/sentry.env"
  echo "SENTRY_DISABLE_PROXY=true" >> "${INSTALL_DIR}/sentry.env"
fi

# Save Nexus-minted recovery invite for provider reset recovery
if [ -n "$INVITE_CODE" ]; then
  echo "$INVITE_CODE" > "${INSTALL_DIR}/join.invite"
  cat > "${BIN_DIR}/rejoin.sh" << REJOINEOF
#!/usr/bin/env bash
# Fabric Rejoin
curl -fsSL "${GITHUB_RAW}/omegavps.sh" | bash -s -- --recover
REJOINEOF
  chmod +x "${BIN_DIR}/rejoin.sh"

  # Generate a startup-command.txt for 30-day reset VPS
  cat > "${INSTALL_DIR}/startup-command.txt" << STARTUP
#!/bin/sh
# Paste this in your VPS provider's startup/user-data script:
curl -fsSL "${GITHUB_RAW}/omegavps.sh" | bash -s -- join '${INVITE_CODE}'
STARTUP
  chmod +x "${INSTALL_DIR}/startup-command.txt" 2>/dev/null || true
fi

chmod 600 "${INSTALL_DIR}/sentry.env" 2>/dev/null || true
ok "Config written"

# Reset-safe startup command: works even when provider wipes disk, as long as
# the provider keeps the startup command/env. This uses the Core token directly
# because one-time invites cannot survive full storage resets.
cat > "${INSTALL_DIR}/startup-command.txt" << STARTUP_DIRECT
#!/bin/sh
curl -fsSL "${GITHUB_RAW}/omegavps.sh" | bash -s -- "${NEXUS_ADDR}" "${AUTH_TOKEN}" "cell-\$(hostname)-\$(date +%s)" "${GROUP}"
STARTUP_DIRECT
chmod +x "${INSTALL_DIR}/startup-command.txt" 2>/dev/null || true

# ── Start sentry-agent ──
if [ -f "$SENTRY_BIN" ] && [ -x "$SENTRY_BIN" ]; then
  info "Starting sentry-agent..."
  SYSTEMD_INSTALLED=false

  # Always run through a wrapper so env loading is identical under systemd,
  # cron, gVisor, containers, and bare nohup. Avoid `env $(cat file | xargs)`:
  # comments and spaces break it and caused localhost:9090 fallbacks.
  cat > "${BIN_DIR}/run-agent.sh" << RUNNER
#!/usr/bin/env bash
set -a
. "${INSTALL_DIR}/sentry.env"
set +a
exec "${SENTRY_BIN}"
RUNNER
  chmod +x "${BIN_DIR}/run-agent.sh"

  cat > "${BIN_DIR}/supervise-agent.sh" << SUPERVISOR
#!/usr/bin/env bash
mkdir -p "${DATA_DIR}"
echo \$\$ > "${DATA_DIR}/supervisor.pid"
while true; do
  "${BIN_DIR}/run-agent.sh" >> "${DATA_DIR}/sentry.log" 2>&1
  code=\$?
  echo "[\$(date)] sentry-agent exited code=\$code; restarting in 5s" >> "${DATA_DIR}/sentry.log"
  sleep 5
done
SUPERVISOR
  chmod +x "${BIN_DIR}/supervise-agent.sh"

  # Try systemd only when systemd is actually usable. gVisor/containers may have
  # /etc/systemd without a running manager.
  if command -v systemctl >/dev/null 2>&1 && systemctl list-units >/dev/null 2>&1 && [ -d /etc/systemd/system ]; then
    cat > "/tmp/omegavps-sentry.service" << SERVICEOF
[Unit]
Description=Fabric Sentry Agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=${BIN_DIR}/run-agent.sh
Restart=always
RestartSec=5
WorkingDirectory=${INSTALL_DIR}
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
SERVICEOF

    if cp "/tmp/omegavps-sentry.service" /etc/systemd/system/omegavps-sentry.service 2>/dev/null; then
      systemctl daemon-reload 2>/dev/null || true
      systemctl enable omegavps-sentry 2>/dev/null || true
      systemctl restart omegavps-sentry 2>/dev/null || true
      ok "Systemd service installed"
      SYSTEMD_INSTALLED=true
    fi
  fi

  if [ "$SYSTEMD_INSTALLED" = false ]; then
    pkill -f "${BIN_DIR}/supervise-agent.sh" 2>/dev/null || true
    nohup "${BIN_DIR}/supervise-agent.sh" >/dev/null 2>&1 &
    echo "$!" > "${DATA_DIR}/supervisor.pid"
    ok "Supervisor running (PID: $(cat "${DATA_DIR}/supervisor.pid"))"
  fi

  # ── Watchdog ──
  cat > "${BIN_DIR}/recover.sh" << RECOVER
#!/usr/bin/env bash
PID_FILE="${DATA_DIR}/supervisor.pid"
if [ -f "\$PID_FILE" ]; then
  pid=\$(cat "\$PID_FILE")
  if kill -0 "\$pid" 2>/dev/null; then
    exit 0
  fi
fi
echo "[\$(date)] Fabric supervisor down. Restarting..." >> "${DATA_DIR}/watchdog.log"
nohup "${BIN_DIR}/supervise-agent.sh" >/dev/null 2>&1 &
echo \$! > "${DATA_DIR}/supervisor.pid"
RECOVER
  chmod +x "${BIN_DIR}/recover.sh"

  if command -v crontab &>/dev/null; then
    (crontab -l 2>/dev/null | grep -v 'omegavps-recover'; echo "*/5 * * * * ${BIN_DIR}/recover.sh # omegavps-recover") | crontab - 2>/dev/null && \
      ok "Cron watchdog installed" || true
  fi

  CONNECTED=false
  for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
    if grep -q "Connected to Nexus" "${DATA_DIR}/sentry.log" 2>/dev/null; then
      CONNECTED=true
      break
    fi
    sleep 2
  done
  if [ "$CONNECTED" = true ]; then
    ok "Cell connected to Core"
  else
    warn "Cell not confirmed yet; last logs:"
    tail -40 "${DATA_DIR}/sentry.log" 2>/dev/null || true
  fi

  echo ""
  echo -e "${GREEN}  ╔════════════════════════════════════╗${NC}"
  echo -e "${GREEN}  ║   ✅ NODE CONNECTED TO MESH!      ║${NC}"
  echo -e "${GREEN}  ╚════════════════════════════════════╝${NC}"
  echo ""
  echo -e "  Node:     ${BOLD}${NODE_ID}${NC}"
  echo -e "  Group:    ${GROUP}"
  echo -e "  Nexus:    ${NEXUS_ADDR}"
  echo ""
  if [ -n "${INVITE_CODE:-}" ]; then
    echo -e "  ${BOLD}♻️  Rejoin after reset:${NC}"
    echo "    curl -fsSL ${GITHUB_RAW}/omegavps.sh | bash -s -- --recover"
    echo ""
  fi
fi

exit 0
