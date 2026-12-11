#!/usr/bin/env python3
"""R28 isolated installer regressions; no network, services or live installation.

Every installer invocation receives a private PATH containing fixture downloaders
and guarded filesystem commands. Only temporary fixture directories are writable
by those commands. --source permits causal checks against a staged preimage.
"""

import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time
import unittest


ROOT = Path(__file__).resolve().parents[2]
SOURCE = ROOT / "install-fabric-cell.sh"
REAL_TOOLS = {
    name: shutil.which(name)
    for name in (
        "sh", "bash", "dash", "tr", "rm", "hostname", "date", "ls", "awk",
        "mkdir", "mktemp", "chmod", "mv", "sha256sum", "shasum", "openssl",
    )
}

MOCK = r'''
import hashlib, json, os, pathlib, signal, subprocess, sys
root = pathlib.Path(os.environ["FIXTURE_ROOT"]).resolve()
name, args = pathlib.Path(sys.argv[0]).name, sys.argv[1:]
tools = json.loads(os.environ["FIXTURE_REAL_TOOLS"])
target = root / "install dir" / "fabric-cell"
event = {"tool": name, "args": args}
if target.is_file():
    event["installed_sha256"] = hashlib.sha256(target.read_bytes()).hexdigest()
with (root / "events.jsonl").open("a") as stream:
    stream.write(json.dumps(event) + "\n")

def guarded(value):
    candidate = pathlib.Path(value).resolve()
    if candidate == root or root not in candidate.parents:
        raise SystemExit("fixture blocked path outside isolated tree: " + value)
    return candidate

if os.environ.get("FIXTURE_FAIL_TOOL") == name:
    raise SystemExit(73)
if name == "uname":
    print(os.environ.get("FIXTURE_OS", "Linux") if args == ["-s"] else
          os.environ.get("FIXTURE_ARCH", "x86_64"))
    raise SystemExit(0)
if name in ("curl", "wget"):
    flag = "-o" if name == "curl" else "-O"
    output = guarded(args[args.index(flag) + 1])
    url = next(arg for arg in args if arg.startswith("https://"))
    primary = "raw.githubusercontent.com" in url
    mode = os.environ.get("FIXTURE_DOWNLOAD", "success")
    if mode == "fail" or (mode.startswith("primary-fail") and primary):
        output.write_bytes(b"partial fixture download")
        raise SystemExit(28)
    if mode == "signal":
        output.write_bytes(b"interrupted fixture download")
        os.kill(os.getppid(), signal.SIGTERM)
        raise SystemExit(143)
    if mode in ("corrupt", "primary-fail-corrupt"):
        output.write_bytes(b"fixture content with the wrong digest")
    elif mode == "empty":
        output.write_bytes(b"")
    else:
        output.write_bytes((root / "payload").read_bytes())
    raise SystemExit(0)
if name == "mkdir":
    for arg in args:
        if not arg.startswith("-"):
            guarded(arg)
elif name in ("chmod", "mv"):
    for arg in args[1:] if name == "chmod" else args:
        if not arg.startswith("-"):
            guarded(arg)
elif name == "mktemp":
    guarded(args[-1])
elif name in ("sha256sum", "shasum", "openssl"):
    guarded(args[-1])
else:
    raise SystemExit("unexpected fixture command " + name)
raise SystemExit(subprocess.run([tools[name], *args], check=False).returncode)
'''

NATIVE = r'''
import json, os, pathlib, sys
keys = ("NEXUS_AUTH_TOKEN", "FABRIC_NODE_ID", "SENTRY_ENROLLMENT_TOKEN",
        "NEXUS_CA_CERT", "NEXUS_DISABLE_TLS", "FABRIC_ALLOW_INSECURE_CORE")
pathlib.Path(os.environ["FIXTURE_NATIVE_LOG"]).write_text(json.dumps({
    "args": sys.argv[1:], "env": {key: os.environ.get(key) for key in keys}
}))
raise SystemExit(int(os.environ.get("FIXTURE_NATIVE_EXIT", "0")))
'''


