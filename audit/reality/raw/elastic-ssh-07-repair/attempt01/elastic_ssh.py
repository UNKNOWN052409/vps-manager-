"""Bounded single-head SSH driver for elastic_scheduler and run_source_job.

Run only on the authorized offload head. No arbitrary host argument, implicit
head execution, automatic started-job retry, production deployment or benchmark
is provided. One slot/peer, <=2 affinity CPUs, per-process address-space limits
and head admission budgets are enforced. These are not dedicated CPU/RAM claims;
RLIMIT_AS is per process, not an aggregate cgroup memory limit. Jobs must be
trusted validation commands. A lost runner/cleanup is UNCERTAIN and stops new
dispatch. Source must remain byte-identical (no implicit gofmt exception).
Cleanup evidence covers only the original runner process group, not descendants
that create another group/session. Full descendant containment is NOT_ESTABLISHED.
Capacity is a visible-cgroup sample: hidden ancestors/effective capacity remain
UNKNOWN even when membership is slash. It is not reserved or guaranteed capacity.

The archive is distribute_snapshot's zlib JSON format. Remote installation uses
its INSTALL helper after an immutable-directory preflight; execution uses the
unmodified source runner. Receipts are fetched from verification-results on the
same authenticated peer, not parsed from potentially truncated runner stdout.
"""

import argparse
import base64
from concurrent.futures import ThreadPoolExecutor
import copy
import hashlib
import json
import math
import os
from pathlib import Path
import re
import selectors
import shlex
import signal
import subprocess
import sys
import threading
import time
import zlib

try:
    import distribute_snapshot as distribution
    from elastic_scheduler import Capacity, ElasticScheduler, Limits, SchedulerError, Target, Task
    from packet_worker import receipt_binding
except ModuleNotFoundError:
    from scripts.reality import distribute_snapshot as distribution
    from scripts.reality.elastic_scheduler import Capacity, ElasticScheduler, Limits, SchedulerError, Target, Task
    from scripts.reality.packet_worker import receipt_binding


MAX_ARCHIVE = 16 * 1024 * 1024
MAX_PACKET = 64 * 1024 * 1024
MAX_WIRE = 6 * 1024 * 1024
MAX_RECEIPT = 3 * 1024 * 1024  # Core's wrapped receipt cap is four MiB.
RUNNER = "scripts/reality/run_source_job.py"
WORKER = "scripts/reality/packet_worker.py"
MAX_STDERR = 64 * 1024


def canonical(value):
    return json.dumps(value, sort_keys=True, separators=(",", ":"), allow_nan=False).encode()


def digest(value):
    return hashlib.sha256(value).hexdigest()


def require(ok, message):
    if not ok:
        raise ValueError(message)


def bounded_json(blob, limit):
    require(len(blob) <= limit, "JSON exceeds bound")
    return json.loads(blob)


def inflate(blob, limit):
    decoder = zlib.decompressobj()
    data = decoder.decompress(blob, limit + 1)
    require(len(data) <= limit and decoder.eof and not decoder.unused_data,
            "compressed packet exceeds bound or is incomplete")
    return data


class Archive:
    def __init__(self, filename):
        filename = Path(filename)
        require(filename.stat().st_size <= MAX_ARCHIVE, "archive too large")
        self.blob = filename.read_bytes()
        self.sha256 = digest(self.blob)
        packet = bounded_json(inflate(self.blob, MAX_PACKET), MAX_PACKET)
        require(isinstance(packet, dict) and isinstance(packet.get("files"), dict) and
                isinstance(packet.get("sha256"), dict), "invalid source archive")
        require(1 <= len(packet["files"]) <= 10000 and
                set(packet["files"]) == set(packet["sha256"]), "archive manifest differs")
        self.files = packet["sha256"]
        self.contents = {}
        for relative, encoded in packet["files"].items():
            p = Path(relative)
            require(not p.is_absolute() and ".." not in p.parts and "\\" not in relative and
                    str(p.as_posix()) == relative and relative != "." and "\x00" not in relative,
                    "unsafe archive path")
            data = base64.b64decode(encoded, validate=True)
            require(digest(data) == self.files[relative], "archive source digest mismatch")
            self.contents[relative] = data
        require(RUNNER in self.contents and WORKER in self.contents, "archive lacks source runner")
        # The head's canonical validator must be identical to the executed one.
        for relative in (RUNNER, WORKER):
            require(self.contents[relative] == Path(distribution.__file__).with_name(Path(relative).name).read_bytes(),
                    "canonical source runner/validator differs from archive")
        self.remote_root = "/tmp/omegavps-reality-" + self.sha256[:20]


class HeadFence:
    """Advisory POSIX lock retained for the complete controller lifetime."""
    def __init__(self, checkpoint):
        import fcntl
        self.fcntl = fcntl
        self.path = Path(str(checkpoint) + ".lock")
        self.stream = None

    def __enter__(self):
        flags = os.O_RDWR | os.O_CREAT | getattr(os, "O_NOFOLLOW", 0)
        self.stream = os.fdopen(os.open(self.path, flags, 0o600), "r+")
        try:
            self.fcntl.flock(self.stream.fileno(), self.fcntl.LOCK_EX | self.fcntl.LOCK_NB)
        except BaseException:
            self.stream.close()
            raise RuntimeError("checkpoint already owned by another head")
        self.stream.seek(0)
        self.stream.truncate()
        self.stream.write(json.dumps({"pid": os.getpid(), "started_unix": time.time()}))
        self.stream.flush()
        os.fsync(self.stream.fileno())
        return self

    def __exit__(self, *unused):
        self.fcntl.flock(self.stream.fileno(), self.fcntl.LOCK_UN)
        self.stream.close()  # Never unlink a lock inode another head may hold.


