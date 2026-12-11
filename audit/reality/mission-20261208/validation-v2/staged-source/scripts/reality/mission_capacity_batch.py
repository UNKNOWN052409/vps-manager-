#!/usr/bin/env python3
"""Observe 20 bounded registered scheduler jobs once. This installs nothing."""
import base64
import datetime
import hashlib
import json
import os
from pathlib import Path
import re
import shlex
import subprocess
import time

WORKER = r'''
import hashlib,json,os,pathlib,platform,resource,sys,time
start=time.monotonic()
def read(p):
 try:return pathlib.Path(p).read_text()[:6000]
 except OSError:return None
allowed=sorted(os.sched_getaffinity(0)); os.sched_setaffinity(0,allowed[:2])
root=pathlib.Path('/sys/fs/cgroup'); member=(read('/proc/self/cgroup') or '').strip().partition('::')[2]
cg={}; candidate=root/member.lstrip('/')
while candidate.is_relative_to(root):
 cg[str(candidate)]={n:read(candidate/n) for n in ('cpu.max','memory.max','memory.current','pids.max','pids.current')}
 if candidate==root:break
 candidate=candidate.parent
candidates=[pathlib.Path(p) for p in ('/tmp/fabric-audit-tools/go/bin/go','/usr/local/go/bin/go','/root/.cache/codex-go-1.26.3/go/bin/go','/opt/magpie-go-share-vps/go/bin/go')]
tools=[]
for p in candidates:
 try:
  if p.is_file():tools.append({'path':str(p),'sha256':hashlib.sha256(p.read_bytes()).hexdigest()})
 except OSError as error:tools.append({'path':str(p),'unavailable':type(error).__name__})
caches={}
for p in ('/tmp/session25-modules-20261208','/tmp/omega-objective-gomod-v2','/tmp/omega-objective-gomod','/root/go/pkg/mod','/home/ms-terminal/go/pkg/mod'):
 try:caches[p]=pathlib.Path(p).is_dir()
 except OSError as error:caches[p]={'unavailable':type(error).__name__}
s=os.statvfs('/tmp')
r={'id':int(sys.argv[1]),'scope':'guest process namespace only; physical independence UNKNOWN','hostname':platform.node(),'timestamp_unix':time.time(),'affinity_before':allowed,'affinity_after':sorted(os.sched_getaffinity(0)),'cgroup':cg,'memory':[x for x in (read('/proc/meminfo') or '').splitlines() if x.split(':')[0] in ('MemTotal','MemAvailable','SwapFree')],'tmp_free_bytes':s.f_bavail*s.f_frsize,'limits':{'nproc':resource.getrlimit(resource.RLIMIT_NPROC),'nofile':resource.getrlimit(resource.RLIMIT_NOFILE)},'toolchains':tools,'module_caches':caches,'wall_seconds':time.monotonic()-start}
print('MISSION_CAPACITY '+json.dumps(r,separators=(',',':')),flush=True)
'''


def main():
    root = Path('/root/projects/vps-manager-latest/audit/reality/mission-20261208/capacity')
    root.mkdir(parents=True, exist_ok=False)
    start = time.monotonic()
    command = ['msc', 'rs', 'status', '--min-mem-mb', '768']
    status = subprocess.run(command, capture_output=True, timeout=100)
    (root/'status.stdout.log').write_bytes(status.stdout)
    (root/'status.stderr.log').write_bytes(status.stderr)
    if status.returncode != 0:
        raise SystemExit('Scheduler capacity status failed; no batch was run')
    code = 'import base64;exec(base64.b64decode('+repr(base64.b64encode(WORKER.encode()).decode())+'))'
    tasks = [shlex.join(['python3','-I','-c',code,str(i)]) for i in range(20)]
    (root/'tasks.txt').write_text('\n'.join(tasks)+'\n')
    command = ['msc','rs','batch','--tasks-file',str(root/'tasks.txt'),'--per-node','1',
               '--retries','0','--timeout','45','--min-mem-mb','768']
    registration = {'schema':1,'jobs':20,'attempts_per_job':1,'command':command,
        'worker_sha256':hashlib.sha256(WORKER.encode()).hexdigest(),
        'created_utc':datetime.datetime.now(datetime.timezone.utc).isoformat(),
        'scope':'Read-only capability observations, not throughput or physical core proof'}
    (root/'registration.json').write_text(json.dumps(registration,indent=2)+'\n')
    result = subprocess.run(command,capture_output=True,timeout=150)
    (root/'batch.stdout.log').write_bytes(result.stdout)
    (root/'batch.stderr.log').write_bytes(result.stderr)
    receipts = []
    for line in result.stdout.decode(errors='replace').splitlines():
        if 'MISSION_CAPACITY ' not in line:
            continue
        try:
            receipts.append(json.loads(line.split('MISSION_CAPACITY ',1)[1]))
        except ValueError:
            pass
    ids = [r['id'] for r in receipts]
    summary={'schema':1,'status':'PASS' if result.returncode==0 and sorted(ids)==list(range(20)) else 'FAIL',
        'exit_code':result.returncode,'jobs_expected':20,'jobs_received':len(receipts),
        'unique_process_hostnames':len(set(r['hostname'] for r in receipts)),
        'physical_independence':'UNKNOWN','wall_seconds':time.monotonic()-start,
        'serial_cpu_probe_seconds_sum':sum(r['wall_seconds'] for r in receipts),
        'swarm_speedup':'NOT_MEASURED; no sequential control',
        'receipts':receipts}
    (root/'summary.json').write_text(json.dumps(summary,indent=2)+'\n')
    print(json.dumps({k:v for k,v in summary.items() if k!='receipts'},indent=2))
    return 0 if summary['status']=='PASS' else 1


if __name__=='__main__':
    raise SystemExit(main())
