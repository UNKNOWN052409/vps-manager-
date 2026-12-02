import os
# LIGHTNING_API_KEY must be set in the environment (was hardcoded and leaked)
from lightning_sdk.lightning_cloud.login import Auth
from lightning_sdk.lightning_cloud.openapi import Configuration, ApiClient, CloudSpaceServiceApi
from lightning_sdk.lightning_cloud.openapi.models import CloudSpaceServiceExecuteCommandInCloudSpaceBody
import sys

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
    try:
        return api.cloud_space_service_execute_command_in_cloud_space(body, pid, sid).to_dict().get('output', '').strip()
    except Exception as e:
        return f"ERROR: {e}"

checks = [
    ("OS", "uname -a"),
    ("PUBLIC_IP", "curl -s ifconfig.me"),
    ("WG", "which wg && wg --version"),
    ("IPTABLES_NAT", "sudo iptables -t nat -L -n 2>&1 | head -5"),
    ("CLOUDFLARED", "which cloudflared 2>&1 || echo NOT_FOUND"),
    ("GOST", "which gost 2>&1 || echo NOT_FOUND"),
    ("SOCAT", "which socat 2>&1 || echo NOT_FOUND"),
    ("FRP", "which frpc 2>&1 || echo NOT_FOUND"),
    ("NOHUP", "which nohup 2>&1"),
    ("SCREEN", "which screen 2>&1 || echo NOT_FOUND"),
    ("TMUX", "which tmux 2>&1 || echo NOT_FOUND"),
    ("PYTHON", "python3 --version"),
    ("GO", "go version 2>/dev/null || echo NOT_FOUND"),
    ("SYSTEMD", "systemctl --version 2>&1 | head -1"),
    ("IP_FORWARD", "cat /proc/sys/net/ipv4/ip_forward"),
    ("INTERNET_SPEED", "curl -s -o /dev/null -w '%{speed_download} B/s' --max-time 15 https://speed.cloudflare.com/__down?bytes=10000000 2>&1 || echo 'speed_test_failed'"),
    ("SENTRY_AGENT", "ps aux | grep sentry | grep -v grep | head -3"),
    ("DOCKER", "docker ps --format '{{.Names}}' 2>&1 | head -5"),
    ("PROXY_REACHABLE", "curl -s -o /dev/null -w '%{http_code}' --max-time 5 https://ourproxy.sryze.cc/ 2>&1 || echo 'proxy_unreachable'"),
    ("AVAILABLE_PORTS", "ss -tlnp 2>/dev/null | head -20"),
    ("PUBLIC_IP6", "curl -s -6 ifconfig.me 2>&1 || echo 'no_ipv6'"),
    ("DEFAULT_ROUTE", "ip route show default"),
]

for label, cmd in checks:
    r = run(cmd)
    r_clean = r.encode('ascii', errors='replace').decode('ascii')
    print(f"[{label}]: {r_clean[:300]}")
    sys.stdout.flush()
