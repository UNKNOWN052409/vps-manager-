"""Run the CI-pinned linter, preserving every diagnostic and its exact source hash."""
import base64
import hashlib
import json
import platform
import re
import subprocess
import tarfile
import tempfile
import urllib.request
import zlib
from pathlib import Path
from cluster_bootstrap import ensure_go, extract_archive, file_sha256

ROOT = Path(__file__).resolve().parents[2]

def main():
    ensure_go()
    ci = (ROOT / '.github/workflows/ci.yml').read_text()
    version = re.search(r'version: v(2\.[0-9]+\.[0-9]+)', ci).group(1)
    arch = {'x86_64': 'amd64', 'aarch64': 'arm64'}[platform.machine()]
    name = f'golangci-lint-{version}-linux-{arch}.tar.gz'
    base = f'https://github.com/golangci/golangci-lint/releases/download/v{version}/'
    with tempfile.TemporaryDirectory(prefix='audit-lint-') as tmp:
        tmp = Path(tmp)
        archive = tmp / name
        urllib.request.urlretrieve(base + name, archive)
        checks = urllib.request.urlopen(base + f'golangci-lint-{version}-checksums.txt', timeout=60).read().decode()
        expected = next(line.split()[0] for line in checks.splitlines() if line.split()[-1] == name)
        with archive.open('rb') as stream:
            actual = file_sha256(stream)
        if actual != expected:
            raise ValueError('linter checksum mismatch')
        with tarfile.open(archive) as t:
            extract_archive(t, tmp)
        executable = tmp / f'golangci-lint-{version}-linux-{arch}' / 'golangci-lint'
        help_result = subprocess.run([str(executable), 'run', '--help'], text=True, capture_output=True, check=True)
        required = ['--output.json.path', '--max-issues-per-linter', '--max-same-issues']
        if any(flag not in help_result.stdout for flag in required):
            raise ValueError('pinned CLI does not support required complete JSON diagnostics')
        diagnostic_file = tmp / 'diagnostics.json'
        args = [str(executable), 'run', '--timeout=5m', '--max-issues-per-linter=0',
                '--max-same-issues=0', '--output.json.path=' + str(diagnostic_file)]
        result = subprocess.run(args, cwd=ROOT / 'nexus', text=True, stdout=subprocess.PIPE,
                                stderr=subprocess.STDOUT, timeout=330)
        raw = json.loads(diagnostic_file.read_text()) if diagnostic_file.is_file() else None
        issues = []
        for issue in (raw or {}).get('Issues') or []:
            item = {key: issue.get(key) for key in ['FromLinter', 'Text', 'Pos']}
            source = ROOT / 'nexus' / item['Pos']['Filename']
            if not source.resolve().is_relative_to((ROOT / 'nexus').resolve()):
                raise ValueError('diagnostic path escapes module')
            item['source_sha256'] = hashlib.sha256(source.read_bytes()).hexdigest()
            issues.append(item)
        report = dict(exit_code=result.returncode, version=version, archive_sha256=actual,
                      issues=issues, complete_json=raw is not None,
                      output_sha256=hashlib.sha256(result.stdout.encode()).hexdigest(),
                      output_tail=result.stdout[-2000:],
                      limitation='All selected lint diagnostics are retained; no baseline is suppressed.')
        output = ROOT / 'audit/context/results/lint.json'
        output.parent.mkdir(parents=True, exist_ok=True)
        output.write_text(json.dumps(report, indent=2))
        payload = base64.b64encode(zlib.compress(json.dumps(report, separators=(',', ':')).encode(), 9)).decode()
        print('AUDIT_LINT_PAYLOAD_ZLIB_BASE64 ' + payload, flush=True)
        print('AUDIT_LINT_SUMMARY_JSON ' + json.dumps(dict(exit_code=result.returncode,
              version=version, issues=len(issues), complete_json=raw is not None)), flush=True)
        return result.returncode

if __name__ == '__main__':
    raise SystemExit(main())
