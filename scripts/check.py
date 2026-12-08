#!/usr/bin/env python3
"""Run workspace checks from go.work, with bounded concurrency and honest exits."""
import argparse
import concurrent.futures
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import time

ROOT = Path(__file__).resolve().parents[1]


def workspace(root=ROOT):
    text = (root / "go.work").read_text(encoding="utf-8-sig")
    version = re.search(r"(?m)^go\s+(\S+)", text)
    block = re.search(r"(?ms)^use\s*\((.*?)\)", text)
    if not version or not block:
        raise ValueError("go.work must declare a Go version and a use block")
    modules = []
    for line in block.group(1).splitlines():
        value = line.split("//", 1)[0].strip().strip('"')
        if not value:
            continue
        module = (root / value).resolve()
        if not module.is_relative_to(root.resolve()) or not (module / "go.mod").is_file():
            raise ValueError(f"invalid workspace module: {value}")
        relative = module.relative_to(root.resolve()).as_posix()
        if relative in modules:
            raise ValueError(f"duplicate workspace module: {relative}")
        modules.append(relative)
    if not modules:
        raise ValueError("empty workspace")
    return version.group(1), modules


def agent_text_files(root):
    """Find agent entry points, including nested editor rules and skill bodies."""
    ignored = {".git", "node_modules", "__pycache__", ".gocache", ".gotmp"}
    names = {"AGENTS.md", "CLAUDE.md", "GEMINI.md", ".clinerules", ".cursorrules", "SKILL.md"}
    for directory, directories, files in os.walk(root):
        current = Path(directory).relative_to(root)
        directories[:] = [name for name in directories if name not in ignored
                           and (current / name).as_posix() not in (".claude/worktrees", "wireguard-go")]
        for name in files:
            relative = (current / name).as_posix()
            if name in names or any(current.parts[i:i + 2] == (".cursor", "rules")
                                    for i in range(len(current.parts) - 1)):
                yield relative


def policy_errors(root=ROOT):
    errors = []
    policy = json.loads((root / "audit/context/policy.json").read_text())
    total = 0
    for name in sorted(agent_text_files(root)):
        if name not in policy["instruction_byte_limits"]:
            errors.append(f"{name}: agent text has no explicit byte budget")
    for name, limit in policy["instruction_byte_limits"].items():
        file = root / name
        if file.exists():
            size = file.stat().st_size
            total += size
            if size > limit:
                errors.append(f"{name}: {size} bytes exceeds {limit}")
    if total > policy["total_instruction_bytes"]:
        errors.append(f"instruction total: {total} exceeds {policy['total_instruction_bytes']}")
    for name in policy["retired_restatements"]:
        if (root / name).exists():
            errors.append(f"{name}: retired; use its executable source of truth")
    for name in policy.get("retired_code_paths", []):
        directory = root / name
        if directory.is_dir() and any(directory.rglob("*.go")):
            errors.append(f"{name}: retired unused package has returned")
    for name in ("ci.yml", "release.yml"):
        text = (root / ".github/workflows" / name).read_text()
        for number, line in enumerate(text.splitlines(), 1):
            if re.search(r"continue-on-error\s*:\s*true|\|\|\s*(?:echo|true)\b", line):
                errors.append(f"{name}:{number}: check failure is being suppressed")
        if "go-version-file: go.work" not in text:
            errors.append(f"{name}: setup-go must read the version from go.work")
    return errors


def run_module(root, module, action, fresh=False, race=False, go="go", timeout=600):
    args = [go, action]
    if action == "test":
        args += [f"-timeout={timeout}s"]
        if fresh:
            args.append("-count=1")
        if race:
            args.append("-race")
    args.append("./...")
    start = time.monotonic()
    try:
        result = subprocess.run(args, cwd=root / module, text=True,
                                stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                                timeout=timeout + 30, check=False)
        return {"module": module, "command": args, "exit_code": result.returncode,
                "seconds": round(time.monotonic() - start, 3), "output": result.stdout}
    except (OSError, subprocess.TimeoutExpired) as error:
        return {"module": module, "command": args, "exit_code": 1,
                "seconds": round(time.monotonic() - start, 3), "output": str(error)}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("modules", "policy", "build", "test", "vet"))
    parser.add_argument("--root", type=Path, default=ROOT)
    parser.add_argument("--module", action="append")
    parser.add_argument("--jobs", type=int, default=2)
    parser.add_argument("--fresh", action="store_true")
    parser.add_argument("--race", action="store_true")
    parser.add_argument("--timeout", type=int, default=600)
    parser.add_argument("--report", type=Path)
    args = parser.parse_args(argv)
    root = args.root.resolve()
    try:
        version, modules = workspace(root)
        if args.action == "modules":
            print(json.dumps(modules))
            return 0
        if args.action == "policy":
            errors = policy_errors(root)
            for error in errors:
                print(error, file=sys.stderr)
            return bool(errors)
        if args.jobs < 1 or args.timeout < 1:
            parser.error("--jobs and --timeout must be positive")
        if args.module:
            unknown = set(args.module) - set(modules)
            if unknown:
                parser.error(f"unknown modules: {sorted(unknown)}")
            modules = [m for m in modules if m in args.module]
    except (ValueError, OSError) as error:
        print(error, file=sys.stderr)
        return 1
    start = time.monotonic()
    with concurrent.futures.ThreadPoolExecutor(max_workers=min(args.jobs, len(modules))) as pool:
        futures = [pool.submit(run_module, root, module, args.action, args.fresh,
                               args.race, os.environ.get("GO", "go"), args.timeout)
                   for module in modules]
        results = [f.result() for f in concurrent.futures.as_completed(futures)]
    results.sort(key=lambda row: row["module"])
    for row in results:
        print(f"[{row['module']}] exit={row['exit_code']} {row['seconds']}s")
        print(row["output"], end="" if row["output"].endswith("\n") else "\n")
    report = {"go_version": version, "action": args.action,
              "wall_seconds": round(time.monotonic() - start, 3), "results": results}
    if args.report:
        args.report.parent.mkdir(parents=True, exist_ok=True)
        args.report.write_text(json.dumps(report, indent=2) + "\n")
    return int(any(row["exit_code"] for row in results))


if __name__ == "__main__":
    sys.exit(main())
