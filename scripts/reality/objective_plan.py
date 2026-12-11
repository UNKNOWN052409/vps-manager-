#!/usr/bin/env python3
"""Register one bounded validation cohort against an immutable source snapshot.

Run on the authorized Linux cluster. The generated scheduler task lines run each
job exactly once through the cooperative worker driver. They do not assert that
the workers have independent physical hosts or security namespaces.
"""
from __future__ import annotations

import argparse
import importlib.util
import json
from pathlib import Path
import shlex
import sys


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", required=True, type=Path)
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--worker-source", required=True, type=Path)
    parser.add_argument("--worker-output", required=True, type=Path)
    parser.add_argument("--toolchain", type=Path, default=Path("/tmp/fabric-audit-tools/go"))
    args = parser.parse_args()
    source, output = args.source.resolve(), args.output.resolve()
    if output.exists() or output.is_relative_to(source):
        raise ValueError("registration requires a fresh output outside the source tree")
    spec = importlib.util.spec_from_file_location("objective_registration", source / "scripts/reality/objective_run.py")
    runner = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(runner)
    snapshot = runner.manifest(source)
    jobs = []

    def add(identifier, argv, cwd=".", kind="command", timeout=900, **metadata):
        jobs.append(dict(id=identifier, argv=argv, cwd=cwd, kind=kind,
                         timeout_seconds=timeout, output_limit_bytes=64 * 1024 * 1024,
                         owner="offloaded-validation-cohort", dependencies=[], attempts=1,
                         cpu_affinity_limit=2, **metadata))

    modules = ("chaos/harness", "client", "nexus", "protocol", "scale_test", "sentry")
    go = "/toolchain/bin/go"
    for module in modules:
        name = module.replace("/", "-")
        # protocol is a library: -o DIRECTORY requires a main package. Its build
        # still compiles the package, while executable modules retain artifacts.
        build = [go, "build", "./..."] if module == "protocol" else [go, "build", "-o", "/work/bin/", "./..."]
        add(name + "-build", build, cwd=module)
        if module != "scale_test":
            add(name + "-test", [go, "test", "-json", "-count=1", "-timeout=600s", "./..."],
                cwd=module, kind="go-test")
        add(name + "-vet", [go, "vet", "./..."], cwd=module)
    add("sentry-storage-race", [go, "test", "-race", "-json", "-count=1", "-timeout=300s",
        "./internal/storage", "./cmd/agent"], cwd="sentry", kind="go-test", race=True)
    add("nexus-boundaries-race", [go, "test", "-race", "-json", "-count=1", "-timeout=300s",
        "./internal/dashboard", "./internal/mount", "./cmd/server", "./cmd/fabric"],
        cwd="nexus", kind="go-test", race=True)
    for name, module, package in (
            ("FuzzUnmarshalEnvBinary", "protocol", "."),
            ("FuzzUnmarshalStreamDataBinary", "protocol", "."),
            ("FuzzRealityVPSRejectsUnmanagedIDs", "nexus", "./internal/hypervisor")):
        add(name, [go, "test", "-json", "-run=^$", "-fuzz=^" + name + "$", "-fuzztime=5s",
            "-parallel=2", package], cwd=module, kind="go-test")
    add("python-project-checks", ["python3", "-m", "unittest", "discover", "-v", "-s", "scripts/tests"])
    add("python-reality-contracts", ["python3", "-m", "unittest", "discover", "-v", "-s", "scripts/reality"],
        timeout=1200)
    add("instruction-policy", ["python3", "scripts/check.py", "policy"])
    for name, path in (
            ("node-npm33", "scripts/reality/npm33.test.cjs"),
            ("node-npm42", "scripts/reality/npm42.test.cjs"),
            ("node-traceui", "nexus/internal/traceui/api_client_test.cjs")):
        add(name, ["node", "--test", path], timeout=300)
    plan = dict(schema="omega.objective.validation-plan.v1", source_sha256=snapshot["sha256"],
                source_manifest_sha256=snapshot["sha256"], created_utc=runner.now(),
                scope="reviewed_source_cooperative_workers_not_production_certification",
                external_network_downloads=False, retries=0, jobs=jobs,
                unavailable_test_scopes=[{"module": "scale_test", "status": "NO_TEST_FILES",
                    "reason": "standalone load-generator program; build and vet are separate checks; no unit-test pass is claimed"}],
                compiler_provenance="SUPPLIED_CACHE_NOT_INDEPENDENTLY_ATTESTED")
    output.mkdir(parents=True)
    runner.write_json(output / "source-manifest.json", snapshot)
    runner.write_json(output / "plan.json", plan)
    commands = []
    for job in jobs:
        argv = ["python3", str(args.worker_source / "scripts/reality/objective_cluster.py"),
                "--source", str(args.worker_source), "--plan", str(args.worker_output / "plan.json"),
                "--job", job["id"], "--output", str(args.worker_output / "jobs" / job["id"]),
                "--toolchain", str(args.toolchain)]
        commands.append(shlex.join(argv))
    (output / "tasks.txt").write_text("\n".join(commands) + "\n")
    print(json.dumps(dict(jobs=len(jobs), source_manifest_sha256=snapshot["sha256"],
                         registration=str(output), retries=0)))
    return 0


if __name__ == "__main__":
    sys.dont_write_bytecode = True
    sys.exit(main())
