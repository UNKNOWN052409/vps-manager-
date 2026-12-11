#!/usr/bin/env python3
"""Bounded probes of supplied, compiled Nexus and Sentry binaries.

Source only: the master runs this on an authorized Linux peer. No builds,
downloads, SSH, service installation, privileged storage, or LXC operations.
An independently verified bubblewrap namespace is mandatory, because several
application listeners do not honor BIND_HOST. There is no unsafe fallback.

Example (master executes through its offload packet):
  python3 infrastructure_probe.py --nexus /packet/nexus --sentry /packet/sentry \
    --manifest /packet/build.json --source-root /packet/source \
    --output /packet/evidence/infrastructure.json

Manifest schema (all REQUIRED_SOURCES below must be present):
  {"schema":1,"build_id":"immutable-packet-id",
   "binaries":{"nexus":{"sha256":"..."},"sentry":{"sha256":"..."}},
   "source_files":{"nexus/cmd/server/main.go":"...", "...":"..."}}

Exit codes: 0 = every required check passed; 1 = observed failure;
3 = required capability/evidence unavailable. Optional physical multi-host,
mTLS, and privileged operations are explicitly BLOCKED, never counted as PASS.
Two Sentry processes on one host are not proof of physical multi-host operation.
"""

import argparse
import errno
import base64
import hashlib
import hmac
import http.client
import json
import os
from pathlib import Path
import platform
import re
import secrets
import shutil
import signal
import socket
import ssl
import stat
import subprocess
import sys
import tempfile
import threading
import time


LIMIT = 1024 * 1024
REQUIRED_SOURCES = (
    "nexus/cmd/server/main.go", "nexus/cmd/server/ws.go",
    "nexus/internal/fleet/registry.go", "nexus/internal/fleet/manager.go",
    "nexus/internal/executor/distributed.go",
    "nexus/internal/auth/auth.go", "nexus/internal/auth/device_credentials.go",
    "nexus/internal/auth/principal.go",
    "sentry/cmd/agent/main.go", "sentry/cmd/agent/packetpair.go",
    "protocol/message.go",
)
REQUIRED_CHECKS = (
    "manifest", "isolation", "nexus_process", "health", "tls_verification",
    "http_no_auth", "http_wrong_auth", "http_admin_auth",
    "enrollment", "enrollment_replay", "device_admin_denied",
    "sentry_processes", "heartbeats", "exec_true", "exec_false",
    "multi_peer_exec", "exec_timeout", "timeout_process_stopped",
    "disconnect", "disconnect_process_stopped", "cleanup",
)
# Exact allowlist: no '*' / FABRIC_TRUSTED_EXEC, input interpolation, or commas.
CMD_OK = 'printf "OMEGA_OK:%s:%s\\n" "$SENTRY_NODE_ID" "$OMEGA_PROBE_NONCE"'
CMD_FAIL = 'printf "OMEGA_FAIL:%s\\n" "$SENTRY_NODE_ID"; exit 7'
CMD_TIMEOUT = 'printf "%s\\n" "$$" > "$HOME/timeout.pid"; exec sleep 8'
CMD_DISCONNECT = 'printf "%s\\n" "$$" > "$HOME/disconnect.pid"; exec sleep 8'
COMMANDS = (CMD_OK, CMD_FAIL, CMD_TIMEOUT, CMD_DISCONNECT)


class Blocked(Exception):
    """A required runtime or input is unavailable, not a successful skip."""


def digest(path):
    h = hashlib.sha256()
    with open(path, "rb") as stream:
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            h.update(block)
    return h.hexdigest()


def require(condition, message):
    if not condition:
        raise AssertionError(message)


def positive_json(status, data, success=False):
    """Never turn an HTTP error, error JSON, or false result into success."""
    require(status == 200, "expected HTTP 200, got %s" % status)
    require(isinstance(data, (dict, list)), "expected JSON object/list")
    if isinstance(data, dict):
        require("error" not in data, "response contains error JSON")
        require(data.get("success") is not False, "response success is false")
    if success:
        require(isinstance(data, dict) and data.get("success") is True,
                "response lacks explicit success:true")
    return data


def validate_manifest(manifest_path, source_root, binaries):
    manifest_path, source_root = Path(manifest_path), Path(source_root).resolve()
    if not manifest_path.is_file() or not source_root.is_dir():
        raise Blocked("supplied manifest/source root is unavailable")
    require(manifest_path.stat().st_size <= LIMIT, "manifest exceeds size limit")
    data = json.loads(manifest_path.read_text(encoding="utf-8-sig"))
    require(data.get("schema") == 1 and isinstance(data.get("build_id"), str)
            and bool(data["build_id"].strip()), "invalid manifest schema/build_id")
    sources = data.get("source_files")
    require(isinstance(sources, dict), "manifest source_files must be an object")
    require(set(REQUIRED_SOURCES).issubset(sources), "manifest lacks required sources")
    require(len(sources) <= 10000, "manifest source list exceeds bound")
    actual = {}
    for rel, expected in sources.items():
        require(isinstance(rel, str) and "\\" not in rel and
                not Path(rel).is_absolute() and ".." not in Path(rel).parts,
                "unsafe source path")
        target = (source_root / rel).resolve()
        require(source_root in target.parents, "source path escapes root")
        if not target.is_file():
            raise Blocked("manifest source file unavailable: " + rel)
        require(isinstance(expected, str) and re.fullmatch(r"[0-9a-f]{64}", expected),
                "invalid source SHA256: " + rel)
        actual[rel] = digest(target)
        require(hmac.compare_digest(expected, actual[rel]), "source hash mismatch: " + rel)
    binary_info = {}
    for name, filename in binaries.items():
        p = Path(filename).resolve()
        if not p.is_file():
            raise Blocked("supplied binary unavailable: " + name)
        expected = data.get("binaries", {}).get(name, {}).get("sha256")
        require(isinstance(expected, str) and re.fullmatch(r"[0-9a-f]{64}", expected),
                "missing/invalid binary hash: " + name)
        actual_hash = digest(p)
        require(hmac.compare_digest(expected, actual_hash), "binary hash mismatch: " + name)
        with p.open("rb") as f:
            require(f.read(4) == b"\x7fELF", "binary is not a Linux ELF: " + name)
        require(bool(p.stat().st_mode & 0o111), "binary is not executable: " + name)
        binary_info[name] = {"path": str(p), "sha256": actual_hash,
                             "bytes": p.stat().st_size}
    return {"build_id": data["build_id"], "manifest_sha256": digest(manifest_path),
            "source_files": actual, "binaries": binary_info,
            "provenance_limit": "hash binding to supplied manifest; not independent build attestation"}


