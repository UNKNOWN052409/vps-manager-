import os, time, base64
# LIGHTNING_API_KEY must be set in the environment (was hardcoded and leaked)
from lightning_sdk.lightning_cloud.login import Auth
from lightning_sdk.lightning_cloud.openapi import Configuration, ApiClient, CloudSpaceServiceApi
from lightning_sdk.lightning_cloud.openapi.models import CloudSpaceServiceExecuteCommandInCloudSpaceBody

auth = Auth()
token = auth.authenticate()
config = Configuration()
config.host = 'https://lightning.ai'
client = ApiClient(configuration=config)
client.default_headers['Authorization'] = token
api = CloudSpaceServiceApi(client)

sid = '01kxngd599cvf5etcz0ap6m26k'; pid = '01kxkmaz9njsbdgnxpncjpybdq'

def run(cmd, timeout=35):
    body = CloudSpaceServiceExecuteCommandInCloudSpaceBody()
    body.command = cmd
    body.timeout_seconds = timeout
    return api.cloud_space_service_execute_command_in_cloud_space(body, pid, sid).to_dict().get('output', '').strip()

# Create router gateway script
router_sh = """#!/bin/bash
# Studio Router Gateway - auto-start on boot
# Routes all traffic through Lightning Studio's internet connection

WATCHDOG_LOG="/var/log/studio-router-watchdog.log"

log() {
    echo "[$(date '+%Y-%m-%d %H:%M:%S')] $1" >> "$WATCHDOG_LOG"
}

ensure_wireguard() {
    if ! ip link show wg0 up 2>/dev/null; then
        log "Starting WireGuard..."
        wg-quick up wg0 2>&1 | while IFS= read -r line; do log "  $line"; done
    fi
    sysctl -w net.ipv4.ip_forward=1 >/dev/null 2>&1
}

ensure_proxy() {
    if ! pgrep -x proxy >/dev/null; then
        log "Starting proxy..."
        /usr/local/bin/proxy &
        sleep 2
        if pgrep -x proxy >/dev/null; then
            log "  proxy started OK"
        else
            log "  proxy FAILED to start"
        fi
    fi
}

ensure_tunnel() {
    if ! pgrep -x cloudflared >/dev/null; then
        log "Starting cloudflared tunnel..."
        CLOUDFLARED="/tmp/cloudflared"
        if [ ! -f "$CLOUDFLARED" ]; then
            log "  downloading cloudflared..."
            curl -fsSL https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-amd64 -o "$CLOUDFLARED"
            chmod +x "$CLOUDFLARED"
        fi
        nohup "$CLOUDFLARED" tunnel --url http://localhost:8080 --no-autoupdate > /tmp/cf_tunnel.log 2>&1 &
        sleep 5
        TUNNEL_URL=$(grep -o 'https://[^ ]*\\.trycloudflare\\.com' /tmp/cf_tunnel.log | head -1)
        if [ -n "$TUNNEL_URL" ]; then
            log "  tunnel started: $TUNNEL_URL"
        else
            log "  tunnel started (URL pending)"
        fi
    fi
}

log "=== STUDIO ROUTER GATEWAY STARTING ==="
ensure_wireguard
ensure_proxy
ensure_tunnel
log "=== STUDIO ROUTER GATEWAY READY ==="

# Monitor loop
while true; do
    sleep 60
    ensure_wireguard
    ensure_proxy
    ensure_tunnel
done
"""

r = run(f"echo '{base64.b64encode(router_sh.encode()).decode()}' | base64 -d | sudo tee /usr/local/bin/studio-router.sh && sudo chmod +x /usr/local/bin/studio-router.sh && echo OK")
print(f"Script installed: {r[:100]}")

# Create systemd service
svc = """[Unit]
Description=Studio Router Gateway - Routes traffic through Lightning Studio
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/bin/studio-router.sh
Restart=always
RestartSec=10
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
"""

r = run(f"echo '{base64.b64encode(svc.encode()).decode()}' | base64 -d | sudo tee /etc/systemd/system/studio-router.service && echo OK")
print(f"Service: {r[:100]}")

r = run("sudo systemctl daemon-reload && sudo systemctl enable studio-router.service && echo OK")
print(f"Enable: {r[:50]}")

# Start it
r = run("sudo systemctl start studio-router.service && sleep 3 && sudo systemctl is-active studio-router.service")
print(f"Started: {r[:50]}")

# Create initial log
r = run("touch /var/log/studio-router-watchdog.log && echo LOG_CREATED")
print(f"Log: {r[:50]}")

# Check status after a few seconds
time.sleep(5)
r = run("sudo journalctl -u studio-router --no-pager -n 20 2>&1 | tail -15")
r_clean = r.encode('ascii', errors='replace').decode('ascii')
print(f"\nJournal:\n{r_clean[:500]}")

# Get the current tunnel URLs
r = run("cat /tmp/cf_tunnel.log | grep -o 'https://[^ ]*\\.trycloudflare\\.com' | tail -1")
TUNNEL_URL = r.strip() if r else "UNKNOWN"
print(f"\n=== ACTIVE TUNNEL URL: {TUNNEL_URL} ===")
print(f"=== STUDIO WG PUBKEY: QGYSOqQp+3E3M0SO6E/imvGRxW1mXADrwfsir6swiho= ===")

    pass
if __name__ == '__main__':
