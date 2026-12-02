import os, base64, time, json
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

# === FULL AUTO-DEPLOY SCRIPT ===
# This self-deploys everything to $HOME so it survives Studio restart

# Step 1: Create home-based dir for our stuff
print("=== 1. Create home structure ===")
run("mkdir -p /home/zeus/.studio-router/bin /home/zeus/.studio-router/log")
print("OK")

# Step 2: Upload proxy binary to home
with open('nexus/cmd/proxy/proxy-compressed', 'rb') as f:
    bin_data = f.read()
chunk_size = 70000
chunks = [bin_data[i:i+chunk_size] for i in range(0, len(bin_data), chunk_size)]
print(f"Uploading proxy ({len(bin_data)} bytes, {len(chunks)} chunks)...")
for i, chunk in enumerate(chunks):
    b64 = base64.b64encode(chunk).decode()
    run(f"echo '{b64}' > /home/zeus/.studio-router/bin/proxy_chunk_{i}", timeout=10)

reassemble = "(" + " && ".join([f"cat /home/zeus/.studio-router/bin/proxy_chunk_{i}" for i in range(len(chunks))]) + ")"
reassemble += " | base64 -d > /home/zeus/.studio-router/bin/proxy && chmod +x /home/zeus/.studio-router/bin/proxy && rm -f /home/zeus/.studio-router/bin/proxy_chunk_*"
r = run(reassemble, timeout=60)
print(f"Proxy installed: {r[:50]}")

# Step 3: Install wireguard-tools + cloudflared (via curl to home)
print("\n=== 3. Install dependencies ===")
r = run("apt-get install -y -qq wireguard-tools 2>&1 | tail -1", timeout=60)
print(f"wireguard-tools: {r[:50]}")

r = run("curl -fsSL https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-amd64 -o /home/zeus/.studio-router/bin/cloudflared && chmod +x /home/zeus/.studio-router/bin/cloudflared && echo OK", timeout=60)
print(f"cloudflared: {r[:50]}")

# Step 4: Generate WG keys and config
print("\n=== 4. Setup WireGuard ===")
r = run("wg genkey | tee /home/zeus/.studio-router/wg_private | wg pubkey > /home/zeus/.studio-router/wg_public && echo PRIVATE:$(cat /home/zeus/.studio-router/wg_private) && echo PUBLIC:$(cat /home/zeus/.studio-router/wg_public)")
r_clean = r.encode('ascii', errors='replace').decode('ascii')
print(r_clean[:300])

r = run("cat /home/zeus/.studio-router/wg_public")
STUDIO_PUBKEY = r.strip()

# Step 5: Create the startup script in $HOME
print("\n=== 5. Create startup script ===")
STARTUP_SCRIPT = """#!/bin/bash
# Studio Router - deployed in $HOME for persistence
HOME_DIR="/home/zeus/.studio-router"
LOG_FILE="$HOME_DIR/log/startup.log"

log() {
    echo "[$(date '+%Y-%m-%d %H:%M:%S')] $1" >> "$LOG_FILE"
}

log "=== STUDIO ROUTER STARTING ==="

# 1. Enable IP forwarding
sysctl -w net.ipv4.ip_forward=1 >/dev/null 2>&1

# 2. Generate WG keys if missing
if [ ! -f "$HOME_DIR/wg_private" ]; then
    wg genkey | tee "$HOME_DIR/wg_private" | wg pubkey > "$HOME_DIR/wg_public"
    log "Generated new WG keys"
fi

# 3. Setup WireGuard interface
PRIVATE_KEY=$(cat "$HOME_DIR/wg_private")
wg-quick up wg0 2>/dev/null || true
if ! ip link show wg0 up 2>/dev/null; then
    ip link add wg0 type wireguard 2>/dev/null
    ip addr add 10.0.0.1/24 dev wg0
    wg set wg0 private-key <(echo "$PRIVATE_KEY") listen-port 51820
    ip link set wg0 up
    iptables -A FORWARD -i wg0 -j ACCEPT 2>/dev/null
    iptables -t nat -A POSTROUTING -o enp39s0 -j MASQUERADE 2>/dev/null
    log "WireGuard interface created"
fi

# 4. Start proxy (SOCKS5:1080 + HTTP:8080)
if ! pgrep -f proxy >/dev/null; then
    $HOME_DIR/bin/proxy > "$HOME_DIR/log/proxy.log" 2>&1 &
    sleep 2
    log "Proxy started (PID: $(pgrep -f proxy))"
fi

# 5. Start cloudflared tunnel
if ! pgrep -f cloudflared >/dev/null; then
    $HOME_DIR/bin/cloudflared tunnel --url http://localhost:8080 --no-autoupdate > "$HOME_DIR/log/cloudflared.log" 2>&1 &
    sleep 8
    TUNNEL_URL=$(grep -o 'https://[^ ]*\\.trycloudflare\\.com' "$HOME_DIR/log/cloudflared.log" | head -1)
    if [ -n "$TUNNEL_URL" ]; then
        log "Tunnel URL: $TUNNEL_URL"
    else
        log "Tunnel started (URL pending)"
    fi
fi

log "=== STUDIO ROUTER READY ==="

# 6. Monitor loop
while true; do
    sleep 120
    if ! pgrep -f proxy >/dev/null; then
        log "Proxy DEAD - restarting"
        $HOME_DIR/bin/proxy > "$HOME_DIR/log/proxy.log" 2>&1 &
    fi
    if ! pgrep -f cloudflared >/dev/null; then
        log "Tunnel DEAD - restarting"
        $HOME_DIR/bin/cloudflared tunnel --url http://localhost:8080 --no-autoupdate > "$HOME_DIR/log/cloudflared.log" 2>&1 &
    fi
done
"""

