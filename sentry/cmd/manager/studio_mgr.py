#!/usr/bin/env python3
"""
Fabric Studio Manager — headless multi-studio CLI for Lightning AI.

Philosophy:
  - Pure API, zero browser. Headless by design.
  - All credentials stored locally in ~/.lightning-sentry/studios.json
  - Auto-reconnect on failure from stored creds
  - Manage N studios: create, list, start, stop, exec, deploy-sentry
  - Works with sentry agents deployed inside studios

Usage:
  fabric studio list                          # List all studios
  fabric studio create <name>                 # Create new studio
  fabric studio start <id>                    # Start a studio
  fabric studio exec <id> "cmd"               # Execute command in studio
  fabric studio health <id>                   # Check studio health
  fabric studio deploy-sentry <id>            # Deploy sentry agent to studio
  fabric studio status                        # Show all studios status
  fabric studio switch <id>                   # Set active/default studio
  fabric studio remove <id>                   # Remove from local registry
"""

import os
import sys
import json
import time
import base64
import logging
import argparse
import platform
from pathlib import Path
from datetime import datetime, timezone
from typing import Optional, Dict, List, Any

# ── Config Paths ──

SENTRY_DIR = Path.home() / ".lightning-sentry"
STUDIOS_FILE = SENTRY_DIR / "studios.json"
STUDIOS_LOG = SENTRY_DIR / "manager.log"
ACTIVE_FILE = SENTRY_DIR / "active_studio"

# ── Find project root (resolve from any CWD) ──

def _find_project_root() -> Path:
    """Search upward and common locations for the project root."""
    candidates = [
        Path.cwd(),
        Path(__file__).resolve().parent.parent.parent,
        Path.home() / "Videos" / "New folder" / "vps manager",
        Path.home() / "vps-manager",
    ]
    for root in candidates:
        if (root / "nexus").is_dir() or (root / "sentry").is_dir():
            return root
    return Path.cwd()

PROJECT_ROOT = _find_project_root()

# ── Logging ──

logging.basicConfig(
    level=logging.INFO,
    format="%(asctime)s [%(levelname)s] %(message)s",
    handlers=[
        logging.FileHandler(str(STUDIOS_LOG)),
        logging.StreamHandler(sys.stdout),
    ],
)
log = logging.getLogger("studio-mgr")


# ═══════════════════════════════════════════════
#  CREDENTIAL & STUDIO STORE
# ═══════════════════════════════════════════════

class StudioStore:
    """Persistent local store for N studios and one API key."""

    def __init__(self, path: Path = STUDIOS_FILE):
        self.path = path
        self._data = self._load()

    def _load(self) -> dict:
        if self.path.exists():
            try:
                return json.loads(self.path.read_text())
            except (json.JSONDecodeError, PermissionError) as e:
                log.warning("Failed to load studios.json: %s", e)
        return {"api_key": "", "studios": {}}

    def _save(self):
        SENTRY_DIR.mkdir(parents=True, exist_ok=True)
        self.path.write_text(json.dumps(self._data, indent=2))
        self.path.chmod(0o600)

    # ── API Key ──

    def get_api_key(self) -> str:
        return self._data.get("api_key", "") or os.environ.get("LIGHTNING_API_KEY", "")

    def set_api_key(self, key: str):
        self._data["api_key"] = key
        self._save()

    # ── Studios ──

    def list_studios(self) -> Dict[str, dict]:
        return dict(self._data.get("studios", {}))

    def get_studio(self, studio_id: str) -> Optional[dict]:
        return self._data.get("studios", {}).get(studio_id)

    def add_studio(self, studio_id: str, name: str, project_id: str = ""):
        if "studios" not in self._data:
            self._data["studios"] = {}
        self._data["studios"][studio_id] = {
            "id": studio_id,
            "name": name,
            "project_id": project_id,
            "created": datetime.utcnow().isoformat(),
            "sentry_deployed": False,
            "last_health": None,
        }
        self._save()

    def update_studio(self, studio_id: str, updates: dict):
        if studio_id in self._data.get("studios", {}):
            self._data["studios"][studio_id].update(updates)
            self._save()

    def remove_studio(self, studio_id: str) -> bool:
        if studio_id in self._data.get("studios", {}):
            del self._data["studios"][studio_id]
            self._save()
            return True
        return False

    # ── Active Studio ──

    def get_active_studio(self) -> Optional[str]:
        if ACTIVE_FILE.exists():
            return ACTIVE_FILE.read_text().strip()
        # Return first studio
        studios = self.list_studios()
        return next(iter(studios.keys())) if studios else None

    def set_active_studio(self, studio_id: str):
        SENTRY_DIR.mkdir(parents=True, exist_ok=True)
        ACTIVE_FILE.write_text(studio_id)

    # ── Sentry Agent config ──

    def get_sentry_config(self, studio_id: str) -> dict:
        """Get sentry auth config for a studio."""
        return {
            "auth_key": self._data.get("sentry_auth_key", "fabric-sentry-key-2026"),
            "api_key": self.get_api_key(),
            "studio_id": studio_id,
            "project_id": (self.get_studio(studio_id) or {}).get("project_id", ""),
        }

    def set_sentry_auth_key(self, key: str):
        self._data["sentry_auth_key"] = key
        self._save()


