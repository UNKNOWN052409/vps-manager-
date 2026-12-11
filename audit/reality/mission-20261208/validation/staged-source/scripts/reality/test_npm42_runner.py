"""Fail-fast orchestration contracts; native compilation belongs on the worker."""

import contextlib
import hashlib
import importlib.util
import io
import json
from pathlib import Path
import subprocess
import tempfile
import unittest


SPEC = importlib.util.spec_from_file_location("npm42_runner", Path(__file__).with_name("run_npm42.py"))
RUNNER = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(RUNNER)


class Npm42RunnerContracts(unittest.TestCase):
    def exercise(self, *, failure=None, omitted=None, invalid_provenance=False):
        with tempfile.TemporaryDirectory(prefix="npm42-runner-contract-") as temporary:
            base = Path(temporary)
            root, output = base / "immutable-source", base / "result"
            source = root / "sentry/cmd/agent/main.go"
            source.parent.mkdir(parents=True)
            source.write_bytes(b"native source fixture\n")
            for name in ("npm42-resolver.py", "npm42.test.cjs"):
                target = root / "scripts/reality" / name
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_bytes(b"read-only fixture\n")
            before = {str(item.relative_to(root)): item.read_bytes() for item in root.rglob("*") if item.is_file()}
            calls = []

            def fake_run(argv, **options):
                phase = ("extract", "build", "test")[len(calls)]
                calls.append((phase, argv, dict(options["env"])))
                if phase == failure:
                    return subprocess.CompletedProcess(argv, 23, "", "fixture " + phase + " failure\n")
                stdout = ""
                if phase == "extract":
                    generated = Path(argv[-1])
                    content = b"package main\nfunc main() {}\n"
                    if omitted != "source":
                        generated.write_bytes(content)
                    stdout = json.dumps({
                        "native_sha256": "0" * 64 if invalid_provenance else hashlib.sha256(source.read_bytes()).hexdigest(),
                        "fixture_sha256": hashlib.sha256(content).hexdigest(),
                        "exact_pieces": {"fixture": "offline"},
                    })
                elif phase == "build" and omitted != "binary":
                    resolver = Path(argv[argv.index("-o") + 1])
                    resolver.write_bytes(b"fixture executable\n")
                    resolver.chmod(0o755)
                return subprocess.CompletedProcess(argv, 0, stdout, "")

            with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
                code = RUNNER.run_fixture(root=root, output=output, go="worker-go", node="worker-node", run=fake_run)
            receipt = json.loads((output / "receipt.json").read_text())
            after = {str(item.relative_to(root)): item.read_bytes() for item in root.rglob("*") if item.is_file()}
            self.assertEqual(before, after, "Fixture orchestration must preserve the immutable source tree")
            return code, calls, receipt

    def test_node_receives_extracted_built_fixture_and_offline_build_environment(self):
        code, calls, receipt = self.exercise()
        self.assertEqual(code, 0)
        self.assertEqual(receipt["status"], "passed")
        self.assertEqual([phase for phase, _, _ in calls], ["extract", "build", "test"])
        _, build_argv, build_env = calls[1]
        _, test_argv, test_env = calls[2]
        self.assertEqual(build_argv[0], "worker-go")
        self.assertEqual(test_argv[:2], ["worker-node", "--test"])
        self.assertEqual(test_env["NPM42_RESOLVER"], build_argv[build_argv.index("-o") + 1])
        for key, expected in {"GOTOOLCHAIN": "local", "GOPROXY": "off", "GOSUMDB": "off", "GOWORK": "off", "GO111MODULE": "off", "CGO_ENABLED": "0"}.items():
            self.assertEqual(build_env[key], expected)
        self.assertNotIn("NODE_OPTIONS", test_env)
        self.assertEqual(len(receipt["fixture_binary_sha256"]), 64)

    def test_failed_prerequisite_stops_without_retry_or_node_launch(self):
        for phase, expected in (("extract", ["extract"]), ("build", ["extract", "build"]), ("test", ["extract", "build", "test"])):
            with self.subTest(phase=phase):
                code, calls, receipt = self.exercise(failure=phase)
                self.assertEqual(code, 23)
                self.assertEqual([item[0] for item in calls], expected)
                self.assertEqual(receipt["status"], "failed")
                self.assertEqual(receipt["exit_code"], 23)

    def test_success_exit_without_fixture_output_cannot_start_tests(self):
        for omitted, phases in (("source", ["extract"]), ("binary", ["extract", "build"])):
            with self.subTest(omitted=omitted):
                code, calls, receipt = self.exercise(omitted=omitted)
                self.assertNotEqual(code, 0)
                self.assertEqual([item[0] for item in calls], phases)
                self.assertIn("error", receipt)

    def test_invalid_extraction_provenance_cannot_start_build_or_tests(self):
        code, calls, receipt = self.exercise(invalid_provenance=True)
        self.assertNotEqual(code, 0)
        self.assertEqual([item[0] for item in calls], ["extract"])
        self.assertIn("provenance", receipt["error"])

    def test_output_inside_source_or_existing_output_is_refused(self):
        with tempfile.TemporaryDirectory(prefix="npm42-output-contract-") as temporary:
            root = Path(temporary) / "source"
            root.mkdir()
            output = Path(temporary) / "existing-result"
            output.mkdir()
            evidence = output / "keep.txt"
            evidence.write_text("prior evidence")
            with self.assertRaises(ValueError):
                RUNNER.run_fixture(root=root, output=root / "result", go="unused", node="unused")
            self.assertEqual(list(root.iterdir()), [])
            with self.assertRaises(FileExistsError):
                RUNNER.run_fixture(root=root, output=output, go="unused", node="unused")
            self.assertEqual(evidence.read_text(), "prior evidence")


if __name__ == "__main__":
    unittest.main()