startup_b64 = base64.b64encode(STARTUP_SCRIPT.encode()).decode()
r = run(f"echo '{startup_b64}' | base64 -d > /home/zeus/.studio-router/start.sh && chmod +x /home/zeus/.studio-router/start.sh && echo OK")
print(f"Start script: {r[:50]}")

# Step 6: Add to .profile for auto-start on login
print("\n=== 6. Add auto-start hook ===")
run("""cat > /home/zeus/.profile.append << 'EOF'

# STUDIO ROUTER - Auto-start tunnel proxy
if [ -f /home/zeus/.studio-router/start.sh ]; then
    nohup /home/zeus/.studio-router/start.sh > /home/zeus/.studio-router/log/boot.log 2>&1 &
fi
EOF
cat /home/zeus/.profile /home/zeus/.profile.append > /home/zeus/.profile.new && mv /home/zeus/.profile.new /home/zeus/.profile && rm /home/zeus/.profile.append && echo OK""")
print("Profile hook added")

# Step 7: Start it now
print("\n=== 7. Start router ===")
run("pkill -f 'proxy|cloudflared|studio-router' 2>/dev/null || true")
time.sleep(2)
r = run("nohup /home/zeus/.studio-router/start.sh > /home/zeus/.studio-router/log/boot.log 2>&1 & sleep 15 && echo 'STARTED' && ps aux | grep -E 'proxy|cloudflared' | grep -v grep | wc -l")
r_clean = r.encode('ascii', errors='replace').decode('ascii')
print(f"Running processes: {r_clean[:100]}")

# Step 8: Get tunnel URL
print("\n=== 8. Get tunnel URL ===")
r = run("grep -o 'https://[^ ]*\\.trycloudflare\\.com' /home/zeus/.studio-router/log/cloudflared.log | tail -1")
TUNNEL_URL = r.strip() if r.strip() else "PENDING"
print(f"TUNNEL URL: {TUNNEL_URL}")

# Step 9: Save config for the user
print("\n=== 9. Save config ===")
config = {
    "tunnel_url": TUNNEL_URL,
    "wg_pubkey": STUDIO_PUBKEY,
    "public_ip": run("curl -s ifconfig.me"),
    "socks5_port": 1080,
    "http_proxy_port": 8080,
    "wg_network": "10.0.0.0/24",
    "wg_server_ip": "10.0.0.1",
}
run(f"echo '{json.dumps(config)}' > /home/zeus/.studio-router/config.json")
print(json.dumps(config, indent=2))

print(f"\n=== ✅ ROUTER READY ===")
print(f"🌐 Tunnel URL: {TUNNEL_URL}")
print(f"🔑 Studio WG PubKey: {STUDIO_PUBKEY}")
print(f"📁 Config saved: /home/zeus/.studio-router/")
print(f"🔄 Auto-start: ~/.profile (survives Studio restart)")

    pass
if __name__ == '__main__':
