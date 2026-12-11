"""Behavioral release contracts for the master's isolated POSIX test packets.

Only this test process's temporary directory is used. Go, GPG and Git are local
fixtures: no actual builds, signing keys, repositories or remotes are touched.
"""

import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[2]
RELEASE = ROOT / "scripts" / "release.sh"
REQUIRED_TOOLS = ("bash", "sha256sum", "cmp", "cp", "cat", "date", "dirname", "ls", "mkdir", "rm")
MISSING_TOOLS = [name for name in REQUIRED_TOOLS if not shutil.which(name)]
EXPECTED_ARTIFACTS = {
    "fabric-linux-amd64", "fabric-linux-arm64", "fabric-darwin-amd64",
    "fabric-darwin-arm64", "fabric-windows-amd64.exe",
    "nexus-server-linux-amd64", "nexus-server-windows-amd64.exe",
    "sentry-agent-linux-amd64", "sentry-agent-linux-arm64",
}

STUB = r'''
import json
import os
from pathlib import Path
import sys

fixture = Path(os.environ["RELEASE_FIXTURE"])
config = json.loads((fixture / "config.json").read_text())
tool = Path(sys.argv[0]).name
args = sys.argv[1:]
with (fixture / "calls.jsonl").open("a") as log:
    log.write(json.dumps({"tool": tool, "args": args}) + "\n")

def stop(code=0):
    raise SystemExit(code)

if tool == "go":
    if config.get("build_fail"):
        stop(17)
    output = Path(args[args.index("-o") + 1])
    output.parent.mkdir(parents=True, exist_ok=True)
    mode = config.get("build_output", "valid")
    if mode == "missing":
        stop()
    if mode == "symlink":
        target = fixture / "other-binary"
        target.write_bytes(b"not the declared build output")
        output.symlink_to(target)
    else:
        output.write_bytes(b"" if mode == "empty" else b"bounded build fixture: " + output.name.encode())
    stop()

if tool == "sha256sum":
    if "--check" not in args:
        if config.get("checksum_output") == "empty":
            stop()
        if config.get("checksum_output") == "wrong":
            print("0" * 64 + "  " + args[0])
            stop()
    real = os.environ["REAL_SHA256SUM"]
    os.execv(real, [real] + args)

if tool == "gpg":
    if "--verify" in args:
        if config.get("verify_fail"):
            stop(19)
        signature, manifest = map(Path, args[-2:])
        stop(0 if signature.read_bytes() == b"fixture signature\n" and manifest.stat().st_size else 20)
    if config.get("sign_fail"):
        stop(18)
    if config.get("signature_output") != "missing":
        output = Path(args[args.index("--output") + 1])
        output.write_bytes(b"" if config.get("signature_output") == "empty" else b"fixture signature\n")
    stop()

if tool == "git":
    head = "a" * 40
    tag_object = "c" * 40 if config.get("annotated") else head
    if args[0] == "describe":
        print(config.get("version", "v1.2.3"))
        stop()
    if args[0] == "rev-parse":
        ref = args[-1]
        if ref == "HEAD^{commit}":
            seen = fixture / "head-read"
            print("e" * 40 if config.get("head_changed") and seen.exists() else head)
            seen.touch()
        elif ref.endswith("^{commit}"):
            print("b" * 40 if config.get("wrong_local_tag") else head)
        else:
            print(tag_object)
        stop()
    if args[0] == "show-ref":
        if config.get("tag_lookup_fail"):
            stop(128)
        stop(0 if config.get("existing_tag") or (fixture / "tag-created").exists() else 1)
    if args[0] == "tag":
        if config.get("tag_fail"):
            stop(21)
        (fixture / "tag-created").write_text(args[1])
        stop()
    if args[0] == "push":
        stop(22 if config.get("push_fail") else 0)
    if args[0] == "ls-remote":
        if config.get("remote_lookup_fail"):
            stop(23)
        print(("d" * 40 if config.get("wrong_remote_tag") else tag_object) + "\t" + args[-1])
        stop()

print("Unexpected fixture command: " + tool + " " + repr(args), file=sys.stderr)
stop(99)
'''


