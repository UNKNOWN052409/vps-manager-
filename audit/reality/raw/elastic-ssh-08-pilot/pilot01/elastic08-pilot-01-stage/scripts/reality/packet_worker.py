"""Execute an immutable, content-addressed test packet on an offload worker.

The launcher carries this module and the compressed JSON packet in the task
itself; it does not assume the scheduler distributes a working directory.
Optional cohort_id/attempt_id bind an invocation; job_sha256 is computed from
the canonical contract excluding files and those three binding fields. Legacy
packets are explicitly unbound. Go suites require -json and default to at least
one executed test. min_tests can raise that minimum; it does not prove suite
membership. Commands run in owned Linux process groups with bounded capture.
"""
import base64
from contextlib import contextmanager
import ctypes
import hashlib
import json
import math
import os
from pathlib import Path
import platform
import re
import selectors
import signal
import subprocess
import sys
import tempfile
import time
import zlib



FORCED_GO_ENV = {"GOFLAGS": "-p=2", "GOMAXPROCS": "2"}
MAX_COMMAND_OUTPUT_BYTES = 4 * 1024 * 1024  # stdout and stderr combined, before decoding.
COMMAND_CLEANUP_SECONDS = 3
BINDING_FIELDS = ("cohort_id", "attempt_id", "job_sha256")
IDENTITY = re.compile(r"[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}\Z")


def canonical_job_sha256(packet):
    """Hash the exact job contract; source bytes and run identity bind separately."""
    job = {key: value for key, value in packet.items()
           if key not in ("files",) + BINDING_FIELDS}
    return hashlib.sha256(json.dumps(
        job, sort_keys=True, separators=(",", ":"), allow_nan=False,
    ).encode()).hexdigest()


def receipt_binding(packet):
    cohort, attempt = packet.get("cohort_id"), packet.get("attempt_id")
    supplied_identity = "cohort_id" in packet or "attempt_id" in packet
    if supplied_identity and not all(
        isinstance(value, str) and IDENTITY.fullmatch(value) for value in (cohort, attempt)
    ):
        raise ValueError("cohort_id and attempt_id must both be nonempty safe identifiers")
    digest = canonical_job_sha256(packet)
    if "job_sha256" in packet and packet["job_sha256"] != digest:
        raise ValueError("job_sha256 does not match the canonical job contract")
    return {"cohort_id": cohort, "attempt_id": attempt, "job_sha256": digest,
            "binding_status": "bound" if supplied_identity else "legacy_unbound"}


def command_test_kind(argv):
    for index, value in enumerate(argv[:-1]):
        if value == "-m" and argv[index + 1] == "unittest":
            return "python-unittest"
        if Path(value).name in ("go", "go.exe") and argv[index + 1] == "test":
            return "go-json"
    return None


@contextmanager
def owned_child_reaper():
    """Adopt orphaned descendants so cleanup can reap this command's group only."""
    if sys.platform != "linux":
        raise RuntimeError("bounded packet commands require Linux process-group ownership")
    libc = ctypes.CDLL(None, use_errno=True)
    previous = ctypes.c_int()
    if libc.prctl(37, ctypes.byref(previous), 0, 0, 0) != 0:  # PR_GET_CHILD_SUBREAPER
        raise OSError(ctypes.get_errno(), "cannot read child-subreaper state")
    if not previous.value and libc.prctl(36, 1, 0, 0, 0) != 0:  # PR_SET_CHILD_SUBREAPER
        raise OSError(ctypes.get_errno(), "cannot own orphaned command descendants")
    try:
        yield
    finally:
        if not previous.value and libc.prctl(36, 0, 0, 0, 0) != 0:
            raise OSError(ctypes.get_errno(), "cannot restore child-subreaper state")


