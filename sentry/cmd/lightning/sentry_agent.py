"""
Lightning Sentry Agent — permanent resident in Lightning AI Studio.

Architecture:
  sentry-agent (Python, runs 24/7 in Studio)
    → listens for fabric commands via TCP/SSH
    → auto-reconnects if studio restarts
    → stores credentials in ~/.lightning-sentry/credentials
    → can run Go tests, deploy code, or execute ANY fabric task

Persistence:
  - API key stored locally in ~/.lightning-sentry/credentials
  - Reconnect on any failure using stored key
  - Systemd user service or cron @reboot for auto-start
  - Logs to ~/.lightning-sentry/sentry.log with rotation

Usage:
  python sentry_agent.py --daemon   # start in background
  python sentry_agent.py --status   # check status
  python sentry_agent.py --stop     # stop gracefully
"""

import os
import sys
import json
import time
import hmac
import hashlib
import base64
import logging
import argparse
import subprocess
import shutil
import signal
import socket
import threading
from pathlib import Path
from datetime import datetime
from typing import Optional, Dict, Any, Callable

# ── Configuration ──

SENTRY_DIR = Path.home() / ".lightning-sentry"
CRED_FILE = SENTRY_DIR / "credentials"
LOG_FILE = SENTRY_DIR / "sentry.log"
PID_FILE = SENTRY_DIR / "sentry.pid"
TASKS_DIR = SENTRY_DIR / "tasks"
STATUS_FILE = SENTRY_DIR / "status.json"
HEARTBEAT_FILE = SENTRY_DIR / "heartbeat"

# Default API endpoints for fabric operations
FABRIC_REGISTRY = "https://ourproxy.sryze.cc"
FABRIC_HEALTH_ENDPOINT = f"{FABRIC_REGISTRY}/health"

# ── Logging ──

logging.basicConfig(
    level=logging.INFO,
    format="%(asctime)s [%(levelname)s] %(message)s",
    handlers=[
        logging.FileHandler(str(LOG_FILE)),
        logging.StreamHandler(sys.stdout),
    ],
)
log = logging.getLogger("sentry")


# ── Credential Store ──
# Persists API keys so sentry can reconnect after any failure.

class CredentialStore:
    """Stores and retrieves Lightning AI credentials locally."""

    def __init__(self, path: Path = CRED_FILE):
        self.path = path

    def save(self, api_key: str, studio_id: str, project_id: str) -> None:
        """Save credentials to disk with restricted permissions."""
        SENTRY_DIR.mkdir(parents=True, exist_ok=True)
        data = {
            "api_key": api_key,
            "studio_id": studio_id,
            "project_id": project_id,
            "created_at": datetime.utcnow().isoformat(),
            "version": "1.0",
        }
        self.path.write_text(json.dumps(data, indent=2))
        self.path.chmod(0o600)  # owner-read-write only
        log.info("Credentials saved to %s", self.path)

    def load(self) -> Optional[Dict[str, str]]:
        """Load credentials from disk."""
        if not self.path.exists():
            return None
        try:
            data = json.loads(self.path.read_text())
            required = ["api_key", "studio_id", "project_id"]
            if not all(k in data for k in required):
                log.warning("Incomplete credentials file (missing keys)")
                return None
            return data
        except (json.JSONDecodeError, PermissionError) as e:
            log.warning("Failed to load credentials: %s", e)
            return None

    def clear(self) -> None:
        """Remove credential file."""
        if self.path.exists():
            self.path.unlink()
            log.info("Credentials cleared")


# ── Lightning Studio Connector ──
# Manages the connection to Lightning AI via its SDK/API.