# The exact same read-only kernel probe runs in the trusted controller and peer.
# A different hostname or inaccessible marker is never a non-head proof. Peers
# sharing the controller's kernel boot are conservatively refused, even with
# different namespaces. This does not establish physical independence.
RUNTIME_PROBE = r'''
import hashlib,json,os,pathlib,re
RUNTIME_NAMESPACES=('mnt','pid','uts','net','ipc','user','cgroup')
def runtime_digest(value):
 return hashlib.sha256(json.dumps(value,sort_keys=True,separators=(',',':'),allow_nan=False).encode()).hexdigest()
def validate_runtime(value):
 if not isinstance(value,dict) or set(value)!={'schema','boot_id','namespaces','sha256'} or type(value['schema']) is not int or value['schema']!=1:raise ValueError('runtime identity unknown: invalid fingerprint')
 boot=value['boot_id']; spaces=value['namespaces']
 if not isinstance(boot,str) or not re.fullmatch(r'[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}',boot) or boot=='00000000-0000-0000-0000-000000000000':raise ValueError('runtime identity unknown: invalid kernel boot ID')
 if not isinstance(spaces,dict) or set(spaces)!=set(RUNTIME_NAMESPACES) or any(type(n) is not int or n<=0 for n in spaces.values()):raise ValueError('runtime identity unknown: incomplete namespaces')
 if value['sha256']!=runtime_digest({'boot_id':boot,'namespaces':spaces}):raise ValueError('runtime identity unknown: fingerprint digest differs')
 return value
def runtime_fingerprint():
 def sample():
  with pathlib.Path('/proc/sys/kernel/random/boot_id').open() as stream:boot=stream.read(65).strip()
  spaces={}
  for name in RUNTIME_NAMESPACES:
   link=str(pathlib.Path('/proc/self/ns/'+name).readlink())
   matched=re.fullmatch(re.escape(name)+r':\[([1-9][0-9]*)\]',link)
   if not matched:raise ValueError('invalid '+name+' namespace link')
   spaces[name]=int(matched[1])
  return {'boot_id':boot,'namespaces':spaces}
 try:
  first=sample(); second=sample()
  if first!=second:raise ValueError('runtime changed during kernel identity sample')
  return validate_runtime({'schema':1,**first,'sha256':runtime_digest(first)})
 except (OSError,ValueError,UnicodeError) as error:
  raise ValueError('runtime identity unknown: '+type(error).__name__+': '+str(error)[:512]) from error
def head_marker():
 try:pathlib.Path('/root/mscompute/gradio-terminal/studios.json').stat()
 except FileNotFoundError:return {'status':'absent'}
 except OSError as error:return {'status':'indeterminate','error':{'type':type(error).__name__,'errno':error.errno,'reason':str(error)[:512]}}
 return {'status':'present'}
def peer_identity(contract,expected_node=None,require_peer=False,phase='inspection'):
 if not isinstance(contract,dict) or set(contract)!={'controller','peer','node'}:raise ValueError('runtime identity unknown: missing controller contract')
 controller=validate_runtime(contract['controller']); current=runtime_fingerprint()
 if current['boot_id']==controller['boot_id']:raise ValueError('head '+phase+' forbidden before write: same controller kernel boot')
 expected=contract['peer']
 if expected is None and require_peer:raise ValueError('runtime identity unknown: inspected peer required before write')
 if expected is not None and validate_runtime(expected)!=current:raise ValueError('runtime identity changed before write')
 node=__import__('platform').node()
 if not node or (contract['node'] is not None and node!=contract['node']) or (expected_node is not None and node!=expected_node):raise ValueError('runtime identity changed before write')
 marker=head_marker()
 if marker['status']=='present':raise ValueError('head '+phase+' forbidden before write: controller registry marker present')
 return {'runtime_identity':current,'head_identity':{'decision':'peer','basis':'distinct_kernel_boot_and_bound_namespaces','controller_sha256':controller['sha256']},'head_marker':marker,'on_head':False if marker['status']=='absent' else None}
'''
exec(compile(RUNTIME_PROBE, '<controller-runtime-probe>', 'exec'))


# Executed through authenticated SSH, never as a local shell. No secrets returned.
REMOTE_COMMON = RUNTIME_PROBE + r'''
import base64,hashlib,json,os,pathlib,platform,sys,time,zlib
def sha(b):return hashlib.sha256(b).hexdigest()
def identity():return platform.node()
def unpack(blob,limit):
 d=zlib.decompressobj(); raw=d.decompress(blob,limit+1)
 if len(raw)>limit or not d.eof or d.unused_data:raise ValueError('compressed evidence exceeds bound/incomplete')
 return raw
def verify(root,expected):
 if root.is_symlink():raise ValueError('snapshot symlink')
 m=root/'snapshot-manifest.json'
 if m.is_symlink():raise ValueError('manifest symlink')
 value=json.loads(m.read_text())
 contract={'archive_sha256':value['archive_sha256'],'files_sha256':sha(json.dumps(value['files'],sort_keys=True,separators=(',',':')).encode())}
 if (value if 'files' in expected else contract)!=expected:raise ValueError('snapshot manifest conflict')
 for name,want in value['files'].items():
  p=root/name
  if not p.resolve().is_relative_to(root.resolve()) or any(x.is_symlink() for x in [p,*p.parents] if x!=root.parent):raise ValueError('source symlink/path')
  if not p.is_file() or sha(p.read_bytes())!=want:raise ValueError('snapshot source mismatch')
 return value
def output(value):print(json.dumps(value,separators=(',',':')),flush=True)
'''

