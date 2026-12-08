"""Run source-bound DDoS07 causal tests in an isolated, Go-only source copy.
Never edits the caller's workspace, source05/06 artifacts, or frozen reconcilers.
"""
import base64
import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import platform
import socket
import signal
import subprocess
import sys
import time
import zlib

ROOT = Path(__file__).resolve().parent
PACKET_SHA256 = "979a8002fb0eaaeae29dc409bdd0caced24b41c615c3b522cd5484a57fa9a198"
MAX_LOG_BYTES = 32 * 1024 * 1024
GO = "/home/ms-terminal/.cache/codex-go-1.26.3/go/bin/go"
GOFMT = "/home/ms-terminal/.cache/codex-go-1.26.3/go/bin/gofmt"
EXPECTED_GO_SHA256 = "d68b7abbc40d0844f673f6cf06ae3cded225c50437c6454fa37ef178d079fe65"
EXPECTED_GOFMT_SHA256 = "f5b77505ba58bdbf60725592b1499c55f50c89b28757a02227165532a73f8545"
OUT = ROOT / "output"
SOURCE = ROOT / "source"
OUT.mkdir(exist_ok=False)
SOURCE.mkdir(exist_ok=False)
sha = lambda data: hashlib.sha256(data).hexdigest()
started = time.time()

def safe_path(relative):
    pure = PurePosixPath(relative)
    if pure.is_absolute() or ".." in pure.parts or "\\" in relative or ":" in relative:
        raise ValueError("unsafe source path")
    return SOURCE.joinpath(*pure.parts)

def save(relative, value):
    data = (json.dumps(value, indent=2, allow_nan=False) + "\n").encode()
    with (OUT / relative).open("xb") as stream:
        stream.write(data)
    return {"file": relative, "bytes": len(data), "sha256": sha(data)}

def source_map():
    return {path.relative_to(SOURCE).as_posix(): sha(path.read_bytes())
            for path in sorted(SOURCE.rglob("*")) if path.is_file()}

def execute(label, argv, timeout):
    stdout_path = OUT / (label + ".stdout.jsonl")
    stderr_path = OUT / (label + ".stderr.txt")
    environment = dict(os.environ)
    environment.update({"GOMAXPROCS": "2", "GOWORK": "off", "GOENV": "off", "GOTOOLCHAIN": "local"})
    command_started = time.time()
    failure = None
    code = None
    with stdout_path.open("xb") as stdout, stderr_path.open("xb") as stderr:
        try:
            process = subprocess.Popen(argv, cwd=SOURCE / "nexus", env=environment,
                                       stdin=subprocess.DEVNULL, stdout=stdout, stderr=stderr,
                                       start_new_session=True)
            try:
                code = process.wait(timeout=timeout)
            except subprocess.TimeoutExpired:
                failure = "TIMEOUT"
                os.killpg(process.pid, signal.SIGTERM)
                try:
                    code = process.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    os.killpg(process.pid, signal.SIGKILL)
                    code = process.wait(timeout=5)
        except OSError as error:
            failure = type(error).__name__ + ": " + str(error)
    logs = {}
    for name, path in (("stdout", stdout_path), ("stderr", stderr_path)):
        size = path.stat().st_size
        if size > MAX_LOG_BYTES:
            raise ValueError("oversized command output: " + path.name)
        data = path.read_bytes()
        logs[name] = {"file": path.name, "bytes": size, "sha256": sha(data)}
    result = {"label": label, "argv": argv, "cwd": str(SOURCE / "nexus"),
              "environment_overrides": {"GOMAXPROCS": "2", "GOWORK": "off", "GOENV": "off", "GOTOOLCHAIN": "local"},
              "timeout_seconds": timeout, "started_unix": command_started,
              "finished_unix": time.time(), "exit_code": code, "problem": failure, "logs": logs}
    save(label + ".command.json", result)
    print(json.dumps({"event": "command_finished", "label": label, "exit_code": code,
                      "problem": failure, "elapsed_seconds": result["finished_unix"] - command_started}), flush=True)
    return result

def parse_go(label):
    stdout = (OUT / (label + ".stdout.jsonl")).read_bytes()
    stderr = (OUT / (label + ".stderr.txt")).read_bytes()
    rows = []
    parse_errors = []
    for number, line in enumerate(stdout.decode("utf-8", "replace").splitlines(), 1):
        if line.strip():
            try:
                rows.append(json.loads(line))
            except ValueError:
                parse_errors.append(number)
    named = lambda action: sorted({row["Test"] for row in rows
                                    if row.get("Action") == action and row.get("Test")})
    assertions = [{"jsonl_line": number, "test": row.get("Test"), "output": row["Output"]}
                  for number, row in enumerate(rows, 1)
                  if row.get("Action") == "output" and row.get("Test") and
                  "ddos_ownership_property_test.go:" in row.get("Output", "")]
    return {"run_tests": named("run"), "passed_tests": named("pass"), "failed_tests": named("fail"),
            "package_passes": sorted({row["Package"] for row in rows if row.get("Action") == "pass"
                                      and not row.get("Test") and row.get("Package")}),
            "package_failures": sorted({row["Package"] for row in rows if row.get("Action") == "fail"
                                        and not row.get("Test") and row.get("Package")}),
            "assertion_outputs": assertions, "json_parse_error_lines": parse_errors,
            "data_race_marker_observed": b"DATA RACE" in stdout + stderr,
            "build_failure_marker_observed": b"[build failed]" in stdout + stderr or
                                             any(row.get("Action") == "build-fail" for row in rows)}

