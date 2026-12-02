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

def run(cmd):
    body = CloudSpaceServiceExecuteCommandInCloudSpaceBody()
    body.command = cmd
    body.timeout_seconds = 30
    return api.cloud_space_service_execute_command_in_cloud_space(body, pid, sid).to_dict().get('output', '').strip()

results = {}

checks = [
    ('OS+ARCH', 'uname -a'),
    ('PUBLIC_IP', 'curl -s ifconfig.me'),
    ('SENTRY', 'ps aux | grep -v grep | grep sentry || true'),
    ('TAILSCALE', 'which tailscale || echo missing'),
    ('WG', 'which wg || echo missing'),
    ('IPTABLES', 'which iptables || echo missing'),
    ('NIX_SHELL', 'which nix-shell || echo missing'),
    ('SUDO', 'sudo -n echo ok 2>&1 || echo no'),
    ('CRONTAB', 'crontab -l 2>&1 || echo empty'),
    ('SYSTEMCTL', 'which systemctl || echo missing'),
    ('SYSCTL', 'which sysctl || echo missing'),
    ('NETSTAT', 'which netstat || echo missing'),
    ('IP_CMD', 'which ip || echo missing'),
    ('DOCKER_PS', 'docker ps --format "{{.Names}}" 2>&1 || true'),
    ('FREE', 'free -h'),
    ('IP_LINK', 'ip link show 2>/dev/null | head -30'),
    ('ROUTE', 'ip route show 2>/dev/null | head -10'),
    ('INTERNET_SPEED', 'curl -s -o /dev/null -w "%{speed_download}" --max-time 10 https://speed.cloudflare.com/__down?bytes=5000000 2>&1 || echo fail'),
]

for label, cmd in checks:
    try:
        r = run(cmd)
        results[label] = r[:300]
    except Exception as e:
        results[label] = 'ERROR: ' + str(e)

for k, v in results.items():
    print('{}: {}'.format(k, v))