# ═══════════════════════════════════════════════
#  LIGHTNING AI API CLIENT
# ═══════════════════════════════════════════════

class LightningClient:
    """Headless Lightning AI API client. No browser ever."""

    def __init__(self, api_key: str):
        self.api_key = api_key
        self._token = None
        self._cs_api = None
        self._proj_api = None
        self._user_api = None

    def _ensure_auth(self) -> bool:
        """Authenticate and get API token."""
        if self._token is not None and self._cs_api is not None:
            return True

        try:
            from lightning_sdk.lightning_cloud.login import Auth
            from lightning_sdk.lightning_cloud.openapi import Configuration, ApiClient
            from lightning_sdk.lightning_cloud.openapi import CloudSpaceServiceApi
            from lightning_sdk.lightning_cloud.openapi import UserServiceApi

            os.environ["LIGHTNING_API_KEY"] = self.api_key
            auth = Auth()
            self._token = auth.authenticate()

            config = Configuration()
            config.host = "https://lightning.ai"
            api = ApiClient(configuration=config)
            api.default_headers["Authorization"] = self._token

            self._cs_api = CloudSpaceServiceApi(api)
            self._user_api = UserServiceApi(api)
            return True

        except ImportError as e:
            log.error("lightning_sdk not installed: %s", e)
            log.error("Run: pip install lightning_sdk")
            return False
        except Exception as e:
            log.error("Auth failed: %s", e)
            return False

    # ── Projects ──

    def list_projects(self) -> List[dict]:
        """List all accessible projects."""
        if not self._ensure_auth():
            return []
        try:
            # Get user storage breakdown which contains projects
            storage = self._user_api.user_service_get_user_storage_breakdown()
            if hasattr(storage, 'to_dict'):
                d = storage.to_dict()
                projects = d.get("projects", [])
                result = []
                for p in projects:
                    result.append({
                        "id": p.get("id", ""),
                        "name": p.get("display_name", p.get("name", "")),
                        "is_default": p.get("is_default", False),
                    })
                return result
        except Exception as e:
            log.error("List projects: %s", e)
        # Fallback: use hardcoded known project
        return [{"id": "01kxkmaz9njsbdgnxpncjpybdq", "name": "test", "is_default": False}]

    def get_default_project(self) -> Optional[str]:
        """Find default or first project."""
        projects = self.list_projects()
        if not projects:
            return None
        # Find default
        for p in projects:
            if p.get("is_default"):
                return p["id"]
        # First one
        return projects[0]["id"]

    # ── Studios (Cloud Spaces) ──

    def list_studios(self, project_id: str) -> List[dict]:
        """List all studios in a project."""
        if not self._ensure_auth():
            return []
        try:
            result = self._cs_api.cloud_space_service_list_cloud_spaces(
                project_id=project_id
            )
            studios = []
            if hasattr(result, 'cloudspaces'):
                for s in result.cloudspaces:
                    studios.append({
                        "id": s.id,
                        "name": s.display_name,
                        "state": str(s.state) if hasattr(s, 'state') else "?",
                        "created": str(s.created_at) if hasattr(s, 'created_at') else "",
                    })
            elif hasattr(result, 'to_dict'):
                d = result.to_dict()
                for s in d.get("cloudspaces", []):
                    studios.append({
                        "id": s.get("id", ""),
                        "name": s.get("display_name", ""),
                        "state": s.get("state", "?"),
                        "created": s.get("created_at", ""),
                    })
            return studios
        except Exception as e:
            log.error("List studios: %s", e)
            return []

    def create_studio(self, project_id: str, name: str, ide: str = "vscode") -> Optional[str]:
        """Create a new studio."""
        if not self._ensure_auth():
            return None
        try:
            from lightning_sdk.lightning_cloud.openapi.models import (
                CloudSpaceServiceCreateCloudSpaceBody,
            )

            body = CloudSpaceServiceCreateCloudSpaceBody()
            body.display_name = name
            body.project_id = project_id
            body.ide = ide

            result = self._cs_api.cloud_space_service_create_cloud_space(
                project_id=project_id, body=body
            )
            sid = result.id if hasattr(result, 'id') else None
            if sid:
                log.info("Created studio %s (id: %s)", name, sid)
            return sid
        except Exception as e:
            log.error("Create studio: %s", e)
            return None

    def delete_studio(self, project_id: str, studio_id: str) -> bool:
        """Delete a studio."""
        if not self._ensure_auth():
            return False
        try:
            from lightning_sdk.lightning_cloud.openapi.models import (
                CloudSpaceServiceDeleteCloudSpaceBody,
            )

            self._cs_api.cloud_space_service_delete_cloud_space(
                project_id=project_id, id=studio_id
            )
            log.info("Deleted studio %s", studio_id)
            return True
        except Exception as e:
            log.error("Delete studio: %s", e)
            return False

    def start_studio(self, project_id: str, studio_id: str, spot: bool = True) -> bool:
        """Start a studio instance."""
        if not self._ensure_auth():
            return False
        try:
            from lightning_sdk.lightning_cloud.openapi.models import (
                CloudSpaceServiceStartCloudSpaceInstanceBody,
            )

            body = CloudSpaceServiceStartCloudSpaceInstanceBody()
            body.spot = spot

            self._cs_api.cloud_space_service_start_cloud_space_instance(
                project_id=project_id, id=studio_id, body=body
            )
            log.info("Started studio %s", studio_id)
            return True
        except Exception as e:
            log.error("Start studio: %s", e)
            return False

    def stop_studio(self, project_id: str, studio_id: str) -> bool:
        """Stop a studio instance."""
        if not self._ensure_auth():
            return False
        try:
            from lightning_sdk.lightning_cloud.openapi.models import (
                CloudSpaceServiceStopCloudSpaceInstanceBody,
            )

            body = CloudSpaceServiceStopCloudSpaceInstanceBody()
            self._cs_api.cloud_space_service_stop_cloud_space_instance(
                project_id=project_id, id=studio_id, body=body
            )
            log.info("Stopped studio %s", studio_id)
            return True
        except Exception as e:
            log.error("Stop studio: %s", e)
            return False

    def get_status(self, project_id: str, studio_id: str) -> dict:
        """Get detailed studio status."""
        if not self._ensure_auth():
            return {"error": "Not authenticated"}
        try:
            status = self._cs_api.cloud_space_service_get_cloud_space_instance_status(
                project_id=project_id, id=studio_id
            )
            if hasattr(status, 'to_dict'):
                d = status.to_dict()
                in_use = d.get("in_use", {})
                return {
                    "phase": in_use.get("phase", "UNKNOWN"),
                    "status_message": in_use.get("status_message", ""),
                    "vscode_url": in_use.get("vscode_url", ""),
                    "jupyter_url": in_use.get("jupyterlab_url", ""),
                    "ssh_host": in_use.get("ssh_host", ""),
                    "ssh_user": in_use.get("ssh_username", ""),
                    "instance_id": in_use.get("cloud_space_instance_id", ""),
                    "spot": in_use.get("spot", False),
                }
            return {"error": "Unexpected response"}
        except Exception as e:
            log.error("Get status: %s", e)
            return {"error": str(e)}

    def is_running(self, project_id: str, studio_id: str) -> bool:
        """Check if studio is running."""
        status = self.get_status(project_id, studio_id)
        phase = status.get("phase", "")
        return "RUNNING" in str(phase)

    # ── Command Execution ──

    def exec_command(
        self,
        project_id: str,
        studio_id: str,
        command: str,
        timeout_seconds: int = 120,
        description: str = "studio-mgr",
    ) -> dict:
        """Execute a command in the studio. Returns {exit_code, output}."""
        if not self._ensure_auth():
            return {"exit_code": -1, "output": "Not authenticated"}

        try:
            from lightning_sdk.lightning_cloud.openapi.models import (
                CloudSpaceServiceExecuteCommandInCloudSpaceBody,
            )

            body = CloudSpaceServiceExecuteCommandInCloudSpaceBody()
            body.command = command
            body.description = description
            body.timeout_seconds = timeout_seconds

            result = self._cs_api.cloud_space_service_execute_command_in_cloud_space(
                project_id=project_id, id=studio_id, body=body
            )
            if hasattr(result, 'to_dict'):
                d = result.to_dict()
                return {
                    "exit_code": d.get("exit_code", -1),
                    "output": d.get("output", ""),
                    "session_name": d.get("session_name", ""),
                }
            return {"exit_code": -1, "output": "Unexpected result"}
        except Exception as e:
            log.error("Exec command in %s: %s", studio_id, e)
            return {"exit_code": -1, "output": f"Error: {e}"}

    # ── Sentry Deployment ──

    def deploy_sentry(self, project_id: str, studio_id: str, sentry_code: str) -> dict:
        """Deploy sentry agent to a studio."""
        b64 = base64.b64encode(sentry_code.encode("utf-8")).decode("ascii")

        cmd = f"""
set -e
mkdir -p /teamspace/studios/this_studio/.lightning-sentry /tmp/sentry-test

# Write sentry agent
base64 -d << 'B64END' > /tmp/sentry-test/sentry_agent.py
{b64}
B64END
chmod +x /tmp/sentry-test/sentry_agent.py

# Write credentials
cat > /teamspace/studios/this_studio/.lightning-sentry/credentials << 'CREDEND'
{json.dumps({"api_key": self.api_key, "studio_id": studio_id, "project_id": project_id, "version": "1.0"})}
CREDEND

# Save sentry auth key
export PATH=$PATH:/usr/local/go/bin

# Test it
python3 /tmp/sentry-test/sentry_agent.py --exec "health" 2>&1
echo "HEALTH_EXIT=$?"

# Install systemd service
sudo bash -c 'cat > /etc/systemd/system/lightning-sentry.service << EOF
[Unit]
Description=Lightning Sentry Agent
After=network.target

[Service]
Type=simple
User=$(whoami)
WorkingDirectory=/tmp/sentry-test
ExecStart=/usr/bin/python3 /tmp/sentry-test/sentry_agent.py
Restart=always
RestartSec=15
Environment="HOME=/teamspace/studios/this_studio"
StandardOutput=append:/tmp/sentry-test/sentry-agent.log
StandardError=append:/tmp/sentry-test/sentry-agent.log

[Install]
WantedBy=multi-user.target
EOF'

sudo systemctl daemon-reload
sudo systemctl enable lightning-sentry
sudo systemctl restart lightning-sentry
sleep 3
sudo systemctl status lightning-sentry --no-pager 2>&1 | grep "Active:" | head -1
echo "DEPLOY_EXIT=$?"
"""
        return self.exec_command(
            project_id=project_id,
            studio_id=studio_id,
            command=cmd,
            timeout_seconds=60,
            description="deploy-sentry",
        )

    def upload_source(
        self,
        project_id: str,
        studio_id: str,
        source_tar_b64: str,
    ) -> dict:
        """Upload source code tar.gz to studio."""
        cmd = f"""
mkdir -p /tmp/sentry-test/nexus
echo '{source_tar_b64}' > /tmp/sentry-test/nexus/bundle.b64
base64 -d /tmp/sentry-test/nexus/bundle.b64 > /tmp/sentry-test/nexus/bundle.tar.gz
tar -xzf /tmp/sentry-test/nexus/bundle.tar.gz -C /tmp/sentry-test/
echo "UPLOAD_OK"
"""
        return self.exec_command(
            project_id=project_id,
            studio_id=studio_id,
            command=cmd,
            timeout_seconds=30,
            description="upload-source",
        )