def outcome(checks):
    states = [checks.get(k, {}).get("status", "BLOCKED") for k in REQUIRED_CHECKS]
    if "FAIL" in states:
        return "FAIL", 1
    if any(s != "PASS" for s in states):
        return "BLOCKED", 3
    return "PASS", 0


class Evidence:
    def __init__(self, metadata):
        self.data = {"schema": 1, "started_unix": time.time(), "metadata": metadata,
                     "checks": {}, "events": [], "processes": [],
                     "capabilities": {
                         "physical_multi_host": {"status": "BLOCKED", "reason":
                             "master must orchestrate separate hosts; this runner uses one host"},
                         "mtls": {"status": "BLOCKED", "reason": "client certificate path not exercised"},
                         "privileged_lxc_storage": {"status": "BLOCKED", "reason":
                             "intentionally outside authorized probe scope"}}}

    def event(self, kind, **fields):
        if len(self.data["events"]) < 2000:
            self.data["events"].append({"event": kind, "monotonic": time.monotonic(), **fields})

    def check(self, name, callback):
        started = time.monotonic()
        try:
            observed = callback()
            self.data["checks"][name] = {"status": "PASS", "observed": observed}
            return observed
        except Exception as exc:
            self.data["checks"][name] = {"status": "BLOCKED" if isinstance(exc, Blocked) else "FAIL",
                                          "reason": str(exc)[:1500], "exception": type(exc).__name__}
            return None
        finally:
            self.data["checks"][name]["elapsed_seconds"] = round(time.monotonic() - started, 4)

    def finish(self):
        for name in REQUIRED_CHECKS:
            self.data["checks"].setdefault(name, {"status": "BLOCKED", "reason": "prerequisite unavailable"})
        status, code = outcome(self.data["checks"])
        self.data.update(status=status, required_checks_passed=status == "PASS",
                         all_capabilities_exercised=False, finished_unix=time.time(), exit_code=code)
        return self.data


def bounded_wait(predicate, seconds, description):
    end, last = time.monotonic() + seconds, None
    while time.monotonic() < end:
        try:
            result = predicate()
            if result:
                return result
        except (OSError, ValueError, http.client.HTTPException, AssertionError) as exc:
            last = type(exc).__name__ + ": " + str(exc)[:200]
        time.sleep(0.15)
    raise AssertionError("deadline waiting for " + description + (": " + last if last else ""))


def free_port(udp=False):
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM if udp else socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def proc_identity(pid):
    p = Path("/proc") / str(pid)
    info = {"pid": pid, "pid_scope": "private PID namespace"}
    try:
        text = (p / "stat").read_text()
        rest = text[text.rfind(")") + 2:].split()
        info.update(start_ticks=rest[19], state=rest[0], exe=str((p / "exe").resolve()),
                    exe_sha256=digest(p / "exe"))
    except (OSError, IndexError):
        info["unavailable"] = True
    return info


def job_state(home, kind):
    p = home / (kind + ".pid")
    if not p.is_file():
        return {"started": False, "alive": False}
    value = p.read_text().strip()
    require(value.isdigit() and int(value) > 1, "invalid owned job PID file")
    pid = int(value)
    try:
        text = (Path("/proc") / value / "stat").read_text()
        alive = text[text.rfind(")") + 2:].split()[0] != "Z"
    except FileNotFoundError:
        alive = False
    return {"started": True, "pid": pid, "alive": alive}



def sanitize_process_log(data, secrets=()):
    """Export bounded diagnostic text, excluding credentials and private keys."""
    text = data.decode("utf-8", errors="replace")
    for value in sorted(set(secrets), key=len, reverse=True):
        if value:
            text = text.replace(value, "[REDACTED]")
    text = re.sub(r"-----BEGIN [^-\r\n]*PRIVATE KEY-----.*?(?:-----END [^-\r\n]*PRIVATE KEY-----|\Z)",
                  "[REDACTED PRIVATE KEY]", text, flags=re.S)
    text = re.sub(r"ovps1\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*", "[REDACTED INVITE]", text)
    text = re.sub(r"(?i)\bBearer\s+[^\s\"']+", "Bearer [REDACTED]", text)
    text = re.sub(r"(?i)\b((?:[A-Z_]*(?:TOKEN|SECRET|PASSWORD|SIGNING_KEY|RECOVERY_INVITE|AUTHORIZATION))[\"']?\s*[:=]\s*)"
                  r"(?:\"[^\"]*\"|'[^']*'|[^\s,}]+)", r"\1[REDACTED]", text)
    text = re.sub(r"(?<![0-9A-Fa-f])[0-9A-Fa-f]{64,}(?![0-9A-Fa-f])", "[REDACTED HEX]", text)
    return text.encode("utf-8")