class Fixture:
    def __init__(self, case, downloader="curl", hasher="sha256sum"):
        self.case = case
        self.temp = tempfile.TemporaryDirectory(prefix="onboarding28-")
        case.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.bin = self.root / "fixture-bin"
        self.bin.mkdir()
        self.install = self.root / "install dir"
        self.install.mkdir()
        self.target = self.install / "fabric-cell"
        self.home = self.root / "home"
        self.home.mkdir()
        self.native_log = self.root / "native.json"
        self.payload = ("#!" + sys.executable + "\n" + NATIVE).encode()
        (self.root / "payload").write_bytes(self.payload)
        self.digest = hashlib.sha256(self.payload).hexdigest()
        self.state = {
            self.install / "sentry.env": b"EXISTING_TOKEN=fixture-owned-token\n",
            self.home / "identity": b"fixture-existing-enrollment-state\n",
        }
        for file, content in self.state.items():
            file.write_bytes(content)
        for name in ("sh", "tr", "rm", "hostname", "date", "ls", "awk"):
            if REAL_TOOLS[name]:
                (self.bin / name).symlink_to(REAL_TOOLS[name])
        for name in ("uname", "mkdir", "mktemp", "chmod", "mv", downloader, hasher):
            if name:
                tool = self.bin / name
                tool.write_text("#!" + sys.executable + "\n" + MOCK)
                tool.chmod(0o755)
        self.env = {
            "PATH": str(self.bin), "HOME": str(self.home), "LC_ALL": "C",
            "TMPDIR": str(self.root), "FIXTURE_ROOT": str(self.root),
            "FIXTURE_REAL_TOOLS": json.dumps(REAL_TOOLS),
            "FIXTURE_NATIVE_LOG": str(self.native_log),
            "FABRIC_INSTALL_DIR": str(self.install), "FABRIC_SHA256": self.digest,
        }

    def existing(self, content=None, mode=0o755):
        self.target.write_bytes(self.payload if content is None else content)
        self.target.chmod(mode)
        return self.target.read_bytes()

    def run(self, *args, **env):
        result = subprocess.run(
            [REAL_TOOLS["sh"], str(SOURCE), *args],
            cwd=self.root, env={**self.env, **env}, text=True,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=15,
        )
        for file, content in self.state.items():
            self.case.assertEqual(file.read_bytes(), content, "user state changed")
        return result

    @property
    def events(self):
        file = self.root / "events.jsonl"
        return [json.loads(line) for line in file.read_text().splitlines()] if file.exists() else []

    @property
    def downloads(self):
        return [event for event in self.events if event["tool"] in ("curl", "wget")]

    def assert_no_success(self, result):
        self.case.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
        self.case.assertNotIn("Installed", result.stdout)
        self.case.assertNotIn("already installed", result.stdout)
        self.case.assertFalse(self.native_log.exists(), "unverified binary executed")
        self.case.assertEqual(list(self.install.glob(".fabric-cell.*")), [], "staging file leaked")