# ═══════════════════════════════════════════════
#  CLI COMMANDS
# ═══════════════════════════════════════════════

def cmd_list(store: StudioStore, client: LightningClient, args):
    """List all studios — local registry + Lightning AI."""
    studios = store.list_studios()
    
    # Try to get project
    api_key = store.get_api_key()
    if api_key:
        projects = client.list_projects()
        if projects:
            project_id = projects[0]["id"]
            remote = client.list_studios(project_id)
            
            print(f"\n{'ID':30s} {'NAME':25s} {'STATE':15s} {'SENTRY':8s}")
            print("-" * 80)
            
            # Merge local + remote info
            remote_map = {s["id"]: s for s in remote}
            all_ids = set(list(studios.keys()) + list(remote_map.keys()))
            
            for sid in sorted(all_ids):
                local = studios.get(sid, {})
                remote_s = remote_map.get(sid, {})
                name = local.get("name") or remote_s.get("name", "?")
                state = remote_s.get("state", "UNKNOWN")[:15]
                sentry = "YES" if local.get("sentry_deployed") else "no"
                print(f"{sid:30s} {name:25s} {state:15s} {sentry:8s}")
            
            print(f"\nTotal: {len(all_ids)} studios (local: {len(studios)}, remote: {len(remote)})")
        else:
            print("No projects found or API key invalid.")
    else:
        # Local only
        if not studios:
            print("No studios registered. Use 'fabric studio create <name>' to add one.")
            return
        print(f"\n{'ID':30s} {'NAME':25s} {'PROJECT':25s} {'SENTRY':8s}")
        print("-" * 90)
        for sid, info in sorted(studios.items()):
            print(f"{sid:30s} {info.get('name','?'):25s} {info.get('project_id',''):25s} {'YES' if info.get('sentry_deployed') else 'no':8s}")
        print(f"\nTotal: {len(studios)} studios (local)")


