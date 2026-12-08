import base64
from concurrent.futures import ThreadPoolExecutor
import hashlib
import io
import json
from pathlib import Path
import subprocess
import tarfile
import time
import zlib

stage = Path(__file__).resolve().parent
registry = json.loads(Path('/root/mscompute/gradio-terminal/studios.json').read_text())['studios']

def run(spec):
    phase, worker = spec
    entry = next(n for n in registry if n['name'] == worker)
    host = entry['ts_host']
    if '.' not in host:
        host += '.tail42abc9.ts.net'
    ssh = ['ssh', '-T', '-p', '2222', '-o', 'BatchMode=yes', '-o', 'ConnectTimeout=8', 'ms-terminal@' + host]
    remote = '/tmp/npm36-independent-20261208-' + phase
    payload = io.BytesIO()
    with tarfile.open(fileobj=payload, mode='w:gz') as archive:
        for name in ('source-packet.json.z', 'worker36.py', 'probe36.cjs', 'native-context.json'):
            if (stage / name).is_file():
                archive.add(stage / name, arcname=name)
    blob = payload.getvalue()
    start = time.time()
    distribution = subprocess.run(ssh + ['mkdir -p ' + remote + ' && tar -xzf - -C ' + remote],
                                  input=blob, capture_output=True, timeout=60)
    log = {'phase': phase, 'worker': worker, 'started_unix': start,
           'distribution_tar_sha256': hashlib.sha256(blob).hexdigest(), 'distribution_exit': distribution.returncode}
    if distribution.returncode:
        log['distribution_stderr'] = distribution.stderr.decode(errors='replace')
    else:
        command = subprocess.run(ssh + ['python3 ' + remote + '/worker36.py ' + phase],
                                 capture_output=True, text=True, timeout=160)
        log.update(exit_code=command.returncode, stdout=command.stdout, stderr=command.stderr)
        for line in command.stdout.splitlines():
            if line.startswith('NPM36_RECEIPT '):
                receipt = json.loads(zlib.decompress(base64.b64decode(line.split(' ', 1)[1])))
                (stage / 'evidence' / (phase + '.json')).write_text(json.dumps(receipt, indent=2) + '\n')
                print(json.dumps({'phase': phase, 'host': receipt['host'], 'exit': receipt['exit_code'],
                                  'probe_exit': receipt.get('independent_probes', {}).get('exit_code'),
                                  'source_unchanged': receipt['source_before'] == receipt['source_after'],
                                  'cpu_affinity': receipt['cpu_affinity']}), flush=True)
                break
        else:
            log['missing_receipt'] = True
    log['finished_unix'] = time.time()
    (stage / 'evidence' / (phase + '-transport.json')).write_text(json.dumps(log, indent=2) + '\n')
    return log

(stage / 'evidence').mkdir(exist_ok=True)
with ThreadPoolExecutor(max_workers=2) as pool:
    logs = list(pool.map(run, [('current', 'node-13'), ('original', 'node-19')]))
raise SystemExit(0 if all(x.get('exit_code') == 0 and not x.get('missing_receipt') for x in logs) else 1)