CAPACITY_PROBE = r'''
import posixpath,re
def read_bound(path):
 with pathlib.Path(path).open() as stream:text=stream.read(1024*1024+1)
 if len(text)>1024*1024:raise ValueError('capacity evidence exceeds bound')
 return text
def absolute_path(value):
 if not value.startswith('/') or value.startswith('//') or '\x00' in value or posixpath.normpath(value)!=value:raise ValueError('invalid cgroup path')
 return value
def unescape_mount(value):
 return absolute_path(re.sub(r'\\([0-7]{3})',lambda m:chr(int(m[1],8)),value))
def memberships():
 rows=[]
 for line in read_bound('/proc/self/cgroup').splitlines():
  fields=line.split(':',2)
  if len(fields)!=3 or not fields[0].isdigit():raise ValueError('invalid cgroup membership')
  rows.append({'version':2 if fields[0]=='0' and not fields[1] else 1,'controllers':fields[1].split(','),'path':absolute_path(fields[2])})
 if not rows or len(rows)>128:raise ValueError('missing/oversized cgroup membership')
 return rows
def cgroup_mounts():
 rows=[]
 for line in read_bound('/proc/self/mountinfo').splitlines():
  before,separator,after=line.partition(' - ')
  left=before.split(); right=after.split()
  if not separator or len(left)<6 or len(right)<3:raise ValueError('invalid mountinfo')
  if right[0] not in ('cgroup','cgroup2'):continue
  rows.append({'version':2 if right[0]=='cgroup2' else 1,'root':unescape_mount(left[3]),'mountpoint':unescape_mount(left[4]),'controllers':right[2].split(',')})
 if len(rows)>512:raise ValueError('too many cgroup mounts')
 return rows
def resolve_controller(controller,groups,mounts):
 # Prefer a v1 controller membership when hybrid v1/v2 namespaces expose both.
 selected=[r for r in groups if r['version']==1 and controller in r['controllers']]
 if not selected:selected=[r for r in groups if r['version']==2]
 result={'mapping_status':'unknown','hidden_ancestors':'UNKNOWN','visible_reads_complete':False,'observations':[],'errors':[]}
 if len(selected)!=1:
  result['errors'].append('missing/ambiguous '+controller+' membership'); return result
 member=selected[0]; result.update(version=member['version'],membership=member['path'])
 candidates=[]
 for mount in mounts:
  if mount['version']!=member['version'] or (mount['version']==1 and controller not in mount['controllers']):continue
  root=mount['root']; group=member['path']; suffix=None; mapping='resolved'
  if group==root:suffix=''
  elif root=='/':suffix=group.lstrip('/')
  elif group.startswith(root+'/'):suffix=group[len(root)+1:]
  elif group=='/':
   # A slash membership alone does not establish that this mount contains us.
   try:own_pid=str(os.getpid()) in read_bound(posixpath.join(mount['mountpoint'],'cgroup.procs')).split()
   except (OSError,ValueError,UnicodeError):own_pid=False
   if own_pid:suffix=''; mapping='namespace_relative_established'
  if suffix is not None:
   candidates.append((len(pathlib.PurePosixPath(root).parts),mount['mountpoint'],mount,suffix,mapping))
 if not candidates:
  result['errors'].append('membership-to-mount mapping unresolved'); return result
 # The broadest visible mount of this hierarchy exposes the most ancestors.
 _,_,mount,suffix,mapping=min(candidates,key=lambda c:(c[0],c[1]))
 leaf=posixpath.join(mount['mountpoint'],suffix) if suffix else mount['mountpoint']
 result.update(mapping_status=mapping,mount_root=mount['root'],mountpoint=mount['mountpoint'],resolved_path=leaf,candidate_mounts=len(candidates),visible_reads_complete=True)
 ancestors=[]; current=leaf
 while True:
  ancestors.append(current)
  if current==mount['mountpoint']:break
  parent=posixpath.dirname(current)
  if len(ancestors)>=64 or parent==current:
   result['visible_reads_complete']=False; result['errors'].append('visible ancestor traversal exceeds bound'); return result
  current=parent
 for directory in ancestors:
  sample={'path':directory,'status':'unknown'}; result['observations'].append(sample)
  try:
   if controller=='cpu':
    if member['version']==2:
     raw=read_bound(posixpath.join(directory,'cpu.max')).strip(); fields=raw.split()
     if len(fields)!=2:raise ValueError('invalid cpu.max')
     q,p=fields; period=int(p); quota=None if q=='max' else int(q)
     sample['cpu.max']=raw
    else:
     q=read_bound(posixpath.join(directory,'cpu.cfs_quota_us')).strip(); p=read_bound(posixpath.join(directory,'cpu.cfs_period_us')).strip()
     period=int(p); quota=None if q=='-1' else int(q)
     sample.update(quota_us=q,period_us=p)
    if period<=0 or (quota is not None and quota<0):raise ValueError('invalid CPU quota/period')
    sample.update(status='unlimited' if quota is None else 'finite',cpu_millis=None if quota is None else quota*1000//period)
   else:
    limit_file='memory.max' if member['version']==2 else 'memory.limit_in_bytes'
    used_file='memory.current' if member['version']==2 else 'memory.usage_in_bytes'
    raw=read_bound(posixpath.join(directory,limit_file)).strip(); used=int(read_bound(posixpath.join(directory,used_file)).strip())
    limit=None if raw=='max' and member['version']==2 else int(raw)
    if used<0 or (limit is not None and limit<0):raise ValueError('invalid memory limit/usage')
    if member['version']==1 and limit>=1<<60:limit=None
    sample.update(status='unlimited' if limit is None else 'finite',limit=raw,usage_bytes=used,headroom_bytes=None if limit is None else max(0,limit-used))
  except (OSError,ValueError,UnicodeError) as error:
   result['visible_reads_complete']=False; sample['error']=str(error)[:160]; result['errors'].append(directory+': '+str(error)[:160])
 return result
def measure_capacity(memory_cap):
 provenance={'schema':1,'basis':'visible_cgroup_bounds','ancestor_coverage':'UNKNOWN','effective_capacity':'UNKNOWN','dedicated_capacity':'NOT_ESTABLISHED'}
 row={'cpu_millis':None,'memory_bytes':None,'cpu_ids':[],'capacity_provenance':provenance,'reason':'capacity unknown'}
 try:
  cpus=sorted(os.sched_getaffinity(0))
  if not cpus or any(type(x) is not int or x<0 for x in cpus):raise ValueError('CPU affinity unknown')
  row['cpu_ids']=cpus[:2]; provenance['affinity_cpu_count']=len(cpus)
  groups=memberships(); mounts=cgroup_mounts()
  cpu=resolve_controller('cpu',groups,mounts); memory=resolve_controller('memory',groups,mounts)
  provenance.update(cpu=cpu,memory=memory)
  quotas=[r['cpu_millis'] for r in cpu['observations'] if r['status']=='finite']
  headroom=[r['headroom_bytes'] for r in memory['observations'] if r['status']=='finite']
  provenance['cpu_bound_kind']='visible_quota_and_affinity' if quotas else 'affinity_policy_only'
  if cpu['visible_reads_complete']:row['cpu_millis']=min(2000,len(cpus)*1000,*quotas)
  available=None
  try:
   for line in read_bound('/proc/meminfo').splitlines():
    if line.startswith('MemAvailable:'):
     values=line.split()
     if len(values)!=3 or values[2]!='kB' or int(values[1])<0:raise ValueError('invalid MemAvailable')
     if available is not None:raise ValueError('ambiguous MemAvailable')
     available=int(values[1])*1024
   if available is None:raise ValueError('memory availability unknown')
   provenance['mem_available_bytes']=available
   if memory['visible_reads_complete'] and headroom:row['memory_bytes']=min(memory_cap,available,*headroom)
   elif memory['visible_reads_complete']:memory['errors'].append('all visible memory limits unlimited; explicit entitlement unknown')
  except (OSError,ValueError,UnicodeError) as error:provenance['mem_available_error']=str(error)[:160]
  errors=[*cpu['errors'],*memory['errors']]
  if 'mem_available_error' in provenance:errors.append(provenance['mem_available_error'])
  row['reason']='; '.join(errors)[:320] if errors else 'visible bounds only; hidden ancestors/effective capacity UNKNOWN'
 except (OSError,ValueError,UnicodeError) as error:
  provenance['error']=str(error)[:160]; row['reason']=str(error)[:160]
 return row
'''

INSPECT = REMOTE_COMMON + CAPACITY_PROBE + r'''
import shutil
guard=peer_identity(json.loads(base64.b64decode(sys.argv[4])))
root=pathlib.Path(sys.argv[1]); expected=json.loads(base64.b64decode(sys.argv[2])); memory_cap=int(sys.argv[3])
row={'node':identity(),**guard,'tools':{},'source_ok':False}
row.update(measure_capacity(memory_cap))
row['tools']['python']=sys.version.split()[0]
go_root=pathlib.Path.home()/'.cache/codex-go-1.26.3/go'; go=go_root/'bin/go'
row['tools']['go']=None
if go.is_file() and (go_root/'src/crypto/tls/tls.go').is_file() and (go_root/'VERSION').is_file():
 version=(go_root/'VERSION').read_text().splitlines()[0]
 if version=='go1.26.3':row['tools']['go']={'path':str(go),'sha256':sha(go.read_bytes()),'version':version,'complete':True}
row['tools']['node']=shutil.which('node')
if root.exists():verify(root,expected); row['source_ok']=True
output(row)
'''