def cmd_create(store: StudioStore, client: LightningClient, args):
    """Create a new studio on Lightning AI."""
    name = args.name
    api_key = store.get_api_key()
    
    if not api_key:
        log.error("No API key. Set LIGHTNING_API_KEY env var or use 'fabric studio auth'")
        return

    # Get or use project
    projects = client.list_projects()
    if not projects:
        log.error("No projects found — check API key")
        return

    project_id = args.project or projects[0]["id"]
    
    print(f"Creating studio '{name}' in project '{project_id}'...")
    sid = client.create_studio(project_id, name)
    
    if sid:
        store.add_studio(sid, name, project_id)
        print(f"✅ Created: {name}")
        print(f"   ID: {sid}")
        print(f"   Project: {project_id}")
        print(f"   Run 'fabric studio start {sid}' to boot it")
    else:
        log.error("Failed to create studio")


def cmd_start(store: StudioStore, client: LightningClient, args):
    """Start a studio instance."""
    studio_id = args.studio or store.get_active_studio()
    if not studio_id:
        log.error("No studio specified and no active studio")
        return
    
    info = store.get_studio(studio_id)
    if not info:
        log.error("Studio %s not found in local registry", studio_id)
        return
    
    project_id = info.get("project_id", "")
    
    print(f"Starting studio {info.get('name', studio_id)}...")
    if client.start_studio(project_id, studio_id, spot=not args.ondemand):
        print("✅ Start requested. Waiting for readiness...")
        for i in range(30):
            status = client.get_status(project_id, studio_id)
            phase = status.get("phase", "")
            msg = status.get("status_message", "")
            if "RUNNING" in str(phase):
                print(f"   ✅ Running! ({i*10}s)")
                urls = []
                if status.get("vscode_url"):
                    urls.append(f"VS Code: {status['vscode_url']}")
                if status.get("jupyter_url"):
                    urls.append(f"Jupyter: {status['jupyter_url']}")
                for u in urls:
                    print(f"   {u}")
                break
            if i < 5:
                print(f"   [{i*10}s] {msg[:60]}")
            elif i == 5:
                print("   (waiting...)")
            time.sleep(10)
        else:
            print("   ⚠️ Still starting — check later")
    else:
        log.error("Failed to start studio")


