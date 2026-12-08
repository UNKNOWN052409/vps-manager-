"""Unique R17 regression: each helper/scenario runs in its own bounded Node child."""
import hashlib
import json
from pathlib import Path
import subprocess
import unittest

SOURCES = [('runtime', 'packages/fabric-cell/bin/fabric-cell.js'),
           ('postinstall', 'packages/fabric-cell/install.js')]
SCENARIOS = ['direct_success', 'absolute_redirect', 'relative_redirect',
             'mixed_redirect_chain', 'scheme_relative_redirect',
             'redirect_loop_rejected', 'redirect_http_error_preserves_existing',
             'truncated_body_preserves_existing', 'write_error_rejects_and_cleans',
             'direct_http_error_preserves_existing', 'missing_location_rejected',
             'unsupported_redirect_protocol_rejected']
RESULTS = []

class R17DownloadRedirectProperties(unittest.TestCase):
    @classmethod
    def tearDownClass(cls):
        folder = Path('results')
        folder.mkdir(exist_ok=True)
        document = {'schema': 1, 'selected': len(SOURCES) * len(SCENARIOS),
                    'scope': 'exact dl helpers; CLI/install entry points suppressed; loopback HTTP',
                    'results': RESULTS}
        with (folder / 'r17-download-properties.json').open('x') as stream:
            stream.write(json.dumps(document, indent=2) + '\n')

def make_test(role, source, scenario):
    def test(self):
        expected_sha = hashlib.sha256(Path(source).read_bytes()).hexdigest()
        command = ['node', 'tests/r17_download_redirect_probe.cjs', source, scenario]
        row = {'test': 'test_' + role + '_' + scenario, 'source': source,
               'scenario': scenario, 'source_sha256': expected_sha, 'argv': command}
        try:
            process = subprocess.run(command, capture_output=True, text=True, timeout=8)
            row.update(exit_code=process.returncode, stdout=process.stdout, stderr=process.stderr)
            self.assertEqual(process.returncode, 0, json.dumps(row, sort_keys=True))
            ready = [json.loads(line[len('R17_HELPER_READY '):]) for line in process.stderr.splitlines()
                     if line.startswith('R17_HELPER_READY ')]
            passed = [json.loads(line[len('R17_PROPERTY_PASS '):]) for line in process.stdout.splitlines()
                      if line.startswith('R17_PROPERTY_PASS ')]
            self.assertEqual(len(ready), 1)
            self.assertEqual(len(passed), 1)
            self.assertEqual(ready[0]['sha256'], expected_sha)
            self.assertEqual(passed[0]['source_sha256'], expected_sha)
            self.assertEqual(passed[0]['scenario'], scenario)
            self.assertEqual(passed[0]['status'], 'PASS')
            self.assertEqual(hashlib.sha256(Path(source).read_bytes()).hexdigest(), expected_sha)
            row.update(status='PASS', evidence=passed[0])
        except BaseException as error:
            row.update(status='FAIL', error_type=type(error).__name__, error=str(error))
            raise
        finally:
            RESULTS.append(row)
            print('R17_PROPERTY_RESULT ' + json.dumps(row, sort_keys=True), flush=True)
    return test

for role, source in SOURCES:
    for scenario in SCENARIOS:
        setattr(R17DownloadRedirectProperties, 'test_' + role + '_' + scenario,
                make_test(role, source, scenario))
