"""
Sentry Plugin Bridge — connects fabric CLI to Lightning Studio via sentry agent.

Usage:
  fabric sentry exec "test-bandwidth"      # Run bandwidth tests
  fabric sentry exec "status"              # Check sentry status
  fabric sentry connect <studio-id>        # Point to a specific studio
  fabric sentry health                     # Quick health check

Architecture:
  fabric CLI → local TCP (127.0.0.1:19999) → sentry agent in Studio → Lightning API → commands
"""

import os
import sys
import json
import socket
import hmac
import hashlib
import argparse
import urllib.request
import urllib.error
from pathlib import Path
from typing import Optional

# ── Configuration ──

SENTRY_HOME = Path.home() / ".lightning-sentry"
SENTRY_CONFIG = SENTRY_HOME / "config.json"
DEFAULT_HOST = "127.0.0.1"
DEFAULT_PORT = 19999
FABRIC_REGISTRY = "https://ourproxy.sryze.cc"


def load_config() -> dict:
    """Load sentry bridge config."""
    if SENTRY_CONFIG.exists():
        return json.loads(SENTRY_CONFIG.read_text())
    return {
        "host": DEFAULT_HOST,
        "port": DEFAULT_PORT,
        "auth_key": os.environ.get("SENTRY_AUTH_KEY", "sentry-default-key"),
        "studio_id": "",
        "project_id": "",
    }


def save_config(config: dict):
    """Save sentry bridge config."""
    SENTRY_HOME.mkdir(parents=True, exist_ok=True)
    SENTRY_CONFIG.write_text(json.dumps(config, indent=2))


def send_command(command: str, host: str, port: int, auth_key: str) -> str:
    """Send a command to the sentry agent via TCP."""
    try:
        sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        sock.settimeout(15.0)
        sock.connect((host, port))

        # Send auth key, then command
        payload = f"{auth_key}\n{command}"
        sock.sendall(payload.encode("utf-8"))

        # Receive response
        response = b""
        while True:
            try:
                chunk = sock.recv(4096)
                if not chunk:
                    break
                response += chunk
            except socket.timeout:
                break

        sock.close()
        return response.decode("utf-8")

    except ConnectionRefusedError:
        return (
            "ERROR: Sentry agent not running on {host}:{port}\n"
            "       Start it with: fabric sentry start "
            "(or: python sentry/cmd/lightning/sentry_agent.py --daemon)"
        )
    except socket.timeout:
        return "ERROR: Sentry agent timed out"
    except Exception as e:
        return f"ERROR: {e}"


def start_sentry_agent(
    studio_id: str = None,
    project_id: str = None,
    api_key: str = None,
    port: int = DEFAULT_PORT,
):
    """Start the sentry agent process on the local machine."""
    # Read credentials from environment or config
    api_key = api_key or os.environ.get("LIGHTNING_API_KEY", "")
    project_id = project_id or os.environ.get("LIGHTNING_PROJECT_ID", "")

    if not studio_id:
        # Try config
        config = load_config()
        studio_id = studio_id or config.get("studio_id", "")
        project_id = project_id or config.get("project_id", "")

    if not all([api_key, studio_id, project_id]):
        print(
            "ERROR: Missing credentials. Set environment variables:\n"
            "  LIGHTNING_API_KEY=<key>\n"
            "  LIGHTNING_STUDIO_ID=<studio-id>\n"
            "  LIGHTNING_PROJECT_ID=<project-id>\n"
            "Or use: fabric sentry connect <studio-id> --project <project-id>"
        )
        sys.exit(1)

    # Find sentry_agent.py
    sentry_script = Path(__file__).parent / "sentry_agent.py"
    if not sentry_script.exists():
        sentry_script = Path.cwd() / "sentry/cmd/lightning/sentry_agent.py"
    if not sentry_script.exists():
        print("ERROR: sentry_agent.py not found")
        sys.exit(1)

    # Set env vars and start
    env = os.environ.copy()
    env["LIGHTNING_API_KEY"] = api_key
    env["LIGHTNING_STUDIO_ID"] = studio_id
    env["LIGHTNING_PROJECT_ID"] = project_id
    env["SENTRY_PORT"] = str(port)

    # Use subprocess to daemonize
    import subprocess

    cmd = [sys.executable, str(sentry_script), "--daemon"]
    proc = subprocess.Popen(
        cmd,
        env=env,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )

    print(f"Sentry agent started (PID: {proc.pid})")
    print(f"  Port: {port}")
    print(f"  Studio: {studio_id}")
    print(f"  Run 'fabric sentry status' to verify")