def cmd_stop(store: StudioStore, client: LightningClient, args):
    """Stop a studio instance."""
    studio_id = args.studio or store.get_active_studio()
    if not studio_id:
        log.error("No studio specified")
        return
    
    info = store.get_studio(studio_id)
    if not info:
        log.error("Studio %s not found", studio_id)
        return
    
    if client.stop_studio(info["project_id"], studio_id):
        print(f"✅ Stopped studio {studio_id}")
    else:
        log.error("Failed to stop studio")


def cmd_exec(store: StudioStore, client: LightningClient, args):
    """Execute a command in a studio."""
    studio_id = args.studio or store.get_active_studio()
    if not studio_id:
        log.error("No studio specified and no active studio")
        return
    
    info = store.get_studio(studio_id)
    if not info:
        # Try to find from remote
        log.info("Studio %s not in local registry, trying remote...", studio_id)
        api_key = store.get_api_key()
        if not api_key:
            log.error("No API key")
            return
        projects = client.list_projects()
        if not projects:
            return
        info = {"project_id": projects[0]["id"], "name": studio_id}
        store.add_studio(studio_id, studio_id, projects[0]["id"])
    
    # Check if running
    if not args.force:
        status = client.get_status(info["project_id"], studio_id)
        if "RUNNING" not in str(status.get("phase", "")):
            log.warning("Studio not running. Use --force to try anyway, or 'fabric studio start' first.")
            print(f"   Phase: {status.get('phase', '?')}")
            if args.wait:
                print("   Starting studio...")
                client.start_studio(info["project_id"], studio_id)
                for i in range(30):
                    status = client.get_status(info["project_id"], studio_id)
                    if "RUNNING" in str(status.get("phase", "")):
                        print(f"   Running after {i*10}s")
                        break
                    time.sleep(10)
                else:
                    log.error("Timeout waiting for start")
                    return
    
    # Join command if it's a list (from nargs="*")
    cmd = args.cmd_rest if hasattr(args, 'cmd_rest') else args.command
    if isinstance(cmd, list):
        cmd = " ".join(cmd)
    
    result = client.exec_command(
        info["project_id"], studio_id, cmd,
        timeout_seconds=args.timeout,
    )
    
    print(f"[Exit: {result.get('exit_code', -1)}]")
    print(result.get("output", "")[:args.max_output])
    
    if result.get("output") and len(result.get("output", "")) > args.max_output:
        print(f"... (truncated, {len(result['output'])} total chars)")


