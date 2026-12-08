import base64
import hashlib
import json
import os
from pathlib import Path
import platform
import subprocess
import sys
import tempfile
import time
import zlib

stage = Path(__file__).resolve().parent
phase = sys.argv[1]
assert phase in ('red', 'green')
os.sched_setaffinity(0, sorted(os.sched_getaffinity(0))[:2])
archive = (stage / ('source-' + phase + '.json.z')).read_bytes()
packet = json.loads(zlib.decompress(archive))
assert packet['phase'] == phase
node = Path.home() / '.cache/codex-reality-node-v22.16.0-linux-x64/node-v22.16.0-linux-x64/bin/node'
go = Path.home() / '.cache/codex-go-1.26.3/go/bin/go'
assert node.is_file() and go.is_file(), 'Cached toolchains required, no downloads'
record = {'phase': phase, 'host': platform.node(), 'started_unix': time.time(),
          'cpu_affinity': sorted(os.sched_getaffinity(0)), 'archive_sha256': hashlib.sha256(archive).hexdigest(),
          'toolchains': {str(t): hashlib.sha256(t.read_bytes()).hexdigest() for t in (node, go)}}
with tempfile.TemporaryDirectory(prefix='npm42-' + phase + '-') as temporary:
    root = Path(temporary)
    before = {}
    for relative, encoded in packet['files'].items():
        target = (root / relative).resolve()
        assert target.is_relative_to(root) and target != root
        data = base64.b64decode(encoded, validate=True)
        before[relative] = hashlib.sha256(data).hexdigest()
        assert before[relative] == packet['sha256'][relative]
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(data)
    env = dict(os.environ)
    for key in tuple(env):
        if key.startswith(('NEXUS_', 'SENTRY_', 'FABRIC_')) or key in ('NODE_OPTIONS','NODE_PATH','NPM33_PREIMAGE'):
            env.pop(key, None)
    env.update(GOTOOLCHAIN='local', GOWORK='off', GOPROXY='off', GOSUMDB='off', GOMAXPROCS='2')
    env['NPM42_RESOLVER'] = str(root / 'resolver')
    def run(argv, timeout=90):
        start = time.monotonic()
        result = subprocess.run(argv, cwd=root, env=env, capture_output=True, text=True, timeout=timeout)
        return {'argv': argv, 'exit_code': result.returncode, 'stdout': result.stdout,
                'stderr': result.stderr, 'seconds': time.monotonic() - start}
    record['node_version'] = run([str(node), '--version'])
    record['go_version'] = run([str(go), 'version'])
    record['extract'] = run(['python3','scripts/reality/npm42-resolver.py','sentry/cmd/agent/main.go','resolver.go'])
    assert record['extract']['exit_code'] == 0, record['extract']
    record['generated_fixture'] = (root / 'resolver.go').read_text()
    record['build'] = run([str(go),'build','-p=2','-o',str(root / 'resolver'),'resolver.go'])
    assert record['build']['exit_code'] == 0, record['build']
    record['resolver_binary_sha256'] = hashlib.sha256((root / 'resolver').read_bytes()).hexdigest()
    record['npm42'] = run([str(node),'--test','--test-concurrency=2','scripts/reality/npm42.test.cjs'])
    if phase == 'green':
        record['npm33'] = run([str(node),'--test','--test-concurrency=2','scripts/reality/npm33.test.cjs'])
    record['source_before'] = before
    record['source_after'] = {rel: hashlib.sha256((root / rel).read_bytes()).hexdigest() for rel in before}
record['finished_unix'] = time.time()
record['expected_outcome'] = (record['npm42']['exit_code'] == (1 if phase == 'red' else 0)
                               and record.get('npm33',{}).get('exit_code',0) == 0
                               and record['source_before'] == record['source_after'])
print('NPM42_RECEIPT ' + base64.b64encode(zlib.compress(json.dumps(record,separators=(',',':')).encode())).decode(), flush=True)
raise SystemExit(0 if record['expected_outcome'] else 1)