class Processes:
    def __init__(self, evidence, log_directory=None):
        self.evidence, self.items = evidence, []
        self.log_directory = log_directory

    def start(self, name, binary, cwd, additions):
        require(re.fullmatch(r"[A-Za-z0-9_-]+", name), "unsafe process log name")
        cwd.mkdir(mode=0o700, parents=True)
        home, temp = cwd / "home", cwd / "tmp"
        home.mkdir(mode=0o700)
        temp.mkdir(mode=0o700)
        env = {"PATH": "/usr/local/bin:/usr/bin:/bin", "HOME": str(home),
               "TMPDIR": str(temp), "XDG_CONFIG_HOME": str(home / "config"),
               "XDG_DATA_HOME": str(home / "data"), "GOMAXPROCS": "2",
               "GOMEMLIMIT": "512MiB", "LANG": "C", **additions}
        process = subprocess.Popen([str(binary)], cwd=cwd, env=env, stdin=subprocess.DEVNULL,
                                   stdout=subprocess.PIPE, stderr=subprocess.PIPE, start_new_session=True)
        record = {"name": name, **proc_identity(process.pid), "pgid": process.pid,
                  "expected_binary_sha256": digest(binary), "log_bytes": 0,
                  "log_overflow": False, "tail": bytearray(), "hash": hashlib.sha256(),
                  "streams": {s: {"buffer": bytearray(), "hash": hashlib.sha256(), "bytes": 0}
                              for s in ("stdout", "stderr")},
                  "secrets": [str(v) for k, v in additions.items() if
                              re.search(r"TOKEN|SECRET|PASSWORD|SIGNING_KEY|INVITE", k, re.I)],
                  "lock": threading.Lock()}
        self.items.append((process, record))

        def drain(stream, label):
            while True:
                block = stream.read1(4096)
                if not block:
                    return
                with record["lock"]:
                    record["hash"].update(block)
                    record["log_bytes"] += len(block)
                    record["tail"].extend(block)
                    del record["tail"][:-8192]
                    state = record["streams"][label]
                    state["hash"].update(block)
                    state["bytes"] += len(block)
                    if record["log_bytes"] <= 4 * LIMIT:
                        state["buffer"].extend(block)
                    else:
                        record["log_overflow"] = True
                if record["log_overflow"]:
                    try:
                        os.killpg(process.pid, signal.SIGKILL)
                    except ProcessLookupError:
                        pass

        threads = [threading.Thread(target=drain, args=(stream, label), daemon=True)
                   for stream, label in ((process.stdout, "stdout"), (process.stderr, "stderr"))]
        record["threads"] = threads
        for thread in threads:
            thread.start()
        self.evidence.event("process_started", name=name, pid=process.pid, pgid=process.pid)
        return process, home

    def capture_logs(self, phase):
        if self.log_directory is None:
            return
        require(re.fullmatch(r"[A-Za-z0-9_-]+", phase), "unsafe log capture phase")
        target = self.log_directory / phase
        target.mkdir(mode=0o700, parents=True, exist_ok=True)
        for _, record in self.items:
            exported = {}
            with record["lock"]:
                for label, state in record["streams"].items():
                    data = sanitize_process_log(bytes(state["buffer"]), record["secrets"])
                    path = target / (record["name"] + "." + label + ".log")
                    path.write_bytes(data)
                    path.chmod(0o600)
                    exported[label] = {"path": phase + "/" + path.name, "sanitized": True,
                                       "bytes": len(data), "sha256": hashlib.sha256(data).hexdigest(),
                                       "raw_bytes": state["bytes"], "raw_sha256": state["hash"].hexdigest(),
                                       "truncated": len(state["buffer"]) < state["bytes"]}
            record["logs"] = exported
            self.evidence.event("process_logs_persisted", name=record["name"], phase=phase,
                                streams=exported)

    def cleanup(self):
        capture_errors = []
        try:
            self.capture_logs("before_process_cleanup")
        except Exception as exc:
            capture_errors.append(type(exc).__name__ + ": " + str(exc))
        for process, record in reversed(self.items):
            for sig in (signal.SIGCONT, signal.SIGTERM):
                try:
                    os.killpg(process.pid, sig)
                except ProcessLookupError:
                    pass
        deadline = time.monotonic() + 3
        for process, _ in self.items:
            try:
                process.wait(timeout=max(0.01, deadline - time.monotonic()))
            except subprocess.TimeoutExpired:
                pass
        for process, _ in self.items:
            try:
                os.killpg(process.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
        for process, record in self.items:
            process.wait(timeout=2)
            for thread in record["threads"]:
                thread.join(timeout=1)
            require(not any(t.is_alive() for t in record["threads"]), "process log pipes were not reaped")
            try:
                self.capture_logs("after_process_reap")
            except Exception as exc:
                capture_errors.append(type(exc).__name__ + ": " + str(exc))
            gone = False
            reap_deadline = time.monotonic() + 1
            while time.monotonic() < reap_deadline:
                try:
                    os.killpg(process.pid, 0)
                except ProcessLookupError:
                    gone = True
                    break
                time.sleep(0.05)
            public = {k: v for k, v in record.items() if k not in
                      ("tail", "hash", "threads", "streams", "secrets", "lock")}
            public.update(returncode=process.returncode, group_gone=gone,
                          log_sha256=record["hash"].hexdigest(),
                          startup_panic=b"panic:" in record["tail"],
                          startup_fatal=b"fatal error:" in record["tail"],
                          log_marker_scope="retained last 8192 bytes; booleans only",
                          log_markers={label: needle in record["tail"] for label, needle in (
                              ("ws_connected", b"Connected to Nexus"),
                              ("ws_connection_lost", b"Connection lost:"),
                              ("ws_dial_failed", b"Connection failed, retrying"),
                              ("heartbeat_write_failed", b"Heartbeat failed:"),
                              ("tls_unknown_authority", b"certificate signed by unknown authority"),
                              ("tls_name_mismatch", b"certificate is valid for"))})
            self.evidence.data["processes"].append(public)
            self.evidence.event("process_reaped", name=record["name"], pid=process.pid,
                                returncode=process.returncode, group_gone=gone)
        require(all(p["group_gone"] and not p["log_overflow"]
                    for p in self.evidence.data["processes"]), "process group/log bound violation")
        require(not capture_errors, "sanitized process log export failed: " + "; ".join(capture_errors))
        return {"all_groups_gone": True, "count": len(self.items)}


class Relay:
    """Transparent loopback TCP relay: observes TLS transport, never weakens TLS."""
    def __init__(self, upstream, evidence, name):
        self.upstream, self.evidence, self.name = upstream, evidence, name
        self.closed, self.connections, self.lock = threading.Event(), [], threading.Lock()
        self.server = socket.socket()
        self.server.bind(("127.0.0.1", 0))
        self.server.listen(4)
        self.server.settimeout(0.2)
        self.port = self.server.getsockname()[1]
        self.thread = threading.Thread(target=self.accept, daemon=True)
        self.thread.start()

    def accept(self):
        while not self.closed.is_set():
            try:
                client, _ = self.server.accept()
            except socket.timeout:
                continue
            except OSError:
                return
            try:
                remote = socket.create_connection(("127.0.0.1", self.upstream), timeout=2)
            except OSError:
                client.close()
                continue
            with self.lock:
                if self.closed.is_set() or len(self.connections) >= 8:
                    client.close()
                    remote.close()
                    continue
                self.connections.extend((client, remote))
            self.evidence.event("tls_transport_connected", peer=self.name)
            for source, dest, direction in ((client, remote, "peer_to_head"), (remote, client, "head_to_peer")):
                threading.Thread(target=self.pump, args=(source, dest, direction), daemon=True).start()

    def pump(self, source, dest, direction):
        total, h = 0, hashlib.sha256()
        try:
            source.settimeout(0.3)
            while not self.closed.is_set():
                try:
                    block = source.recv(65536)
                except socket.timeout:
                    continue
                if not block:
                    break
                total += len(block)
                require(total <= 16 * LIMIT, "transport exceeds bounded byte budget")
                h.update(block)
                dest.sendall(block)
        except (OSError, AssertionError):
            pass
        finally:
            for sock in (source, dest):
                try:
                    sock.shutdown(socket.SHUT_RDWR)
                except OSError:
                    pass
                sock.close()
            self.evidence.event("tls_transport_closed", peer=self.name, direction=direction,
                                bytes=total, sha256=h.hexdigest())

    def close(self):
        self.closed.set()
        self.server.close()
        with self.lock:
            for sock in self.connections:
                try:
                    sock.shutdown(socket.SHUT_RDWR)
                except OSError:
                    pass
                sock.close()
        self.thread.join(timeout=1)


class API:
    def __init__(self, port, cert, token, evidence):
        self.port, self.token, self.evidence = port, token, evidence
        self.context = ssl.create_default_context(cafile=str(cert))

    def request(self, route, payload=None, token="ADMIN", raw=False, timeout=7):
        conn = http.client.HTTPSConnection("localhost", self.port, context=self.context, timeout=timeout)
        headers = {}
        if token:
            headers["Authorization"] = "Bearer " + (self.token if token == "ADMIN" else token)
        if isinstance(payload, str):
            body = payload.encode()
            headers["Content-Type"] = "text/plain"
        else:
            body = None if payload is None else json.dumps(payload).encode()
            headers["Content-Type"] = "application/json"
        started = time.monotonic()
        try:
            conn.request("GET" if payload is None else "POST", route, body, headers)
            response = conn.getresponse()
            content = response.read(LIMIT + 1)
            require(len(content) <= LIMIT, "response exceeds bound")
            response_headers = dict(response.getheaders())
            ddos_status = response.getheader("X-DDoS-Status", "")
            self.evidence.event("http", route=route, status=response.status,
                                bytes=len(content), body_sha256=hashlib.sha256(content).hexdigest(),
                                ddos_status=ddos_status if ddos_status in ("blocked", "rate_limited", "challenge") else "",
                                elapsed_seconds=round(time.monotonic() - started, 4))
            if raw:
                data = content.decode()
            else:
                try:
                    data = json.loads(content)
                except (ValueError, UnicodeDecodeError):
                    if 200 <= response.status < 300:
                        raise
                    # Preserve the HTTP rejection without exporting a possibly secret body.
                    data = {"error": "non-JSON HTTP response", "status": response.status}
            return response.status, data, response_headers
        finally:
            conn.close()

    def nodes(self):
        status, data, _ = self.request("/internal/nodes")
        positive_json(status, data)
        require(isinstance(data, list), "nodes is not a list")
        return {n["id"]: n for n in data}

    def cluster(self, nodes, command, timeout="2s"):
        return self.request("/api/cluster/exec", {"nodes": nodes, "command": command,
                            "strategy": "node", "reducer": "jsonlist", "timeout": timeout}, timeout=7)


def invite(signing, address, group, expires=None):
    uid = secrets.token_hex(16)
    payload = ("nexus=%s|group=%s|role=member|expires=%d|uid=%s" %
               (address, group, expires or int(time.time()) + 180, uid)).encode()
    encode = lambda b: base64.urlsafe_b64encode(b).rstrip(b"=").decode()
    return "ovps1.%s.%s" % (encode(payload), encode(hmac.new(signing.encode(), payload, hashlib.sha256).digest())), uid


def parse_enrollment(text):
    fields = {}
    for line in text.splitlines():
        key, separator, value = line.partition("=")
        require(separator and key not in fields, "invalid/duplicate enrollment field")
        fields[key] = json.loads(value)
        require(isinstance(fields[key], str), "non-string enrollment field")
    require(set(fields) == {"NEXUS_ADDR", "AUTH_TOKEN", "GROUP", "ROLE", "INVITE_UID", "RECOVERY_INVITE"},
            "unexpected enrollment fields")
    require(re.fullmatch(r"[0-9a-f]{64}", fields["AUTH_TOKEN"]), "invalid device credential")
    return fields


def isolation(metadata):
    if platform.system() != "Linux" or not Path("/proc/self/ns/net").exists():
        raise Blocked("Linux network/PID namespaces required")
    interfaces = [line.split(":", 1)[0].strip() for line in Path("/proc/net/dev").read_text().splitlines()[2:]]
    require(interfaces == ["lo"], "sandbox has a non-loopback interface")
    netns = os.readlink("/proc/self/ns/net")
    pidns = os.readlink("/proc/self/ns/pid")
    require(netns != metadata["parent_netns"] and pidns != metadata["parent_pidns"],
            "sandbox did not create private network and PID namespaces")
    status = Path("/proc/self/status").read_text()
    for field in ("CapEff", "CapPrm", "CapInh", "CapAmb", "CapBnd"):
        cap = re.search(r"^" + field + r":\s*([0-9a-fA-F]+)$", status, re.M)
        require(cap and int(cap.group(1), 16) == 0, "sandbox has capabilities: " + field)
    uids, gids = os.getresuid(), os.getresgid()
    require(len(set(uids)) == len(set(gids)) == 1 and uids[0] != 0 and gids[0] != 0
            and not os.getgroups(), "sandbox identity must be nonroot without supplementary groups")
    require(re.search(r"^NoNewPrivs:\s*1$", status, re.M), "sandbox must retain no_new_privs")
    namespaces = {name: os.readlink("/proc/self/ns/" + name)
                  for name in metadata.get("parent_namespaces", {})}
    require(all(value != metadata["parent_namespaces"][name]
                for name, value in namespaces.items()), "sandbox retained a parent namespace")
    require(bool(os.statvfs("/packet").f_flag & os.ST_RDONLY), "packet mount is not read-only")
    try:
        Path("/packet/forbidden-write").write_bytes(b"no")
    except OSError as error:
        require(error.errno == errno.EROFS, "packet write denied without proving a read-only mount")
    else:
        raise AssertionError("packet mount is writable")
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
    return {"netns": netns, "pidns": pidns, "interfaces": interfaces, "effective_capabilities": 0,
            "read_only_packet": True, "uids": uids, "gids": gids,
            "namespaces": namespaces, "all_capability_sets_zero": True, "no_new_privs": True}



def nexus_certificate_path(cwd, nexus_id, additions):
    """Match SOURCE09 fabricStateBase/data/NEXUS_ID, never a legacy directory."""
    base = additions.get("FABRIC_STATE_DIR") or additions.get("NEXUS_DATA_DIR")
    require(base and Path(base).is_absolute(), "explicit absolute Nexus state base required")
    require(nexus_id and Path(nexus_id).name == nexus_id and nexus_id not in (".", ".."),
            "invalid Nexus identifier")
    return Path(base) / "data" / nexus_id / "nexus-cert.pem"

def exercise(metadata):
    evidence, relays = Evidence(metadata), []
    evidence.data["checks"]["manifest"] = {"status": "PASS", "observed": "outer validated hashes and staged immutable copies"}
    processes = Processes(evidence, Path("/work/artifacts"))
    creds, peers, homes, ids = [], [], [], []
    disconnect_started = [None]
    nonce, group = secrets.token_hex(16), "probe-" + secrets.token_hex(6)
    try:
        if evidence.check("isolation", lambda: isolation(metadata)) is None:
            return evidence.finish()
        if not shutil.which("sh") or not shutil.which("sleep"):
            raise Blocked("bounded execution probes require sh and sleep in sandbox")
        work = Path("/work")
        nexus_id = "probe-" + secrets.token_hex(6)
        admin, signing = secrets.token_hex(32), secrets.token_hex(32)
        port = free_port()
        additions = {"BIND_HOST": "127.0.0.1", "NEXUS_PORT": str(port), "NEXUS_ID": nexus_id,
                     "NEXUS_IS_PRIMARY": "false", "NEXUS_AUTH_TOKEN": admin,
                     "OMEGAVPS_SIGNING_KEY": signing, "JWT_HMAC_SECRET": secrets.token_hex(32),
                     "LB_PORT": str(free_port()), "BW_PROXY_PORT": str(free_port()),
                     "BOND_PORT": str(free_port(True)), "GOSSIP_BIND": "127.0.0.1:%d" % free_port(True),
                     "FABRIC_BONDING_ENABLED": "false", "RAFT_ENABLED": "false",
                     "FABRIC_STATE_DIR": "/work/nexus/state", "NEXUS_DATA_DIR": "/work/nexus/data",
                     "FABRIC_BACKUP_DIR": "/work/nexus/backups"}
        head, _ = processes.start("nexus", Path("/packet/nexus"), work / "nexus", additions)

        def nexus_process():
            bounded_wait(lambda: head.poll() is None and proc_identity(head.pid).get("exe_sha256") ==
                         metadata["binaries"]["nexus"]["sha256"], 2, "compiled Nexus process")
            return proc_identity(head.pid)
        evidence.check("nexus_process", nexus_process)
        cert = nexus_certificate_path(work / "nexus", nexus_id, additions)
        bounded_wait(lambda: cert.is_file() and cert.stat().st_size > 0, 20, "Nexus public certificate")
        api = API(port, cert, admin, evidence)

        def health():
            def ready():
                require(head.poll() is None, "Nexus exited during startup")
                status, data, _ = api.request("/health", token=None, timeout=1)
                positive_json(status, data)
                require(data.get("status") == "ok" and data.get("nexus_id") == nexus_id,
                        "wrong health status/Nexus identity")
                return data
            return bounded_wait(ready, 20, "authenticated TLS health endpoint")
        if evidence.check("health", health) is None:
            return evidence.finish()

        def tls_verification():
            context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)  # Deliberately empty trust store.
            try:
                with socket.create_connection(("127.0.0.1", port), timeout=2) as raw:
                    with context.wrap_socket(raw, server_hostname="localhost"):
                        pass
            except ssl.SSLCertVerificationError:
                return {"untrusted_cert_rejected": True, "trusted_cert_sha256": digest(cert)}
            raise AssertionError("untrusted TLS certificate was accepted")
        evidence.check("tls_verification", tls_verification)

        def denied(token):
            status, body, _ = api.request("/internal/health", token=token)
            require(status == 401 and body.get("error") == "unauthorized", "internal endpoint did not reject credential")
            return {"http_status": status}
        evidence.check("http_no_auth", lambda: denied(None))
        evidence.check("http_wrong_auth", lambda: denied(secrets.token_hex(32)))

        def admin_auth():
            status, body, _ = api.request("/internal/health")
            positive_json(status, body)
            require(body.get("nexus_id") == nexus_id and body.get("status") == "ok", "admin health mismatch")
            return {"http_status": status, "nexus_id": nexus_id}
        evidence.check("http_admin_auth", admin_auth)

        def enrollment():
            for i in range(2):
                code, uid = invite(signing, "localhost:%d" % port, group)
                status, text, headers = api.request("/api/invites/redeem", code, token=None, raw=True)
                require(status == 200, "enrollment HTTP status %d" % status)
                fields = parse_enrollment(text)
                require(fields["GROUP"] == group and fields["ROLE"] == "member" and fields["INVITE_UID"] == uid
                        and fields["NEXUS_ADDR"] == "localhost:%d" % port
                        and fields["RECOVERY_INVITE"].startswith("ovps1."), "enrollment claims mismatch")
                require(headers.get("Cache-Control") == "no-store", "credential response is cacheable")
                creds.append({"token": fields["AUTH_TOKEN"], "code": code})
                ids.append("probe-peer-%d-%s" % (i + 1, secrets.token_hex(4)))
            require(len({c["token"] for c in creds}) == 2 and all(c["token"] != admin for c in creds),
                    "device tokens must be distinct and not administrator credential")
            return {"devices": 2, "distinct_credentials": True, "group": group, "node_ids": ids}
        if evidence.check("enrollment", enrollment) is None:
            return evidence.finish()

        def replay():
            status, _, _ = api.request("/api/invites/redeem", creds[0]["code"], token=None, raw=True)
            require(status == 409, "used invite was not rejected with HTTP 409")
            return {"http_status": status}
        evidence.check("enrollment_replay", replay)
        evidence.check("device_admin_denied", lambda: denied(creds[0]["token"]))

        def start_sentries():
            for i, node_id in enumerate(ids):
                relay = Relay(port, evidence, node_id)
                relays.append(relay)
                peer, home = processes.start(node_id, Path("/packet/sentry"), work / node_id,
                    {"NEXUS_ADDR": "localhost:%d" % relay.port, "NEXUS_AUTH_TOKEN": creds[i]["token"],
                     "SENTRY_NODE_ID": node_id, "SENTRY_GROUP": group, "SENTRY_WS_SCHEME": "wss",
                     "SSL_CERT_FILE": str(cert), "SENTRY_DISABLE_PROXY": "true",
                     "SENTRY_DISABLE_STORAGE": "true", "SENTRY_STORAGE_DIR": "/work/%s/storage" % node_id,
                     "SENTRY_PROBE_PORT": str(free_port(True)), "SENTRY_EXEC_WHITELIST": ",".join(COMMANDS),
                     "OMEGA_PROBE_NONCE": nonce})
                peers.append(peer)
                homes.append(home)
            def running():
                return all(p.poll() is None and proc_identity(p.pid).get("exe_sha256") ==
                           metadata["binaries"]["sentry"]["sha256"] for p in peers)
            bounded_wait(running, 3, "two real compiled Sentry processes")
            require(peers[0].pid != peers[1].pid, "peer PIDs are not distinct")
            return [proc_identity(p.pid) for p in peers]
        if evidence.check("sentry_processes", start_sentries) is None:
            return evidence.finish()

        def heartbeats():
            def live():
                nodes = api.nodes()
                return nodes if all(i in nodes and nodes[i].get("group") == group and
                                   nodes[i].get("status") in ("ALIVE", "OVERLOADED") for i in ids) else None
            first = bounded_wait(live, 25, "two authenticated heartbeat identities")
            def advancing():
                nodes = live()
                return nodes if nodes and all(nodes[i].get("last_seen", "") > first[i].get("last_seen", "")
                                              for i in ids) else None
            second = bounded_wait(advancing, 6, "independent heartbeat timestamps advance")
            status, health_body, _ = api.request("/internal/health")
            positive_json(status, health_body)
            require(health_body.get("nodes") == 2, "WebSocket registry does not contain exactly two peers")
            require(all(p.poll() is None for p in peers), "Sentry exited")
            return {i: {"first_seen": first[i]["last_seen"], "last_seen": second[i]["last_seen"],
                        "status": second[i]["status"]} for i in ids}
        if evidence.check("heartbeats", heartbeats) is None:
            return evidence.finish()

        def exec_true():
            observations = []
            for node_id in ids:
                status, body, _ = api.request("/api/nodes/exec", {"node_id": node_id, "command": CMD_OK, "timeout": "1s"})
                positive_json(status, body, success=True)
                require(body.get("output") == "OMEGA_OK:%s:%s\n" % (node_id, nonce) and body.get("cmd_id"),
                        "execution output/correlation mismatch")
                observations.append({"node_id": node_id, "cmd_id": body["cmd_id"], "http_status": status})
            return observations
        evidence.check("exec_true", exec_true)

        def exec_false():
            status, body, _ = api.request("/api/nodes/exec", {"node_id": ids[0], "command": CMD_FAIL, "timeout": "1s"})
            require(status == 200 and body.get("success") is False and
                    "OMEGA_FAIL:" + ids[0] in body.get("output", "") and
                    "exit status 7" in body.get("output", ""), "nonzero command was not truthfully reported")
            # This checks the current per-node contract (HTTP 200 + success:false),
            # never counts that response as a successful command.
            status2, body2, _ = api.cluster(ids, CMD_FAIL)
            require(status2 == 502 and body2.get("success") is False and body2.get("error"),
                    "cluster failure did not propagate as HTTP 502/error JSON")
            return {"node_http_status": status, "command_success": False, "cluster_http_status": status2}
        evidence.check("exec_false", exec_false)

        def multi_peer():
            status, body, _ = api.cluster(ids, CMD_OK)
            positive_json(status, body, success=True)
            rows = json.loads(body["output"])
            require(isinstance(rows, list) and len(rows) == 2 and {r["node_id"] for r in rows} == set(ids),
                    "missing/duplicate distributed peer results")
            require(all(r.get("success") is True and not r.get("error") and
                        r.get("output") == "OMEGA_OK:%s:%s\n" % (r["node_id"], nonce) for r in rows),
                    "distributed execution returned failure/wrong output")
            return {"peer_ids": sorted(ids), "http_status": status, "real_sentry_processes": 2}
        evidence.check("multi_peer_exec", multi_peer)

        def timeout_check():
            started = time.monotonic()
            status, body, _ = api.cluster([ids[0]], CMD_TIMEOUT, "350ms")
            elapsed = time.monotonic() - started
            require(status == 502 and body.get("success") is False and body.get("error") and elapsed < 4,
                    "deadline did not propagate promptly as failed HTTP result")
            require(job_state(homes[0], "timeout")["started"], "deadline command never started")
            return {"http_status": status, "seconds": elapsed, **job_state(homes[0], "timeout")}
        evidence.check("exec_timeout", timeout_check)

        def timeout_stopped():
            require(job_state(homes[0], "timeout")["started"], "timeout PID artifact missing")
            result = bounded_wait(lambda: (job_state(homes[0], "timeout") if
                                 not job_state(homes[0], "timeout")["alive"] else None), 2, "timed out process exits")
            return result
        evidence.check("timeout_process_stopped", timeout_stopped)

        def disconnect():
            result = {}
            disconnect_started[0] = time.monotonic()
            def execute():
                try:
                    result["response"] = api.cluster([ids[1]], CMD_DISCONNECT, "3s")
                except Exception as exc:
                    result["error"] = type(exc).__name__
            request = threading.Thread(target=execute, daemon=True)
            request.start()
            before = bounded_wait(lambda: job_state(homes[1], "disconnect") if
                                  job_state(homes[1], "disconnect")["alive"] else None,
                                  2, "disconnect command running")
            require(peers[1].poll() is None, "Sentry not alive before transport close")
            relays[1].close()
            evidence.event("transport_forced_disconnect", node_id=ids[1], sentry_pid=peers[1].pid)
            def removed():
                status, h, _ = api.request("/internal/health")
                positive_json(status, h)
                n = api.nodes().get(ids[1], {})
                return {"registry_nodes": h.get("nodes"), "node_status": n.get("status")} if (
                    h.get("nodes") == 1 and n.get("status") == "RECOVERING") else None
            observed = bounded_wait(removed, 3, "WebSocket disconnect observed by Nexus")
            request.join(timeout=4)
            require(not request.is_alive() and "response" in result, "disconnect request did not yield bounded HTTP evidence")
            status, body, _ = result["response"]
            require(status == 502 and body.get("success") is False and body.get("error"),
                    "disconnected execution returned apparent success")
            require(peers[1].poll() is None, "disconnect probe killed the Sentry process")
            elapsed = time.monotonic() - disconnect_started[0]
            require(elapsed < 6, "disconnect response too late to distinguish cancellation from natural exit")
            return {**observed, "command_pid": before["pid"], "sentry_alive": True,
                    "http_status": status, "elapsed_seconds": elapsed}
        evidence.check("disconnect", disconnect)

        def disconnected_job_stopped():
            require(job_state(homes[1], "disconnect")["started"], "disconnect PID artifact missing")
            require(disconnect_started[0] is not None, "disconnect attempt did not start")
            remaining = 6 - (time.monotonic() - disconnect_started[0])
            require(remaining > 0, "cancellation observation exceeded six seconds; natural exit not excluded")
            observed = bounded_wait(lambda: job_state(homes[1], "disconnect") if
                                    not job_state(homes[1], "disconnect")["alive"] else None,
                                    min(1, remaining), "disconnect canceled owned command before natural eight-second exit")
            require(time.monotonic() - disconnect_started[0] < 6,
                    "process stopped too late to exclude natural eight-second exit")
            return observed
        evidence.check("disconnect_process_stopped", disconnected_job_stopped)
    except Exception as exc:
        evidence.data["abort"] = {"type": type(exc).__name__, "reason": str(exc)[:1500]}
        if not isinstance(exc, Blocked):
            evidence.data["checks"]["probe_execution"] = {"status": "FAIL", "reason": str(exc)[:1500]}
    finally:
        for relay in relays:
            relay.close()
        evidence.check("cleanup", processes.cleanup)
    result = evidence.finish()
    if result.get("abort") and result["abort"]["type"] != "Blocked":
        result.update(status="FAIL", required_checks_passed=False, exit_code=1)
    return result