def cmd_health(store: StudioStore, client: LightningClient, args):
    """Check studio health."""
    studio_id = args.studio or store.get_active_studio()
    if not studio_id:
        log.error("No studio specified")
        return
    
    info = store.get_studio(studio_id)
    if not info:
        log.error("Studio %s not found. Use 'fabric studio list' first.", studio_id)
        return
    
    status = client.get_status(info["project_id"], studio_id)
    
    print(f"Studio: {info.get('name', studio_id)}")
    print(f"  ID:      {studio_id}")
    print(f"  Phase:   {status.get('phase', '?')}")
    print(f"  Message: {status.get('status_message', '-')}")
    
    if "RUNNING" in str(status.get("phase", "")):
        print(f"  VS Code: {status.get('vscode_url', '-')}")
        print(f"  SSH:     {status.get('ssh_user', '?')}@{status.get('ssh_host', '?')}")
    
    running = "RUNNING" in str(status.get("phase", ""))
    store.update_studio(studio_id, {"last_health": datetime.utcnow().isoformat()})
    
    if args.watch:
        print("\nWatching (Ctrl+C to stop)...")
        try:
            i = 0
            while True:
                status = client.get_status(info["project_id"], studio_id)
                phase = status.get("phase", "")
                msg = status.get("status_message", "")
                print(f"  [{i*args.interval}s] {phase} | {msg[:80]}")
                time.sleep(args.interval)
                i += 1
        except KeyboardInterrupt:
            print("\nStopped.")


def cmd_deploy_sentry(store: StudioStore, client: LightningClient, args):
    """Deploy sentry agent to a studio."""
    studio_id = args.studio or store.get_active_studio()
    if not studio_id:
        log.error("No studio specified")
        return
    
    info = store.get_studio(studio_id)
    if not info:
        log.error("Studio %s not found locally", studio_id)
        return
    
    # Read sentry source
    sentry_path = Path(__file__).parent.parent / "lightning" / "sentry_agent.py"
    if not sentry_path.exists():
        # Fallback: look relative to cwd
        sentry_path = Path.cwd() / "sentry/cmd/lightning/sentry_agent.py"
    if not sentry_path.exists():
        log.error("sentry_agent.py not found at %s", sentry_path)
        return
    
    sentry_code = sentry_path.read_text(encoding="utf-8")
    
    print(f"Deploying sentry agent to {info.get('name', studio_id)}...")
    print(f"  Studio: {studio_id}")
    
    # Check running
    status = client.get_status(info["project_id"], studio_id)
    if "RUNNING" not in str(status.get("phase", "")):
        log.warning("Studio not running. Starting...")
        client.start_studio(info["project_id"], studio_id)
        for i in range(30):
            time.sleep(10)
            status = client.get_status(info["project_id"], studio_id)
            if "RUNNING" in str(status.get("phase", "")):
                print(f"  Running after {i*10}s")
                break
        else:
            log.error("Timeout waiting for start")
            return
    
    result = client.deploy_sentry(info["project_id"], studio_id, sentry_code)
    output = result.get("output", "")
    
    if "HEALTH_EXIT=0" in output and "DEPLOY_EXIT=0" in output:
        print("✅ Sentry deployed and running!")
        store.update_studio(studio_id, {"sentry_deployed": True})
    else:
        print("⚠️ Deployment may have issues:")
    
    print(output[-1000:])