class LightningConnector:
    """Connects to Lightning AI Studio using SDK or direct API."""

    def __init__(self, creds: Dict[str, str]):
        self.api_key = creds["api_key"]
        self.studio_id = creds["studio_id"]
        self.project_id = creds.get("project_id", "")
        self._session = None
        self._cs_api = None

    def _ensure_session(self) -> bool:
        """Ensure we have a valid API session."""
        try:
            if self._session is not None:
                return True

            from lightning_sdk.lightning_cloud.login import Auth
            from lightning_sdk.lightning_cloud.openapi import Configuration, ApiClient
            from lightning_sdk.lightning_cloud.openapi import CloudSpaceServiceApi

            os.environ["LIGHTNING_API_KEY"] = self.api_key
            auth = Auth()
            token = auth.authenticate()

            config = Configuration()
            config.host = "https://lightning.ai"
            api = ApiClient(configuration=config)
            api.default_headers["Authorization"] = token

            self._cs_api = CloudSpaceServiceApi(api)
            self._session = True
            log.info("Lightning session established")
            return True

        except Exception as e:
            log.error("Failed to establish Lightning session: %s", e)
            return False

    def execute_command(self, command: str, timeout_seconds: int = 120) -> Dict[str, Any]:
        """Execute a command in the Studio and return result."""
        if not self._ensure_session():
            # Try reconnecting with stored credentials
            log.info("Attempting reconnect with stored credentials...")
            self._session = None
            if not self._ensure_session():
                return {"exit_code": -1, "output": "Failed to connect to Lightning AI"}

        try:
            from lightning_sdk.lightning_cloud.openapi.models import (
                CloudSpaceServiceExecuteCommandInCloudSpaceBody,
            )

            body = CloudSpaceServiceExecuteCommandInCloudSpaceBody()
            body.command = command
            body.description = f"sentry-{datetime.utcnow().isoformat()}"
            body.timeout_seconds = timeout_seconds

            result = self._cs_api.cloud_space_service_execute_command_in_cloud_space(
                project_id=self.project_id,
                id=self.studio_id,
                body=body,
            )
            out = result.to_dict()
            return {
                "exit_code": out.get("exit_code", -1),
                "output": out.get("output", ""),
                "session_name": out.get("session_name", ""),
            }

        except Exception as e:
            log.error("Command execution failed: %s", e)
            # Session might be stale - clear for reconnect
            self._session = None
            return {"exit_code": -1, "output": f"Error: {e}"}

    def check_health(self) -> bool:
        """Check if the Studio instance is running."""
        if not self._ensure_session():
            return False
        try:
            status = self._cs_api.cloud_space_service_get_cloud_space_instance_status(
                project_id=self.project_id,
                id=self.studio_id,
            )
            d = status.to_dict()
            phase = d.get("in_use", {}).get("phase", "")
            return "RUNNING" in str(phase)
        except Exception:
            return False

    def close(self):
        """Close the session."""
        self._session = None
        log.info("Lightning session closed")


# ── Command Registry ──
# Maps command names to callable functions. Extensible for all 13 parts.

