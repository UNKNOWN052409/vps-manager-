#!/usr/bin/env python3
"""Disposable compiler/runtime properties for the two historical log migrations.

Supports standard unittest discovery with repository helpers and an existing Go
compiler, or explicit --helpers-dir/--evidence-dir/--go arguments. Never invokes
a migration main() or traverses its historical repository targets. Only temporary
Go files are transformed. --legacy permits the documented preimage adapters for
causal red: internal definition-only loading and server path retargeting.
"""
import argparse
import ast
import contextlib
import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import time
import unittest
from unittest import mock

HELPERS = None
EVIDENCE = None
GO = None
LEGACY = False
EVENTS = []


def digest(data):
    return hashlib.sha256(data).hexdigest()


def invoke(argv, cwd):
    started = time.monotonic()
    env = dict(os.environ, GOWORK='off', GO111MODULE='off', GOMAXPROCS='2', GOFLAGS='-p=2')
    result = subprocess.run([str(a) for a in argv], cwd=cwd, env=env,
                            capture_output=True, text=True, timeout=60)
    return dict(argv=[str(a) for a in argv], exit_code=result.returncode,
                stdout=result.stdout, stderr=result.stderr,
                seconds=time.monotonic() - started)


def transform(helper, fixture):
    source = (HELPERS / helper).read_text(encoding='utf-8')
    tree = ast.parse(source, filename=helper)
    namespace = {'__name__': 'r22_imported_helper', '__file__': str(HELPERS / helper)}
    adapter = 'normal guarded module import'
    if LEGACY and helper == '_migrate_internal_log.py':
        # Preserve exact original function bodies, excluding unsafe module entrypoint.
        tree.body = [node for node in tree.body
                     if isinstance(node, (ast.Import, ast.ImportFrom, ast.FunctionDef))
                     or (isinstance(node, ast.Assign) and any(
                         isinstance(t, ast.Name) and t.id == 'ROOT' for t in node.targets))]
        adapter = 'legacy internal: definition-only AST projection; function bodies unchanged'
    elif LEGACY and helper == '_migrate_log_srv.py':
        assignments = [node for node in tree.body if isinstance(node, ast.Assign)
                       and len(node.targets) == 1 and isinstance(node.targets[0], ast.Name)
                       and node.targets[0].id == 'path']
        if len(assignments) != 1:
            raise AssertionError('unexpected legacy server path binding')
        assignments[0].value = ast.Constant(str(fixture))
        ast.fix_missing_locations(tree)
        adapter = 'legacy server: only hardcoded path assignment retargeted to disposable fixture'
    output = io.StringIO()
    with contextlib.redirect_stdout(output):
        exec(compile(tree, str(HELPERS / helper), 'exec'), namespace)
        if helper == '_migrate_internal_log.py':
            namespace['convert_simple'](str(fixture))
        elif not LEGACY:
            namespace['convert_file'](str(fixture))
    return dict(adapter=adapter, stdout=output.getvalue())