packet_bytes = (ROOT / "source-packet.json.z").read_bytes()
if sha(packet_bytes) != PACKET_SHA256:
    raise ValueError("packet hash mismatch")
packet = json.loads(zlib.decompress(packet_bytes))
if len(packet["source_files"]) > 700:
    raise ValueError("oversized source inventory")
original = {}
for row in packet["source_files"]:
    relative = row["path"]
    if relative in original:
        raise ValueError("duplicate source path")
    data = base64.b64decode(row["data"], validate=True)
    if len(data) != row["bytes"] or sha(data) != row["sha256"]:
        raise ValueError("source pin mismatch: " + relative)
    path = safe_path(relative)
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("xb") as stream:
        stream.write(data)
    original[relative] = data
expected = {name: sha(data) for name, data in original.items()}
for relative, digest in packet["frozen_handoff"].items():
    if expected.get(relative) != digest:
        raise ValueError("frozen handoff mismatch")
preimages = {}
for relative, row in packet["preimages"].items():
    data = base64.b64decode(row["data"], validate=True)
    if relative not in original or sha(data) != row["sha256"]:
        raise ValueError("invalid preimage pin")
    preimages[relative] = data
identity = {"hostname": socket.gethostname(), "python": platform.python_version(),
            "physical_ownership": "UNKNOWN"}
for filename in ("/etc/machine-id", "/proc/sys/kernel/random/boot_id", "/proc/self/cgroup"):
    try:
        data = Path(filename).read_bytes()
        identity[filename + "_sha256"] = sha(data)
    except OSError as error:
        identity[filename + "_unavailable"] = type(error).__name__
for namespace in ("pid", "mnt", "user", "net", "uts"):
    try:
        identity["namespace_" + namespace] = os.readlink("/proc/self/ns/" + namespace)
    except OSError as error:
        identity["namespace_" + namespace + "_unavailable"] = type(error).__name__
save("identity.json", identity)
save("initial-source-sha256.json", expected)
toolchain = {"go_path": GO, "go_sha256": sha(Path(GO).read_bytes()),
             "gofmt_path": GOFMT, "gofmt_sha256": sha(Path(GOFMT).read_bytes())}
if toolchain["go_sha256"] != EXPECTED_GO_SHA256 or toolchain["gofmt_sha256"] != EXPECTED_GOFMT_SHA256:
    raise ValueError("toolchain digest differs from retained infrastructure04b receipt")
save("toolchain-pins.json", toolchain)
execute("toolchain-version", [GO, "version"], 10)
red_roots = ["TestDDoSSequentialRequestsBeyondConnectionCap",
             "TestDDoSConcurrentRequestsHoldLimitAndDeniedRequestsOwnNothing",
             "TestDDoSDownstreamReturnsAndPanicsReleaseSlot",
             "TestDDoSRequestCancellationKeepsSlotUntilHandlerReturns",
             "TestDDoSHijackedConnectionOwnsSlotUntilClose",
             "TestDDoSHijackedCloseErrorReturnsSlot"]
red_test_path = "nexus/cmd/server/middleware/ddos_ownership_property_test.go"
new_api_test = "nexus/internal/ddos/request_ownership_property_test.go"
red_expected = dict(expected)
for relative, data in preimages.items():
    red_expected[relative] = sha(data)
red_expected.pop(new_api_test)
red = None
red_evidence = None
red_source_bound = False
try:
    for relative, data in preimages.items():
        safe_path(relative).write_bytes(data)
    safe_path(new_api_test).unlink()
    red_source = source_map()
    red_source_bound = red_source == red_expected
    save("red-source-sha256.json", red_source)
    if not red_source_bound:
        raise ValueError("red source substitution differed from exact contract")
    argv = [GO, "test", "-json", "-race", "-mod=readonly", "-count=1", "-p=2", "-timeout=90s",
            "-run=^(" + "|".join(red_roots) + ")$", "./cmd/server/middleware"]
    red = execute("red-source05-preimage", argv, 300)
    red_evidence = parse_go("red-source05-preimage")
finally:
    for relative, data in preimages.items():
        safe_path(relative).write_bytes(original[relative])
    safe_path(new_api_test).write_bytes(original[new_api_test])
restored = source_map()
save("restored-source-sha256.json", restored)
if restored != expected:
    raise ValueError("source restoration mismatch; refusing green run")
format_result = execute("gofmt-readonly", [GOFMT, "-l"] +
                        [str(safe_path(relative)) for relative in packet["frozen_handoff"]], 30)
