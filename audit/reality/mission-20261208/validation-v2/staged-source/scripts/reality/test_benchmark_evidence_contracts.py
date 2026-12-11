"""Prevent known false-positive evidence from re-entering the ceiling harness."""
import ast
from pathlib import Path
import unittest


SOURCE = Path(__file__).resolve().parents[2] / "ml-engine/test/bench_ceiling.py"


class BenchmarkEvidenceTests(unittest.TestCase):
    def setUp(self):
        self.source = SOURCE.read_text(encoding="utf-8-sig")
        self.tree = ast.parse(self.source)

    def test_no_unconditional_pass_or_projection_as_measurement(self):
        for call in ast.walk(self.tree):
            if not isinstance(call, ast.Call) or not isinstance(call.func, ast.Name):
                continue
            if call.func.id == "check":
                self.assertGreaterEqual(len(call.args), 2)
                self.assertFalse(isinstance(call.args[1], ast.Constant) and
                                 call.args[1].value is True,
                                 "a literal True cannot establish a measured result")
                if isinstance(call.args[0], ast.Constant):
                    self.assertNotIn(call.args[0].value, (
                        "adapter_memory_mb", "inference_01core_20tokens"))

    def test_verdict_cannot_succeed_with_failed_or_unmeasured_dimensions(self):
        # Evaluate only the actual exit predicate, independently of numpy imports.
        exit_call = next(node for node in ast.walk(self.tree)
                         if isinstance(node, ast.Call) and isinstance(node.func, ast.Attribute)
                         and isinstance(node.func.value, ast.Name)
                         and node.func.value.id == "sys" and node.func.attr == "exit")
        code = compile(ast.Expression(exit_call.args[0]), str(SOURCE), "eval")
        for total, failed, warned, expected in [(0, 0, 0, 1), (20, 0, 0, 0),
                                                (20, 1, 0, 1), (20, 0, 1, 1)]:
            self.assertEqual(eval(code, {"__builtins__": {}}, {
                "verdict": {"total": total, "fail": failed, "warn": warned, "score": 100}
            }), expected)


if __name__ == "__main__":
    unittest.main()
