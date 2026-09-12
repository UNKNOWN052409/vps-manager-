import os, time, base64, json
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

print("=== 1. Clean slate ===")
run("sudo pkill proxy; sudo pkill cloudflared; sudo pkill relay; sleep 2")
print("cleaned")

print("\n=== 2. Get tunnel URL ===")
r = run("cat /tmp/cf_tunnel.log 2>&1 | grep -o 'https://[^ ]*\\.trycloudflare\\.com' | head -1")
TUNNEL_URL = r.strip() if r else "UNKNOWN"
print(f"Tunnel URL: {TUNNEL_URL}")

print("\n=== 3. Get WG public key ===")
r = run("cat /tmp/wg_public 2>/dev/null || (wg genkey | tee /tmp/wg_private | wg pubkey > /tmp/wg_public && cat /tmp/wg_public)")
STUDIO_PUBKEY = r.strip()
print(f"Studio WG PubKey: {STUDIO_PUBKEY}")

print("\n=== 4. Get public IP ===")
r = run("curl -s ifconfig.me")
PUBLIC_IP = r.strip()
print(f"Studio Public IP: {PUBLIC_IP}")

print("\n=== 5. Check WireGuard interface ===")
r = run("sudo wg show wg0 2>&1")
print(r[:300])

print("\n=== 6. Restart proxy + cloudflared ===")
r = run("sudo nohup /usr/local/bin/proxy > /tmp/proxy.log 2>&1 & sleep 2 && echo 'proxy ok'")
print(r[:100])
r = run("sudo nohup /tmp/cloudflared tunnel --url http://localhost:8080 --no-autoupdate > /tmp/cf_tunnel.log 2>&1 & sleep 8 && cat /tmp/cf_tunnel.log | grep -o 'https://[^ ]*\\.trycloudflare\\.com' | head -1")
TUNNEL_URL = r.strip()
print(f"New Tunnel: {TUNNEL_URL}")

print("\n=== 7. Verify proxy works ===")
r = run("curl -s -o /dev/null -w '%{http_code}' --max-time 5 http://localhost:8080 2>&1")
print(f"HTTP proxy: {r}")

print("\n=== SAVE CONFIG ===")
config = {
    "studio_public_ip": PUBLIC_IP,
    "studio_wg_pubkey": STUDIO_PUBKEY,
    "tunnel_url": TUNNEL_URL,
    "socks5_port": 1080,
    "http_proxy_port": 8080,
    "wg_network": "10.0.0.0/24",
    "wg_server_ip": "10.0.0.1",
    "wg_port": 51820,
    "wg_preshared_key": "",
    "setup_date": "2026-07-18",
    "status": "active"
}
print(json.dumps(config, indent=2))

# Save to Studio
config_b64 = base64.b64encode(json.dumps(config).encode()).decode()
run(f"echo '{config_b64}' | base64 -d | sudo tee /etc/studio-routing.json")
print("\nConfig saved to /etc/studio-routing.json on Studio")

    pass
if __name__ == '__main__':
