"""Extract/build the native resolver fixture, then run the actual npm42 tests.

Run on an ms-cluster Linux worker with Python, Node and Go already supplied.
All generated files and caches go in a fresh directory outside the source tree.
The fixture proves resolver/environment contracts, not a running native agent.
"""

import argparse
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys


ROOT = Path(__file__).resolve().parents[2]


def sha256(filename):
    return hashlib.sha256(filename.read_bytes()).hexdigest()


def run_fixture(*, root, output, go, node, run=subprocess.run):
    root, output = Path(root).resolve(), Path(output).resolve()
    if output == root or root in output.parents:
        raise ValueError("npm42 output must be outside the immutable source tree")
    # Never overwrite another run's evidence or cache.
    output.mkdir(parents=True, exist_ok=False)
    receipt = {
        "schema": "npm42-fixture-run/v1", "status": "failed", "exit_code": 1,
        "source_root": str(root), "output_root": str(output), "steps": [],
        "evidence_scope": "Extracted native resolver and TLS/environment selection; no networking, enrollment, admission or independent resource proof",
    }

    def invoke(name, argv, environment, timeout):
        step = {"name": name, "argv": [str(arg) for arg in argv], "cwd": str(root)}
        receipt["steps"].append(step)
        print(json.dumps({"npm42_step": name, "argv": step["argv"]}), flush=True)
        try:
            result = run(step["argv"], cwd=root, env=environment, capture_output=True,
                         text=True, timeout=timeout, check=False)
            code, stdout, stderr = result.returncode, result.stdout or "", result.stderr or ""
        except subprocess.TimeoutExpired as error:
            code, stdout, stderr = 124, "", str(error)
        except OSError as error:
            code, stdout, stderr = 127, "", str(error)
        step.update(returncode=code, stdout=str(output / (name + ".stdout.log")),
                    stderr=str(output / (name + ".stderr.log")))
        Path(step["stdout"]).write_text(stdout, encoding="utf-8")
        Path(step["stderr"]).write_text(stderr, encoding="utf-8")
        if stdout:
            print(stdout, end="" if stdout.endswith("\n") else "\n", flush=True)
        if stderr:
            print(stderr, end="" if stderr.endswith("\n") else "\n", file=sys.stderr, flush=True)
        return code, stdout

    try:
        source = root / "sentry/cmd/agent/main.go"
        extractor = root / "scripts/reality/npm42-resolver.py"
        tests = root / "scripts/reality/npm42.test.cjs"
        inputs = [source, extractor, tests, *sorted((root / "npm-package/bin").glob("*.js"))]
        receipt["source_hashes"] = {str(item.relative_to(root)): sha256(item) for item in inputs}
        generated, resolver = output / "resolver.go", output / "npm42-resolver"
        environment = os.environ.copy()
        environment.update(GOTOOLCHAIN="local", GOWORK="off", GO111MODULE="off",
                           GOPROXY="off", GOSUMDB="off", CGO_ENABLED="0", GOFLAGS="",
                           GOMAXPROCS="2", GOCACHE=str(output / "go-cache"),
                           GOTMPDIR=str(output / "go-tmp"))
        environment.pop("NODE_OPTIONS", None)
        environment.pop("NODE_PATH", None)
        (output / "go-tmp").mkdir()

        code, manifest_text = invoke("extract", [sys.executable, extractor, source, generated], environment, 30)
        if code:
            receipt["exit_code"] = code
            return code
        manifest = json.loads(manifest_text)
        if not generated.is_file() or not generated.stat().st_size:
            raise ValueError("Extractor did not produce a nonempty Go fixture")
        if manifest["native_sha256"] != sha256(source) or manifest["native_sha256"] != receipt["source_hashes"]["sentry/cmd/agent/main.go"]:
            raise ValueError("Native source changed during extraction or extraction provenance is invalid")
        if manifest["fixture_sha256"] != sha256(generated):
            raise ValueError("Generated fixture does not match extraction provenance")
        (output / "resolver-extraction.json").write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
        receipt["fixture_source_sha256"] = sha256(generated)

        code, _ = invoke("build", [go, "build", "-p=2", "-trimpath", "-o", resolver, generated], environment, 300)
        if code:
            receipt["exit_code"] = code
            return code
        if not resolver.is_file() or not resolver.stat().st_size or not os.access(resolver, os.X_OK):
            raise ValueError("Go build did not produce an executable native resolver fixture")
        receipt["fixture_binary_sha256"] = sha256(resolver)
        environment["NPM42_RESOLVER"] = str(resolver)
        receipt["test_environment"] = {"NPM42_RESOLVER": str(resolver)}
        code, _ = invoke("test", [node, "--test", tests], environment, 180)
        receipt.update(status="passed" if code == 0 else "failed", exit_code=code)
        return code
    except (OSError, ValueError, KeyError) as error:
        receipt["error"] = str(error)
        print("npm42 fixture setup failed: " + str(error), file=sys.stderr, flush=True)
        return 1
    finally:
        (output / "receipt.json").write_text(json.dumps(receipt, indent=2) + "\n", encoding="utf-8")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default="go", help="Worker Go executable (for example /toolchain/bin/go)")
    parser.add_argument("--node", default="node", help="Worker Node executable")
    parser.add_argument("--output", required=True, type=Path, help="Fresh writable directory outside the source tree")
    arguments = parser.parse_args()
    try:
        return run_fixture(root=ROOT, output=arguments.output, go=arguments.go, node=arguments.node)
    except (OSError, ValueError) as error:
        print("npm42 fixture setup failed: " + str(error), file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
