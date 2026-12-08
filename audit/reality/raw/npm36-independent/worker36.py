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
assert phase in ('current', 'original')
available = sorted(os.sched_getaffinity(0))
os.sched_setaffinity(0, available[:2])
archive = (stage / 'source-packet.json.z').read_bytes()
digest = hashlib.sha256(archive).hexdigest()
assert digest == '8f5b3cadadc96cdf8c18bfbc5f710b4e9e9f48c619a48fa05c095828761a07d8'
packet = json.loads(zlib.decompress(archive))
node = Path.home() / '.cache/codex-reality-node-v22.16.0-linux-x64/node-v22.16.0-linux-x64/bin/node'
assert node.is_file(), 'Pinned cached Node required; no downloads permitted'
record = {'phase': phase, 'host': platform.node(), 'cpu_affinity': sorted(os.sched_getaffinity(0)),
          'archive_sha256': digest, 'node_path': str(node), 'node_sha256': hashlib.sha256(node.read_bytes()).hexdigest(),
          'node_version': subprocess.check_output([str(node), '--version'], text=True).strip(),
          'started_unix': time.time()}
with tempfile.TemporaryDirectory(prefix='npm36-independent-') as temporary:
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
    for key in ('NODE_OPTIONS', 'NODE_PATH', 'NPM33_PREIMAGE', 'NEXUS_AUTH_TOKEN', 'FABRIC_AUTH_TOKEN', 'OMEGAVPS_TOKEN'):
        env.pop(key, None)
    if phase == 'original':
        env['NPM33_PREIMAGE'] = '1'
    argv = [str(node), '--test', '--test-concurrency=2', 'scripts/reality/npm33.test.cjs']
    started = time.monotonic()
    result = subprocess.run(argv, cwd=root, env=env, capture_output=True, text=True, timeout=90)
    record.update(argv=argv, exit_code=result.returncode, stdout=result.stdout, stderr=result.stderr,
                  seconds=time.monotonic() - started, source_before=before,
                  source_after={rel: hashlib.sha256((root / rel).read_bytes()).hexdigest() for rel in before})
    if phase == 'current' and (stage / 'probe36.cjs').is_file():
        (root / 'probe36.cjs').write_bytes((stage / 'probe36.cjs').read_bytes())
        (root / 'native-context.json').write_bytes((stage / 'native-context.json').read_bytes())
        probe = subprocess.run([str(node), '--test', '--test-concurrency=1', 'probe36.cjs'],
                               cwd=root, env=env, capture_output=True, text=True, timeout=60)
        record['independent_probes'] = {'exit_code': probe.returncode, 'stdout': probe.stdout, 'stderr': probe.stderr,
                                       'probe_sha256': hashlib.sha256((stage / 'probe36.cjs').read_bytes()).hexdigest()}
record['finished_unix'] = time.time()
print('NPM36_RECEIPT ' + base64.b64encode(zlib.compress(json.dumps(record, separators=(',', ':')).encode())).decode(), flush=True)
raise SystemExit(0 if record['exit_code'] == (1 if phase == 'original' else 0) and record.get('independent_probes', {}).get('exit_code', 0) == 0 else 1)