class InstallerRuntime(unittest.TestCase):
    def test_missing_or_malformed_digest_fails_before_mutation(self):
        for digest in ("", "a" * 63, "g" * 64):
            with self.subTest(digest=digest):
                fixture = Fixture(self)
                old = fixture.existing(b"existing fixture binary")
                result = fixture.run("install", FABRIC_SHA256=digest, FABRIC_FORCE_INSTALL="1")
                fixture.assert_no_success(result)
                self.assertEqual(fixture.target.read_bytes(), old)
                self.assertEqual(fixture.downloads, [])

    def test_mismatching_cache_is_preserved_and_rejected(self):
        fixture = Fixture(self)
        old = fixture.existing(b"existing fixture binary")
        result = fixture.run("install")
        fixture.assert_no_success(result)
        self.assertEqual(fixture.target.read_bytes(), old)
        self.assertEqual(fixture.downloads, [])

    def test_nonexecutable_cache_is_preserved_and_rejected(self):
        fixture = Fixture(self)
        fixture.existing(mode=0o640)
        result = fixture.run("install")
        fixture.assert_no_success(result)
        self.assertEqual(fixture.target.stat().st_mode & 0o777, 0o640)
        self.assertEqual(fixture.downloads, [])

    def test_verified_cache_is_reused_without_network_or_chmod(self):
        fixture = Fixture(self)
        fixture.existing(mode=0o750)
        result = fixture.run("install", FABRIC_SHA256=fixture.digest.upper())
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(fixture.downloads, [])
        self.assertEqual(fixture.target.stat().st_mode & 0o777, 0o750)
        self.assertFalse(any(event["tool"] == "chmod" for event in fixture.events))

    def test_missing_checksum_tool_fails_closed(self):
        fixture = Fixture(self, hasher=None)
        result = fixture.run("install")
        fixture.assert_no_success(result)
        self.assertEqual(fixture.downloads, [])
        self.assertFalse(fixture.target.exists())

    def test_checksum_tool_failure_cannot_publish(self):
        fixture = Fixture(self)
        old = fixture.existing(b"existing fixture binary")
        result = fixture.run("install", FABRIC_FORCE_INSTALL="1", FIXTURE_FAIL_TOOL="sha256sum")
        fixture.assert_no_success(result)
        self.assertEqual(fixture.target.read_bytes(), old)

    def test_failed_downloads_preserve_executable_and_exit_status(self):
        fixture = Fixture(self)
        old = fixture.existing(b"existing fixture binary", mode=0o750)
        result = fixture.run("install", FABRIC_FORCE_INSTALL="1", FIXTURE_DOWNLOAD="fail")
        fixture.assert_no_success(result)
        self.assertEqual(result.returncode, 28)
        self.assertEqual(fixture.target.read_bytes(), old)
        self.assertEqual(fixture.target.stat().st_mode & 0o777, 0o750)
        self.assertEqual(len(fixture.downloads), 2)

    def test_wrong_digest_preserves_existing_binary(self):
        fixture = Fixture(self)
        old = fixture.existing(b"existing fixture binary")
        result = fixture.run("install", FABRIC_FORCE_INSTALL="1", FIXTURE_DOWNLOAD="corrupt")
        fixture.assert_no_success(result)
        self.assertEqual(fixture.target.read_bytes(), old)

    def test_empty_download_is_not_an_install(self):
        fixture = Fixture(self)
        result = fixture.run("install", FIXTURE_DOWNLOAD="empty")
        fixture.assert_no_success(result)
        self.assertFalse(fixture.target.exists())

    def test_verified_staging_is_published_atomically(self):
        fixture = Fixture(self)
        old = fixture.existing(b"existing fixture binary")
        old_digest = hashlib.sha256(old).hexdigest()
        result = fixture.run("install", FABRIC_FORCE_INSTALL="1")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(fixture.target.read_bytes(), fixture.payload)
        self.assertEqual(fixture.target.stat().st_mode & 0o777, 0o755)
        download = fixture.downloads[0]
        output = Path(download["args"][download["args"].index("-o") + 1])
        self.assertNotEqual(output, fixture.target)
        self.assertEqual(output.parent, fixture.install)
        self.assertEqual(download["installed_sha256"], old_digest)
        tools = [event["tool"] for event in fixture.events]
        self.assertLess(tools.index("sha256sum"), tools.index("chmod"))
        self.assertLess(tools.index("chmod"), tools.index("mv"))
        self.assertEqual(tools.count("mv"), 1)
        self.assertFalse(fixture.native_log.exists(), "install unexpectedly executed the agent")
        self.assertEqual(list(fixture.install.glob(".fabric-cell.*")), [])

    def test_fallback_keeps_digest_platform_and_staging(self):
        fixture = Fixture(self)
        result = fixture.run("install", FIXTURE_DOWNLOAD="primary-fail")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(fixture.target.read_bytes(), fixture.payload)
        self.assertEqual(len(fixture.downloads), 2)
        outputs, urls = [], []
        for event in fixture.downloads:
            args = event["args"]
            outputs.append(args[args.index("-o") + 1])
            urls.append(next(arg for arg in args if arg.startswith("https://")))
        self.assertEqual(outputs[0], outputs[1])
        self.assertNotEqual(outputs[0], str(fixture.target))
        self.assertEqual(urls[0].split("/")[-1], urls[1].split("/")[-1])
        self.assertIn("/releases/download/v3.0.0/", urls[1])

    def test_fallback_with_another_digest_is_rejected(self):
        fixture = Fixture(self)
        old = fixture.existing(b"existing fixture binary")
        result = fixture.run("install", FABRIC_FORCE_INSTALL="1", FIXTURE_DOWNLOAD="primary-fail-corrupt")
        fixture.assert_no_success(result)
        self.assertEqual(fixture.target.read_bytes(), old)

    def test_curl_requires_https_redirects_and_timeouts(self):
        fixture = Fixture(self)
        result = fixture.run("install")
        self.assertEqual(result.returncode, 0, result.stderr)
        args = fixture.downloads[0]["args"]
        for flag in ("--proto", "--proto-redir"):
            self.assertIn(flag, args)
            self.assertEqual(args[args.index(flag) + 1], "=https")
        for flag in ("--connect-timeout", "--max-time"):
            self.assertGreater(int(args[args.index(flag) + 1]), 0)
        self.assertNotIn("--insecure", args)
        self.assertNotIn("-k", args)

    def test_wget_fallback_requires_https_and_timeouts(self):
        fixture = Fixture(self, downloader="wget")
        result = fixture.run("install", FIXTURE_DOWNLOAD="primary-fail")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(fixture.target.read_bytes(), fixture.payload)
        self.assertEqual(len(fixture.downloads), 2)
        for event in fixture.downloads:
            args = event["args"]
            self.assertIn("--https-only", args)
            self.assertIn("--timeout=30", args)
            self.assertIn("--tries=2", args)
            self.assertNotIn("--no-check-certificate", args)

    def test_filesystem_failures_preserve_existing_and_propagate(self):
        for tool in ("mkdir", "mktemp", "chmod", "mv"):
            with self.subTest(tool=tool):
                fixture = Fixture(self)
                old = fixture.existing(b"existing fixture binary")
                result = fixture.run("install", FABRIC_FORCE_INSTALL="1", FIXTURE_FAIL_TOOL=tool)
                fixture.assert_no_success(result)
                self.assertEqual(result.returncode, 73)
                self.assertEqual(fixture.target.read_bytes(), old)

    def test_interrupted_download_preserves_existing_and_cleans_staging(self):
        fixture = Fixture(self)
        old = fixture.existing(b"existing fixture binary")
        result = fixture.run("install", FABRIC_FORCE_INSTALL="1", FIXTURE_DOWNLOAD="signal")
        fixture.assert_no_success(result)
        self.assertEqual(result.returncode, 143)
        self.assertEqual(fixture.target.read_bytes(), old)

    def test_missing_connect_inputs_fail_before_network_or_install(self):
        for args in (("connect",), ("connect", "core.invalid:443"), ("connect", "", "fixture-token")):
            with self.subTest(args=args):
                fixture = Fixture(self)
                result = fixture.run(*args)
                fixture.assert_no_success(result)
                self.assertEqual(fixture.downloads, [])
                self.assertFalse(fixture.target.exists())

    def test_connect_preserves_credentials_security_environment_and_exit(self):
        fixture = Fixture(self)
        token = 'fixture token "$HOME";$(never-execute-this)'
        node = "fixture node with spaces"
        result = fixture.run(
            "connect", "core.invalid:443", token, node,
            FABRIC_TOKEN="unused-fixture-token", FIXTURE_NATIVE_EXIT="37",
            SENTRY_ENROLLMENT_TOKEN="fixture-enrollment", NEXUS_CA_CERT="fixture-ca.pem",
        )
        self.assertEqual(result.returncode, 37, result.stdout + result.stderr)
        native = json.loads(fixture.native_log.read_text())
        self.assertEqual(native["args"], ["core.invalid:443", token, node])
        self.assertEqual(native["env"]["NEXUS_AUTH_TOKEN"], token)
        self.assertEqual(native["env"]["FABRIC_NODE_ID"], node)
        self.assertEqual(native["env"]["SENTRY_ENROLLMENT_TOKEN"], "fixture-enrollment")
        self.assertEqual(native["env"]["NEXUS_CA_CERT"], "fixture-ca.pem")
        self.assertIsNone(native["env"]["NEXUS_DISABLE_TLS"])
        self.assertIsNone(native["env"]["FABRIC_ALLOW_INSECURE_CORE"])
        self.assertNotIn(token, result.stdout + result.stderr)

    def test_connect_environment_inputs_and_verified_cache(self):
        fixture = Fixture(self)
        fixture.existing()
        result = fixture.run("connect", FABRIC_CORE="core.invalid:443", FABRIC_TOKEN="fixture-token", FABRIC_NODE_ID="fixture-node")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(json.loads(fixture.native_log.read_text())["args"], ["core.invalid:443", "fixture-token", "fixture-node"])
        self.assertEqual(fixture.downloads, [])

    def test_connect_never_executes_unverified_cache(self):
        fixture = Fixture(self)
        fixture.existing(fixture.payload + b"\n# different artifact\n")
        result = fixture.run("connect", "core.invalid:443", "fixture-token", "fixture-node")
        fixture.assert_no_success(result)
        self.assertEqual(fixture.downloads, [])

    def test_checksum_tool_alternatives(self):
        for tool in ("shasum", "openssl"):
            with self.subTest(tool=tool):
                if not REAL_TOOLS[tool]:
                    self.skipTest(tool + " is unavailable on this fixture worker")
                fixture = Fixture(self, hasher=tool)
                result = fixture.run("install")
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(fixture.target.read_bytes(), fixture.payload)
                self.assertTrue(any(event["tool"] == tool for event in fixture.events))

    def test_supported_platform_asset_names(self):
        for os_name, arch, asset in (
            ("Linux", "x86_64", "sentry-agent-linux-amd64"),
            ("Linux", "aarch64", "sentry-agent-linux-arm64"),
            ("Darwin", "arm64", "sentry-agent-darwin-arm64"),
            ("MSYS_NT", "x86_64", "sentry-agent-windows-amd64.exe"),
        ):
            with self.subTest(os=os_name, arch=arch):
                fixture = Fixture(self)
                result = fixture.run("install", FIXTURE_OS=os_name, FIXTURE_ARCH=arch)
                self.assertEqual(result.returncode, 0, result.stderr)
                url = next(arg for arg in fixture.downloads[0]["args"] if arg.startswith("https://"))
                self.assertTrue(url.endswith("/" + asset), url)

    def test_directory_install_target_is_preserved_before_download(self):
        fixture = Fixture(self)
        fixture.target.mkdir()
        sentinel = fixture.target / "user-data"
        sentinel.write_bytes(b"preserve directory")
        result = fixture.run("install", FABRIC_FORCE_INSTALL="1")
        fixture.assert_no_success(result)
        self.assertEqual(sentinel.read_bytes(), b"preserve directory")
        self.assertEqual(fixture.downloads, [])

    def test_help_does_not_require_download_platform_or_digest(self):
        fixture = Fixture(self, hasher=None)
        result = fixture.run("help", FABRIC_SHA256="", FIXTURE_OS="unsupported-fixture-os")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("FABRIC_SHA256", result.stdout)
        self.assertEqual(fixture.downloads, [])