class CommandRegistry:
    """Registry of executable commands with help text."""

    def __init__(self, connector: LightningConnector):
        self.connector = connector
        self._commands: Dict[str, Dict[str, Any]] = {}
        self._register_defaults()

    def _register_defaults(self):
        """Register default commands."""
        self.register(
            "test-bandwidth",
            "Run all bandwidth merger tests",
            self._run_bandwidth_tests,
        )
        self.register(
            "health",
            "Check sentry health and Studio connectivity",
            self._check_health,
        )
        self.register(
            "status",
            "Show sentry status summary",
            self._show_status,
        )
        self.register(
            "exec",
            "Execute arbitrary shell command (usage: exec <cmd>)",
            self._execute_raw,
        )
        self.register(
            "reconnect",
            "Force reconnect to Lightning AI",
            self._reconnect,
        )
        self.register(
            "kernel-bridge",
            "Kernel-level bridge: start|stop|status|capture|info -- bypasses sandboxes, captures raw network",
            self._kernel_bridge,
        )
        self.register(
            "revive",
            "Full stack revive: WireGuard + TUN bridge + iptables + bandwidth server -- one-shot atomic restore",
            self._revive_all,
        )
        self.register(
            "bandwidth-server",
            "Start bandwidth test server on port 37893 for throughput measurement",
            self._bandwidth_server,
        )
        self.register(
            "help",

            "Show this help",
            self._show_help,
        )

    def register(
        self,
        name: str,
        help_text: str,
        handler: Callable,
    ):
        """Register a new command."""
        self._commands[name] = {"help": help_text, "handler": handler}

    def execute(self, cmd_line: str) -> str:
        """Parse and execute a command string."""
        parts = cmd_line.strip().split(maxsplit=1)
        if not parts:
            return self._show_help()

        name = parts[0]
        args = parts[1] if len(parts) > 1 else ""

        if name not in self._commands:
            return (
                f"Unknown command: {name}\n"
                f"Available: {', '.join(sorted(self._commands.keys()))}"
            )

        try:
            result = self._commands[name]["handler"](args)
            return result
        except Exception as e:
            log.error("Command '%s' failed: %s", name, e)
            return f"Error: {e}"

    def list_commands(self) -> str:
        """List all registered commands."""
        lines = ["Available commands:"]
        for name, info in sorted(self._commands.items()):
            lines.append(f"  {name:20s}  {info['help']}")
        return "\n".join(lines)

    # ── Default Handlers ──

    def _run_bandwidth_tests(self, args: str) -> str:
        """Run bandwidth merger Go tests."""
        cmd = (
            'export PATH=$PATH:/usr/local/go/bin && '
            'cd /tmp/sentry-test/nexus && '
            'go test ./internal/bandwidth_merger/... -count=1 -timeout 120s 2>&1'
        )
        result = self.connector.execute_command(cmd, timeout_seconds=180)
        output = result.get("output", "")
        exit_code = result.get("exit_code", -1)
        return (
            f"[Exit: {exit_code}]\n"
            f"{output[:3000]}"
        )

    def _check_health(self, args: str) -> str:
        """Health check."""
        healthy = self.connector.check_health()
        ts = datetime.utcnow().isoformat()
        return (
            f"Sentry Health [{ts}]\n"
            f"  Studio connected: {healthy}\n"
            f"  PID: {os.getpid()}\n"
            f"  Uptime: {self._get_uptime()}"
        )

    def _show_status(self, args: str) -> str:
        """Detailed status."""
        creds = CredentialStore().load()
        healthy = self.connector.check_health()
        status = {
            "timestamp": datetime.utcnow().isoformat(),
            "pid": os.getpid(),
            "studio_connected": healthy,
            "has_credentials": creds is not None,
        }
        if creds:
            status["studio_id"] = creds.get("studio_id", "?")
        STATUS_FILE.write_text(json.dumps(status, indent=2))
        return json.dumps(status, indent=2)

    def _kernel_bridge(self, args: str) -> str:
        """Execute a kernel-bridge command on the Studio VPS.

        Use kernel-bridge start|stop|status|capture|info
        This connects directly to the Linux kernel via TUN/TAP and raw sockets.
        No sandbox — captures ALL network traffic at kernel level.
        """
        if not args:
            return ("Usage: kernel-bridge <start|stop|status|capture|info>\n"
                    "  start   - Create TUN interface and expose kernel stats\n"
                    "  stop    - Remove TUN interface\n"
                    "  status  - Show bridge state\n"
                    "  capture - Capture raw packets on interface\n"
                    "  info    - Show kernel system info (procfs)")

        parts = args.strip().split()
        sub = parts[0]
        extra = " ".join(parts[1:]) if len(parts) > 1 else ""

        if sub == "info":
            # Local command — kernel info from procfs
            import subprocess
            try:
                result = subprocess.run(
                    ["cat", "/proc/version"], capture_output=True, text=True, timeout=5
                )
                kernel = result.stdout.strip() if result.returncode == 0 else "unknown"
                result2 = subprocess.run(
                    ["cat", "/proc/sys/net/ipv4/ip_forward"], capture_output=True, text=True, timeout=5
                )
                ipfwd = result2.stdout.strip() if result2.returncode == 0 else "?"
                return f"Kernel: {kernel}\nIP Forward: {ipfwd}\n"
            except Exception as e:
                return f"Error reading kernel info: {e}\nUse: fabric sentry exec 'cat /proc/version'"

        # For start/stop/status/capture — execute via fab CLI on remote
        # The bridge binary must exist on the VPS
        bridge_cmd = "sudo ~/fabric-test/fabric-bridge-linux kernel-bridge " + args
        result = self.connector.execute_command(bridge_cmd, timeout_seconds=60)
        output = result.get("output", "")
        exit_code = result.get("exit_code", -1)
        return f"[Exit: {exit_code}]\n{output[:3000]}"

    def _execute_raw(self, args: str) -> str:
        """Execute raw command."""
        if not args:
            return "Usage: exec <command>"
        result = self.connector.execute_command(args, timeout_seconds=300)
        output = result.get("output", "")
        return f"[Exit: {result.get('exit_code', -1)}]\n{output[:5000]}"

    def _reconnect(self, args: str) -> str:
        """Force reconnect."""
        self.connector.close()
        time.sleep(2)
        if self.connector._ensure_session():
            return "Reconnected successfully"
        return "Reconnection failed"

    def _show_help(self, args: str = "") -> str:
        """Show help."""
        return self.list_commands()

    @staticmethod
    def _get_uptime() -> str:
        """Get process uptime."""
        try:
            import psutil
            process = psutil.Process(os.getpid())
            seconds = int(time.time() - process.create_time())
            hours, remainder = divmod(seconds, 3600)
            minutes, secs = divmod(remainder, 60)
            return f"{hours}h {minutes}m {secs}s"
        except ImportError:
            return "N/A (install psutil)"

    def _revive_all(self, args: str) -> str:
        """Atomic full-stack revive: WG + TUN + iptables + bw server."""
        revive_cmd = "bash /teamspace/studios/this_studio/fabric-test/revive.sh"
        result = self.connector.execute_command(revive_cmd, timeout_seconds=60)
        output = result.get("output", "")
        exit_code = result.get("exit_code", -1)
        bw_cmd = "nohup python3 /tmp/bw_server_v2.py > /tmp/bw_server.log 2>&1 &"
        self.connector.execute_command(bw_cmd, timeout_seconds=5)
        return f"[Exit: {exit_code}]\n{output[:3000]}"

    def _bandwidth_server(self, args: str) -> str:
        """Start bandwidth test server on UDP port 37893."""
        check = "ls /tmp/bw_server_v2.py 2>/dev/null && echo EXISTS || echo MISSING"
        r = self.connector.execute_command(check, timeout_seconds=5)
        if "MISSING" in r.get("output", ""):
            setup = (
                "cat > /tmp/bw_server_v2.py << 'PYEOF'\n"
                "import socket, struct, time\n"
                "PORT=37893; MAGIC=0x4641425249444745\n"
                "sock=socket.socket(socket.AF_INET,socket.SOCK_DGRAM)\n"
                "sock.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1)\n"
                "sock.bind(('0.0.0.0',PORT)); sock.settimeout(30.0)\n"
                "print(f'BW: Listening on 0.0.0.0:{PORT}',flush=True)\n"
                "total=0\n"
                "while True:\n"
                "    data,addr=sock.recvfrom(2048)\n"
                "    if len(data)<16: continue\n"
                "    magic=struct.unpack('<Q',data[:8])[0]\n"
                "    if magic!=MAGIC: continue\n"
                "    seq=struct.unpack('<Q',data[8:16])[0]; total+=1\n"
                "    resp=struct.pack('<QQQQ',MAGIC,seq,int(time.time()*1e9),total)\n"
                "    sock.sendto(resp,addr)\n"
                "PYEOF"
            )
            self.connector.execute_command(setup, timeout_seconds=10)
        start = (
            "pkill -f bw_server_v2 2>/dev/null; sleep 1; "
            "nohup python3 /tmp/bw_server_v2.py > /tmp/bw_server.log 2>&1 & "
            "sleep 2; cat /tmp/bw_server.log"
        )
        result = self.connector.execute_command(start, timeout_seconds=15)
        return f"[Exit: {result.get('exit_code', -1)}]\n{result.get('output', '')[:1500]}"