def namespace_launch_context():
    """Record the actual parent of the namespace launch, including nested launches."""
    context = {"uid": os.getuid(), "euid": os.geteuid(), "gid": os.getgid(),
               "egid": os.getegid(), "groups": os.getgroups()}
    for name in ("status", "uid_map", "gid_map", "cgroup", "attr/current"):
        try:
            text = Path("/proc/self", name).read_text()
            if name == "status":
                text = "\n".join(line for line in text.splitlines() if line.startswith(
                    ("Uid:", "Gid:", "Groups:", "Cap", "NoNewPrivs:", "Seccomp:")))
            context[name] = text[:8192]
        except OSError as error:
            context[name] = {"unavailable": type(error).__name__, "errno": error.errno}
    context["namespaces"] = {}
    for name in ("user", "mnt", "net", "pid", "ipc", "uts", "cgroup"):
        try:
            context["namespaces"][name] = os.readlink("/proc/self/ns/" + name)
        except OSError as error:
            context["namespaces"][name] = {"unavailable": type(error).__name__, "errno": error.errno}
    return context


def sandbox_command(bwrap, packet, work):
    # Preserve the caller's nonroot identity. The default uid 0 in a fresh user
    # namespace is neither the rootless contract nor necessarily mapped by an
    # enclosing rootless sandbox. Never retry with fewer namespace restrictions.
    require(os.geteuid() != 0 and os.getegid() != 0,
            "namespace launcher must already have a nonroot uid and gid")
    command = [bwrap, "--unshare-all", "--unshare-user", "--uid", str(os.geteuid()),
               "--gid", str(os.getegid()), "--cap-drop", "ALL", "--die-with-parent",
               "--new-session", "--tmpfs", "/"]
    for directory in ("/usr", "/bin", "/sbin", "/lib", "/lib64"):
        p = Path(directory)
        if p.is_symlink():
            command += ["--symlink", os.readlink(p), directory]
        elif p.is_dir():
            command += ["--ro-bind", directory, directory]
    command += ["--dir", "/etc"]
    # Keep localhost deterministic without importing host DNS/NSS configuration.
    # These generated packet files are mounted read-only with loopback entries only.
    for filename, content in (("hosts", "127.0.0.1 localhost\n::1 localhost\n"),
                              ("nsswitch.conf", "hosts: files\n")):
        generated = packet / filename
        with generated.open("x", encoding="ascii") as stream:
            stream.write(content)
        generated.chmod(0o400)
        command += ["--ro-bind", str(generated), "/etc/" + filename]
    for filename in ("/etc/os-release", "/etc/ld.so.cache"):
        if Path(filename).is_file():
            command += ["--ro-bind", filename, filename]
    command += ["--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp", "--dir", "/run",
                "--dir", "/sys", "--ro-bind", str(packet), "/packet", "--bind", str(work), "/work",
                "--chdir", "/work", "--clearenv", "--setenv", "PATH", "/usr/local/bin:/usr/bin:/bin",
                "--setenv", "PYTHONDONTWRITEBYTECODE", "1", str(Path(sys.executable).resolve()),
                "/packet/probe.py", "--_worker", "/packet/metadata.json"]
    return command