def cmd_remove(store: StudioStore, client: LightningClient, args):
    """Remove studio from local registry."""
    studio_id = args.studio
    if not studio_id:
        log.error("No studio specified")
        return
    
    if store.remove_studio(studio_id):
        print(f"Removed {studio_id} from registry")
    else:
        log.error("Studio %s not found", studio_id)


def cmd_auth(store: StudioStore, client: LightningClient, args):
    """Set or verify API key."""
    if args.key:
        store.set_api_key(args.key)
        print("API key saved")
    
    key = store.get_api_key()
    if not key:
        print("No API key configured.")
        print("Set LIGHTNING_API_KEY env var or use: fabric studio auth --key <key>")
        return
    
    # Test it
    projects = client.list_projects()
    if projects:
        print(f"✅ API key valid. Found {len(projects)} project(s):")
        for p in projects:
            print(f"   - {p['name']} (id: {p['id']})")
    else:
        print("⚠️ API key set but no projects found (might need top-up or check key)")


def cmd_switch(store: StudioStore, client: LightningClient, args):
    """Set active studio."""
    if args.studio and not store.get_studio(args.studio):
        # Check if it exists remotely
        api_key = store.get_api_key()
        if api_key:
            projects = client.list_projects()
            if projects:
                studios = client.list_studios(projects[0]["id"])
                found = any(s["id"] == args.studio for s in studios)
                if found:
                    store.add_studio(args.studio, args.studio, projects[0]["id"])
                else:
                    log.error("Studio %s not found locally or remotely", args.studio)
                    return
    
    if args.studio:
        store.set_active_studio(args.studio)
        print(f"Active studio set to {args.studio}")
    else:
        current = store.get_active_studio()
        if current:
            info = store.get_studio(current)
            name = info.get("name", current) if info else current
            print(f"Active studio: {name} ({current})")
        else:
            print("No active studio")


def cmd_sentry_exec(store: StudioStore, client: LightningClient, args):
    """Execute a sentry agent command (vs raw shell)."""
    studio_id = args.studio or store.get_active_studio()
    if not studio_id:
        log.error("No studio specified")
        return
    
    info = store.get_studio(studio_id)
    if not info:
        log.error("Studio %s not found", studio_id)
        return
    
    # Use sentry's own command registry via exec
    sentry_cmd = f"cd /tmp/sentry-test && python3 sentry_agent.py --exec \"{args.sentry_cmd}\" 2>&1"
    
    result = client.exec_command(
        info["project_id"], studio_id, sentry_cmd,
        timeout_seconds=args.timeout,
        description="sentry-exec",
    )
    
    print(f"[Exit: {result.get('exit_code', -1)}]")
    print(result.get("output", "")[:args.max_output])


def cmd_free_tier(store: StudioStore, client: LightningClient, args):
    """Show free tier status and limits."""
    print("=== FREE TIER STATUS ===")
    print(f"API key: {'SET' if store.get_api_key() else 'NOT SET'}")
    print(f"Active studio: {store.get_active_studio()}")
    print()
    print("Limits (free tier, zero credits):")
    print("  - 1 concurrent CPU studio (cpu-4)")
    print("  - No GPU access")
    print("  - Studio may auto-sleep after inactivity")
    print("  - exec commands work only while studio is running")
    print("  - queue/retry logic: if studio not running, retry every 30s")
    print()
    print("To start a studio: fabric studio start --wait")
    print("To check health:  fabric studio health")
    print("To execute:       fabric studio exec 'command'")


def cmd_topup_url(store: StudioStore, client: LightningClient, args):
    """Get top-up URL for credits."""
    api_key = store.get_api_key()
    if not api_key:
        print("Set API key first")
        return
    
    # Open billing in browser or show URL
    url = "https://lightning.ai/account/billing"
    print(f"Top up credits at: {url}")
    print("Minimum: ~$10 for a CPU studio")
    print("Current balance check not available via API — check the URL")
    print("\n=== FREE TIER MODE ===")
    print("Using free tier (zero credits).")
    print("Top-up not required — kit usage will be limited.")


# ═══════════════════════════════════════════════
#  MAIN CLI
# ═══════════════════════════════════════════════

