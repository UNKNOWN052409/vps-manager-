import sys
sys.dont_write_bytecode=True
import datetime,hashlib,json,pathlib,time
ROOT=pathlib.Path(__file__).resolve().parent
SHA=lambda b:hashlib.sha256(b).hexdigest()
NOW=lambda:datetime.datetime.now(datetime.timezone.utc).isoformat()
SEAL=json.loads((ROOT/'discovery-input-seal.json').read_bytes())
for name,expected in SEAL['files'].items():
 if SHA((ROOT/name).read_bytes())!=expected:raise ValueError('frozen discovery input changed: '+name)
sys.path.insert(0,str(ROOT/'scripts/reality'))
import elastic_ssh as repair
BASE=json.loads((ROOT/'pilot-preflight-baseline.json').read_bytes())
OUT=ROOT/'outputs';OUT.mkdir(mode=0o700)
def write(name,value):
 with (OUT/name).open('x') as f:json.dump(value,f,indent=2);f.write(chr(10))
start=NOW();began=time.monotonic()
try:
 if not repair.distribution.REGISTRY.is_file():raise RuntimeError('trusted controller registry unavailable')
 controller=repair.runtime_fingerprint()
 before=repair.distribution.REGISTRY.read_bytes();rows=repair.distribution.registered_targets();after=repair.distribution.REGISTRY.read_bytes()
 if before!=after:raise ValueError('authoritative registry changed during observation')
 if len({r['name'] for r in rows})!=len(rows):raise ValueError('duplicate authorized registry names')
 old={r['name']:r for r in BASE['targets']};current={r['name']:r for r in rows}
 additions=[r for r in rows if r['name'] not in old]
 changed=[{'previous':old[n],'current':r} for n,r in current.items() if n in old and old[n]['host']!=r['host']]
 removed=[r for n,r in old.items() if n not in current]
 unchanged=[r for n,r in current.items() if n in old and old[n]['host']==r['host']]
 controller_same=controller==BASE['controller_runtime_identity']
 result={'schema':1,'status':'REGISTRY_DELTA_OBSERVED','started_utc':start,'finished_utc':NOW(),'elapsed_seconds':time.monotonic()-began,'baseline_registry_count':len(old),'current_registered_count':len(rows),'registry_path':str(repair.distribution.REGISTRY),'registry_sha256':SHA(before),'targets':sorted(rows,key=lambda r:r['name']),'added':additions,'changed_bindings':changed,'removed':removed,'unchanged_count':len(unchanged),'unavailable':[],'controller_runtime_identity':controller,'controller_runtime_matches_pilot':controller_same,'candidate_targets':additions+[x['current'] for x in changed],'identity_capacity_ssh_calls':0,'new_task_executions':0,'source_stage_or_execute_calls':0,'existing_workers_reprobed':0,'discovery_only':True}
 write('registry-delta.json',result)
 print(json.dumps({'event':'REGISTRY_DELTA','current_registered':len(rows),'added':len(additions),'changed_bindings':len(changed),'removed':len(removed),'candidate_count':len(result['candidate_targets']),'new_task_executions':0}),flush=True)
except Exception as error:
 write('registry-unavailable.json',{'schema':1,'status':'REGISTRY_UNAVAILABLE','started_utc':start,'finished_utc':NOW(),'error':repair.exception_evidence(error),'additions':'UNKNOWN','new_task_executions':0});raise