class LogMigrationProperties(unittest.TestCase):
    def fixture(self, name, source, helper, fatal=False, balance_control=False):
        record = dict(name=name, helper=helper, input_go=source,
                      input_sha256=digest(source.encode()), balance_only_control=balance_control)
        EVENTS.append(record)
        with tempfile.TemporaryDirectory(prefix='r22-log-fixture-') as directory:
            work = Path(directory)
            fixture = work / 'main.go'
            binary = work / 'fixture'
            fixture.write_text(source, encoding='utf-8')
            record['before_compile'] = invoke([GO, 'build', '-o', binary, fixture], work)
            self.assertEqual(record['before_compile']['exit_code'], 0, record['before_compile'])
            record['transform'] = transform(helper, fixture)
            result = fixture.read_text(encoding='utf-8')
            record['raw_transformed_go'] = result
            if balance_control and LEGACY:
                broken = 'slog.Error(fmt.Sprintf("fatal value=%d", compute())'
                self.assertEqual(result.count(broken), 1)
                result = result.replace(broken, broken + ')', 1)
                record['control_edit'] = 'one extra closing parenthesis only; no exit/import repair'
                fixture.write_text(result, encoding='utf-8')
            record['transformed_go'] = result
            record['transformed_sha256'] = digest(result.encode())
            record['after_compile'] = invoke([GO, 'build', '-o', binary, fixture], work)
            self.assertEqual(record['after_compile']['exit_code'], 0, record['after_compile'])
            record['run'] = invoke([binary], work)
            self.assertEqual(record['run']['exit_code'], 1 if fatal else 0, record['run'])
            if fatal:
                combined = record['run']['stdout'] + record['run']['stderr']
                self.assertNotIn('AFTER_FATAL', combined)
                self.assertNotIn('DEFER_RAN', combined)
                self.assertIn('fatal value=37', combined)
                self.assertEqual(combined.count('ARG_ONCE'), 1)
            return result, record

    def test_internal_removes_unused_log_import(self):
        self.fixture('internal_unused_log_block', '''package main
import (
    "log"
)
func main() {
    log.Println("started")
}
''', '_migrate_internal_log.py')

    def test_internal_ignores_slog_and_literal_comment_lookalikes(self):
        self.fixture('internal_selector_lookalikes', '''package main
import (
    "fmt"
    "log"
    "log/slog"
)
func main() {
    slog.Info("already structured")
    // log.Print is only a comment, not a package use.
    fmt.Println("log.Printf is only text")
    log.Printf("started id=%d", 7)
}
''', '_migrate_internal_log.py')

    def test_internal_keeps_real_log_type(self):
        result, _ = self.fixture('internal_retained_log_type', '''package main
import (
    "log"
)
var logger *log.Logger
func main() {
    _ = logger
    log.Println("started")
}
''', '_migrate_internal_log.py')
        self.assertIn('"log"', result)

    def test_internal_supports_single_import(self):
        self.fixture('internal_single_import', '''package main
import "log"
func main() {
    log.Print("started")
}
''', '_migrate_internal_log.py')

    @staticmethod
    def fatal_source(extra_imports='', prefix=''):
        return '''package main
import (
    "fmt"
    "log"
''' + extra_imports + ''')
func compute() int { fmt.Println("ARG_ONCE"); return 37 }
func main() {
    defer fmt.Println("DEFER_RAN")
''' + prefix + '''    log.Fatalf("fatal value=%d", compute())
    fmt.Println("AFTER_FATAL")
}
'''

    def test_server_fatalf_compiles_and_exits_without_running_defers(self):
        self.fixture('server_fatalf', self.fatal_source(), '_migrate_log_srv.py', fatal=True)

    def test_server_fatalf_balance_only_control_still_requires_exit(self):
        source = self.fatal_source('    "log/slog"\n    "os"\n',
                                  '    _ = slog.Default()\n    _ = os.Stdout\n    log.Print("BEFORE_FATAL")\n')
        self.fixture('server_fatalf_exit_control', source, '_migrate_log_srv.py',
                     fatal=True, balance_control=True)

    def test_server_multiline_fatalf_preserves_nested_arguments(self):
        source = self.fatal_source().replace(
            '    log.Fatalf("fatal value=%d", compute())',
            '    log.Fatalf(\n        "fatal value=%d (nested, ) marker)",\n'
            '        func() int { /* ) must not close the call */ return compute() }(),\n    ) // fatal')
        self.fixture('server_fatalf_multiline_nested', source, '_migrate_log_srv.py', fatal=True)

    def test_server_nonfatal_and_fatal_literal_paths(self):
        source = '''package main
import "log"
func main() {
    log.Printf("nonfatal value=%d", 37)
    log.Println("two", 37)
}
'''
        _, record = self.fixture('server_nonfatal', source, '_migrate_log_srv.py')
        combined = record['run']['stdout'] + record['run']['stderr']
        self.assertIn('nonfatal value=37', combined)
        self.assertIn('two 37', combined)
        source = self.fatal_source().replace('log.Fatalf("fatal value=%d", compute())',
                                            'log.Fatal(fmt.Sprintf("fatal value=%d", compute()))')
        self.fixture('server_fatal_literal', source, '_migrate_log_srv.py', fatal=True)

    def assert_inert_import(self, helper):
        source = (HELPERS / helper).read_text(encoding='utf-8')
        namespace = {'__name__': 'r22_inert_import', '__file__': str(HELPERS / helper)}
        with mock.patch('builtins.open', side_effect=AssertionError('module import attempted file IO')):
            with contextlib.redirect_stdout(io.StringIO()):
                exec(compile(source, str(HELPERS / helper), 'exec'), namespace)

    def test_internal_import_is_inert(self):
        self.assert_inert_import('_migrate_internal_log.py')

    def test_server_import_is_inert(self):
        self.assert_inert_import('_migrate_log_srv.py')


