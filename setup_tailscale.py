import os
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

sid = '01kxngd599cvf5etcz0ap6m26k'
pid = '01kxkmaz9njsbdgnxpncjpybdq'

def run(cmd, timeout=60):
    body = CloudSpaceServiceExecuteCommandInCloudSpaceBody()
    body.command = cmd
    body.timeout_seconds = timeout
    return api.cloud_space_service_execute_command_in_cloud_space(body, pid, sid).to_dict().get('output', '').strip()

# Step 1: Install Tailscale
print("=== Installing Tailscale ===")
r = run("curl -fsSL https://tailscale.com/install.sh | sh 2>&1", timeout=120)
print(r[:800])

# Step 2: Check if installed
print("\n=== Check Tailscale ===")
r = run("which tailscale && tailscale version 2>&1")
print(r[:300])

# Step 3: Enable IP forwarding (needed for exit node)
print("\n=== Enable IP Forwarding ===")
r = run("sudo sysctl -w net.ipv4.ip_forward=1 && sudo sysctl -w net.ipv6.conf.all.forwarding=1 2>&1")
print(r[:300])

# Step 4: Make IP forwarding persistent
print("\n=== Persistent IP Forwarding ===")
r = run("echo 'net.ipv4.ip_forward=1' | sudo tee /etc/sysctl.d/99-tailscale.conf && echo 'net.ipv6.conf.all.forwarding=1' | sudo tee -a /etc/sysctl.d/99-tailscale.conf 2>&1")
print(r[:300])

# Step 5: Start Tailscale as exit node
print("\n=== Start Tailscale Exit Node ===")
r = run("sudo tailscale up --advertise-exit-node --accept-routing --accept-dns=false 2>&1")
print(r[:1000])

# Step 6: Check login URL
print("\n=== Tailscale Status ===")
r = run("tailscale status 2>&1")
print(r[:500])