# ── TCP Listener ──
# Listens for inbound commands on a configurable port.

class SentryListener:
    """TCP listener for incoming sentry commands."""

    def __init__(
        self,
        registry: CommandRegistry,
        host: str = "127.0.0.1",
        port: int = 19999,
        auth_key: Optional[str] = None,
    ):
        self.registry = registry
        self.host = host
        self.port = port
        self.auth_key = auth_key or os.environ.get("SENTRY_AUTH_KEY", "sentry-default-key")
        self.server: Optional[socket.socket] = None
        self.running = False

    def start(self):
        """Start the TCP listener in a background thread."""
        self.running = True
        thread = threading.Thread(target=self._serve, daemon=True)
        thread.start()
        log.info("Sentry listener started on %s:%d", self.host, self.port)

    def stop(self):
        """Stop the listener."""
        self.running = False
        if self.server:
            try:
                self.server.close()
            except OSError:
                pass
        log.info("Sentry listener stopped")

    def _serve(self):
        """Accept connections and handle commands."""
        self.server = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        self.server.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        self.server.settimeout(1.0)  # allow checking self.running

        try:
            self.server.bind((self.host, self.port))
            self.server.listen(5)
        except OSError as e:
            log.error("Failed to bind listener: %s", e)
            return

        while self.running:
            try:
                conn, addr = self.server.accept()
                thread = threading.Thread(
                    target=self._handle_connection,
                    args=(conn, addr),
                    daemon=True,
                )
                thread.start()
            except socket.timeout:
                continue
            except OSError:
                break

    def _handle_connection(self, conn: socket.socket, addr: tuple):
        """Handle a single connection."""
        with conn:
            conn.settimeout(30.0)
            try:
                data = conn.recv(65536).decode("utf-8").strip()
            except (socket.timeout, OSError):
                return

            if not data:
                return

            # Verify auth key (first line is auth, rest is command)
            lines = data.split("\n", 1)
            received_key = lines[0].strip()
            command = lines[1].strip() if len(lines) > 1 else ""

            if not hmac.compare_digest(received_key, self.auth_key):
                conn.sendall(b"ERROR: Unauthorized\n")
                return

            if not command:
                conn.sendall(b"ERROR: No command\n")
                return

            # Execute
            log.info("Executing command from %s: %s", addr, command[:100])
            result = self.registry.execute(command)
            conn.sendall(result.encode("utf-8"))