green = execute("green-ddos07", [GO, "test", "-json", "-race", "-mod=readonly", "-count=1", "-p=2",
                                   "-timeout=120s", "./internal/ddos", "./cmd/server/middleware"], 300)
green_evidence = parse_go("green-ddos07")
final = source_map()
save("final-source-sha256.json", final)
new_test_names = red_roots + ["TestConnectionLeaseFailedAcquireCannotReleaseOwner",
    "TestConnectionLeaseOwnershipModel", "TestConnectionLeaseConcurrentLimitAndRelease",
    "TestBeginRequestDenialRetainsOnlyExistingOwner", "TestEvaluateRequestDoesNotRetainSlots",
    "TestDDoSHijackFailuresAndPanicReleaseSlot", "TestDDoSResponseWriterPreservesFlush",
    "TestDDoSResponseWriterPreservesUnsupportedFlush", "TestDDoS_RateLimits", "TestFullChain_DDoSBlocksBeforeAuth"]
red_evidence = red_evidence or {}
red_failed_roots = {name.split("/")[0] for name in red_evidence.get("failed_tests", [])}
red_assertion_roots = {row["test"].split("/")[0] for row in red_evidence.get("assertion_outputs", [])}
checks = {
    "packet_hash_bound": sha(packet_bytes) == PACKET_SHA256,
    "exact_red_source_substitution": red_source_bound,
    "same_new_middleware_test_bytes_red_and_green": red_expected[red_test_path] == expected[red_test_path],
    "red_go_exit_one": red is not None and red["exit_code"] == 1 and red["problem"] is None,
    "all_six_red_roots_failed": set(red_roots) <= red_failed_roots,
    "all_six_red_roots_have_named_assertion_output": set(red_roots) <= red_assertion_roots,
    "red_not_build_failure": not red_evidence.get("build_failure_marker_observed", True),
    "red_no_observed_data_race_marker": not red_evidence.get("data_race_marker_observed", True),
    "red_json_parsed": red_evidence.get("json_parse_error_lines") == [],
    "all_472_source_files_restored_before_green": len(expected) == 472 and restored == expected,
    "green_go_exit_zero": green["exit_code"] == 0 and green["problem"] is None,
    "all_16_required_roots_ran_and_passed": set(new_test_names) <= set(green_evidence["run_tests"]) and
                                             set(new_test_names) <= set(green_evidence["passed_tests"]),
    "both_owned_packages_passed": set(green_evidence["package_passes"]) ==
       {"github.com/omega-vps/nexus/internal/ddos", "github.com/omega-vps/nexus/cmd/server/middleware"},
    "green_no_failed_tests_or_packages": not green_evidence["failed_tests"] and not green_evidence["package_failures"],
    "green_no_observed_data_race_marker": not green_evidence["data_race_marker_observed"],
    "green_not_build_failure": not green_evidence["build_failure_marker_observed"],
    "green_json_parsed": green_evidence["json_parse_error_lines"] == [],
    "frozen_source_unchanged_after_commands": final == expected,
}
report = {"schema": 1, "kind": "ddos07-causal-test-evidence", "checks": checks,
          "all_checks": all(checks.values()), "started_unix": started, "finished_unix": time.time(),
          "packet_sha256": PACKET_SHA256, "driver_sha256": sha(Path(__file__).read_bytes()),
          "frozen_handoff": packet["frozen_handoff"], "source_file_count": len(expected), "toolchain": toolchain,
          "preimage_sha256": {name: sha(data) for name, data in preimages.items()},
          "red_expected_roots": red_roots, "green_required_roots": new_test_names,
          "red": red, "red_evidence": red_evidence, "gofmt_readonly": format_result,
          "green": green, "green_evidence": green_evidence, "identity": identity,
          "red_test_context": "Exact four source05 preimages; omit only the new ddos API test file so the old API compiles. The new middleware lifetime test file is byte-identical in both arms.",
          "limitations": ["Package/property tests and net.Pipe hijack fixtures; no real Nexus/Sentry probe.",
                          "Original source05/06 archives and frozen reconciler/control contracts are not executed or modified.",
                          "Host identity fingerprints do not prove physical ownership.",
                          "No workspace or staged source bytes are formatted; gofmt -l is read-only.",
                          "No DATA RACE marker observed is a statement about captured runs only."]}
save("causal-evidence.json", report)
artifacts = [{"file": path.name, "bytes": path.stat().st_size, "sha256": sha(path.read_bytes())}
             for path in sorted(OUT.iterdir()) if path.is_file()]
save("artifact-manifest.json", {"schema": 1, "packet_sha256": PACKET_SHA256,
                                 "driver_sha256": sha(Path(__file__).read_bytes()), "files": artifacts})
print(json.dumps({"event": "causal_summary", "all_checks": all(checks.values()),
                  "failed_checks": [name for name, passed in checks.items() if not passed],
                  "red_failed_tests": len(red_evidence.get("failed_tests", [])),
                  "green_passed_tests": len(green_evidence["passed_tests"])}), flush=True)
sys.exit(0 if all(checks.values()) else 2)