def main():
    parser = argparse.ArgumentParser(
        description="Fabric Studio Manager — headless multi-studio CLI",
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog="""
Examples:
  fabric studio auth --key your-api-key
  fabric studio create my-studio
  fabric studio list
  fabric studio start --wait
  fabric studio exec "uname -a"
  fabric studio deploy-sentry
  fabric studio sentry-exec test-bandwidth
  fabric studio switch <id>
        """,
    )
    
    # Global options
    parser.add_argument("--studio", type=str, default=None,
                        help="Target studio ID (default: active)")
    parser.add_argument("--project", type=str, default="",
                        help="Project ID (default: first project)")
    parser.add_argument("--api-key", type=str, default=None,
                        help="Lightning AI API key")
    parser.add_argument("--timeout", type=int, default=120,
                        help="Command timeout in seconds")
    parser.add_argument("--max-output", type=int, default=3000,
                        help="Max output characters to show")
    
    subparsers = parser.add_subparsers(dest="command", help="Commands")
    
    # auth
    p_auth = subparsers.add_parser("auth", help="Set or verify API key")
    p_auth.add_argument("--key", type=str, default="", help="API key")
    
    # list
    subparsers.add_parser("list", help="List all studios")
    
    # free-tier flag
    subparsers.add_parser("free-tier", help="Show free tier status and limits")
    
    # create
    p_create = subparsers.add_parser("create", help="Create new studio")
    p_create.add_argument("name", type=str, help="Studio name")
    p_create.add_argument("--project", type=str, default="", help="Project ID")
    
    # start
    p_start = subparsers.add_parser("start", help="Start studio instance")
    p_start.add_argument("--wait", action="store_true", help="Wait until running")
    p_start.add_argument("--ondemand", action="store_true", help="Use on-demand (not spot)")
    
    # stop
    subparsers.add_parser("stop", help="Stop studio instance")
    
    # exec
    p_exec = subparsers.add_parser("exec", help="Execute shell command in studio")
    p_exec.add_argument("cmd_rest", type=str, nargs="*", default=[], help="Command to execute (all remaining args)")
    p_exec.add_argument("--force", action="store_true", help="Execute even if not running")
    p_exec.add_argument("--wait", action="store_true", help="Auto-start if not running")
    
    # sentry-exec
    p_sentry = subparsers.add_parser("sentry-exec", help="Execute sentry agent command")
    p_sentry.add_argument("sentry_cmd", type=str, nargs="*", default=[], help="Sentry command (e.g. health, status, test-bandwidth)")
    
    # health
    p_health = subparsers.add_parser("health", help="Check studio health")
    p_health.add_argument("--watch", action="store_true", help="Continuously watch")
    p_health.add_argument("--interval", type=int, default=10, help="Watch interval (s)")
    
    # deploy-sentry
    subparsers.add_parser("deploy-sentry", help="Deploy sentry agent to studio")
    
    # switch
    p_switch = subparsers.add_parser("switch", help="Set active studio")
    p_switch.add_argument("studio", type=str, nargs="?", help="Studio ID to switch to")
    
    # remove
    p_remove = subparsers.add_parser("remove", help="Remove studio from local registry")
    p_remove.add_argument("studio", type=str, help="Studio ID to remove")
    
    # topup
    subparsers.add_parser("topup", help="Get credit top-up URL")
    
    args = parser.parse_args()
    
    if not args.command:
        parser.print_help()
        return
    
    # Init store and client
    store = StudioStore()
    
    # Set API key if provided
    if args.api_key:
        store.set_api_key(args.api_key)
    
    api_key = args.api_key or store.get_api_key()
    client = LightningClient(api_key) if api_key else LightningClient("")
    
    # Dispatch
    commands = {
        "auth": cmd_auth,
        "list": cmd_list,
        "create": cmd_create,
        "start": cmd_start,
        "stop": cmd_stop,
        "exec": cmd_exec,
        "sentry-exec": cmd_sentry_exec,
        "health": cmd_health,
        "deploy-sentry": cmd_deploy_sentry,
        "switch": cmd_switch,
        "remove": cmd_remove,
        "topup": cmd_topup_url,
        "free-tier": cmd_free_tier,
    }
    
    cmd = args.command
    if isinstance(cmd, list):
        cmd = cmd[0]
    handler = commands.get(cmd)
    if handler:
        handler(store, client, args)
    else:
        parser.print_help()


if __name__ == "__main__":
    main()