class InstallerStatic(unittest.TestCase):
    def test_posix_and_bash_syntax(self):
        for shell in ("sh", "dash", "bash"):
            if REAL_TOOLS[shell]:
                with self.subTest(shell=shell):
                    result = subprocess.run([REAL_TOOLS[shell], "-n", str(SOURCE)], capture_output=True, text=True, timeout=10)
                    self.assertEqual(result.returncode, 0, result.stderr)

    def test_no_tls_bypass_or_privilege_escalation(self):
        text = SOURCE.read_text()
        for forbidden in ("--insecure", "--no-check-certificate", "NEXUS_DISABLE_TLS=", "FABRIC_ALLOW_INSECURE_CORE=", "sudo "):
            self.assertNotIn(forbidden, text)


class RecordingResult(unittest.TextTestResult):
    def startTest(self, test):
        super().startTest(test)
        self.completed.append(test.id())


def main():
    global SOURCE
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", type=Path, default=SOURCE)
    parser.add_argument("--group", choices=("all", "runtime", "static"), default="all")
    parser.add_argument("--json-report", type=Path)
    args = parser.parse_args()
    SOURCE = args.source.resolve(strict=True)
    suite = unittest.TestSuite()
    for group, case in (("runtime", InstallerRuntime), ("static", InstallerStatic)):
        if args.group in ("all", group):
            suite.addTests(unittest.defaultTestLoader.loadTestsFromTestCase(case))
    runner = unittest.TextTestRunner(verbosity=2, resultclass=RecordingResult)
    RecordingResult.completed = []
    start = time.time()
    result = runner.run(suite)
    if args.json_report:
        args.json_report.parent.mkdir(parents=True, exist_ok=True)
        args.json_report.write_text(json.dumps({
            "schema": 1, "source": str(SOURCE),
            "source_sha256": hashlib.sha256(SOURCE.read_bytes()).hexdigest(),
            "group": args.group, "tests_run": result.testsRun,
            "successful": result.wasSuccessful(), "test_ids": result.completed,
            "failures": [{"test": test.id(), "traceback": trace} for test, trace in result.failures],
            "errors": [{"test": test.id(), "traceback": trace} for test, trace in result.errors],
            "skipped": [{"test": test.id(), "reason": reason} for test, reason in result.skipped],
            "elapsed_seconds": round(time.time() - start, 3),
            "execution": {"euid": os.geteuid(), "cpu_affinity": sorted(os.sched_getaffinity(0))},
            "isolation": "temporary fixture tree; guarded PATH; mocked curl/wget; no live install or network",
        }, indent=2) + "\n")
    return 0 if result.wasSuccessful() else 1


if __name__ == "__main__":
    raise SystemExit(main())