class RecordedResult(unittest.TextTestResult):
    def startTest(self, test):
        super().startTest(test)
        self.stream.write('R22_EVENT ' + json.dumps({'action': 'run', 'test': test.id()}) + '\n')

    def addSuccess(self, test):
        super().addSuccess(test)
        self.stream.write('R22_EVENT ' + json.dumps({'action': 'pass', 'test': test.id()}) + '\n')

    def addFailure(self, test, err):
        super().addFailure(test, err)
        self.stream.write('R22_EVENT ' + json.dumps({'action': 'fail', 'test': test.id()}) + '\n')

    def addError(self, test, err):
        super().addError(test, err)
        self.stream.write('R22_EVENT ' + json.dumps({'action': 'error', 'test': test.id()}) + '\n')


def collect_evidence(result=None):
    evidence = dict(schema=1, legacy=LEGACY,
                    helper_sha256={name: digest((HELPERS / name).read_bytes()) for name in (
                        '_migrate_internal_log.py', '_migrate_log_srv.py')},
                    test_sha256=digest(Path(__file__).read_bytes()),
                    go_path=GO, go_sha256=digest(Path(GO).read_bytes()),
                    go_version=invoke([GO, 'version'], HELPERS), fixtures=EVENTS)
    if result is not None:
        evidence.update(tests_run=result.testsRun, failures=len(result.failures),
                        errors=len(result.errors), skipped=len(result.skipped),
                        success=result.wasSuccessful())
    return evidence


_DISCOVERY_EVIDENCE = None


def setUpModule():
    """Configure the real helpers/compiler for both unittest discovery and CLI."""
    global HELPERS, EVIDENCE, GO, _DISCOVERY_EVIDENCE
    if HELPERS is None:
        HELPERS = Path(__file__).resolve().parents[2]
    for name in ('_migrate_internal_log.py', '_migrate_log_srv.py'):
        if not (HELPERS / name).is_file():
            raise FileNotFoundError('required migration helper is missing: ' + str(HELPERS / name))
    GO = shutil.which(GO or 'go')
    if GO is None:
        raise RuntimeError('Go compiler is required for log migration properties; put go on PATH')
    if EVIDENCE is None:
        _DISCOVERY_EVIDENCE = tempfile.TemporaryDirectory(prefix='r22-log-discovery-')
        EVIDENCE = Path(_DISCOVERY_EVIDENCE.name)
    EVIDENCE.mkdir(parents=True, exist_ok=True)
    EVENTS.clear()


def tearDownModule():
    global EVIDENCE, _DISCOVERY_EVIDENCE
    if _DISCOVERY_EVIDENCE is None:
        return
    try:
        evidence = collect_evidence()
        (EVIDENCE / 'evidence.json').write_text(json.dumps(evidence, indent=2) + '\n', encoding='utf-8')
    finally:
        _DISCOVERY_EVIDENCE.cleanup()
        _DISCOVERY_EVIDENCE = None
        EVIDENCE = None
    evidence['temporary_evidence_removed'] = True
    print('R22_DISCOVERY_EVIDENCE ' + json.dumps(evidence, separators=(',', ':')), flush=True)


def main():
    global HELPERS, EVIDENCE, GO, LEGACY
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--helpers-dir', type=Path, required=True)
    parser.add_argument('--evidence-dir', type=Path, required=True)
    parser.add_argument('--go', required=True)
    parser.add_argument('--legacy', action='store_true')
    args = parser.parse_args()
    HELPERS = args.helpers_dir.resolve()
    EVIDENCE = args.evidence_dir.resolve()
    GO = shutil.which(args.go) or str(Path(args.go).resolve())
    LEGACY = args.legacy
    EVIDENCE.mkdir(parents=True, exist_ok=True)
    suite = unittest.defaultTestLoader.loadTestsFromTestCase(LogMigrationProperties)
    result = unittest.TextTestRunner(verbosity=2, resultclass=RecordedResult).run(suite)
    evidence = collect_evidence(result)
    (EVIDENCE / 'evidence.json').write_text(json.dumps(evidence, indent=2) + '\n', encoding='utf-8')
    raise SystemExit(0 if result.wasSuccessful() else 1)


if __name__ == '__main__':
    main()
