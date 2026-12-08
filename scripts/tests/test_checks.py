import contextlib
import importlib.util
import io
import json
import os
from pathlib import Path
import random
import sys
import tempfile
import unittest
from unittest.mock import patch

SPEC = importlib.util.spec_from_file_location("repo_check", Path(__file__).parents[1] / "check.py")
check = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(check)


class RepositoryContracts(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)

    def make_workspace(self, modules=("one", "nested/two")):
        self.root.joinpath("go.work").write_text("go 1.26.3\nuse (\n" +
                                                "\n".join("./" + m for m in modules) + "\n)\n")
        for name in modules:
            module = self.root / name
            module.mkdir(parents=True, exist_ok=True)
            (module / "go.mod").write_text("module example.com/" + name + "\n")
            # Real subprocesses exercise aggregate exit handling, independent of Go.
            program = ("import os, sys\n"
                       "from pathlib import Path\n"
                       "Path('visited').write_text(' '.join(sys.argv[1:]))\n"
                       "sys.exit(9 if Path.cwd().name == os.getenv('FAIL_MODULE') else 0)\n")
            for action in ("build", "test", "vet"):
                (module / action).write_text(program)

    def invoke(self, *args):
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
            return check.main([*args, "--root", str(self.root)])

    def test_a_failing_module_cannot_be_hidden_by_successful_siblings(self):
        self.make_workspace()
        with patch.dict(os.environ, {"GO": sys.executable, "FAIL_MODULE": "two"}):
            self.assertEqual(self.invoke("test", "--jobs", "2"), 1)
        self.assertTrue((self.root / "one/visited").exists())
        self.assertTrue((self.root / "nested/two/visited").exists())

    def test_missing_tool_is_a_failure(self):
        self.make_workspace()
        with patch.dict(os.environ, {"GO": str(self.root / "missing-go")}):
            self.assertEqual(self.invoke("build"), 1)

    def test_source_directory_names_do_not_skip_builds(self):
        self.make_workspace()
        with patch.dict(os.environ, {"GO": sys.executable, "FAIL_MODULE": ""}):
            self.assertEqual(self.invoke("build"), 0)
        for module in ("one", "nested/two"):
            self.assertTrue((self.root / module / "visited").exists())

    def test_fresh_race_mode_reaches_every_test_process(self):
        self.make_workspace()
        report = self.root / "results/checks.json"
        with patch.dict(os.environ, {"GO": sys.executable, "FAIL_MODULE": ""}):
            self.assertEqual(self.invoke("test", "--fresh", "--race", "--report", str(report)), 0)
        self.assertEqual(len(json.loads(report.read_text())["results"]), 2)
        for module in ("one", "nested/two"):
            flags = (self.root / module / "visited").read_text().split()
            self.assertIn("-count=1", flags)
            self.assertIn("-race", flags)

    def test_generated_workspaces_run_each_declared_module_once(self):
        rng = random.Random(54725)
        for _ in range(25):
            modules = ["pkg" + str(n) for n in rng.sample(range(100), rng.randint(1, 8))]
            self.make_workspace(modules)
            version, actual = check.workspace(self.root)
            self.assertEqual(version, "1.26.3")
            self.assertEqual(actual, modules)

    def test_workspace_cannot_execute_outside_its_root(self):
        for value in ("../escape", "../../escape", str(self.root.parent / "escape")):
            self.root.joinpath("go.work").write_text(f"go 1.26.3\nuse (\n{value}\n)\n")
            with self.assertRaises(ValueError):
                check.workspace(self.root)

    def test_duplicate_and_empty_module_sets_are_rejected(self):
        self.make_workspace(("one",))
        for content in ("use (\n)", "use (\n./one\n./one\n)"):
            self.root.joinpath("go.work").write_text("go 1.26.3\n" + content)
            with self.assertRaises(ValueError):
                check.workspace(self.root)

    def make_policy(self):
        (self.root / "audit/context").mkdir(parents=True)
        (self.root / ".github/workflows").mkdir(parents=True)
        (self.root / "audit/context/policy.json").write_text(json.dumps({
            "instruction_byte_limits": {"AGENTS.md": 20},
            "total_instruction_bytes": 20, "retired_restatements": ["INTERFACES.md"]}))
        for name in ("ci.yml", "release.yml"):
            (self.root / ".github/workflows" / name).write_text("go-version-file: go.work\n")

    def test_swallowed_gate_failures_are_rejected(self):
        self.make_policy()
        for bypass in ("run: go test ./... || echo skipped", "continue-on-error: true",
                       "run: govulncheck ./... || true"):
            (self.root / ".github/workflows/ci.yml").write_text("go-version-file: go.work\n" + bypass)
            self.assertTrue(any("suppressed" in e for e in check.policy_errors(self.root)))

    def test_instruction_growth_and_retired_contract_copies_are_rejected(self):
        self.make_policy()
        (self.root / "AGENTS.md").write_text("x" * 21)
        (self.root / "INTERFACES.md").write_text("duplicated types")
        errors = check.policy_errors(self.root)
        self.assertTrue(any("exceeds" in e for e in errors))
        self.assertTrue(any("retired" in e for e in errors))

    def test_nested_rules_and_skills_cannot_bypass_context_budget(self):
        self.make_policy()
        for name in ("nexus/AGENTS.md", ".cursor/rules/hidden.mdc", "nexus/.cursor/rules/nested.mdc", ".agents/skills/a/SKILL.md"):
            file = self.root / name
            file.parent.mkdir(parents=True, exist_ok=True)
            file.write_text("additional instructions")
        errors = check.policy_errors(self.root)
        for name in ("nexus/AGENTS.md", ".cursor/rules/hidden.mdc", ".agents/skills/a/SKILL.md"):
            self.assertTrue(any(name + ":" in error for error in errors))

    def test_retired_packages_cannot_return_unchecked(self):
        self.make_policy()
        policy_file = self.root / "audit/context/policy.json"
        policy = json.loads(policy_file.read_text())
        policy["retired_code_paths"] = ["one/internal/retired"]
        policy_file.write_text(json.dumps(policy))
        directory = self.root / "one/internal/retired"
        directory.mkdir(parents=True)
        (directory / "implementation.go").write_text("package retired\n")
        self.assertTrue(any("retired unused package" in error for error in check.policy_errors(self.root)))

    def test_dependency_and_nested_checkout_instructions_are_not_local_policy(self):
        self.make_policy()
        for name in ("node_modules/a/AGENTS.md", ".claude/worktrees/old/CLAUDE.md", "wireguard-go/AGENTS.md"):
            file = self.root / name
            file.parent.mkdir(parents=True, exist_ok=True)
            file.write_text("third-party instructions")
        self.assertEqual(check.policy_errors(self.root), [])


if __name__ == "__main__":
    unittest.main()