# ── Heartbeat ──
# Periodic health check to detect disconnection.

class HeartbeatMonitor:
    """Periodically checks Studio health and logs status."""

    def __init__(self, connector: LightningConnector, interval: int = 60):
        self.connector = connector
        self.interval = interval
        self.running = False
        self.failures = 0
        self.max_failures = 3  # trigger reconnect after 3 consecutive failures

    def start(self):
        """Start heartbeat in background thread."""
        self.running = True
        thread = threading.Thread(target=self._run, daemon=True)
        thread.start()
        log.info("Heartbeat monitor started (interval=%ds)", self.interval)

    def stop(self):
        """Stop heartbeat."""
        self.running = False

    def _run(self):
        """Heartbeat loop."""
        while self.running:
            try:
                healthy = self.connector.check_health()
                if healthy:
                    self.failures = 0
                    HEARTBEAT_FILE.write_text(
                        json.dumps({
                            "ok": True,
                            "timestamp": datetime.utcnow().isoformat(),
                        })
                    )
                else:
                    self.failures += 1
                    log.warning(
                        "Heartbeat failure %d/%d",
                        self.failures,
                        self.max_failures,
                    )
                    if self.failures >= self.max_failures:
                        log.error("Max heartbeat failures reached, reconnecting...")
                        self.connector.close()
                        time.sleep(5)
                        self.failures = 0
            except Exception as e:
                log.error("Heartbeat error: %s", e)
                self.failures += 1

            time.sleep(self.interval)


# ── Main Sentry Agent ──

class SentryAgent:
    """The persistent sentry agent running inside Lightning Studio."""

    def __init__(self, api_key: str, studio_id: str, project_id: str):
        self.creds = {
            "api_key": api_key,
            "studio_id": studio_id,
            "project_id": project_id,
        }
        self.cred_store = CredentialStore()
        self.connector = LightningConnector(self.creds)
        self.registry = CommandRegistry(self.connector)
        self.listener = SentryListener(self.registry)
        self.heartbeat = HeartbeatMonitor(self.connector)
        self.running = False

    def start(self):
        """Start the sentry agent."""
        log.info("=" * 50)
        log.info("Lightning Sentry Agent starting...")
        log.info("=" * 50)

        # Save credentials for reconnect
        self.cred_store.save(
            self.creds["api_key"],
            self.creds["studio_id"],
            self.creds["project_id"],
        )

        # Write PID file
        PID_FILE.write_text(str(os.getpid()))

        # Ensure workspace exists
        self._setup_workspace()

        # Start listener
        self.listener.start()

        # Start heartbeat
        self.heartbeat.start()

        self.running = True
        log.info("Sentry Agent started successfully")
        log.info("Listening on 127.0.0.1:%d", self.listener.port)
        log.info("Commands: %s", ", ".join(self.registry._commands.keys()))

        # Keep running
        try:
            while self.running:
                time.sleep(5)
        except KeyboardInterrupt:
            self.stop()

    def stop(self):
        """Stop the sentry agent."""
        log.info("Sentry Agent stopping...")
        self.running = False
        self.heartbeat.stop()
        self.listener.stop()
        self.connector.close()
        if PID_FILE.exists():
            PID_FILE.unlink()
        log.info("Sentry Agent stopped")

    def _setup_workspace(self):
        """Ensure the test workspace exists."""
        workspace_cmds = [
            "mkdir -p /tmp/sentry-test",
        ]
        for cmd in workspace_cmds:
            self.connector.execute_command(cmd, timeout_seconds=10)

    def execute_command(self, command: str) -> str:
        """Execute a command via the registry (for CLI usage)."""
        return self.registry.execute(command)


