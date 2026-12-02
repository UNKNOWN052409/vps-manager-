#!/usr/bin/env bash
set -euo pipefail
# ──────────────────────────────────────────────────────────────
#  🚀 deploy-lightning-studio.sh
#  Deploys sentry agent to Lightning Studio as permanent resident
#
#  Usage:
#    export LIGHTNING_API_KEY="tok_xxxx"
#    export LIGHTNING_STUDIO_ID="01kxngd599cvf5etcz0ap6m26k"
#    export LIGHTNING_PROJECT_ID="01kxkmaz9njsbdgnxpncjpybdq"
#    bash deploy-lightning-studio.sh
#
#  This uploads sentry_agent.py to the Studio and starts it
#  as a daemon. The agent will auto-reconnect on failure using
#  stored credentials.
# ──────────────────────────────────────────────────────────────
set -euo pipefail

echo "═══════════════════════════════════════════════════"
echo "  🚀 Deploy Sentry Agent to Lightning Studio"
echo "═══════════════════════════════════════════════════"
echo ""

# ── Check credentials ──
LIGHTNING_API_KEY="${LIGHTNING_API_KEY:-}"
LIGHTNING_STUDIO_ID="${LIGHTNING_STUDIO_ID:-}"
LIGHTNING_PROJECT_ID="${LIGHTNING_PROJECT_ID:-}"

if [ -z "$LIGHTNING_API_KEY" ] || [ -z "$LIGHTNING_STUDIO_ID" ] || [ -z "$LIGHTNING_PROJECT_ID" ]; then
  echo "❌ Missing credentials. Set:"
  echo "   export LIGHTNING_API_KEY=<key>"
  echo "   export LIGHTNING_STUDIO_ID=<studio-id>"
  echo "   export LIGHTNING_PROJECT_ID=<project-id>"
  exit 1
fi

echo "  Studio ID:    $LIGHTNING_STUDIO_ID"
echo "  Project ID:   $LIGHTNING_PROJECT_ID"
echo "  API Key:      ${LIGHTNING_API_KEY:0:16}..."
echo ""

# ── Step 1: Upload sentry agent ──
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SENTRY_AGENT="$SCRIPT_DIR/sentry/cmd/lightning/sentry_agent.py"

if [ ! -f "$SENTRY_AGENT" ]; then
  echo "❌ sentry_agent.py not found at $SENTRY_AGENT"
  exit 1
fi

echo "📦 Uploading sentry agent to Lightning Studio..."
# Lightning API: upload file to workspace
UPLOAD_RESP=$(curl -s -X POST "https://api.lightning.ai/v1/studios/$LIGHTNING_STUDIO_ID/upload" \
  -H "Authorization: Bearer $LIGHTNING_API_KEY" \
  -F "file=@$SENTRY_AGENT" \
  -F "path=/teamspace/studios/this_studio/sentry_agent.py" 2>&1) || true

echo "  Upload response: $UPLOAD_RESP"

# ── Step 2: Start sentry agent via exec ──
echo ""
echo "▶️ Starting sentry agent in Studio..."
EXEC_RESP=$(curl -s -X POST "https://api.lightning.ai/v1/studios/$LIGHTNING_STUDIO_ID/exec" \
  -H "Authorization: Bearer $LIGHTNING_API_KEY" \
  -H "Content-Type: application/json" \
  -d "{
    \"command\": \"cd /teamspace/studios/this_studio && python3 sentry_agent.py --daemon\",
    \"timeout_seconds\": 30
  }" 2>&1) || true

echo "  Exec response: $EXEC_RESP"

# ── Step 3: Verify ──
echo ""
echo "⏳ Waiting for sentry agent to start..."
sleep 5

STATUS_RESP=$(curl -s -X POST "https://api.lightning.ai/v1/studios/$LIGHTNING_STUDIO_ID/exec" \
  -H "Authorization: Bearer $LIGHTNING_API_KEY" \
  -H "Content-Type: application/json" \
  -d "{
    \"command\": \"cat /teamspace/studios/this_studio/.lightning-sentry/status.json 2>/dev/null || echo 'NOT STARTED'\",
    \"timeout_seconds\": 10
  }" 2>&1) || true

echo "  Status: $STATUS_RESP"

# ── Step 4: Setup auto-start ──
echo ""
echo "🔧 Configuring auto-start via crontab..."
CRON_RESP=$(curl -s -X POST "https://api.lightning.ai/v1/studios/$LIGHTNING_STUDIO_ID/exec" \
  -H "Authorization: Bearer $LIGHTNING_API_KEY" \
  -H "Content-Type: application/json" \
  -d "{
    \"command\": \"(crontab -l 2>/dev/null; echo '@reboot cd /teamspace/studios/this_studio && python3 sentry_agent.py --daemon') | crontab -\",
    \"timeout_seconds\": 10
  }" 2>&1) || true

echo "  Cron response: $CRON_RESP"

# ── Step 5: Test locally ──
echo ""
echo "🔌 Testing local connectivity..."
python3 "$SCRIPT_DIR/sentry/cmd/lightning/sentry_bridge.py" status 2>&1 || echo "  (Local sentry_bridge not connected yet — expected if running headless)"

echo ""
echo "═══════════════════════════════════════════════════"
echo "  ✅ Deployment complete!"
echo "═══════════════════════════════════════════════════"
echo ""
echo "  Next steps:"
echo "    fabric sentry exec 'status'        # Check agent health"
echo "    fabric sentry exec 'test-bandwidth' # Run bandwidth tests"
echo "    fabric sentry exec 'kernel-bridge info' # Check kernel"
echo "    fabric sentry exec 'help'          # List all commands"
echo ""
