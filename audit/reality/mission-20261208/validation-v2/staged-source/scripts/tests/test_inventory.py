"""Contracts for the stdlib inventory API; import by file path for discovery."""

import contextlib
import importlib.util
import io
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch


SPEC = importlib.util.spec_from_file_location(
    "repository_inventory_under_test",
    Path(__file__).resolve().parents[1] / "audit" / "inventory.py",
)
inventory = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(inventory)


class InventoryContracts(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name).resolve()

    def write(self, relative, content):
        path = self.root / relative
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(content.encode("utf-8") if isinstance(content, str) else content)
        return path

    def invoke(self, *arguments, root=None):
        stdout, stderr = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
            status = inventory.main([
                "--root", str(root if root is not None else self.root),
                "--metadata-only", *arguments,
            ])
        return status, stdout.getvalue(), stderr.getvalue()

    def snapshot(self, existing=None):
        manifest, contents = inventory.build_inventory(self.root)
        claims = inventory.build_claims(
            self.root, manifest, contents, {} if existing is None else existing,
        )
        return manifest, contents, claims

    def block_with_text(self, claims, text):
        return next(
            block
            for document in claims["documents"]
            for block in document["blocks"]
            if claims["texts"][block["text_id"]] == text
        )

    def test_nonempty_lines_and_assertive_headings_are_retained(self):
        lines = [
            "# Overview", "", "# Mandatory checks", "",
            "## All checks passed", "", "### All checks PASS", "",
            "#### 95% coverage", "", "##### Never hide failures", "",
            "A paragraph with a", "continuation line.", "",
            "- First instruction", "  continued instruction", "- Second instruction", "",
            "| Check | Result |", "| --- | --- |", "| build | passed |", "",
            "---", "", "~~~text", "# Mandatory text inside a fence", "", "~~~", "",
            "~~~~python", "print('unterminated fence')",
        ]
        self.write("AGENTS.md", "\ufeff" + "\r\n".join(lines) + "\r\n")
        manifest, contents, claims = self.snapshot()
        self.assertEqual(manifest["scan_errors"], [])
        document, = claims["documents"]
        covered = [0] * len(lines)
        kinds = set()
        for block in document["blocks"]:
            start, end = block["line_start"], block["line_end"]
            self.assertGreaterEqual(start, 1)
            self.assertGreaterEqual(end, start)
            self.assertLessEqual(end, len(lines))
            self.assertEqual(claims["texts"][block["text_id"]], "\n".join(lines[start - 1:end]))
            kinds.add(block["kind"])
            for offset in range(start - 1, end):
                covered[offset] += 1
        for number, line in enumerate(lines, 1):
            if line.strip():
                self.assertEqual(covered[number - 1], 1, "unaccounted or repeated line %d" % number)
        self.assertEqual(document["nonempty_lines"], sum(bool(line.strip()) for line in lines))
        self.assertEqual(document["line_coverage"], "complete")
        self.assertTrue(claims["summary"]["all_nonempty_lines_segmented"])
        self.assertEqual(kinds, {
            "heading", "paragraph", "list-item", "table-row", "table-separator",
            "separator", "fenced-block",
        })
        self.assertFalse(self.block_with_text(claims, "# Overview")["is_claim"])
        for heading in (
            "# Mandatory checks", "## All checks passed", "### All checks PASS",
            "#### 95% coverage", "##### Never hide failures",
        ):
            with self.subTest(heading=heading):
                block = self.block_with_text(claims, heading)
                self.assertTrue(block["is_claim"], "assertive heading classified as structural: " + heading)
                self.assertIn(block["category"], inventory.CATEGORIES)

    def test_reviews_require_matching_document_and_fresh_source_bytes(self):
        original = "# Overview\n\nSurrounding note.\n\nNever hide failures.\n"
        self.write("AGENTS.md", original)
        source = self.write("src/worker.py", "raise RuntimeError('failure')\n")
        manifest, contents, existing = self.snapshot()
        reviewed = self.block_with_text(existing, "Never hide failures.")
        reviewed.update({
            "review_status": "source-inspected",
            "classification_rule": "manual-block-review",
            "reason": "Reviewed against the fixture source.",
            "evidence_ids": ["worker-source"],
        })
        existing["evidence"] = [{
            "id": "worker-source", "path": "src/worker.py",
            "sha256": inventory.digest(source.read_bytes()),
        }]
        def regenerate():
            # build_claims refreshes evidence in place: give each run an independent input.
            previous = json.loads(inventory.encode_json(existing))
            return inventory.build_claims(self.root, manifest, contents, previous)

        first, second = regenerate(), regenerate()
        self.assertEqual(inventory.encode_json(first), inventory.encode_json(second))
        self.assertEqual(self.block_with_text(first, "Never hide failures."), reviewed)
        self.assertEqual(first["evidence"][0]["freshness"], "matches-inspected-bytes")

        # Unrelated text changes the document hash even with identical block IDs.
        self.write("AGENTS.md", original.replace("Surrounding note.", "Unrelated note changed."))
        changed_manifest, _, changed = self.snapshot(json.loads(inventory.encode_json(existing)))
        changed_block = self.block_with_text(changed, "Never hide failures.")
        self.assertEqual(changed_block["id"], reviewed["id"])
        self.assertEqual(changed_block["text_id"], reviewed["text_id"])
        self.assertNotEqual(changed_manifest["files"][0]["sha256"], manifest["files"][0]["sha256"])
        self.assertEqual(changed_block["review_status"], "heuristic-unreviewed")
        self.assertNotIn("reason", changed_block)

        self.write("AGENTS.md", original)
        for content in (b"raise ValueError('changed')\n", None):
            with self.subTest(source_missing=content is None):
                if content is None:
                    source.unlink()
                else:
                    source.write_bytes(content)
                stale = regenerate()
                block = self.block_with_text(stale, "Never hide failures.")
                self.assertEqual(block["review_status"], "stale-source-review")
                self.assertEqual(block["assertion_status"], "requires-reinspection")
                self.assertEqual(stale["evidence"][0]["freshness"], "stale-or-missing")
                self.assertEqual(stale["evidence"][0]["current_sha256"],
                                 None if content is None else inventory.digest(content))

    def test_cli_reports_parse_decode_and_read_errors(self):
        claims_path = self.write("malformed/audit/context/claims.json", "{ broken JSON\n")
        self.write("malformed/AGENTS.md", "Never hide errors.\n")
        before = claims_path.read_bytes()
        status, stdout, stderr = self.invoke(root=self.root / "malformed")
        self.assertEqual(status, 2)
        self.assertEqual(stdout, "")
        self.assertIn("JSONDecodeError:", stderr)
        self.assertEqual(claims_path.read_bytes(), before)
        self.assertFalse((claims_path.parent / "inventory.json").exists())

        self.write("decode/AGENTS.md", b"\xff\xfeinvalid UTF-8\n")
        status, stdout, stderr = self.invoke(root=self.root / "decode")
        self.assertEqual(status, 2)
        self.assertEqual(stderr, "")
        self.assertEqual(json.loads(stdout)["scan_errors"], [
            {"path": "AGENTS.md", "error": "UnicodeDecodeError"},
        ])

        unreadable = self.write("read/AGENTS.md", "Never hide errors.\n")
        read_bytes = Path.read_bytes
        def fail_target_read(path):
            if path == unreadable:
                raise PermissionError("fixture denies this document read")
            return read_bytes(path)

        with patch.object(Path, "read_bytes", fail_target_read):
            status, stdout, stderr = self.invoke(root=self.root / "read")
        self.assertEqual(status, 2)
        self.assertEqual(stderr, "")
        self.assertEqual(json.loads(stdout)["scan_errors"], [
            {"path": "AGENTS.md", "error": "PermissionError"},
        ])

    def test_cli_check_reports_staleness_without_writing(self):
        self.write("AGENTS.md", "Never hide failures.\n")
        outputs = [self.root / "audit/context" / name
                   for name in ("inventory.json", "claims.json")]
        status, stdout, stderr = self.invoke("--check")
        self.assertEqual((status, stderr), (1, ""))
        self.assertEqual(json.loads(stdout)["stale_outputs"], [path.name for path in outputs])
        self.assertFalse(any(path.exists() for path in outputs))

        status, stdout, stderr = self.invoke()
        self.assertEqual((status, stderr), (0, ""))
        self.assertEqual(json.loads(stdout)["scan_errors"], [])
        before = [path.read_bytes() for path in outputs]
        status, stdout, stderr = self.invoke("--check")
        self.assertEqual((status, stderr), (0, ""))
        self.assertEqual(json.loads(stdout)["stale_outputs"], [])
        self.assertEqual([path.read_bytes() for path in outputs], before)

        self.write("AGENTS.md", "Never discard failures without review.\n")
        status, stdout, stderr = self.invoke("--check")
        self.assertEqual((status, stderr), (1, ""))
        self.assertEqual(json.loads(stdout)["stale_outputs"], [path.name for path in outputs])
        self.assertEqual([path.read_bytes() for path in outputs], before)

    def test_nested_checkouts_are_separate_from_active_instruction_totals(self):
        active = b"Root instructions.\n"
        self.write("AGENTS.md", active)
        self.write(".agents/skills/local/SKILL.md", "Local skill.\n")
        self.write(".gitignore", ".claude/\n")
        nested = ".claude/worktrees/snapshot"
        self.write(nested + "/.git", "gitdir: ../../../../missing-owner\n")
        self.write(nested + "/AGENTS.md", "Nested instructions.\n")
        self.write(nested + "/.agents/skills/nested/SKILL.md", "Nested skill.\n")
        self.write("vendor/snapshot/CLAUDE.md", "Other checkout instructions.\n")
        (self.root / "vendor/snapshot/.git").mkdir()
        self.write("node_modules/dependency/AGENTS.md", "Dependency instructions.\n")
        manifest, _, claims = self.snapshot()
        rows = {row["path"]: row for row in manifest["files"]}
        self.assertEqual(manifest["scan_errors"], [])
        self.assertEqual(manifest["summary"]["by_location"], {
            "active-checkout": 2, "nested-worktree": 2, "nested-repository": 1,
        })
        self.assertEqual(manifest["summary"]["active_checkout_files"], 2)
        self.assertEqual(manifest["summary"]["active_entrypoint_bytes"], len(active))
        self.assertEqual(manifest["summary"]["repository_skill_paths"], [
            ".agents/skills/local/SKILL.md",
        ])
        for relative in ("AGENTS.md", ".agents/skills/nested/SKILL.md"):
            with self.subTest(nested_document=relative):
                row = rows[nested + "/" + relative]
                self.assertEqual(row["owner_root"], nested)
                self.assertEqual(row["owner_path"], relative)
                self.assertEqual(row["location"], "nested-worktree")
                self.assertEqual(row["root_git_state"], "nested-checkout-ignored")
        self.assertEqual(rows["vendor/snapshot/CLAUDE.md"]["location"], "nested-repository")
        self.assertNotIn("node_modules/dependency/AGENTS.md", rows)
        self.assertEqual({document["path"] for document in claims["documents"]}, set(rows))


if __name__ == "__main__":
    unittest.main()