def reap_command_group(process):
    """Kill the owned group and reap its leader and adopted descendants, finitely."""
    deadline = time.monotonic() + COMMAND_CLEANUP_SECONDS
    try:
        os.killpg(process.pid, signal.SIGKILL)
    except ProcessLookupError:
        pass
    leader_reaped = False
    try:
        process.wait(timeout=max(0.01, deadline - time.monotonic()))
        leader_reaped = True
    except subprocess.TimeoutExpired:
        pass
    adopted_reaped = 0
    group_gone = False
    while leader_reaped and time.monotonic() < deadline:
        try:
            while os.waitpid(-process.pid, os.WNOHANG)[0]:
                adopted_reaped += 1
        except ChildProcessError:
            pass
        try:
            os.killpg(process.pid, 0)
        except ProcessLookupError:
            group_gone = True
            break
        time.sleep(0.01)
    return {"scope": "linux-owned-process-group", "leader_reaped": leader_reaped,
            "group_gone": group_gone, "adopted_reaped": adopted_reaped}


def run_bounded_command(argv, *, cwd, env, timeout_seconds=120):
    """Retain a finite raw-byte prefix; overflow, timeout, or failed cleanup rejects.

    This owns descendants remaining in the new process group. It is not a PID
    namespace and does not claim ownership of deliberate setsid/group escapes.
    """
    buffers = {"stdout": bytearray(), "stderr": bytearray()}
    observed = {"stdout": 0, "stderr": 0}
    captured = 0
    timed_out = output_limit_exceeded = False
    deadline = time.monotonic() + timeout_seconds
    with owned_child_reaper(), selectors.DefaultSelector() as selector:
        process = subprocess.Popen(
            argv, cwd=cwd, env=env, stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE,
            start_new_session=True, bufsize=0,
        )
        try:
            for name in buffers:
                selector.register(getattr(process, name), selectors.EVENT_READ, name)
            while selector.get_map() or process.poll() is None:
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    timed_out = True
                    break
                for key, _ in selector.select(min(0.05, remaining)):
                    block = os.read(key.fileobj.fileno(), 65536)
                    if not block:
                        selector.unregister(key.fileobj)
                        continue
                    observed[key.data] += len(block)
                    keep = min(len(block), MAX_COMMAND_OUTPUT_BYTES - captured)
                    buffers[key.data].extend(block[:keep])
                    captured += keep
                    if keep != len(block):
                        output_limit_exceeded = True
                        break
                if output_limit_exceeded:
                    break
        finally:
            try:
                cleanup = reap_command_group(process)
            finally:
                process.stdout.close()
                process.stderr.close()
    complete = not timed_out and not output_limit_exceeded
    cleanup_ok = cleanup["leader_reaped"] and cleanup["group_gone"]
    return {
        "exit_code": process.returncode if complete and cleanup_ok else None,
        "process_returncode": process.returncode,
        "stdout": bytes(buffers["stdout"]).decode(errors="replace"),
        "stderr": bytes(buffers["stderr"]).decode(errors="replace"),
        "timed_out": timed_out, "output_limit_exceeded": output_limit_exceeded,
        "output_limit_bytes": MAX_COMMAND_OUTPUT_BYTES,
        "captured_output_bytes": captured, "observed_output_bytes": observed,
        "output_complete": complete, "process_cleanup": cleanup,
    }


def validate_commands(commands):
    if not isinstance(commands, list) or not commands:
        raise ValueError("commands must be a nonempty list")
    for spec in commands:
        if type(spec.get("expected_exit", 0)) is not int:
            raise ValueError("expected_exit must be an integer")
        timeout = spec.get("timeout_seconds", 120)
        if (type(timeout) not in (int, float) or not math.isfinite(timeout) or timeout <= 0):
            raise ValueError("timeout_seconds must be a finite positive number")
        kind = command_test_kind(spec["argv"])
        if kind == "go-json" and "-json" not in spec["argv"]:
            raise ValueError("Go test suites require -json execution evidence; use go build for compile-only")
        if "min_tests" in spec:
            minimum = spec["min_tests"]
            kind = command_test_kind(spec["argv"])
            if type(minimum) is not int or minimum < 1:
                raise ValueError("min_tests must be a positive integer")
            if kind is None or (kind == "go-json" and "-json" not in spec["argv"]):
                raise ValueError("min_tests requires python -m unittest or go test -json")


