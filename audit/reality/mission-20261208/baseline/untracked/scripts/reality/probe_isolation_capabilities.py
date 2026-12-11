#!/usr/bin/env python3
"""Listener-free prerequisites for the existing infrastructure probe, not a bypass.

Master runs on registered node-04 through its immutable ms-offload packet:
  python3 scripts/reality/probe_isolation_capabilities.py
The JSON report goes to stdout; exit 0 means rootless bwrap prerequisites were
observed, exit 3 means BLOCKED or namespace-only evidence. Neither authorizes
application listeners: infrastructure_probe.py must independently pass its gate.

No downloads, installs, sudo, sysctl changes, application execution, socket binds,
SSH, environment dumps or physical ownership assertions. Only disposable child
namespaces and a temporary empty packet directory are used. A package/source
install is a proposal, never an action performed by this helper.
"""

import argparse
import errno
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import selectors
import shutil
import signal
import stat
import subprocess
import sys
import tempfile
import time
import uuid


NAMES = ("user", "net", "pid", "mnt", "ipc", "uts")
TRIAL_SECONDS = 6.0
OUTPUT_LIMIT = 16384
TOOL_LIMIT = 16 * 1024 * 1024
SOURCE_LIMIT = 65536
SYSCTLS = (
    "/proc/sys/kernel/unprivileged_userns_clone",
    "/proc/sys/user/max_user_namespaces",
    "/proc/sys/user/max_net_namespaces",
    "/proc/sys/kernel/apparmor_restrict_unprivileged_userns",
)


def bounded_read(path, limit):
    with open(path, "rb") as stream:
        data = stream.read(limit + 1)
    if len(data) > limit:
        raise ValueError("read bound exceeded")
    return data


def namespace_snapshot():
    result = {}
    for name in NAMES:
        info = os.stat("/proc/self/ns/" + name)
        result[name] = {"device": info.st_dev, "inode": info.st_ino}
    return result


def process_status():
    text = bounded_read("/proc/self/status", 16384).decode("ascii")
    result = {}
    for name in ("CapEff", "CapPrm", "NoNewPrivs", "Seccomp"):
        match = re.search(r"^" + name + r":\s*([0-9a-fA-F]+)$", text, re.M)
        result[name] = int(match.group(1), 16 if name.startswith("Cap") else 10) if match else None
    return result


def observation(nonce, packet_check=False):
    interfaces = [line.split(":", 1)[0].strip() for line in
                  bounded_read("/proc/net/dev", 16384).decode("ascii").splitlines()[2:]]
    readonly = None
    if packet_check:
        try:
            with open("/packet/isolation-write-check", "xb") as stream:
                stream.write(b"unexpected-write")
        except OSError as error:
            readonly = error.errno == errno.EROFS
        else:
            os.unlink("/packet/isolation-write-check")
            readonly = False
    return {"schema": 1, "nonce": nonce, "namespaces": namespace_snapshot(),
            "interfaces": interfaces, "uid": os.getuid(), "euid": os.geteuid(),
            "status": process_status(), "readonly_packet": readonly}


# Kept self-contained: the child uses only fixed /proc paths and an empty packet.
CHILD = r'''
import errno,json,os,pathlib,re,sys
def read(path):
 with open(path,'rb') as f:data=f.read(16385)
 if len(data)>16384:raise ValueError('probe read bound exceeded')
 return data.decode('ascii')
namespaces={}
for name in ('user','net','pid','mnt','ipc','uts'):
 s=os.stat('/proc/self/ns/'+name);namespaces[name]={'device':s.st_dev,'inode':s.st_ino}
status={};text=read('/proc/self/status')
for name in ('CapEff','CapPrm','NoNewPrivs','Seccomp'):
 m=re.search(r'^'+name+r':\s*([0-9a-fA-F]+)$',text,re.M)
 status[name]=int(m.group(1),16 if name.startswith('Cap') else 10) if m else None
readonly=None
if sys.argv[2]=='packet':
 try:
  with open('/packet/isolation-write-check','xb') as f:f.write(b'unexpected-write')
 except OSError as error:readonly=error.errno==errno.EROFS
 else:os.unlink('/packet/isolation-write-check');readonly=False
print(json.dumps({'schema':1,'nonce':sys.argv[1],'namespaces':namespaces,
 'interfaces':[line.split(':',1)[0].strip() for line in read('/proc/net/dev').splitlines()[2:]],
 'uid':os.getuid(),'euid':os.geteuid(),'status':status,'readonly_packet':readonly},sort_keys=True))
'''