STAGE = REMOTE_COMMON + r'''
expected_node=sys.argv[3]
guard=peer_identity(json.loads(base64.b64decode(sys.argv[4])),expected_node,True,'staging')
blob=sys.stdin.buffer.read(16*1024*1024+1)
if len(blob)>16*1024*1024 or sha(blob)!=sys.argv[1]:raise ValueError('archive mismatch')
root=pathlib.Path('/tmp/omegavps-reality-'+sys.argv[1][:20]); packet=json.loads(unpack(blob,64*1024*1024)); expected={'archive_sha256':sys.argv[1],'files':packet['sha256']}
if root.exists():verify(root,expected)
else:
 import io
 previous=sys.stdin
 try:
  sys.stdin=io.TextIOWrapper(io.BytesIO(blob))
   guard=peer_identity(json.loads(base64.b64decode(sys.argv[4])),expected_node,True,'staging')
  exec(base64.b64decode(sys.argv[2]).decode(),{'__name__':'__stage__'})
 finally:sys.stdin=previous
 verify(root,expected)
output({'node':identity(),**guard,'archive_sha256':sys.argv[1],'source_ok':True})
'''

EXECUTE = REMOTE_COMMON + r'''
import fcntl,resource,signal,subprocess
guard=peer_identity(json.loads(base64.b64decode(sys.argv[10])),sys.argv[3],True,'execution')
root=pathlib.Path(sys.argv[1]); job=json.loads(base64.b64decode(sys.argv[2])); host=sys.argv[3]; memory=int(sys.argv[4]); cpu_seconds=int(sys.argv[5]); cpus=json.loads(sys.argv[6]); deadline=float(sys.argv[7])
expected=json.loads(base64.b64decode(sys.argv[8])); verify(root,expected)
if job.get('go'):
 tool=json.loads(base64.b64decode(sys.argv[9])); go=pathlib.Path(tool['path']); go_root=go.parents[1]
 if not go.is_file() or sha(go.read_bytes())!=tool['sha256'] or not (go_root/'src/crypto/tls/tls.go').is_file() or (go_root/'VERSION').read_text().splitlines()[0]!='go1.26.3':raise ValueError('pinned Go changed/incomplete; bootstrap forbidden')
guard=peer_identity(json.loads(base64.b64decode(sys.argv[10])),host,True,'execution')
slot=os.open('/tmp/omegavps-elastic-slot-'+str(os.getuid())+'.lock',os.O_RDWR|os.O_CREAT|os.O_NOFOLLOW,0o600)
fcntl.flock(slot,fcntl.LOCK_EX|fcntl.LOCK_NB)
for task in pathlib.Path('/proc/self/task').iterdir():os.sched_setaffinity(int(task.name),set(cpus))
resource.setrlimit(resource.RLIMIT_AS,(memory,memory)); resource.setrlimit(resource.RLIMIT_CPU,(cpu_seconds,cpu_seconds))
resource.setrlimit(resource.RLIMIT_FSIZE,(8*1024*1024,8*1024*1024))
evidence=root/'verification-results'
if evidence.is_symlink():raise ValueError('evidence symlink')
evidence.mkdir(exist_ok=True)
marker=evidence/('elastic-'+job['id']+'.started')
with marker.open('xb') as stream:
 stream.write(json.dumps({'job':job['id'],'node':host,'pid':os.getpid(),'binding':{k:job[k] for k in ('cohort_id','attempt_id','job_sha256')}}).encode()); stream.flush(); os.fsync(stream.fileno())
args=[sys.executable,str(root/'scripts/reality/run_source_job.py'),sys.argv[2]]
log=evidence/('elastic-'+job['id']+'.log')
with log.open('xb') as output_stream:
 env={k:os.environ[k] for k in ('HOME','PATH') if k in os.environ}
 env.update(GOTOOLCHAIN='local',GOFLAGS='-p=2',GOMAXPROCS='2')
 proc=subprocess.Popen(args,stdout=output_stream,stderr=subprocess.STDOUT,start_new_session=True,env=env,pass_fds=(slot,))
 try:code=proc.wait(timeout=deadline)
 except subprocess.TimeoutExpired:code=None
 # Kill any descendants remaining in this process group even on apparent success.
 try:os.killpg(proc.pid,signal.SIGKILL)
 except ProcessLookupError:pass
 try:proc.wait(timeout=5)
 except subprocess.TimeoutExpired:pass
stopped=False; cleanup_until=time.monotonic()+2
while time.monotonic()<cleanup_until:
 try:os.killpg(proc.pid,0)
 except ProcessLookupError:stopped=True; break
 time.sleep(0.02)
if code is not None and stopped:
 matching=[]
 for p in evidence.glob(job['id']+'-*.json.z'):
  if p.stat().st_size>4*1024*1024:raise ValueError('receipt oversized')
  if p.is_symlink():raise ValueError('receipt symlink')
  data=p.read_bytes(); raw=unpack(data,3*1024*1024)
  value=json.loads(raw)
  if all(value.get(k)==job[k] for k in ('id','cohort_id','attempt_id','job_sha256')):matching.append((p,data,value))
 if len(matching)!=1:raise ValueError('missing/ambiguous durable receipt')
 p,data,value=matching[0]
 with p.open('rb') as stream:os.fsync(stream.fileno())
 events=[]
 with log.open('r') as stream:
  for line in stream:
   if len(line)>65536:raise ValueError('oversized runner event')
   try:row=json.loads(line)
   except ValueError:continue
   if row.get('event')=='head_job_relay':raise ValueError('implicit relay forbidden')
   if row.get('event')=='validation_finished':events.append(row)
 if len(events)!=1:raise ValueError('missing/ambiguous validation event')
 event=events[0]
 if event.get('node')!=host or any(event.get(k)!=job[k] for k in ('cohort_id','attempt_id','job_sha256')):raise ValueError('event identity/binding mismatch')
 terminal={'node':host,'wrapper_pid':os.getpid(),'runner_pid':proc.pid,'runner_exit':code,'process_group_cleanup_confirmed':stopped,'cleanup_scope':'runner_process_group','descendant_containment':'NOT_ESTABLISHED','event':event,'receipt_name':p.name,'receipt_sha256':sha(data),'receipt_bytes':len(data)}
 temporary=evidence/('elastic-'+job['id']+'.terminal.tmp'); final=evidence/('elastic-'+job['id']+'.terminal.json')
 with temporary.open('xb') as stream:stream.write(json.dumps(terminal).encode()); stream.flush(); os.fsync(stream.fileno())
 if final.exists():raise ValueError('terminal already exists')
 os.replace(temporary,final)
 fd=os.open(evidence,os.O_RDONLY); os.fsync(fd); os.close(fd)
 output({'node':host,'terminal':final.name})
else:output({'node':host,'uncertain':True,'process_group_cleanup_confirmed':stopped,'cleanup_scope':'runner_process_group','descendant_containment':'NOT_ESTABLISHED'})
'''

COLLECT = REMOTE_COMMON + r'''
root=pathlib.Path(sys.argv[1]); task=sys.argv[2]; host=sys.argv[3]
if identity()!=host:raise ValueError('receipt peer changed')
evidence=root/'verification-results'; terminal_path=evidence/('elastic-'+task+'.terminal.json')
if evidence.is_symlink():raise ValueError('evidence directory symlink')
if terminal_path.is_symlink() or terminal_path.stat().st_size>65536:raise ValueError('invalid terminal')
terminal=json.loads(terminal_path.read_text()); name=terminal['receipt_name']
if pathlib.Path(name).name!=name:raise ValueError('unsafe receipt name')
p=evidence/name
if p.is_symlink() or not p.is_file() or p.stat().st_size>4*1024*1024:raise ValueError('invalid receipt file')
data=p.read_bytes()
if sha(data)!=terminal['receipt_sha256'] or len(data)!=terminal['receipt_bytes']:raise ValueError('durable receipt changed')
output({'node':identity(),'terminal':terminal,'receipt_b64':base64.b64encode(data).decode()})
'''