def test_counts(spec, event):
    """Count execution evidence, never occurrences of PASS in arbitrary output.

    Python's terminal unittest summary includes skips. Go counts distinct named
    tests/subtests with paired run/terminal JSON events; output events cannot
    manufacture test completions. These counts do not replace suite membership.
    """
    kind = command_test_kind(spec["argv"])
    streams = [event.get("stdout") or "", event.get("stderr") or ""]
    if kind == "python-unittest":
        summaries = []
        for stream in streams:
            summaries.extend(re.finditer(
                r"(?m)^Ran ([0-9]+) tests? in [^\r\n]+\r?\n(?:[ \t]*\r?\n)*"
                r"(OK(?: \([^\r\n]*\))?|FAILED(?: \([^\r\n]*\))?)[ \t]*\s*\Z",
                stream,
            ))
        if len(summaries) != 1:
            return {"format": kind, "valid": False, "error": "missing/ambiguous unittest summary"}
        count = int(summaries[0].group(1))
        skipped = re.search(r"\bskipped=([0-9]+)", summaries[0].group(2))
        skipped = int(skipped.group(1)) if skipped else 0
        return {"format": kind, "valid": skipped <= count, "tests_run": count,
                "skipped": skipped, "tests_executed": count - skipped}
    if kind == "go-json" and "-json" in spec["argv"]:
        active, executed, skipped, completed_packages = set(), set(), set(), set()
        try:
            for line in streams[0].splitlines():
                if not line.strip():
                    continue
                row = json.loads(line)
                if not isinstance(row, dict) or not isinstance(row.get("Action"), str):
                    raise ValueError("invalid Go JSON event")
                action, package, name = row["Action"], row.get("Package"), row.get("Test")
                if name is None:
                    if action in ("pass", "fail", "skip") and isinstance(package, str):
                        completed_packages.add(package)
                    continue
                if not isinstance(package, str) or not package or not isinstance(name, str) or not name:
                    raise ValueError("invalid Go test identity")
                key = (package, name)
                if action == "run":
                    if key in active:
                        raise ValueError("duplicate active Go test")
                    active.add(key)
                elif action in ("pass", "fail", "skip"):
                    if key not in active:
                        raise ValueError("Go completion without run")
                    active.remove(key)
                    (skipped if action == "skip" else executed).add(key)
            if active or not {package for package, _ in executed | skipped} <= completed_packages:
                raise ValueError("incomplete Go test events")
        except (ValueError, TypeError) as error:
            return {"format": kind, "valid": False, "error": str(error)}
        skipped -= executed
        return {"format": kind, "valid": True, "tests_run": len(executed | skipped),
                "skipped": len(skipped), "tests_executed": len(executed),
                "packages_completed": sorted(completed_packages)}
    return None