def supervise(argv, seconds=TRIAL_SECONDS, limit=OUTPUT_LIMIT):
    """Bound both streams and the whole process group; never return raw stderr."""
    if not 0 < seconds <= 30 or not 0 < limit <= OUTPUT_LIMIT:
        raise ValueError("invalid supervisor bounds")
    started = time.monotonic()
    process = subprocess.Popen(argv, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                               stderr=subprocess.PIPE, start_new_session=True,
                               env={"PATH": "/usr/local/bin:/usr/bin:/bin", "LC_ALL": "C",
                                    "PYTHONDONTWRITEBYTECODE": "1"})
    output = {"stdout": bytearray(), "stderr": bytearray()}
    timed_out = overflow = forced = False
    selector = selectors.DefaultSelector()
    try:
        for name in output:
            selector.register(getattr(process, name), selectors.EVENT_READ, name)
        while selector.get_map():
            remaining = seconds - (time.monotonic() - started)
            if remaining <= 0:
                timed_out = True
                break
            for key, _ in selector.select(min(0.1, remaining)):
                block = os.read(key.fileobj.fileno(), 4096)
                if not block:
                    selector.unregister(key.fileobj)
                    continue
                target = output[key.data]
                room = max(0, limit - len(target))
                target.extend(block[:room])
                if len(block) > room:
                    overflow = True
                    break
            if overflow:
                break
        if not timed_out and not overflow:
            try:
                process.wait(timeout=max(0.001, seconds - (time.monotonic() - started)))
            except subprocess.TimeoutExpired:
                timed_out = True
    finally:
        selector.close()
        if process.poll() is None or timed_out or overflow:
            forced = True
            try:
                os.killpg(process.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
        try:
            process.wait(timeout=1.0)
        except subprocess.TimeoutExpired:
            pass
        process.stdout.close()
        process.stderr.close()
    stderr = bytes(output["stderr"])
    reason = "UNRESOLVED"
    for token, code in ((b"operation not permitted", "EPERM"),
                        (b"permission denied", "EACCES"),
                        (b"unrecognized option", "UNSUPPORTED_OPTION"),
                        (b"no such file or directory", "MISSING_RUNTIME")):
        if token in stderr.lower():
            reason = code
            break
    return {"exit_code": process.returncode, "direct_child_reaped": process.returncode is not None,
            "timeout": timed_out, "output_bound_hit": overflow, "forced_group_kill": forced,
            "seconds": time.monotonic() - started, "stdout": bytes(output["stdout"]),
            "stderr_bytes_retained": len(stderr), "stderr_sha256": hashlib.sha256(stderr).hexdigest(),
            "stderr_reason": reason}


def tool_info(name, explicit=None):
    selected = explicit or shutil.which(name)
    if not selected:
        return {"available": False, "reason": "NOT_FOUND"}
    path = Path(selected).resolve()
    try:
        info = path.stat()
        if not stat.S_ISREG(info.st_mode) or not os.access(path, os.X_OK):
            raise ValueError("NOT_EXECUTABLE_REGULAR_FILE")
        if info.st_mode & (stat.S_ISUID | stat.S_ISGID | stat.S_IWGRP | stat.S_IWOTH):
            raise ValueError("PRIVILEGED_OR_WRITABLE_TOOL_REJECTED")
        try:
            capability = os.getxattr(path, "security.capability")
        except OSError as error:
            if error.errno != errno.ENODATA:
                raise ValueError("FILE_CAPABILITY_CHECK_UNAVAILABLE") from None
            capability = b""
        if capability:
            raise ValueError("FILE_CAPABILITIES_REJECTED")
        digest = hashlib.sha256(bounded_read(path, TOOL_LIMIT)).hexdigest()
        return {"available": True, "path": str(path), "sha256": digest,
                "mode": stat.S_IMODE(info.st_mode), "file_capabilities": False}
    except (OSError, ValueError) as error:
        return {"available": False, "reason": str(error) if isinstance(error, ValueError) else type(error).__name__}


def namespace_argv(kind, executable, python, nonce, packet):
    if kind == "unshare":
        return [executable, "--user", "--map-root-user", "--net", "--pid", "--fork",
                "--kill-child=KILL", "--mount", "--mount-proc", "--ipc", "--uts", "--",
                python, "-I", "-c", CHILD, nonce, "none"]
    if kind != "bwrap":
        raise ValueError("unsupported namespace helper")
    argv = [executable, "--unshare-user", "--unshare-net", "--unshare-pid", "--unshare-ipc",
            "--unshare-uts", "--cap-drop", "ALL", "--die-with-parent", "--tmpfs", "/"]
    for name in ("/usr", "/bin", "/sbin", "/lib", "/lib64"):
        path = Path(name)
        if path.is_symlink():
            argv += ["--symlink", os.readlink(path), name]
        elif path.is_dir():
            argv += ["--ro-bind", name, name]
    argv += ["--dir", "/etc"]
    for name in ("/etc/ld.so.cache", "/etc/os-release"):
        if Path(name).is_file():
            argv += ["--ro-bind", name, name]
    return argv + ["--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp", "--dir", "/sys",
                   "--ro-bind", str(packet), "/packet", "--clearenv", "--setenv", "PATH",
                   "/usr/local/bin:/usr/bin:/bin", python, "-I", "-c", CHILD, nonce, "packet"]


def validate_observation(data, parent, nonce):
    fields = {"schema", "nonce", "namespaces", "interfaces", "uid", "euid", "status", "readonly_packet"}
    if not isinstance(data, dict) or set(data) != fields or type(data["schema"]) is not int or data["schema"] != 1:
        raise ValueError("INVALID_OBSERVATION_SCHEMA")
    if data["nonce"] != nonce or not isinstance(nonce, str) or not re.fullmatch(r"[0-9a-f]{32}", nonce):
        raise ValueError("WRONG_NONCE")
    for name in ("uid", "euid"):
        if type(data[name]) is not int or not 0 <= data[name] < 2 ** 32:
            raise ValueError("INVALID_UID")
    namespaces = data["namespaces"]
    if not isinstance(namespaces, dict) or set(namespaces) != set(NAMES):
        raise ValueError("INVALID_NAMESPACE_SET")
    for name in NAMES:
        row = namespaces[name]
        if (not isinstance(row, dict) or set(row) != {"device", "inode"}
                or any(type(row[key]) is not int or not 0 <= row[key] < 2 ** 64 for key in row)
                or row["inode"] == 0):
            raise ValueError("INVALID_NAMESPACE_ID")
    interfaces = data["interfaces"]
    if (not isinstance(interfaces, list) or not 1 <= len(interfaces) <= 16
            or any(not isinstance(name, str) or not re.fullmatch(r"[A-Za-z0-9_.-]{1,32}", name) for name in interfaces)):
        raise ValueError("INVALID_INTERFACE_LIST")
    status = data["status"]
    if not isinstance(status, dict) or set(status) != {"CapEff", "CapPrm", "NoNewPrivs", "Seccomp"}:
        raise ValueError("INVALID_PROCESS_STATUS")
    if any(value is not None and (type(value) is not int or not 0 <= value < 2 ** 64) for value in status.values()):
        raise ValueError("INVALID_PROCESS_STATUS")
    if status["NoNewPrivs"] not in (None, 0, 1) or status["Seccomp"] not in (None, 0, 1, 2):
        raise ValueError("INVALID_PROCESS_STATUS")
    if data["readonly_packet"] is not None and type(data["readonly_packet"]) is not bool:
        raise ValueError("INVALID_PACKET_OBSERVATION")
    changes = {name: namespaces[name] != parent["namespaces"][name] for name in NAMES}
    namespace_ready = all(changes.values()) and interfaces == ["lo"]
    zero_caps = status["CapEff"] == 0 and status["CapPrm"] == 0
    return {"namespace_changed": changes, "loopback_only": interfaces == ["lo"],
            "namespace_prerequisites_observed": namespace_ready,
            "zero_effective_capabilities": status["CapEff"] == 0,
            "zero_permitted_capabilities": status["CapPrm"] == 0,
            "readonly_packet_observed": data["readonly_packet"] is True,
            "bwrap_prerequisites_observed": namespace_ready and zero_caps and data["readonly_packet"] is True}


def assess(kind, result, parent, nonce):
    record = {key: value for key, value in result.items() if key != "stdout"}
    record.update(kind=kind, status="BLOCKED", namespace_prerequisites_observed=False,
                  bwrap_prerequisites_observed=False)
    if (result["exit_code"] != 0 or not result["direct_child_reaped"] or result["timeout"]
            or result["output_bound_hit"] or result["forced_group_kill"]):
        record["reason"] = "TRIAL_DID_NOT_COMPLETE_CLEANLY"
        return record
    try:
        data = json.loads(result["stdout"])
        checked = validate_observation(data, parent, nonce)
    except (ValueError, TypeError, UnicodeError) as error:
        record["reason"] = "INVALID_CHILD_EVIDENCE"
        record["error_type"] = type(error).__name__
        return record
    record.update(observed=data, **checked)
    # unshare proves namespace creation only, never parity with the bwrap gate.
    record["bwrap_prerequisites_observed"] = kind == "bwrap" and checked["bwrap_prerequisites_observed"]
    record["status"] = ("BWRAP_PREREQUISITES_OBSERVED" if record["bwrap_prerequisites_observed"] else
                        "NAMESPACE_PREREQUISITES_ONLY" if checked["namespace_prerequisites_observed"] else "BLOCKED")
    return record


def collect(bwrap=None):
    report = {"schema": 1, "target_label": "node-04", "target_label_is_not_remote_attestation": True,
              "status": "BLOCKED", "physical_ownership": "UNKNOWN", "application_listener_authorized": False,
              "application_gate_unchanged": True, "installs_performed": False,
              "scope": "disposable namespace prerequisites only; no application or listener exercised",
              "bounds": {"trial_seconds": TRIAL_SECONDS, "bytes_per_output_stream": OUTPUT_LIMIT,
                         "trials": 2, "kill_reap_seconds": 1}, "trials": [], "sysctls": {},
              "proposal": {"status": "PROPOSAL_ONLY", "install_performed": False,
                  "rootless_bwrap": "If namespace creation is observed, use a separately approved, version/digest-pinned distribution package extraction or source build in a private staging directory. No sudo, setuid, file capabilities, system package install or policy changes; supply its verified absolute path through infrastructure_probe.py --bwrap.",
                  "alternative": "unshare is diagnostic only. Replacing the existing bwrap gate would require separate review and equivalent mount, PID, network, capability, lifecycle and loopback reachability checks. This helper never substitutes it.",
                  "blocked_policy": "If namespace attempts fail, executable installation alone is not evidence of usable isolation. Keep the application gate closed and request an authorized runtime with the prerequisites."}}
    if platform.system() != "Linux":
        report["reason"] = "LINUX_PEER_REQUIRED"
        return report
    try:
        parent = observation(uuid.uuid4().hex)
        report["parent"] = parent
        if parent["euid"] == 0 or parent["uid"] == 0 or parent["status"]["CapEff"] != 0 or parent["status"]["CapPrm"] != 0:
            report["reason"] = "NONPRIVILEGED_CALLER_REQUIRED"
            return report
        for path in SYSCTLS:
            try:
                value = bounded_read(path, 64).strip()
                report["sysctls"][path] = int(value) if re.fullmatch(rb"[0-9]{1,20}", value) else None
            except (OSError, ValueError):
                report["sysctls"][path] = None
        report["sysctl_scope"] = "hints only; missing values and enable bits do not establish usable namespaces"
        with tempfile.TemporaryDirectory(prefix="omega-isolation-capability-") as temporary:
            packet = Path(temporary) / "packet"
            packet.mkdir(mode=0o700)
            for kind in ("bwrap", "unshare"):
                tool = tool_info(kind, bwrap if kind == "bwrap" else None)
                if not tool["available"]:
                    report["trials"].append({"kind": kind, "tool": tool, "status": "BLOCKED",
                                             "reason": "SAFE_HELPER_UNAVAILABLE"})
                    continue
                nonce = uuid.uuid4().hex
                argv = namespace_argv(kind, tool["path"], str(Path(sys.executable).resolve()), nonce, packet)
                try:
                    trial = assess(kind, supervise(argv), parent, nonce)
                except OSError as error:
                    trial = {"kind": kind, "status": "BLOCKED", "reason": "EXECUTION_UNAVAILABLE",
                             "error_type": type(error).__name__}
                trial["tool"] = tool
                report["trials"].append(trial)
        report["temporary_state_removed"] = not Path(temporary).exists()
        if not report["temporary_state_removed"]:
            report["reason"] = "TEMPORARY_CLEANUP_UNCONFIRMED"
            return report
        if any(row.get("bwrap_prerequisites_observed") for row in report["trials"]):
            report["status"] = "BWRAP_PREREQUISITES_OBSERVED"
        elif any(row.get("namespace_prerequisites_observed") for row in report["trials"]):
            report["status"] = "NAMESPACE_PREREQUISITES_ONLY"
    except (OSError, ValueError) as error:
        report.update(status="BLOCKED", reason="CAPABILITY_MEASUREMENT_UNAVAILABLE", error_type=type(error).__name__)
    return report


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bwrap", help="explicit verified rootless bubblewrap executable; never installed here")
    args = parser.parse_args(argv)
    report = collect(args.bwrap)
    try:
        report["source_sha256"] = hashlib.sha256(bounded_read(__file__, SOURCE_LIMIT)).hexdigest()
    except (OSError, ValueError):
        report.update(status="BLOCKED", reason="SOURCE_PROVENANCE_UNAVAILABLE")
    print(json.dumps(report, sort_keys=True))
    return 0 if report["status"] == "BWRAP_PREREQUISITES_OBSERVED" else 3


if __name__ == "__main__":
    raise SystemExit(main())
