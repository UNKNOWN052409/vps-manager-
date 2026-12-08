import base64
import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tarfile
import time
import zlib

os.sched_setaffinity(0, sorted(os.sched_getaffinity(0))[:2])
stage = Path(__file__).resolve().parent
phase = sys.argv[1]
assert phase in ('red','green')
packet_name = 'source-' + phase + '.json.z'
registry = json.loads(Path('/root/mscompute/gradio-terminal/studios.json').read_text())['studios']
worker = 'node-13' if phase == 'red' else 'node-19'
entry = next(n for n in registry if n['name'] == worker)
host = entry['ts_host']
if '.' not in host: host += '.tail42abc9.ts.net'
ssh = ['ssh','-T','-p','2222','-o','BatchMode=yes','-o','ConnectTimeout=8','ms-terminal@'+host]
remote = '/tmp/npm42-6c9e42a1-' + phase
payload = io.BytesIO()
with tarfile.open(fileobj=payload, mode='w:gz') as archive:
    for name in (packet_name,'worker42.py'):
        archive.add(stage/name, arcname=name)
blob = payload.getvalue()
start = time.time()
distribution = subprocess.run(ssh+['mkdir -p '+remote+' && tar -xzf - -C '+remote],input=blob,capture_output=True,timeout=60)
log = {'phase':phase,'worker':worker,'host':host,'started_unix':start,
       'distribution_tar_sha256':hashlib.sha256(blob).hexdigest(),'distribution_exit':distribution.returncode}
if distribution.returncode:
    log['stderr'] = distribution.stderr.decode(errors='replace')
else:
    result = subprocess.run(ssh+['python3 '+remote+'/worker42.py '+phase],capture_output=True,text=True,timeout=240)
    log.update(exit_code=result.returncode,stdout=result.stdout,stderr=result.stderr)
    for line in result.stdout.splitlines():
        if line.startswith('NPM42_RECEIPT '):
            receipt = json.loads(zlib.decompress(base64.b64decode(line.split(' ',1)[1])))
            (stage/'evidence'/(phase+'.json')).write_text(json.dumps(receipt,indent=2)+'\n')
            print(json.dumps({'phase':phase,'host':receipt['host'],'npm42_exit':receipt['npm42']['exit_code'],
                              'npm33_exit':receipt.get('npm33',{}).get('exit_code'),
                              'source_unchanged':receipt['source_before']==receipt['source_after'],
                              'cpu_affinity':receipt['cpu_affinity']}),flush=True)
            break
    else: log['missing_receipt'] = True
log['finished_unix'] = time.time()
(stage/'evidence'/(phase+'-transport.json')).write_text(json.dumps(log,indent=2)+'\n')
if log.get('exit_code') != 0 or log.get('missing_receipt'): raise SystemExit(1)
# These commits bind the frozen red and green inputs in a separate evidence repo.
# The shared workspace's index and history are never changed.
control = stage/'source-control'
control.mkdir(exist_ok=True)
def git(*args):
    return subprocess.check_output(['git','-c','user.name=R42 Evidence','-c','user.email=r42@invalid','-c','pack.threads=2',*args],cwd=control,text=True).strip()
if phase == 'red':
    git('init','--initial-branch=codex/npm42-evidence')
packet = json.loads(zlib.decompress((stage/packet_name).read_bytes()))
for relative,encoded in packet['files'].items():
    target = control/relative
    target.parent.mkdir(parents=True,exist_ok=True)
    target.write_bytes(base64.b64decode(encoded))
git('add','--all')
git('commit','-m',phase.upper()+' R42 frozen native destination contract')
commit = git('rev-parse','HEAD')
(stage/'evidence'/(phase+'-source-control.json')).write_text(json.dumps({'phase':phase,'commit':commit,'archive_sha256':receipt['archive_sha256']},indent=2)+'\n')
if phase == 'green':
    git('bundle','create',str(stage/'evidence'/'red-green.bundle'),'--all')
    (stage/'evidence'/'repair.patch').write_text(git('diff','HEAD~1','HEAD','--','npm-package/bin/fabric.js')+'\n')
print(json.dumps({'phase':phase,'commit':commit}),flush=True)
