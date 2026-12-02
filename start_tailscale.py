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

# Step 1: Start tailscaled daemon
print("=== Start tailscaled ===")
r = run("sudo systemctl start tailscaled 2>&1", timeout=30)
print(r[:500])

# Step 2: Check status
print("\n=== Check status ===")
r = run("sudo systemctl status tailscaled 2>&1 | head -20", timeout=15)
print(r[:500])

# Step 3: Enable on boot
print("\n=== Enable on boot ===")
r = run("sudo systemctl enable tailscaled 2>&1", timeout=15)
print(r[:300])

# Step 4: Start Tailscale as exit node (correct flags)
print("\n=== Start Tailscale exit node ===")
r = run("sudo tailscale up --advertise-exit-node --reset 2>&1", timeout=30)
print(r[:1000])

# Step 5: Check Tailscale status
print("\n=== Tailscale Status ===")
r = run("tailscale status 2>&1")
print(r[:500])