@unittest.skipIf(os.name == "nt" or MISSING_TOOLS,
                 "Master packet needs POSIX Bash and coreutils: " + ", ".join(MISSING_TOOLS))
class ReleaseContracts(unittest.TestCase):
    def run_release(self, mode=None, *, config=None, key="fixture-key"):
        with tempfile.TemporaryDirectory(prefix="release-contract-") as temporary:
            fixture_root = Path(temporary)
            for directory in ("scripts", "nexus", "sentry", "stub-bin"):
                (fixture_root / directory).mkdir()
            target = fixture_root / "scripts" / "release.sh"
            target.write_bytes(RELEASE.read_bytes().replace(b"\r\n", b"\n"))
            (fixture_root / "config.json").write_text(json.dumps(config or {}))
            for name in ("go", "gpg", "git", "sha256sum"):
                stub = fixture_root / "stub-bin" / name
                stub.write_text("#!" + sys.executable + "\n" + STUB)
                stub.chmod(0o755)
            environment = os.environ.copy()
            environment.pop("GPG_KEY_ID", None)
            if key is not None:
                environment["GPG_KEY_ID"] = key
            environment["PATH"] = str(fixture_root / "stub-bin") + os.pathsep + environment.get("PATH", "")
            environment["RELEASE_FIXTURE"] = str(fixture_root)
            environment["REAL_SHA256SUM"] = shutil.which("sha256sum")
            command = [shutil.which("bash"), str(target)] + ([] if mode is None else [mode])
            result = subprocess.run(command, cwd=fixture_root, env=environment,
                                    capture_output=True, text=True, timeout=25, check=False)
            log = fixture_root / "calls.jsonl"
            calls = [json.loads(line) for line in log.read_text().splitlines()] if log.exists() else []
            artifacts = {item.name: item.read_bytes() for item in (fixture_root / "dist").glob("*") if item.is_file()}
            return result, calls, artifacts

    def assert_failed(self, result):
        self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertNotIn("ready in", result.stdout)
        self.assertNotIn("Published ", result.stdout)

    def assert_manifest(self, artifacts):
        manifest = artifacts["SHA256SUMS.txt"].decode()
        self.assertEqual(artifacts["sha256sums.txt"], artifacts["SHA256SUMS.txt"])
        rows = [line.split() for line in manifest.splitlines()]
        self.assertEqual(len(rows), len(EXPECTED_ARTIFACTS))
        self.assertEqual({name for _, name in rows}, EXPECTED_ARTIFACTS)
        for digest, name in rows:
            self.assertEqual(digest, hashlib.sha256(artifacts[name]).hexdigest())
            self.assertEqual(artifacts[name + ".sha256"].decode(), digest + "  " + name + "\n")

    def test_unsigned_build_validates_all_nine_artifacts(self):
        result, calls, artifacts = self.run_release(key=None)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("ready in", result.stdout)
        self.assert_manifest(artifacts)
        self.assertFalse(any(call["tool"] == "gpg" for call in calls))
        self.assertNotIn("SHA256SUMS.txt.asc", artifacts)

    def test_signing_and_publishing_require_key_before_build(self):
        for mode in ("--sign", "--publish"):
            with self.subTest(mode=mode):
                result, calls, _ = self.run_release(mode, key=None)
                self.assert_failed(result)
                self.assertIn("GPG_KEY_ID", result.stderr)
                self.assertFalse(any(call["tool"] in ("go", "gpg") for call in calls))

    def test_unknown_mode_fails_before_build(self):
        result, calls, _ = self.run_release("--siggn")
        self.assert_failed(result)
        self.assertEqual(calls, [])

    def test_successful_go_without_valid_output_is_failure(self):
        for mode in ("missing", "empty", "symlink"):
            with self.subTest(output=mode):
                result, calls, _ = self.run_release(config={"build_output": mode})
                self.assert_failed(result)
                self.assertIn("artifact", result.stderr)
                self.assertFalse(any(call["tool"] == "sha256sum" for call in calls))

    def test_build_failure_propagates(self):
        result, _, _ = self.run_release(config={"build_fail": True})
        self.assert_failed(result)
        self.assertIn("Build failed", result.stderr)

    def test_empty_or_incorrect_checksum_is_failure(self):
        for mode in ("empty", "wrong"):
            with self.subTest(output=mode):
                result, calls, _ = self.run_release("--sign", config={"checksum_output": mode})
                self.assert_failed(result)
                self.assertFalse(any(call["tool"] == "gpg" for call in calls))

    def test_signing_missing_empty_and_verification_failures_propagate(self):
        for config in ({"sign_fail": True}, {"signature_output": "missing"},
                       {"signature_output": "empty"}, {"verify_fail": True}):
            with self.subTest(config=config):
                result, calls, _ = self.run_release("--publish", config=config)
                self.assert_failed(result)
                self.assertNotIn("Signed and verified", result.stdout)
                self.assertFalse(any(call["tool"] == "git" and call["args"][0] in ("tag", "push") for call in calls))

    def test_signed_checksum_uses_workflow_filename(self):
        result, calls, artifacts = self.run_release("--sign")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assert_manifest(artifacts)
        self.assertTrue(artifacts["SHA256SUMS.txt.asc"])
        verify = [call for call in calls if call["tool"] == "gpg" and "--verify" in call["args"]]
        self.assertEqual(len(verify), 1)
        self.assertEqual(verify[0]["args"][-2:], ["SHA256SUMS.txt.asc", "SHA256SUMS.txt"])

    def test_nonrelease_versions_never_publish(self):
        for version in ("", "dev", "abc1234", "v1.2.3-dirty", "v1.2.3-2-gabc1234"):
            with self.subTest(version=version):
                result, calls, _ = self.run_release("--publish", config={"version": version})
                self.assert_failed(result)
                self.assertFalse(any(call["tool"] == "go" for call in calls))

    def test_tag_creation_lookup_push_and_remote_verification_fail_closed(self):
        for key in ("tag_fail", "tag_lookup_fail", "push_fail", "remote_lookup_fail", "wrong_remote_tag"):
            with self.subTest(failure=key):
                result, calls, _ = self.run_release("--publish", config={key: True})
                self.assert_failed(result)
                operations = [call["args"][0] for call in calls if call["tool"] == "git"]
                if key in ("tag_fail", "tag_lookup_fail"):
                    self.assertNotIn("push", operations)
                if key == "push_fail":
                    self.assertNotIn("ls-remote", operations)

    def test_existing_tag_at_other_commit_never_pushes(self):
        result, calls, _ = self.run_release("--publish", config={"existing_tag": True, "wrong_local_tag": True})
        self.assert_failed(result)
        self.assertFalse(any(call["tool"] == "git" and call["args"][0] in ("tag", "push") for call in calls))

    def test_commit_change_during_build_never_pushes(self):
        result, calls, _ = self.run_release("--publish", config={"head_changed": True})
        self.assert_failed(result)
        self.assertIn("commit changed", result.stderr)
        self.assertFalse(any(call["tool"] == "git" and call["args"][0] in ("tag", "push") for call in calls))

    def test_publish_normalizes_tag_and_verifies_remote_object(self):
        for config in ({}, {"version": "1.2.3"}, {"existing_tag": True, "annotated": True}):
            with self.subTest(config=config):
                result, calls, artifacts = self.run_release("--publish", config=config)
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                self.assertIn("Published v1.2.3 (remote tag verified)", result.stdout)
                self.assertNotIn("vv1.2.3", result.stdout)
                self.assert_manifest(artifacts)
                git_calls = [call["args"] for call in calls if call["tool"] == "git"]
                self.assertIn(["push", "origin", "refs/tags/v1.2.3:refs/tags/v1.2.3"], git_calls)
                self.assertIn(["ls-remote", "--exit-code", "--refs", "origin", "refs/tags/v1.2.3"], git_calls)
                if config.get("existing_tag"):
                    self.assertFalse(any(args[0] == "tag" for args in git_calls))


if __name__ == "__main__":
    unittest.main()