# ── CLI Entry Point ──

def _resolve_credentials():
    """Resolve credentials: check local file first, then env vars."""
    cred_store = CredentialStore()
    creds = cred_store.load()
    if creds:
        log.info("Loaded credentials from %s", cred_store.path)
        return creds, cred_store

    api_key = os.environ.get("LIGHTNING_API_KEY")
    studio_id = os.environ.get("LIGHTNING_STUDIO_ID")
    project_id = os.environ.get("LIGHTNING_PROJECT_ID")

    if not all([api_key, studio_id, project_id]):
        log.error(
            "No credentials found. Set LIGHTNING_API_KEY, "
            "LIGHTNING_STUDIO_ID, and LIGHTNING_PROJECT_ID env vars."
        )
        return None, cred_store

    creds = {"api_key": api_key, "studio_id": studio_id, "project_id": project_id}
    cred_store.save(api_key, studio_id, project_id)
    return creds, cred_store


def main():
    parser = argparse.ArgumentParser(
        description="Lightning Sentry Agent - Permanent Studio Resident",
    )
    parser.add_argument(
        "--daemon",
        action="store_true",
        help="Run as background daemon process",
    )
    parser.add_argument("--status", action="store_true", help="Show status and exit")
    parser.add_argument("--stop", action="store_true", help="Stop running sentry")
    parser.add_argument(
        "--exec", type=str, help="Execute a sentry command and exit"
    )
    parser.add_argument("--port", type=int, default=19999, help="Listener port")
    args = parser.parse_args()

    # Ensure sentry directory
    SENTRY_DIR.mkdir(parents=True, exist_ok=True)

    # Load credentials (file first, then env)
    resolved = _resolve_credentials()
    if resolved is None:
        sys.exit(1)
    creds, cred_store = resolved

    # ── Status only ──
    if args.status:
        if PID_FILE.exists():
            pid = PID_FILE.read_text().strip()
            status_data = {}
            if STATUS_FILE.exists():
                status_data = json.loads(STATUS_FILE.read_text())
            print(f"Sentry running (PID: {pid})")
            print(json.dumps(status_data, indent=2))
        else:
            print("Sentry not running")
        return

    # ── Stop ──
    if args.stop:
        if PID_FILE.exists():
            pid = PID_FILE.read_text().strip()
            try:
                os.kill(int(pid), signal.SIGTERM)
                print(f"Sent stop signal to PID {pid}")
            except ProcessLookupError:
                print(f"PID {pid} not found, removing stale PID file")
                PID_FILE.unlink()
        else:
            print("Sentry not running")
        return

    # ── Execute one command ──
    if args.exec:
        agent = SentryAgent(
            creds["api_key"], creds["studio_id"], creds["project_id"]
        )
        # Quick one-shot — skip heartbeat/listener
        agent.connector._ensure_session()
        result = agent.execute_command(args.exec)
        print(result)
        return

    # ── Daemon mode ──
    if args.daemon:
        pid = os.fork()
        if pid > 0:
            print(f"Sentry agent started (PID: {pid})")
            sys.exit(0)
        # Child continues
        os.setsid()

    # ── Start agent ──
    agent = SentryAgent(creds["api_key"], creds["studio_id"], creds["project_id"])
    try:
        agent.start()
    except KeyboardInterrupt:
        agent.stop()
    except Exception as e:
        log.error("Fatal error: %s", e)
        agent.stop()
        sys.exit(1)


if __name__ == "__main__":
    main()
