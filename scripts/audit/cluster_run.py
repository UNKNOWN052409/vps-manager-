"""Cluster-only verification; emit a bounded, machine-readable result to stdout."""
import argparse
import importlib.util
import json
import os
from pathlib import Path
import platform
import shutil
import subprocess
import tempfile
import time

from cluster_bootstrap import ensure_go

ROOT = Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location("workspace_check", ROOT / "scripts/check.py")
check = importlib.util.module_from_spec(spec)
spec.loader.exec_module(check)


def command(argv, cwd=ROOT, env=None, timeout=900):
    start = time.monotonic()
    try:
        result = subprocess.run(argv, cwd=cwd, env=env, text=True, stdout=subprocess.PIPE,
                                stderr=subprocess.STDOUT, timeout=timeout, check=False)
        return {"command": argv, "exit_code": result.returncode,
                "seconds": round(time.monotonic() - start, 3),
                "output": result.stdout[-16000:] if result.returncode else result.stdout[-1500:]}
    except (OSError, subprocess.TimeoutExpired) as error:
        return {"command": argv, "exit_code": 1, "seconds": round(time.monotonic() - start, 3),
                "infrastructure_error": str(error)}


def probes(source, go):
    with tempfile.TemporaryDirectory(prefix="protocol-probes-") as temp:
        target = Path(temp) / "protocol"
        shutil.copytree(source, target)
        shutil.copyfile(ROOT / "scripts/audit/probe_protocol_test.go", target / "audit_probe_test.go")
        env = dict(os.environ, GOWORK="off", FABRIC_TLS_INSECURE="", OMEGAVPS_TLS_INSECURE="")
        results = {}
        for group in ("LegacyWire", "UTF8Boundary", "Malformed", "DeclaredLengths",
                      "ArbitraryFrames", "StreamRoundTrip"):
            results[group] = command([go, "test", "-count=1", "-run", "^TestAudit" + group + "$", "./..."],
                                     target, env)
        env386 = dict(env, GOARCH="386", CGO_ENABLED="0")
        results["DeclaredLengths386"] = command(
            [go, "test", "-count=1", "-run", "^TestAuditDeclaredLengths$", "./..."], target, env386)
        (target / "audit_probe_test.go").unlink()
        results["ExistingSuite"] = command([go, "test", "-count=1", "./..."], target, env)
        results["RaceSuite"] = command([go, "test", "-race", "-count=1", "./..."], target, env)
        score = 2 * sum(results[name]["exit_code"] == 0 for name in (
            "LegacyWire", "UTF8Boundary", "Malformed", "ArbitraryFrames", "StreamRoundTrip",
            "ExistingSuite", "RaceSuite"))
        score += 2 * (results["DeclaredLengths"]["exit_code"] == 0 and
                      results["DeclaredLengths386"]["exit_code"] == 0)
        return {"automatic_score": score, "maximum": 16, "groups": results}


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("mode", choices=("baseline", "verify", "probes", "trials"))
    parser.add_argument("--source", type=Path, default=ROOT / "protocol")
    args = parser.parse_args()
    go = ensure_go()
    report = {"mode": args.mode, "node": platform.node(), "checks": {}}
    if args.mode in ("baseline", "verify"):
        for action in ("build", "vet", "test"):
            rows = []
            for module in check.workspace(ROOT)[1]:
                row = check.run_module(ROOT, module, action, fresh=True, go=go, timeout=300)
                row["output"] = row["output"][-10000:] if row["exit_code"] else row["output"][-1000:]
                rows.append(row)
                print(f"{action} {module}: exit={row['exit_code']} seconds={row['seconds']}", flush=True)
            report["checks"][action] = rows
        report["checks"]["python"] = command(["python3", "-m", "unittest", "discover", "-s", "scripts/tests", "-v"])
        report["checks"]["policy"] = command(["python3", "scripts/check.py", "policy"])
        report["probes"] = probes(args.source, go)
    elif args.mode == "trials":
        report["trials"] = {}
        for source in sorted((ROOT / "audit/trial-inputs").iterdir()):
            if source.is_dir():
                report["trials"][source.name] = probes(source / "protocol", go)
                print("trial", source.name, report["trials"][source.name]["automatic_score"], flush=True)
    else:
        report["probes"] = probes(args.source, go)
    output = ROOT / "audit/context/results" / (args.mode + ".json")
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text(json.dumps(report, indent=2) + "\n")
    print("AUDIT_RESULT_JSON " + json.dumps(report, separators=(",", ":")), flush=True)
    failures = any(row["exit_code"] for rows in report["checks"].values() for row in (rows if isinstance(rows, list) else [rows]))
    if "probes" in report:
        failures = failures or report["probes"]["automatic_score"] != report["probes"]["maximum"]
    if "trials" in report:
        failures = failures or any(r["automatic_score"] != r["maximum"] for r in report["trials"].values())
    return int(failures)


if __name__ == "__main__":
    raise SystemExit(main())
