"""Generated fixtures and adversarial mutations for the explicit R19 index."""

import copy
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

from verify_handoff import verify_handoff


class VerifyHandoffTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.base = Path(self.temp.name)
        self.root = self.base / "root"
        self.root.mkdir()
        self.index = self.base / "index.json"
        self.payload = b"sealed handoff\r\nraw bytes\n\x00\xff"
        self.path = self.root / "nested" / "proof.bin"
        self.path.parent.mkdir()
        self.path.write_bytes(self.payload)
        self.record = {"path": "nested/proof.bin", "size": len(self.payload),
                       "sha256": hashlib.sha256(self.payload).hexdigest()}
        self.doc = {"schema_version": 1, "files": [copy.deepcopy(self.record)]}

    def check(self, document=None):
        self.index.write_text(json.dumps(self.doc if document is None else document), encoding="utf-8")
        return verify_handoff(self.index, self.root)

    def rejected(self, document=None, message=None):
        result = self.check(document)
        self.assertFalse(result["valid"], result)
        self.assertTrue(result["errors"], result)
        if message:
            self.assertIn(message, " ".join(result["errors"]))
        return result

    def mutate(self, key, value):
        document = copy.deepcopy(self.doc)
        document["files"][0][key] = value
        return document

    def link(self, link, target, directory=False):
        try:
            link.symlink_to(target, target_is_directory=directory)
        except (OSError, NotImplementedError) as error:
            self.skipTest("symlink creation unavailable: " + str(error))

    def cli(self, *extra):
        script = Path(__file__).with_name("verify_handoff.py")
        return subprocess.run([sys.executable, str(script), "--index", str(self.index),
                               "--root", str(self.root), *extra], capture_output=True, text=True)

    def test_generated_exact_binary_newline_and_unicode_files(self):
        files = []
        for number in range(24):
            payload = bytes(range(number)) + ("fixture %d: λ\r\n\n" % number).encode("utf-8")
            if number == 0:
                payload = b""
            path = "generated/receipt-%02d.bin" % number
            target = self.root / path
            target.parent.mkdir(exist_ok=True)
            target.write_bytes(payload)
            files.append({"path": path, "size": len(payload), "sha256": hashlib.sha256(payload).hexdigest()})
        result = self.check({"schema_version": 1, "files": files})
        self.assertEqual(result, {"valid": True, "files_checked": 24, "errors": []})

    def test_same_size_byte_mutations_fail(self):
        for number in range(24):
            with self.subTest(mutation=number):
                altered = bytearray(self.payload)
                altered[number % len(altered)] ^= number + 1
                self.path.write_bytes(altered)
                self.rejected(message="sha256 mismatch")

    def test_newline_normalization_is_not_allowed(self):
        self.path.write_bytes(self.payload.replace(b"\r\n", b"\n"))
        result = self.rejected(message="sha256 mismatch")
        self.assertIn("size mismatch", " ".join(result["errors"]))

    def test_wrong_but_canonical_hash_rejected(self):
        self.rejected(self.mutate("sha256", "0" * 64), "sha256 mismatch")

    def test_wrong_sizes_rejected(self):
        for size in (0, len(self.payload) - 1, len(self.payload) + 1):
            with self.subTest(size=size):
                self.rejected(self.mutate("size", size), "size mismatch")

    def test_missing_file_rejected(self):
        self.path.unlink()
        result = self.rejected()
        self.assertEqual(result["files_checked"], 0)

    def test_directory_is_not_a_file(self):
        self.rejected(self.mutate("path", "nested"), "regular file")

    def test_noncanonical_sizes_rejected(self):
        for size in (-1, True, False, 1.0, 0.0, "1", None, [], {}):
            with self.subTest(size=size):
                self.rejected(self.mutate("size", size), "size must")

    def test_noncanonical_hashes_rejected(self):
        correct = self.record["sha256"]
        for digest in (correct.upper(), correct + "\n", " " + correct, "0x" + correct,
                       correct[:-1], correct + "0", "g" * 64, 42, None, [], {}):
            with self.subTest(digest=digest):
                self.rejected(self.mutate("sha256", digest), "sha256 must")

    def test_absolute_parent_and_noncanonical_paths_rejected(self):
        paths = ("/tmp/proof", "//server/share", "C:/proof", "C:proof", "C:\\proof",
                 "\\server\\proof", "../proof", "nested/../../proof", "nested/../proof",
                 "./nested/proof.bin", "nested/./proof.bin", "nested//proof.bin", "nested/",
                 "nested\\proof.bin", "nested/proof.bin:stream", "", ".", "..",
                 "nested/proof.bin.", "nested/proof.bin ", "nested/\x00proof", "nested/\nproof",
                 None, 42, [], {})
        for path in paths:
            with self.subTest(path=path):
                self.rejected(self.mutate("path", path))

    def test_duplicate_indexed_paths_rejected(self):
        document = copy.deepcopy(self.doc)
        document["files"].append(copy.deepcopy(self.record))
        self.rejected(document, "duplicate indexed path")

    def test_symlink_escape_file_rejected(self):
        outside = self.base / "outside.bin"
        outside.write_bytes(self.payload)
        self.link(self.root / "escape.bin", outside)
        result = self.rejected(self.mutate("path", "escape.bin"), "symlink escape")
        self.assertEqual(result["files_checked"], 0)

    def test_symlink_escape_directory_rejected(self):
        outside = self.base / "outside"
        outside.mkdir()
        (outside / "proof.bin").write_bytes(self.payload)
        self.link(self.root / "escape", outside, True)
        self.rejected(self.mutate("path", "escape/proof.bin"), "symlink escape")

    def test_internal_symlink_allowed(self):
        self.link(self.root / "alias.bin", self.path)
        self.assertTrue(self.check(self.mutate("path", "alias.bin"))["valid"])

    def test_duplicate_resolved_paths_rejected(self):
        self.link(self.root / "alias.bin", self.path)
        document = copy.deepcopy(self.doc)
        alias = dict(self.record, path="alias.bin")
        document["files"].append(alias)
        self.rejected(document, "duplicate resolved path")

    def test_broken_symlink_rejected(self):
        self.link(self.root / "broken.bin", self.base / "absent")
        self.rejected(self.mutate("path", "broken.bin"))

    def test_symlink_loop_rejected(self):
        self.link(self.root / "loop", self.root / "loop")
        self.rejected(self.mutate("path", "loop"))

    def test_root_must_exist_and_be_directory(self):
        self.check()
        for root in (self.base / "missing-root", self.path):
            with self.subTest(root=str(root)):
                result = verify_handoff(self.index, root)
                self.assertFalse(result["valid"])
                self.assertTrue(result["errors"])

    def test_schema_is_explicit_and_closed(self):
        variants = [[], None, {}, {"schema_version": 1, "files": []},
                    {"schema_version": 1, "files": {}}, {"schema_version": True, "files": [self.record]},
                    {"schema_version": 1.0, "files": [self.record]},
                    {"schema_version": 2, "files": [self.record]}]
        extra = copy.deepcopy(self.doc)
        extra["historical_citations"] = []
        variants.append(extra)
        for document in variants:
            with self.subTest(document=document):
                self.index.write_text(json.dumps(document), encoding="utf-8")
                self.assertFalse(verify_handoff(self.index, self.root)["valid"])

    def test_file_fields_are_exact_and_required(self):
        for key in ("path", "size", "sha256"):
            with self.subTest(missing=key):
                document = copy.deepcopy(self.doc)
                del document["files"][0][key]
                self.rejected(document)
        self.rejected(self.mutate("historical_hash", "0" * 64), "schema fields")
        document = copy.deepcopy(self.doc)
        document["files"] = [None]
        self.rejected(document, "object")

    def test_duplicate_json_members_rejected(self):
        valid = json.dumps(self.doc)
        variants = [valid[:-1] + ', "schema_version": 1}',
                    valid.replace('"size":', '"size": 0, "size":', 1),
                    valid[:-1] + ', "acceptance": {"status":"FAIL","status":"PASS","total":1,"passed":1,"failed":0}}']
        for text in variants:
            with self.subTest(text=text):
                self.index.write_text(text, encoding="utf-8")
                result = verify_handoff(self.index, self.root)
                self.assertFalse(result["valid"])
                self.assertIn("duplicate JSON member", " ".join(result["errors"]))

    def test_malformed_json_and_noncanonical_numbers_rejected(self):
        valid = json.dumps(self.doc)
        variants = ["{", valid + " trailing", valid.replace('"size": ' + str(len(self.payload)), '"size": -0'),
                    valid.replace('"size": ' + str(len(self.payload)), '"size": NaN'),
                    valid.replace('"size": ' + str(len(self.payload)), '"size": Infinity'),
                    valid.replace('"size": ' + str(len(self.payload)), '"size": -Infinity')]
        for text in variants:
            with self.subTest(text=text):
                self.index.write_text(text, encoding="utf-8")
                self.assertFalse(verify_handoff(self.index, self.root)["valid"])

    def test_missing_or_non_utf8_index_rejected(self):
        self.assertFalse(verify_handoff(self.index, self.root)["valid"])
        self.index.write_bytes(b"\xff\xfe")
        self.assertFalse(verify_handoff(self.index, self.root)["valid"])

    def test_generated_consistent_terminal_tallies(self):
        for total in range(1, 13):
            for failed in range(total + 1):
                with self.subTest(total=total, failed=failed):
                    document = copy.deepcopy(self.doc)
                    document["acceptance"] = {"status": "FAIL" if failed else "PASS", "total": total,
                                              "passed": total - failed, "failed": failed}
                    self.assertTrue(self.check(document)["valid"])

    def test_generated_false_pass_tallies_rejected(self):
        for total in range(1, 13):
            for failed in range(1, total + 1):
                with self.subTest(total=total, failed=failed):
                    document = copy.deepcopy(self.doc)
                    document["acceptance"] = {"status": "PASS", "total": total,
                                              "passed": total - failed, "failed": failed}
                    self.rejected(document, "status contradicts")

    def test_malformed_terminal_tallies_rejected(self):
        valid = {"status": "PASS", "total": 1, "passed": 1, "failed": 0}
        tallies = [None, [], {}, dict(valid, status="PENDING"), dict(valid, status="pass"),
                   dict(valid, status="FAIL"), dict(valid, total=0, passed=0), dict(valid, total=2),
                   dict(valid, passed=2), dict(valid, unknown=0)]
        for key in ("total", "passed", "failed"):
            for value in (-1, True, False, 1.0, "1", None):
                tallies.append(dict(valid, **{key: value}))
        for key in valid:
            missing = dict(valid)
            del missing[key]
            tallies.append(missing)
        for tally in tallies:
            with self.subTest(tally=tally):
                document = copy.deepcopy(self.doc)
                document["acceptance"] = tally
                self.rejected(document)

    def test_arbitrary_indexed_json_is_never_interpreted(self):
        opaque = {"history": [{"path": "../missing", "sha256": "obsolete", "status": "PASS", "failed": 8}]}
        payload = json.dumps(opaque).encode("utf-8")
        self.path.write_bytes(payload)
        document = self.mutate("size", len(payload))
        document["files"][0]["sha256"] = hashlib.sha256(payload).hexdigest()
        self.assertTrue(self.check(document)["valid"])

    def test_mixed_missing_and_valid_files_cannot_false_pass(self):
        document = copy.deepcopy(self.doc)
        document["files"].append(dict(self.record, path="missing.bin"))
        result = self.rejected(document)
        self.assertEqual(result["files_checked"], 1)

    def test_cli_pass_json_and_exit_zero(self):
        self.check()
        completed = self.cli()
        self.assertEqual(completed.returncode, 0, completed.stderr)
        self.assertEqual(json.loads(completed.stdout), {"valid": True, "files_checked": 1, "errors": []})
        self.assertEqual(completed.stderr, "")

    def test_cli_wrong_bytes_returns_nonzero_json(self):
        self.check()
        self.path.write_bytes(b"wrong bytes")
        completed = self.cli()
        self.assertEqual(completed.returncode, 1, completed.stderr)
        self.assertFalse(json.loads(completed.stdout)["valid"])
        self.assertEqual(completed.stderr, "")

    def test_cli_false_pass_returns_nonzero_json(self):
        document = copy.deepcopy(self.doc)
        document["acceptance"] = {"status": "PASS", "total": 11, "passed": 3, "failed": 8}
        self.check(document)
        completed = self.cli()
        self.assertEqual(completed.returncode, 1, completed.stderr)
        self.assertFalse(json.loads(completed.stdout)["valid"])
        self.assertEqual(completed.stderr, "")

    def test_cli_requires_explicit_index_and_root(self):
        script = Path(__file__).with_name("verify_handoff.py")
        for args in ([], ["--index", str(self.index)], ["--root", str(self.root)]):
            with self.subTest(args=args):
                completed = subprocess.run([sys.executable, str(script), *args], capture_output=True, text=True)
                self.assertEqual(completed.returncode, 2)


if __name__ == "__main__":
    unittest.main(verbosity=2)