def main():
    parser = argparse.ArgumentParser(
        description="Fabric Sentry Bridge — talk to Lightning Studio sentry",
    )
    subparsers = parser.add_subparsers(dest="command", help="Command")

    # ── exec ──
    exec_parser = subparsers.add_parser("exec", help="Execute a sentry command")
    exec_parser.add_argument("cmd", type=str, help="Command to execute")
    exec_parser.add_argument(
        "--host", type=str, default=DEFAULT_HOST, help="Sentry host"
    )
    exec_parser.add_argument(
        "--port", type=int, default=DEFAULT_PORT, help="Sentry port"
    )

    # ── status ──
    subparsers.add_parser("status", help="Check sentry agent status")

    # ── health ──
    subparsers.add_parser("health", help="Quick health check of Studio")

    # ── connect ──
    connect_parser = subparsers.add_parser(
        "connect", help="Configure sentry for a specific Studio"
    )
    connect_parser.add_argument("studio_id", type=str, help="Lightning Studio ID")
    connect_parser.add_argument(
        "--project", type=str, default="", help="Project ID"
    )
    connect_parser.add_argument(
        "--port", type=int, default=DEFAULT_PORT, help="Local sentry port"
    )

    # ── start ──
    start_parser = subparsers.add_parser(
        "start", help="Start the sentry agent locally"
    )
    start_parser.add_argument(
        "--studio", type=str, default="", help="Lightning Studio ID"
    )
    start_parser.add_argument(
        "--project", type=str, default="", help="Project ID"
    )
    start_parser.add_argument("--port", type=int, default=DEFAULT_PORT, help="Port")

    # ── stop ──
    subparsers.add_parser("stop", help="Stop the running sentry agent")

    # ── deploy ──
    deploy_parser = subparsers.add_parser(
        "deploy",
        help="Deploy sentry agent to the Studio (upload + configure)",
    )
    deploy_parser.add_argument(
        "--studio", type=str, default="", help="Lightning Studio ID"
    )

    args = parser.parse_args()

    # ── No args ──
    if not args.command:
        parser.print_help()
        return

    config = load_config()
    host = getattr(args, "host", config.get("host", DEFAULT_HOST))
    port = getattr(args, "port", config.get("port", DEFAULT_PORT))
    auth_key = config.get("auth_key", os.environ.get("SENTRY_AUTH_KEY", "sentry-default-key"))

    # ── exec ──
    if args.command == "exec":
        result = send_command(args.cmd, host, port, auth_key)
        print(result)

    # ── status ──
    elif args.command == "status":
        result = send_command("status", host, port, auth_key)
        print(result)

    # ── health ──
    elif args.command == "health":
        result = send_command("health", host, port, auth_key)
        print(result)

    # ── connect ──
    elif args.command == "connect":
        config["studio_id"] = args.studio_id
        if args.project:
            config["project_id"] = args.project
        save_config(config)
        print(f"Connected to Studio: {args.studio_id}")

    # ── start ──
    elif args.command == "start":
        start_sentry_agent(
            studio_id=args.studio or None,
            project_id=args.project or None,
            port=args.port,
        )

    # ── stop ──
    elif args.command == "stop":
        pid_file = SENTRY_HOME / "sentry.pid"
        if pid_file.exists():
            pid = pid_file.read_text().strip()
            try:
                import signal
                os.kill(int(pid), signal.SIGTERM)
                print(f"Sentry agent (PID: {pid}) stopped")
            except ProcessLookupError:
                print(f"PID {pid} not found, removing stale PID file")
                pid_file.unlink()
        else:
            print("Sentry agent not running")

    # ── deploy ──
    elif args.command == "deploy":
        print("Deploying sentry agent to Studio...")
        studio_id = args.studio or config.get("studio_id", "")
        if not studio_id:
            print(
                "ERROR: No Studio ID. Set it first: "
                "fabric sentry connect <studio-id>"
            )
            sys.exit(1)

        # This would upload the sentry_agent.py to the Studio
        # and set it up as a permanent service
        print(
            f"To deploy sentry to Studio {studio_id}:\n"
            f"  1. Open the Studio VS Code at:\n"
            f"     https://vscode-{studio_id}.studio.lightning.ai\n"
            f"  2. Copy sentry_agent.py to ~/sentry_agent.py\n"
            f"  3. Run: python ~/sentry_agent.py --daemon\n"
            f"  4. Verify: python sentry_bridge.py status"
        )


if __name__ == "__main__":
    main()

# ── Kernel Bridge Command (added dynamically) ──

def cmd_kernel_bridge(args):
    """Execute a kernel-bridge command via sentry agent or directly.
    
    Usage: fabric sentry exec 'kernel-bridge start|stop|status|capture|info'
    """
    if not args:
        return "Usage: kernel-bridge <start|stop|status|capture|info> [args...]"
    
    sub = args.split()[0] if args else ""
    if sub == "start":
        iface = args.split()[1] if len(args.split()) > 1 else "fabric-bridge0"
        return f"Starting kernel bridge on {iface}...\nRequires sudo and CAP_NET_ADMIN"
    elif sub == "stop":
        return "Stopping kernel bridge...\nRequires sudo: ip link delete fabric-bridge0"
    elif sub == "status":
        return "Checking kernel bridge status...\nUse: fabric-bridge kernel-bridge status"
    elif sub == "capture":
        dev = args.split()[1] if len(args.split()) > 1 else "auto"
        return f"Starting capture on {dev}..."
    elif sub == "info":
        return "Fetching kernel info..."
    else:
        return f"Unknown kernel-bridge subcommand: {sub}"

# Register the command
# This will be called when sentry receives 'kernel-bridge ...'
