#!/usr/bin/env python3
"""Run one source-pinned validation job on an authorized Linux cluster worker.

This cooperative runner is NOT a sandbox. It is for the reviewed repository's
build/test/vet jobs on the existing worker account. The separate
objective_validate.py runner supplies the rootless namespace security checks.
No installation, network download, shell interpolation, or retry is performed.
"""
from __future__ import annotations

import argparse
import ctypes
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import resource
import shutil
import subprocess
import sys
import tempfile


def load(path):
    spec = importlib.util.spec_from_file_location("objective_cluster_receipts", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", required=True, type=Path)
    parser.add_argument("--plan", required=True, type=Path)
    parser.add_argument("--job", required=True)
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--toolchain", required=True, type=Path)
    parser.add_argument("--gomod", type=Path,
                        help="offline cache; otherwise select an existing provisioned worker cache")
    parser.add_argument("--node-bin", type=Path, default=Path("/tmp/omega-objective-tools/nodebin"))
    args = parser.parse_args()
    source, output = args.source.resolve(), args.output.resolve()
    if output.exists() or output.is_relative_to(source):
        raise ValueError("fresh output directory outside source required")
    plan = json.loads(args.plan.read_text())
    expected = plan.get("source_manifest_sha256")
    if not isinstance(expected, str) or len(expected) != 64:
        raise ValueError("registered source manifest hash required")
    selected = [job for job in plan["jobs"] if job["id"] == args.job]
    if len(selected) != 1:
        raise ValueError("select exactly one registered job")
    runner = load(source / "scripts/reality/objective_run.py")
    if runner.manifest(source)["sha256"] != expected:
        raise ValueError("source differs from the registered snapshot")
    toolchain = args.toolchain.resolve()
    caches = ([args.gomod] if args.gomod else [Path("/tmp/omega-objective-gomod-v2"),
              Path("/tmp/session25-modules-20261208"),
              Path("/tmp/omega-objective-gomod"), Path.home() / "go/pkg/mod"])
    gomod = next((candidate.resolve() for candidate in caches if candidate.is_dir()), None)
    if not (toolchain / "bin/go").is_file() or gomod is None:
        raise FileNotFoundError("supplied offline compiler/module cache unavailable")
    output.mkdir(parents=True, mode=0o700)
    for name in ("home", "tmp", "cache", "go", "bin", "result"):
        (output / name).mkdir(mode=0o700)
    job = dict(selected[0])
    prefixes = {"/source": str(source), "/toolchain": str(toolchain), "/work": str(output)}
    def translate(value):
        for prefix, target in prefixes.items():
            if value == prefix or value.startswith(prefix + "/"):
                return target + value[len(prefix):]
        return value
    job["argv"] = [translate(value) for value in job["argv"]]
    derived = {"schema": 1, "source_sha256": expected,
               "source_manifest_sha256": expected, "jobs": [job]}
    runner.write_json(output / "selected-plan.json", derived)
    allowed = sorted(os.sched_getaffinity(0))[:2]
    if not allowed:
        raise ValueError("no allowed CPUs")
    os.sched_setaffinity(0, allowed)
    if os.geteuid() == 0:
        import pwd
        account = pwd.getpwnam("nobody")
        for directory, _, files in os.walk(output):
            os.chown(directory, account.pw_uid, account.pw_gid)
            for name in files:
                os.chown(Path(directory) / name, account.pw_uid, account.pw_gid)
        os.setgroups([])
        os.setresgid(account.pw_gid, account.pw_gid, account.pw_gid)
        os.setresuid(account.pw_uid, account.pw_uid, account.pw_uid)
    libc = ctypes.CDLL(None, use_errno=True)
    if libc.prctl(38, 1, 0, 0, 0) != 0:
        raise OSError(ctypes.get_errno(), "cannot set no-new-privileges")
    resource.setrlimit(resource.RLIMIT_CORE, (0, 0))
    soft, hard = resource.getrlimit(resource.RLIMIT_NOFILE)
    resource.setrlimit(resource.RLIMIT_NOFILE, (min(4096, soft), hard))
    # A long receipt path can exceed sockaddr_un.sun_path when a Go test appends
    # its test name and a socket filename. Keep disposable scratch independent
    # of the evidence path; record and remove it after the supervised job exits.
    scratch = Path(tempfile.mkdtemp(prefix="om-", dir="/tmp"))
    environment = {"PATH": str(args.node_bin) + ":" + str(toolchain / "bin") + ":/usr/local/bin:/usr/bin:/bin",
        "HOME": str(output / "home"), "TMPDIR": str(scratch),
        "LANG": "C", "LC_ALL": "C", "PYTHONDONTWRITEBYTECODE": "1",
        "GOTOOLCHAIN": "local", "GOENV": "off", "GOTELEMETRY": "off",
        "GOPROXY": "off", "GOSUMDB": "off", "GOWORK": str(source / "go.work"),
        "GOMODCACHE": str(gomod), "GOCACHE": str(output / "cache"),
        "GOPATH": str(output / "go"), "GOROOT": str(toolchain),
        "GOFLAGS": "-mod=readonly -p=2 -buildvcs=false", "GOMAXPROCS": "2", "GOMEMLIMIT": "768MiB",
        "CGO_ENABLED": "1" if job.get("race") else "0",
        "GOOS": "linux", "GOARCH": "amd64"}
    status = Path("/proc/self/status").read_text()
    proof = {"schema": 1, "id": args.job, "attempts": 1,
        "isolation": "COOPERATIVE_ACCOUNT_ONLY_NOT_A_SECURITY_SANDBOX",
        "network_isolated": False, "mounts_readonly_enforced": False,
        "toolchain_trust": "SUPPLIED_CACHE_NOT_INDEPENDENTLY_ATTESTED",
        "gomod_sum_verification": "separate go-mod-verify receipt; downloads disabled here",
        "uid": os.getuid(), "gid": os.getgid(), "groups": os.getgroups(),
        "affinity": allowed, "proc_status": status, "environment": environment,
        "original_argv": selected[0]["argv"], "translated_argv": job["argv"],
        "input_plan_sha256": hashlib.sha256(args.plan.read_bytes()).hexdigest(),
        "source_manifest_sha256": expected, "resources": runner.resources()}
    fields = dict(line.split(":", 1) for line in status.splitlines() if ":" in line)
    if (os.getuid() == 0 or int(fields.get("NoNewPrivs", "0")) != 1 or
            any(int(fields.get(name, "0"), 16) for name in ("CapEff", "CapPrm", "CapInh", "CapAmb"))):
        raise ValueError("non-root no-new-privileges worker required")
    runner.write_json(output / "worker-before.json", proof)
    invocation = [sys.executable, str(source / "scripts/reality/objective_run.py"), "job",
                  "--root", str(source), "--plan", str(output / "selected-plan.json"),
                  "--job", args.job, "--output", str(output / "result")]
    try:
        code = subprocess.call(invocation, env=environment, stdin=subprocess.DEVNULL)
    finally:
        shutil.rmtree(scratch)
    receipt_path = output / "result" / (args.job + ".json")
    receipt = json.loads(receipt_path.read_text()) if receipt_path.exists() else {}
    passed = code == 0 and receipt.get("status") == "PASS"
    if job.get("kind") == "go-test":
        counts = (receipt.get("go_events") or {}).get("counts", {})
        passed = passed and counts.get("pass", 0) > 0 and counts.get("package_pass", 0) > 0
    products = []
    for relative in job.get("required_outputs", []):
        product = (output / relative).resolve()
        if not product.is_relative_to(output) or not product.is_file():
            passed = False
            continue
        products.append({"path": str(product), "bytes": product.stat().st_size,
                         "sha256": hashlib.sha256(product.read_bytes()).hexdigest()})
    final = {"schema": 1, "id": args.job, "status": "PASS" if passed else "FAIL",
        "runner_exit_code": code, "products": products, "attempts": 1,
        "scratch_path": str(scratch), "scratch_removed": not scratch.exists(),
        "source_manifest_sha256": expected,
        "isolation": proof["isolation"], "runner_receipt": str(receipt_path),
        "runner_receipt_sha256": hashlib.sha256(receipt_path.read_bytes()).hexdigest()
            if receipt_path.exists() else None}
    runner.write_json(output / "receipt.json", final)
    print(json.dumps(final))
    return 0 if passed else 1


if __name__ == "__main__":
    sys.dont_write_bytecode = True
    sys.exit(main())