def run_packet(packet, emit=True):
    result = {
        "schema": 1, "id": packet["id"], "node": platform.node(),
        "started_unix": time.time(), "scope": packet["scope"],
        "source": [], "commands": [], "environment": dict(FORCED_GO_ENV),
    }
    with tempfile.TemporaryDirectory(prefix="reality-packet-") as temporary:
        root = Path(temporary)
        for relative, encoded in packet["files"].items():
            target = (root / relative).resolve()
            if not target.is_relative_to(root) or target == root:
                raise ValueError("packet path escapes its workspace")
            data = base64.b64decode(encoded, validate=True)
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_bytes(data)
            result["source"].append({
                "path": relative, "bytes": len(data),
                "sha256": hashlib.sha256(data).hexdigest(),
            })
        previous = os.getcwd()
        try:
            os.chdir(root)
            result.update(receipt_binding(packet))
            validate_commands(packet["commands"])
            if packet.get("go"):
                sys.path.insert(0, str(root / "scripts/audit"))
                from cluster_bootstrap import ensure_go
                go = ensure_go()
                version = run_bounded_command(
                    [go, "version"], cwd=root, env=dict(os.environ, **FORCED_GO_ENV),
                    timeout_seconds=30,
                )
                if version["exit_code"] != 0:
                    raise RuntimeError("Go version probe failed its output/deadline/cleanup bound")
                result["go"] = version["stdout"].strip()
            if packet.get("node"):
                sys.path.insert(0, str(root / "scripts/reality"))
                from node_bootstrap import ensure_node
                result["node_runtime"] = ensure_node()
            for command in packet["commands"]:
                started = time.monotonic()
                argv = command["argv"]
                cwd = (root / command.get("cwd", ".")).resolve()
                if not cwd.is_relative_to(root):
                    raise ValueError("command cwd escapes packet")
                event = run_bounded_command(
                    argv, cwd=cwd, timeout_seconds=command.get("timeout_seconds", 120),
                    env=dict(os.environ, **FORCED_GO_ENV),
                )
                event.update(argv=argv, cwd=command.get("cwd", "."))
                event["seconds"] = time.monotonic() - started
                result["commands"].append(event)
            for event, spec in zip(result["commands"], packet["commands"]):
                output = (event.get("stdout") or "") + (event.get("stderr") or "")
                counts = test_counts(spec, event)
                coverage_ok = True
                if counts is not None:
                    event["test_counts"] = counts
                    minimum = spec.get("min_tests", 1)
                    if (counts["format"] == "go-json" and "min_tests" not in spec
                            and spec.get("expected_exit", 0) != 0 and spec.get("required_output")):
                        minimum = 0  # Diagnostic-matched compilation control, not an executed suite.
                    coverage_ok = bool(counts.get("valid") and
                                       counts.get("tests_executed", 0) >= minimum)
                if "min_tests" in spec:
                    coverage_ok = bool(counts and counts.get("valid") and
                                       counts.get("tests_executed", 0) >= spec["min_tests"])
                event["matches_expectation"] = (
                    type(event.get("exit_code")) is int
                    and not event.get("timed_out", False)
                    and not event.get("output_limit_exceeded", False)
                    and event["exit_code"] == spec.get("expected_exit", 0)
                    and coverage_ok
                    and all(re.search(pattern, output) for pattern in spec.get("required_output", []))
                    and not any(re.search(pattern, output) for pattern in spec.get("forbidden_output", []))
                )
            result["all_expected"] = bool(result["commands"]) and all(
                event["matches_expectation"] for event in result["commands"]
            )
            result["final_source"] = []
            for relative in packet["files"]:
                data = (root / relative).read_bytes()
                result["final_source"].append({
                    "path": relative, "bytes": len(data),
                    "sha256": hashlib.sha256(data).hexdigest(),
                })
            result["returned_files"] = {}
            for relative in packet.get("return_files", []):
                target = (root / relative).resolve()
                if not target.is_relative_to(root) or target == root:
                    raise ValueError("returned file escapes packet workspace")
                data = target.read_bytes()
                if len(data) > 1024 * 1024:
                    raise ValueError("returned file exceeds one MiB")
                result["returned_files"][relative] = base64.b64encode(data).decode()
        except Exception as error:
            result["setup_error"] = type(error).__name__ + ": " + str(error)
            result["all_expected"] = False
        finally:
            os.chdir(previous)
    result["finished_unix"] = time.time()
    if emit:
        print("REALITY_PACKET_Z " + base64.b64encode(zlib.compress(
            json.dumps(result, separators=(",", ":")).encode())).decode(), flush=True)
    return result