class SSHOperationError(ValueError):
    """Bounded stderr retained with the original remote exception text."""
    def __init__(self, returncode, stderr):
        self.returncode, self.stderr = returncode, stderr
        super().__init__('SSH operation failed exit=%s: %s' % (
            returncode, stderr.decode(errors='replace').strip()[:4096]))


def exception_evidence(error):
    chain, visited = [], set()
    while error is not None and id(error) not in visited and len(chain) < 8:
        visited.add(id(error))
        row = {'type': type(error).__name__, 'reason': str(error)[:4096]}
        if isinstance(error, SSHOperationError):
            row.update(returncode=error.returncode, stderr=error.stderr.decode(errors='replace'))
        if isinstance(error, OSError):
            row['errno'] = error.errno
        chain.append(row)
        error = error.__cause__ or (None if error.__suppress_context__ else error.__context__)
    return {'exception_type': chain[0]['type'], 'reason': chain[0]['reason'], 'cause_chain': chain}


def bounded_process(argv, *, data=b"", timeout=30, output_limit=MAX_WIRE):
    """Drain/write pipes incrementally, with a fixed capture cap and owned join.

    POSIX only. This joins the owned local SSH process; it does not establish
    cancellation of remote work or containment of escaped local descendants.
    """
    require(type(output_limit) is int and 1 <= output_limit <= MAX_WIRE and
            0 < timeout <= 900 and len(data) <= MAX_ARCHIVE, "invalid SSH pipe budget")
    process = subprocess.Popen(argv, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                               stderr=subprocess.PIPE, start_new_session=True)
    selector = selectors.DefaultSelector()
    captured, errors, sent = bytearray(), bytearray(), 0
    deadline = time.monotonic() + timeout
    try:
        os.set_blocking(process.stdout.fileno(), False)
        os.set_blocking(process.stderr.fileno(), False)
        os.set_blocking(process.stdin.fileno(), False)
        selector.register(process.stdout, selectors.EVENT_READ)
        selector.register(process.stderr, selectors.EVENT_READ)
        if data:
            selector.register(process.stdin, selectors.EVENT_WRITE)
        else:
            process.stdin.close()
        while selector.get_map():
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                raise subprocess.TimeoutExpired(argv, timeout, output=bytes(captured))
            for key, _ in selector.select(min(remaining, 0.1)):
                if key.fileobj in (process.stdout, process.stderr):
                    buffer, limit = (captured, output_limit) if key.fileobj is process.stdout else (errors, MAX_STDERR)
                    try:
                        chunk = os.read(key.fd, min(65536, limit - len(buffer) + 1))
                    except BlockingIOError:
                        continue
                    if not chunk:
                        selector.unregister(key.fileobj)
                        key.fileobj.close()
                    else:
                        require(len(buffer) + len(chunk) <= limit,
                                'SSH %s exceeds bound' % ('output' if buffer is captured else 'stderr'))
                        buffer.extend(chunk)
                else:
                    try:
                        count = os.write(key.fd, memoryview(data)[sent:sent + 65536])
                    except BlockingIOError:
                        continue
                    except BrokenPipeError:
                        count = 0
                    sent += count
                    if not count or sent == len(data):
                        selector.unregister(key.fileobj)
                        key.fileobj.close()
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise subprocess.TimeoutExpired(argv, timeout, output=bytes(captured))
        process.wait(timeout=remaining)
        if process.returncode != 0:
            raise SSHOperationError(process.returncode, bytes(errors))
        require(sent == len(data), 'SSH incomplete input')
        return bytes(captured)
    except BaseException:
        if process.returncode is None:
            try:
                os.killpg(process.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
        try:
            process.wait(timeout=5)
        except subprocess.TimeoutExpired as error:
            raise RuntimeError("owned local SSH join unconfirmed") from error
        raise
    finally:
        selector.close()
        for stream in (process.stdin, process.stdout, process.stderr):
            if not stream.closed:
                stream.close()


class SSH:
    """Finite SSH subprocess; host key verification is mandatory, no fallback."""
    def __init__(self, user="ms-terminal"):
        require(re.fullmatch(r"[A-Za-z_][A-Za-z0-9_-]{0,31}", user), "invalid SSH user")
        self.user = user

    def __call__(self, target, program, args=(), *, data=b"", timeout=30):
        command = shlex.join(["python3", "-c", program, *map(str, args)])
        argv = ["ssh", "-T", "-p", "2222", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8",
                "-o", "StrictHostKeyChecking=yes", "-o", "ServerAliveInterval=5",
                "-o", "ServerAliveCountMax=2", self.user + "@" + target.host, command]
        # Runner output stays remote. A faulty authenticated endpoint cannot
        # allocate an unbounded controller buffer before the size check.
        output = bounded_process(argv, data=data, timeout=timeout)
        final = output.rstrip(b"\r\n").rsplit(b"\n", 1)[-1]
        require(bool(final), "SSH response missing")
        # INSTALL emits its own receipt before our final record.
        return bounded_json(final, MAX_WIRE)


class SSHAdapter:
    def __init__(self, archive, receipt_dir, *, registry=distribution.registered_targets,
                 ssh=None, worker_memory_bytes=1024**3):
        require(type(worker_memory_bytes) is int and 64 * 1024**2 <= worker_memory_bytes <= 16 * 1024**3,
                "invalid worker memory cap")
        self.archive, self.registry = archive, registry
        self.ssh = ssh or SSH()
        self.memory_cap = worker_memory_bytes
        self.head_runtime = runtime_fingerprint()  # Trusted local kernel, never a registry/SSH assertion.
        self.receipt_dir = Path(receipt_dir)
        self.receipt_dir.mkdir(mode=0o700, parents=True, exist_ok=True)
        self.observed = {}
        self.peer_runtimes = {}
        self.observed_lock = threading.Lock()

    def observations(self):
        with self.observed_lock:
            return copy.deepcopy(self.observed)

    def authorize(self, target):
        require(isinstance(target, Target), "target object required")
        rows = self.registry()
        require(isinstance(rows, list) and len(rows) <= 256 and
                len({r['name'] for r in rows}) == len(rows) and
                len({r['host'] for r in rows}) == len(rows), "invalid authoritative registry")
        require({"name": target.name, "host": target.host} in rows, "target is not registered")
        require(re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9-]{0,62}" + re.escape(distribution.SUFFIX), target.host),
                "unsafe peer hostname")

    def call(self, target, program, args=(), **kwargs):
        require(runtime_fingerprint() == self.head_runtime, 'controller runtime identity changed before connection')
        self.authorize(target)  # Recheck before every connection, not just discovery.
        return self.ssh(target, program, args, **kwargs)

    def identity_contract(self, peer=None, node=None):
        return base64.b64encode(canonical({'controller': self.head_runtime, 'peer': peer, 'node': node})).decode()

    def validate_peer(self, row, previous=None):
        require(isinstance(row, dict) and isinstance(row.get('node'), str) and row['node'],
                'runtime identity unknown: missing peer node')
        current = validate_runtime(row.get('runtime_identity'))
        require(current['boot_id'] != self.head_runtime['boot_id'], 'head/implicit relay is not an execution peer')
        proof, marker = row.get('head_identity'), row.get('head_marker')
        require(isinstance(proof, dict) and proof == {
                    'decision': 'peer', 'basis': 'distinct_kernel_boot_and_bound_namespaces',
                    'controller_sha256': self.head_runtime['sha256']}, 'runtime identity unknown: non-head proof missing')
        require(isinstance(marker, dict) and marker.get('status') in ('absent', 'indeterminate') and
                ((marker['status'] == 'absent' and row.get('on_head') is False) or
                 (marker['status'] == 'indeterminate' and row.get('on_head') is None and
                  isinstance(marker.get('error'), dict) and isinstance(marker['error'].get('type'), str))),
                'head/indeterminate marker evidence inconsistent')
        if previous is not None:
            require(current == previous['runtime_identity'] and row['node'] == previous['node'],
                    'runtime identity changed after inspection')
        return current

    def inspect(self, target):
        with self.observed_lock:
            previous = copy.deepcopy(self.peer_runtimes.get(target.name))
        require(previous is None or previous['host'] == target.host, 'registered runtime host changed')
        manifest = {"archive_sha256": self.archive.sha256, "files_sha256": digest(canonical(self.archive.files))}
        row = self.call(target, INSPECT, [self.archive.remote_root,
                        base64.b64encode(canonical(manifest)).decode(), self.memory_cap,
                        self.identity_contract(previous['runtime_identity'] if previous else None,
                                               previous['node'] if previous else None)])
        require(isinstance(row, dict), 'inspection must be an object')
        with self.observed_lock:
            self.observed[target.name] = copy.deepcopy(row)
        current = self.validate_peer(row, previous)
        with self.observed_lock:
            self.peer_runtimes[target.name] = {'host': target.host, 'node': row['node'],
                                             'runtime_identity': copy.deepcopy(current)}
        provenance = row.get('capacity_provenance')
        require(isinstance(provenance, dict) and provenance.get('schema') == 1 and
                provenance.get('basis') == 'visible_cgroup_bounds' and
                provenance.get('ancestor_coverage') == 'UNKNOWN' and
                provenance.get('effective_capacity') == 'UNKNOWN' and
                all(isinstance(provenance.get(key), dict) and
                    provenance[key].get('visible_reads_complete') is True and
                    provenance[key].get('mapping_status') in ('resolved', 'namespace_relative_established')
                    for key in ('cpu', 'memory')), 'unknown/incomplete visible cgroup provenance')
        cpu, memory = row.get("cpu_millis"), row.get("memory_bytes")
        require(type(cpu) is int and 0 <= cpu <= 2000 and type(memory) is int and
                0 <= memory <= self.memory_cap and isinstance(row.get("cpu_ids"), list) and
                0 < len(row["cpu_ids"]) <= 2 and all(type(x) is int and x >= 0 for x in row['cpu_ids']),
                "unknown CPU/memory/affinity")
        if cpu == 0 or memory == 0:
            return Capacity(cpu, memory, 0, row["node"], eligible=False,
                            reason=row.get('reason') or "zero observed budget")
        if not row.get("source_ok"):
            staged = self.call(target, STAGE, [self.archive.sha256,
                               base64.b64encode(distribution.INSTALL.encode()).decode(), row['node'],
                               self.identity_contract(current, row['node'])],
                               data=self.archive.blob, timeout=90)
            try:
                self.validate_peer(staged, row)
            except ValueError as error:
                raise ValueError('staging identity/source mismatch: ' + str(error)) from error
            require(staged.get("source_ok") is True and staged.get("archive_sha256") == self.archive.sha256,
                    'staging identity/source mismatch')
            row['staging'] = staged
            row['source_ok'] = True
        row['archive_sha256'] = self.archive.sha256
        with self.observed_lock:
            self.observed[target.name] = copy.deepcopy(row)
        return Capacity(cpu, memory, 1, row["node"], {self.archive.sha256: self.archive.files},
                        eligible=True, reason="visible cgroup sample; hidden ancestors/effective capacity UNKNOWN; not physical entitlement")

    def validate_task(self, task):
        spec = task.normalized()
        binding = receipt_binding(spec["job"])
        require(binding["binding_status"] == "bound" and
                spec["job"].get("job_sha256") == binding["job_sha256"], "adapter requires bound job")
        require(re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_-]{0,100}", spec['id']), "runner-safe task ID required")
        require(not spec["retry_safe"] and spec["max_attempts"] == 1, "adapter never retries started work")
        require(spec["cpu_millis"] in (1000, 2000) and spec["memory_bytes"] <= self.memory_cap,
                "task exceeds per-worker pilot budget")
        require(spec['timeout_seconds'] <= 300 and not spec['job'].get('node'),
                'pilot deadline <=300s; Node bootstrap is not supported by this adapter')
        require(type(spec['job'].get('go', False)) is bool, 'Go option must be a boolean')
        require(len(canonical(spec['job'])) <= 48 * 1024, 'job exceeds bounded SSH argument size')
        require(spec["archive_sha256"] == self.archive.sha256 and
                spec["source_files"] == self.archive.files, "task archive differs")
        require(sum(c.get("timeout_seconds", 120) for c in spec['job']['commands']) + 30 <
                spec["timeout_seconds"], "task deadline lacks runner/collection headroom")
        for command in spec['job']['commands']:
            require(type(command.get('min_tests')) is int and command['min_tests'] >= 1,
                    "adapter validation commands require nonvacuous min_tests")
            if 'go' == Path(command['argv'][0]).name:
                require(spec['job'].get('go') is True, 'Go tests require pinned runtime preflight')
        if spec['job'].get('go'):
            bootstrap = 'scripts/audit/cluster_bootstrap.py'
            require(self.archive.contents.get('go.work', b'').splitlines()[:1] == [b'go 1.26.3'] and
                    bootstrap in self.archive.contents and
                    self.archive.contents[bootstrap] == Path(distribution.__file__).parents[1].joinpath('audit/cluster_bootstrap.py').read_bytes(),
                    'Go source/bootstrap contract unavailable; cannot allow bootstrap download')
        return spec

    def execute(self, target, lease):
        with self.observed_lock:
            row = copy.deepcopy(self.observed[target.name])
            previous = copy.deepcopy(self.peer_runtimes.get(target.name))
        require(previous is not None and previous['host'] == target.host, 'inspected runtime identity unknown')
        self.validate_peer(row, previous)
        require(lease['worker'] == target.name and row.get('node') == lease.get('host_id'),
                "lease worker/namespace mismatch")
        require(row.get('source_ok') is True and row.get('archive_sha256') == self.archive.sha256 and
                len(row.get('cpu_ids', [])) >= lease['cpu_millis'] // 1000,
                'fresh staged source/CPU inspection unavailable')
        job = lease['job']
        if job.get('go'):
            tool = row.get('tools', {}).get('go')
            require(isinstance(tool, dict) and tool.get('complete') is True and
                    tool.get('version') == 'go1.26.3' and
                    re.fullmatch('[0-9a-f]{64}', tool.get('sha256', '')),
                    "pinned complete cached Go unavailable; no bootstrap/relay")
        # Node/bootstrap paths may download: unavailable tools block, never skip-pass.
        if job.get('node'):
            require(row.get('tools', {}).get('node'), "Node runtime unavailable")
        manifest = {"archive_sha256": self.archive.sha256, "files_sha256": digest(canonical(self.archive.files))}
        remaining = lease['expires_at'] - time.time() - 5
        require(remaining > 20, "execution lease lacks collection headroom")
        result = self.call(target, EXECUTE, [self.archive.remote_root,
                           base64.b64encode(canonical(job)).decode(), row['node'],
                           lease['memory_bytes'], max(1, math.ceil(remaining * 2)),
                           json.dumps(row['cpu_ids'][:lease['cpu_millis'] // 1000]), remaining - 20,
                            base64.b64encode(canonical(manifest)).decode(),
                             base64.b64encode(canonical(row.get('tools', {}).get('go'))).decode(),
                             self.identity_contract(row['runtime_identity'], row['node'])], timeout=remaining)
        require(result.get('node') == row['node'] and not result.get('uncertain'),
                "runner timeout/cleanup uncertain")
        collected = self.call(target, COLLECT, [self.archive.remote_root, job['id'], row['node']], timeout=15)
        require(collected.get('node') == row['node'], "receipt collected from wrong node")
        terminal = collected['terminal']
        require(terminal.get('node') == row['node'] and terminal.get('runner_exit') == 0 and
                terminal.get('process_group_cleanup_confirmed') is True and
                terminal.get('cleanup_scope') == 'runner_process_group' and
                terminal.get('descendant_containment') == 'NOT_ESTABLISHED',
                "runner/process-group cleanup scope not confirmed")
        require(all(type(terminal.get(key)) is int and terminal[key] > 0
                    for key in ('wrapper_pid', 'runner_pid')), 'runner process evidence missing')
        packed = base64.b64decode(collected['receipt_b64'], validate=True)
        require(len(packed) == terminal['receipt_bytes'] and digest(packed) == terminal['receipt_sha256'],
                "receipt transport digest differs")
        packet = bounded_json(inflate(packed, MAX_RECEIPT), MAX_RECEIPT)
        require(packet.get('node') == row['node'], "implicit relay/wrong packet node")
        local = self.receipt_dir / (job['id'] + '-' + terminal['receipt_sha256'] + '.json.z')
        if local.exists():
            require(local.read_bytes() == packed, "local evidence conflict")
        else:
            with local.open('xb') as stream:
                stream.write(packed)
                stream.flush()
                os.fsync(stream.fileno())
            fd = os.open(local.parent, os.O_RDONLY)
            try:
                os.fsync(fd)
            finally:
                os.close(fd)
        # Keep the actual terminal event and inspection next to the compressed
        # packet. A hash in the checkpoint alone is not a reviewable receipt.
        metadata = canonical({'schema': 1, 'peer': {'name': target.name, 'host': target.host},
                              'archive_sha256': self.archive.sha256, 'inspection': row,
                              'terminal': terminal})
        evidence = local.with_suffix(local.suffix + '.transport.json')
        if evidence.exists():
            require(evidence.read_bytes() == metadata, 'transport evidence conflict')
        else:
            with evidence.open('xb') as stream:
                stream.write(metadata)
                stream.flush()
                os.fsync(stream.fileno())
            fd = os.open(evidence.parent, os.O_RDONLY)
            try:
                os.fsync(fd)
            finally:
                os.close(fd)
        return {"validation_finished": terminal['event'], "packet": packet}


class Driver:
    """Warm up to parallel peers concurrently, then rotate bounded refreshes."""
    def __init__(self, scheduler, adapter, *, max_peers=20, discovery_batch=2):
        require(type(max_peers) is int and 1 <= max_peers <= 20 and
                type(discovery_batch) is int and 1 <= discovery_batch <= max_peers,
                'invalid discovery bounds')
        self.scheduler, self.adapter = scheduler, adapter
        self.max_peers, self.discovery_batch = max_peers, discovery_batch
        self.inspection_parallel = min(scheduler.limits.max_parallel, max_peers)
        self.warmed = False
        self.cursor, self.seen = 0, {}
        self.uncertain = False
        self.discovery_error = None
        self.inspection_failures = {}
        self._inspection_errors = {}
        self.stopping = threading.Event()

    def discover(self):
        rows = self.adapter.registry()
        require(len(rows) <= self.max_peers, "registered peer count exceeds pilot budget")
        # Network work is outside the core lock. The controller can finish a
        # receipt while this bounded rotating batch inspects/stages a new peer.
        selected = []
        if rows:
            width = min(len(rows), self.inspection_parallel,
                        self.discovery_batch if self.warmed else self.inspection_parallel)
            selected = [rows[(self.cursor + offset) % len(rows)] for offset in range(width)]
            self.cursor = (self.cursor + width) % len(rows)
        if self.stopping.is_set():
            return {}
        if selected:
            # All network/staging work remains outside the scheduler lock. A
            # single discovery owner applies the cache only after this batch.
            def inspect_one(row):
                capacity = self.adapter.inspect(Target(**row))
                return row['host'], time.monotonic(), capacity
            with ThreadPoolExecutor(max_workers=min(self.inspection_parallel, len(selected))) as pool:
                pending = [(row, pool.submit(inspect_one, row)) for row in selected]
                for row, future in pending:
                    try:
                        cached = future.result()
                    except Exception as error:
                        self.seen.pop(row['name'], None)
                        self._inspection_errors[row['name']] = (row['host'], error)
                        self.inspection_failures[row['name']] = {'target': dict(row), **exception_evidence(error)}
                    else:
                        self.seen[row['name']] = cached
                        self._inspection_errors.pop(row['name'], None)
                        self.inspection_failures.pop(row['name'], None)
            self.warmed = True
        if self.stopping.is_set():
            return {}
        # Authorization may have changed during staging. Never resurrect the
        # earlier registry snapshot when applying the new capacity cache.
        rows = self.adapter.registry()
        require(len(rows) <= self.max_peers, "registered peer count exceeds pilot budget")
        now, seen, failures = time.monotonic(), dict(self.seen), dict(self._inspection_errors)
        class Cached:
            def inspect(self, target):
                cached = seen.get(target.name)
                if cached and cached[0] == target.host and now - cached[1] < 120:
                    return cached[2]
                failure = failures.get(target.name)
                if failure and failure[0] == target.host:
                    raise failure[1]  # Preserve the originating cause; never mask it with cache-pending.
                raise ValueError('fresh quota/source discovery pending')
        self.scheduler.registry = lambda: rows
        self.scheduler.transport = Cached()
        return self.scheduler.rediscover()

    def run(self, deadline_seconds=180, poll_seconds=1):
        until = time.monotonic() + deadline_seconds
        active = {}
        pool = ThreadPoolExecutor(max_workers=self.scheduler.limits.max_parallel)
        discovery_pool = ThreadPoolExecutor(max_workers=1)
        discovery = None
        try:
            while time.monotonic() < until and not self.uncertain:
                # Process durable completions before potentially slow discovery.
                for future, (name, lease) in list(active.items()):
                    if not future.done():
                        continue
                    del active[future]
                    try:
                        receipt = future.result()
                        accepted = self.scheduler.finish(name, lease['task_id'], lease['token'], receipt)
                        require(accepted, 'late/stale receipt cannot complete task')
                    except Exception:
                        self.uncertain = True
                        try:
                            self.scheduler.worker_failed(name, 'started SSH/receipt/cleanup uncertain; no retry')
                        except (SchedulerError, ValueError):
                            self.scheduler.tick()
                snapshot = self.scheduler.snapshot()
                if any(r['state'] == 'UNCERTAIN' for r in snapshot['tasks'].values()):
                    self.uncertain = True
                    break
                if all(r['state'] in ('SUCCEEDED', 'FAILED', 'BLOCKED') for r in snapshot['tasks'].values()):
                    break
                if discovery is not None and discovery.done():
                    try:
                        discovery.result()
                        self.discovery_error = None
                    except Exception as error:
                        self.discovery_error = exception_evidence(error)
                        if active:
                            self.uncertain = True
                            break
                    discovery = None
                if discovery is None:
                    discovery = discovery_pool.submit(self.discover)
                for name, worker in self.scheduler.snapshot()['workers'].items():
                    if self.uncertain or len(active) >= self.scheduler.limits.max_parallel:
                        break
                    if any(n == name for n, _ in active.values()) or not worker.get('capacity'):
                        continue
                    if not worker['capacity'].get('eligible'):
                        continue
                    try:
                        lease = self.scheduler.pull(name, steal_unstarted=True)
                    except SchedulerError:
                        continue  # Registry freshness/eligibility expired; rediscover.
                    if lease:
                        try:
                            lease = self.scheduler.start(name, lease['task_id'], lease['token'])
                        except SchedulerError:
                            continue
                        if lease:
                            target = Target(**worker['target'])
                            active[pool.submit(self.adapter.execute, target, lease)] = (name, lease)
                time.sleep(poll_seconds)
        finally:
            self.stopping.set()
            discovery_pool.shutdown(wait=True, cancel_futures=True)
            # Killing a local SSH process cannot prove remote cancellation. Leave
            # every unresolved started task UNCERTAIN; never reclaim for new work.
            for future, (name, lease) in active.items():
                try:
                    self.scheduler.worker_failed(name, 'controller stopped with started work unresolved')
                except (SchedulerError, ValueError):
                    pass
            pool.shutdown(wait=True, cancel_futures=True)
        return self.scheduler.snapshot()


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--archive', required=True)
    parser.add_argument('--tasks', required=True, help='JSON list of Task objects; source hashes match archive')
    parser.add_argument('--checkpoint', required=True)
    parser.add_argument('--receipts', required=True)
    parser.add_argument('--output', required=True)
    parser.add_argument('--cpu-millis', type=int, default=4000)
    parser.add_argument('--memory-bytes', type=int, default=2 * 1024**3)
    parser.add_argument('--worker-memory-bytes', type=int, default=1024**3)
    parser.add_argument('--parallel', type=int, default=2)
    parser.add_argument('--deadline', type=float, default=180)
    args = parser.parse_args(argv)
    require(os.name == 'posix' and 1 <= args.parallel <= 20 and 1 <= args.deadline <= 900,
            'bounded Linux head required')
    archive = Archive(args.archive)
    adapter = SSHAdapter(archive, args.receipts, worker_memory_bytes=args.worker_memory_bytes)
    tasks_path = Path(args.tasks)
    require(tasks_path.stat().st_size <= 4 * 1024**2, 'tasks file too large')
    values = json.loads(tasks_path.read_text())
    require(isinstance(values, list) and 1 <= len(values) <= 1000, 'invalid task count')
    tasks = [Task(**value) for value in values]
    for task in tasks:
        adapter.validate_task(task)
    checkpoint = Path(args.checkpoint)
    checkpoint.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    output = Path(args.output)
    output.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    require(not output.exists(), 'output already exists; preserve prior pilot evidence')
    with HeadFence(checkpoint):
        if checkpoint.exists():
            scheduler = ElasticScheduler.recover(checkpoint, adapter.registry, adapter,
                                                stop_on_uncertain=True)
            require(scheduler.limits == Limits(args.cpu_millis, args.memory_bytes,
                    max_parallel=args.parallel, max_workers=20), 'recovery limits differ from pilot arguments')
        else:
            scheduler = ElasticScheduler(checkpoint, adapter.registry, adapter,
                Limits(args.cpu_millis, args.memory_bytes, max_parallel=args.parallel, max_workers=20),
                registry_ttl_seconds=300, stop_on_uncertain=True)
        scheduler.submit(tasks)
        driver = Driver(scheduler, adapter)
        snapshot = driver.run(args.deadline)
        summary = {'schema': 1, 'archive_sha256': archive.sha256,
                   'all_succeeded': all(r['state'] == 'SUCCEEDED' for r in snapshot['tasks'].values()),
                   'tasks': {k: {'state': r['state'], 'attempts': r['attempts'],
                                 'completion': r.get('completion')} for k, r in snapshot['tasks'].items()},
                   'physical_independence_verified': False, 'exactly_once_external': False,
                   'source_policy': 'unchanged source only; no format exception',
                   'resource_policy': 'one slot/peer; <=2 affinity CPUs; observed quota admission; per-process RLIMIT_AS',
                    'capacity_policy': 'visible cgroup bounds; hidden ancestors/effective capacity UNKNOWN',
                    'cleanup_scope': 'runner_process_group', 'descendant_containment': 'NOT_ESTABLISHED',
                    'discovery_policy': {'initial_parallel': driver.inspection_parallel,
                                         'refresh_batch': driver.discovery_batch, 'peer_limit': driver.max_peers},
                   'head': {'pid': os.getpid(), 'hostname': os.uname().nodename},
                   'controller_source_sha256': {name: digest(Path(__file__).with_name(name).read_bytes())
                        for name in ('elastic_ssh.py', 'elastic_scheduler.py', 'distribute_snapshot.py',
                                     'run_source_job.py', 'packet_worker.py')},
                    'workers': snapshot['workers'], 'inspections': adapter.observations(),
                   'discovery_error': driver.discovery_error,
                    'inspection_failures': driver.inspection_failures,
                    'controller_runtime_identity': adapter.head_runtime,
                   'application_integration_claim': False}
        with output.open('x') as stream:
            json.dump(summary, stream, indent=2)
            stream.write('\n')
            stream.flush()
            os.fsync(stream.fileno())
        fd = os.open(output.parent, os.O_RDONLY)
        try:
            os.fsync(fd)
        finally:
            os.close(fd)
    return 0 if summary['all_succeeded'] else 2


if __name__ == '__main__':
    raise SystemExit(main())