def supervise(command, seconds):
    launch_context = namespace_launch_context()
    process = subprocess.Popen(command, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                               stderr=subprocess.PIPE, start_new_session=True,
                               env={"PATH": "/usr/local/bin:/usr/bin:/bin", "LANG": "C"})
    buffers, overflow = [bytearray(), bytearray()], threading.Event()
    def drain(stream, buffer):
        while True:
            block = stream.read(4096)
            if not block:
                return
            if len(buffer) + len(block) > 8 * LIMIT:
                overflow.set()
            else:
                buffer.extend(block)
    threads = [threading.Thread(target=drain, args=(stream, buffer), daemon=True)
               for stream, buffer in zip((process.stdout, process.stderr), buffers)]
    for thread in threads:
        thread.start()
    expired = False
    try:
        end = time.monotonic() + seconds
        while process.poll() is None:
            if overflow.is_set() or time.monotonic() >= end:
                expired = True
                break
            time.sleep(0.1)
    finally:
        # The namespace init must die too: its PID namespace reaps/kills any
        # application sessions that escaped the supervisor's process group.
        for sig in (signal.SIGTERM, signal.SIGKILL):
            try:
                os.killpg(process.pid, sig)
            except ProcessLookupError:
                pass
            try:
                process.wait(timeout=2)
            except subprocess.TimeoutExpired:
                continue
        for thread in threads:
            thread.join(timeout=2)
    require(process.poll() is not None and not any(t.is_alive() for t in threads),
            "namespace supervisor/pipes were not reaped")
    return {"argv": list(command), "launcher": launch_context,
            "pid": process.pid, "pid_scope": "launcher's PID namespace", "returncode": process.returncode,
            "deadline_or_output_bound_hit": expired, "output_overflow": overflow.is_set(),
            "stdout": bytes(buffers[0]), "stderr": bytes(buffers[1]), "reaped": True}


