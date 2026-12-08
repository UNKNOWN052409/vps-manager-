#!/usr/bin/env python3
"""Execute each standalone scanner against disposable adversarial Go inputs.

SCANNER_BINARY selects an already compiled scanner for distributed shards.
Without it, this suite compiles all three source files individually. These
commands deliberately remain standalone programs, not a shared Go package.
"""

import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest
from unittest import mock


class ScannerContracts(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.build_directory = tempfile.TemporaryDirectory(prefix="scanner-contracts-")
        cls.addClassCleanup(cls.build_directory.cleanup)
        cls.binaries = []
        selected = os.environ.get("SCANNER_BINARY")
        if selected:
            cls.binaries = [Path(selected).resolve(strict=True)]
            return
        compiler = shutil.which("go")
        if not compiler:
            raise RuntimeError("Go compiler required; scanner contracts cannot be skipped")
        repository = Path(__file__).resolve().parents[2]
        source = repository / "vault" / "audit"
        if os.environ.get("SCANNER_PREIMAGE") == "1":
            source = repository / "audit" / "reality" / "raw" / "scanner29" / "preimage"
        if os.environ.get("SCANNER_ATTEMPT03") == "1":
            source = repository / "audit" / "reality" / "raw" / "scanner29" / "attempt03-preimage"
        names = ("scanner.go", "scanner_v2.go", "scanner_v3.go")
        variant = os.environ.get("SCANNER_VARIANT")
        if variant is not None:
            if variant not in ("0", "1", "2"):
                raise ValueError("SCANNER_VARIANT must be 0, 1, or 2")
            names = (names[int(variant)],)
        for name in names:
            output = Path(cls.build_directory.name) / name.removesuffix(".go")
            subprocess.run(
                [compiler, "build", "-o", str(output), str(source / name)],
                env={**os.environ, "GOWORK": "off"},
                check=True, capture_output=True, text=True, timeout=180,
            )
            cls.binaries.append(output)

    def invoke(self, binary, root, cwd):
        return subprocess.run(
            [str(binary), str(root)], cwd=cwd, capture_output=True,
            text=True, timeout=15,
        )

    def test_findings_include_filename_for_all_root_forms(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder, "requested")
            root.mkdir()
            root.joinpath("finding.go").write_text(
                "package sample\ntype mock struct{}\nvar callback = func() {}\n", encoding="utf-8"
            )
            for binary in self.binaries:
                for args, cwd in (([], root), (["requested"], folder), ([str(root)], folder)):
                    with self.subTest(scanner=binary.name, args=args):
                        result = subprocess.run(
                            [str(binary), *args], cwd=cwd, capture_output=True,
                            text=True, timeout=15,
                        )
                        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                        self.assertIn("finding.go:2", result.stdout)

    def test_directory_symlink_is_reported_incomplete(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder, "requested")
            root.mkdir()
            outside = Path(folder, "outside")
            outside.mkdir()
            outside.joinpath("positive.go").write_text(
                "package sample\nvar callback = func() {}\n", encoding="utf-8"
            )
            root.joinpath("linked").symlink_to(outside, target_is_directory=True)
            for binary in self.binaries:
                with self.subTest(scanner=binary.name):
                    result = self.invoke(binary, root, folder)
                    self.assertEqual(result.returncode, 2, result.stdout + result.stderr)
                    self.assertIn("SCAN_STATUS=INCOMPLETE", result.stdout)
                    self.assertIn("candidates=0 scanned=0 failed=1", result.stdout)
                    self.assertIn("symbolic link not followed", result.stderr)

    def test_failed_class_setup_cleans_temp_directory(self):
        class MissingBinary(ScannerContracts):
            pass

        with tempfile.TemporaryDirectory() as folder:
            with mock.patch.dict(os.environ, {"SCANNER_BINARY": str(Path(folder, "absent"))}):
                with mock.patch.object(tempfile, "tempdir", folder):
                    result = unittest.TestResult()
                    unittest.TestSuite([
                        MissingBinary("test_missing_root_is_incomplete")
                    ]).run(result)
            self.assertEqual(len(result.errors), 1)
            self.assertIn("FileNotFoundError", result.errors[0][1])
            self.assertEqual(list(Path(folder).iterdir()), [])

    def test_missing_root_is_incomplete(self):
        with tempfile.TemporaryDirectory() as folder:
            for binary in self.binaries:
                with self.subTest(scanner=binary.name):
                    result = self.invoke(binary, Path(folder) / "absent", folder)
                    self.assertEqual(result.returncode, 2, result.stdout + result.stderr)
                    self.assertIn("SCAN_STATUS=INCOMPLETE", result.stdout)
                    self.assertTrue(result.stderr)

    def test_parse_error_is_incomplete(self):
        with tempfile.TemporaryDirectory() as folder:
            Path(folder, "broken.go").write_text("package sample\nfunc (", encoding="utf-8")
            for binary in self.binaries:
                with self.subTest(scanner=binary.name):
                    result = self.invoke(binary, folder, folder)
                    self.assertEqual(result.returncode, 2, result.stdout + result.stderr)
                    self.assertIn("candidates=1 scanned=0 failed=1", result.stdout)

    def test_discovered_root_is_used_instead_of_cwd(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder, "requested")
            root.mkdir()
            root.joinpath("target.go").write_text(
                "package sample\ntype bridgeTarget struct{}\n", encoding="utf-8"
            )
            Path(folder, "target.go").write_text("invalid CWD source", encoding="utf-8")
            for binary in self.binaries:
                with self.subTest(scanner=binary.name):
                    result = self.invoke(binary, root, folder)
                    self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                    self.assertIn("candidates=1 scanned=1 failed=0", result.stdout)
                    if binary.name.endswith("v3"):
                        self.assertIn("bridgeTarget", result.stdout)

    def test_interface_typed_function_does_not_panic(self):
        with tempfile.TemporaryDirectory() as folder:
            Path(folder, "callback.go").write_text(
                "package sample\nvar callback interface{} = func() {}\n",
                encoding="utf-8",
            )
            for binary in self.binaries:
                with self.subTest(scanner=binary.name):
                    result = self.invoke(binary, folder, folder)
                    self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                    self.assertNotIn("panic:", result.stderr)

    def test_success_literal_does_not_assert_always_success(self):
        with tempfile.TemporaryDirectory() as folder:
            Path(folder, "branch.go").write_text(
                "package sample\ntype Result struct { Success bool }\n"
                "func work(err error) Result {\n"
                " if err != nil { return Result{Success: false} }\n"
                " return Result{Success: true}\n}\n", encoding="utf-8",
            )
            for binary in self.binaries:
                with self.subTest(scanner=binary.name):
                    result = self.invoke(binary, folder, folder)
                    self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                    self.assertNotIn("always returns Success: true", result.stdout)
                    self.assertIn("review candidates", result.stdout)

    def test_exclusions_match_directory_components(self):
        with tempfile.TemporaryDirectory() as folder:
            for name in (".git", "my.git-source", "node_modules", "node_modules_extra"):
                directory = Path(folder, name)
                directory.mkdir()
                directory.joinpath("input.go").write_text(
                    "this is excluded" if name in (".git", "node_modules") else "package sample\n",
                    encoding="utf-8",
                )
            for binary in self.binaries:
                with self.subTest(scanner=binary.name):
                    result = self.invoke(binary, folder, folder)
                    self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                    self.assertIn("candidates=2 scanned=2 failed=0 excluded_dirs=2", result.stdout)

    def test_go_symlink_is_reported_incomplete(self):
        with tempfile.TemporaryDirectory() as folder:
            Path(folder, "outside.go").symlink_to("missing-target")
            for binary in self.binaries:
                with self.subTest(scanner=binary.name):
                    result = self.invoke(binary, folder, folder)
                    self.assertEqual(result.returncode, 2, result.stdout + result.stderr)
                    self.assertIn("candidates=1 scanned=0 failed=1", result.stdout)

    def test_root_file_is_rejected(self):
        with tempfile.TemporaryDirectory() as folder:
            source = Path(folder, "input.go")
            source.write_text("package sample\n", encoding="utf-8")
            for binary in self.binaries:
                with self.subTest(scanner=binary.name):
                    result = self.invoke(binary, source, folder)
                    self.assertEqual(result.returncode, 2, result.stdout + result.stderr)
                    self.assertIn("SCAN_STATUS=INCOMPLETE", result.stdout)


if __name__ == "__main__":
    unittest.main()
