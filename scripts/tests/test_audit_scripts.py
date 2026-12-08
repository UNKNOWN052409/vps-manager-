"""Compiler smoke check for cluster-only Python tooling; executes no script body."""
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]

class AuditScriptSyntax(unittest.TestCase):
    def test_all_repository_check_and_audit_scripts_compile(self):
        scripts = [ROOT / 'scripts/check.py', *(ROOT / 'scripts/audit').glob('*.py')]
        self.assertGreater(len(scripts), 1)
        for script in sorted(scripts):
            with self.subTest(script=script.relative_to(ROOT).as_posix()):
                compile(script.read_bytes(), str(script), 'exec', dont_inherit=True)

if __name__ == '__main__':
    unittest.main()