def run(args):
    report = Evidence({"scope": "one real Nexus and two real Sentry processes on one physical host"})
    metadata = report.data["metadata"]
    code = 3
    try:
        binaries = {"nexus": args.nexus, "sentry": args.sentry}
        metadata.update(validate_manifest(args.manifest, args.source_root, binaries))
        report.data["checks"]["manifest"] = {"status": "PASS", "observed": "source/binary hashes match supplied manifest"}
        metadata.update(helper_sha256=digest(__file__), python_version=platform.python_version(),
                        host_id_sha256=hashlib.sha256((platform.node() + "|" +
                            (Path("/etc/machine-id").read_text().strip() if Path("/etc/machine-id").is_file() else "unavailable")).encode()).hexdigest())
        if platform.system() != "Linux":
            raise Blocked("must be run by master on an authorized Linux cluster peer")
        bwrap = args.bwrap or shutil.which("bwrap")
        if not bwrap or not Path(bwrap).is_file():
            raise Blocked("bubblewrap unavailable; refusing public/wildcard application listeners")
        metadata.update(bwrap_sha256=digest(bwrap), parent_netns=os.readlink("/proc/self/ns/net"),
                        parent_pidns=os.readlink("/proc/self/ns/pid"),
                        parent_namespaces=namespace_launch_context()["namespaces"],
                        namespace_prerequisite_only=bool(args.namespace_prerequisite_only))
        with tempfile.TemporaryDirectory(prefix="omega-infra-") as directory:
            temp = Path(directory)
            temp.chmod(0o700)
            packet, work = temp / "packet", temp / "work"
            packet.mkdir(mode=0o700)
            work.mkdir(mode=0o700)
            for name, filename in binaries.items():
                shutil.copyfile(filename, packet / name)
                (packet / name).chmod(0o500)
                require(digest(packet / name) == metadata["binaries"][name]["sha256"], "binary changed during staging")
            shutil.copyfile(__file__, packet / "probe.py")
            require(digest(packet / "probe.py") == metadata["helper_sha256"], "helper changed during staging")
            (packet / "metadata.json").write_text(json.dumps(metadata), encoding="utf-8")
            command = sandbox_command(str(Path(bwrap).resolve()), packet, work)
            if args.namespace_prerequisite_only:
                command[-2] = "--_namespace-worker"
            observed = supervise(command, args.deadline)
            # Export before TemporaryDirectory removes the only application logs, even on FAIL.
            artifacts = work / "artifacts"
            if artifacts.is_dir():
                exported = Path(str(args.output) + ".logs")
                shutil.copytree(artifacts, exported)
                metadata["sanitized_process_logs"] = str(exported.resolve())
            outer = {k: v for k, v in observed.items() if k not in ("stdout", "stderr")}
            outer["stderr_sha256"] = hashlib.sha256(observed["stderr"]).hexdigest()
            outer["stderr_preview"] = observed["stderr"][:2048].decode("utf-8", errors="replace")
            # Persist the namespace launch's raw output before handling a startup
            # failure. The orchestrator's stderr only contains its own launcher.
            launch_logs = Path(str(args.output) + ".namespace-logs")
            launch_logs.mkdir(mode=0o700)
            outer["raw_logs"] = {}
            for name in ("stdout", "stderr"):
                filename = launch_logs / (name + ".log")
                with filename.open("xb") as stream:
                    filename.chmod(0o600)
                    stream.write(observed[name])
                outer["raw_logs"][name] = {"path": str(filename.resolve()),
                                           "bytes": len(observed[name]), "sha256": digest(filename)}
            metadata["supervisor"] = outer
            if not observed["stdout"].strip() and not observed["deadline_or_output_bound_hit"]:
                # User namespaces/bwrap may be administratively unavailable.
                metadata["supervisor"] = outer
                errors = observed["stderr"].lower()
                unavailable = (b"bwrap:" in errors and any(reason in errors for reason in (
                    b"operation not permitted", b"permission denied", b"no permissions",
                    b"no such file or directory", b"not supported", b"creating new namespace")))
                if unavailable:
                    detail = observed["stderr"][:2048].decode("utf-8", errors="replace").strip()
                    raise Blocked("namespace launch rejected before application startup (exit " +
                                  str(observed["returncode"]) + "): " + detail)
                raise AssertionError("sandbox emitted no worker evidence; unexpected startup failure")
            require(not observed["deadline_or_output_bound_hit"], "sandbox exceeded deadline/output bound")
            child = json.loads(observed["stdout"])
            require(child.get("schema") == 1 and isinstance(child.get("checks"), dict), "invalid worker evidence")
            require(child["metadata"].get("helper_sha256") == metadata["helper_sha256"], "worker/helper identity mismatch")
            report.data = child
            report.data["metadata"]["supervisor"] = outer
            if artifacts.is_dir():
                report.data["metadata"]["sanitized_process_logs"] = str(exported.resolve())
            require(observed["returncode"] == child.get("exit_code"), "worker exit/result mismatch")
            # The temporary directory is removed only after the namespace has exited.
        report.data["temporary_state_removed"] = not temp.exists()
    except Blocked as exc:
        report.data["blocker"] = str(exc)
    except Exception as exc:
        report.data["checks"]["outer_execution"] = {"status": "FAIL", "reason": str(exc)[:1500], "exception": type(exc).__name__}
    result = report.finish()
    if report.data["checks"].get("outer_execution", {}).get("status") == "FAIL" or report.data.get("abort", {}).get("type") not in (None, "Blocked"):
        result.update(status="FAIL", required_checks_passed=False, exit_code=1)
    code = result["exit_code"]
    # Exclusive output protects other agents' evidence and prior immutable packets.
    with open(args.output, "x", encoding="utf-8") as stream:
        os.chmod(args.output, stat.S_IRUSR | stat.S_IWUSR)
        json.dump(result, stream, indent=2, sort_keys=True)
        stream.write("\n")
    print(json.dumps({"status": result["status"], "output": str(Path(args.output).resolve()),
                      "evidence_sha256": digest(args.output), "exit_code": code}))
    return code


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--nexus")
    parser.add_argument("--sentry")
    parser.add_argument("--manifest")
    parser.add_argument("--source-root")
    parser.add_argument("--output")
    parser.add_argument("--bwrap", help="supplied bubblewrap path; otherwise resolve bwrap from PATH")
    parser.add_argument("--deadline", type=int, default=120, help="whole sandbox deadline, 60..180 seconds")
    parser.add_argument("--namespace-prerequisite-only", action="store_true",
                        help="check only namespace startup/isolation; keep unrun strict checks BLOCKED")
    parser.add_argument("--_worker", help=argparse.SUPPRESS)
    parser.add_argument("--_namespace-worker", help=argparse.SUPPRESS)
    args = parser.parse_args(argv)
    if args._namespace_worker:
        require(args._namespace_worker == "/packet/metadata.json", "invalid namespace metadata path")
        metadata = json.loads(Path(args._namespace_worker).read_text())
        require(metadata.get("namespace_prerequisite_only") is True, "namespace-only scope missing")
        evidence = Evidence(metadata)
        evidence.data["checks"]["manifest"] = {"status": "PASS", "observed": "outer validated hashes and immutable copies"}
        observed = evidence.check("isolation", lambda: isolation(metadata))
        evidence.data["namespace_prerequisite_ready"] = observed is not None
        evidence.data["blocker"] = "namespace prerequisite only; application checks deliberately unexecuted"
        result = evidence.finish()
        print(json.dumps(result))
        return result["exit_code"]
    if args._worker:
        require(args._worker == "/packet/metadata.json", "invalid worker metadata path")
        result = exercise(json.loads(Path(args._worker).read_text()))
        print(json.dumps(result))
        return result["exit_code"]
    for name in ("nexus", "sentry", "manifest", "source_root", "output"):
        if not getattr(args, name):
            parser.error("--" + name.replace("_", "-") + " is required")
    require(60 <= args.deadline <= 180, "deadline must be 60..180 seconds")
    require(not Path(args.output).exists(), "output path already exists; use a fresh evidence path")
    return run(args)


if __name__ == "__main__":
    sys.exit(main())
