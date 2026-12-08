import sys
sys.dont_write_bytecode=True
import datetime,hashlib,json,os,pathlib,platform,resource,threading,time,traceback
root=pathlib.Path(__file__).resolve().parent
seal=json.loads((root/'exclusive-candidate.json').read_text())
sha=lambda b:hashlib.sha256(b).hexdigest()
for name,want in seal['staged_files'].items():
 if sha((root/name).read_bytes())!=want:raise ValueError('exclusive candidate differs: '+name)
resource.setrlimit(resource.RLIMIT_FSIZE,(16*1024*1024,16*1024*1024))
resource.setrlimit(resource.RLIMIT_CPU,(120,120))
sys.path.insert(0,str(root/'scripts/reality'))
import elastic_ssh as repair
if not repair.distribution.REGISTRY.is_file():raise RuntimeError('trusted controller registry absent; refuse worker/head substitution')
archive=repair.Archive(root/'repair-source.json.z')
if archive.sha256!=seal['archive_sha256']:raise ValueError('source freeze differs')
for relative,data in archive.contents.items():
 if relative in seal['staged_files'] and sha(data)!=seal['staged_files'][relative]:raise ValueError('controller differs from frozen source')
values=json.loads((root/'tasks.json').read_text())
if len(values)!=2 or any(v['job']['cohort_id']!=seal['cohort_id'] for v in values):raise ValueError('exclusive live job contract differs')
output=root/'outputs'
output.mkdir(mode=0o700)
lock=threading.Lock()
def now():return datetime.datetime.now(datetime.timezone.utc).isoformat()
def write(name,value):
 with (output/name).open('x') as stream:json.dump(value,stream,indent=2);stream.write('\n')
def journal(value):
 with lock:
  with (output/'ssh-operations.jsonl').open('a') as stream:stream.write(json.dumps(value,separators=(',',':'))+'\n')
  print(json.dumps({k:value.get(k) for k in ('event','phase','target','status','elapsed_seconds') if k in value}),flush=True)
raw_ssh=repair.SSH()
programs={repair.digest(v.encode()):name for name,v in [('INSPECT',repair.INSPECT),('STAGE',repair.STAGE),('EXECUTE',repair.EXECUTE),('COLLECT',repair.COLLECT)]}
def actual_ssh(target,program,args=(),**kwargs):
 phase=programs.get(sha(program.encode()),'UNEXPECTED');began=time.monotonic()
 if phase=='UNEXPECTED':raise ValueError('unfrozen SSH program')
 journal({'event':'SSH_STARTED','phase':phase,'target':{'name':target.name,'host':target.host},'at_utc':now(),'program_sha256':sha(program.encode())})
 try:
  result=raw_ssh(target,program,args,**kwargs)
  journal({'event':'SSH_FINISHED','phase':phase,'target':{'name':target.name,'host':target.host},'at_utc':now(),'status':'RETURNED','elapsed_seconds':round(time.monotonic()-began,3),'result':result})
  return result
 except Exception as error:
  journal({'event':'SSH_FINISHED','phase':phase,'target':{'name':target.name,'host':target.host},'at_utc':now(),'status':'ERROR','elapsed_seconds':round(time.monotonic()-began,3),'error':repair.exception_evidence(error)})
  raise
# Reorder the complete fresh canonical registry only; never invent or replace hosts.
preferred={'node-19':0,'node-15':1,'node-04':2}
def registry():
 rows=repair.distribution.registered_targets()
 return sorted(rows,key=lambda row:(preferred.get(row['name'],3),row['name']))
adapter=repair.SSHAdapter(archive,output/'receipts',registry=registry,ssh=actual_ssh,worker_memory_bytes=536870912)
tasks=[repair.Task(**value) for value in values]
for task in tasks:adapter.validate_task(task)
actual_execute=adapter.execute
def traced_execute(target,lease):
 try:return actual_execute(target,lease)
 except Exception as error:
  with lock:write('execute-error-'+lease['task_id']+'.json',{'at_utc':now(),'target':{'name':target.name,'host':target.host},'task_id':lease['task_id'],'error':repair.exception_evidence(error),'traceback':traceback.format_exc()})
  raise
adapter.execute=traced_execute
started=now()
write('execution-start.json',{'schema':1,'started_utc':started,'cohort_id':seal['cohort_id'],'archive_sha256':archive.sha256,'exclusive_candidate_sha256':sha((root/'exclusive-candidate.json').read_bytes()),'controller':{'hostname':platform.node(),'pid':os.getpid(),'runtime_identity':adapter.head_runtime},'tasks':[t.id for t in tasks],'source06_reused':False,'cpu_millis':1000,'memory_bytes':536870912,'max_parallel':1,'deadline_seconds':120})
with repair.HeadFence(output/'checkpoint.json'):
 scheduler=repair.ElasticScheduler(output/'checkpoint.json',registry,adapter,repair.Limits(1000,536870912,max_parallel=1,max_workers=20),registry_ttl_seconds=300,stop_on_uncertain=True)
 scheduler.submit(tasks)
 driver=repair.Driver(scheduler,adapter)
 try:snapshot=driver.run(deadline_seconds=120,poll_seconds=0.25)
 except Exception as error:
  write('controller-exception.json',{'error':repair.exception_evidence(error),'traceback':traceback.format_exc()})
  raise
 result={'schema':1,'started_utc':started,'finished_utc':now(),'cohort_id':seal['cohort_id'],'archive_sha256':archive.sha256,'all_succeeded':all(v['state']=='SUCCEEDED' for v in snapshot['tasks'].values()),'tasks':{k:{'state':v['state'],'attempts':v['attempts'],'completion':v.get('completion')} for k,v in snapshot['tasks'].items()},'workers':snapshot['workers'],'inspections':adapter.observations(),'inspection_failures':driver.inspection_failures,'discovery_error':driver.discovery_error,'controller_runtime_identity':adapter.head_runtime,'controller':{'hostname':platform.node(),'pid':os.getpid()},'source_files':archive.files,'resource_policy':'unchanged measured visible-cgroup admission; one slot/peer; 1000 millis global CPU budget; per-process RLIMIT_AS; no dedicated capacity claim','source_policy':'unchanged','cleanup_scope':'runner_process_group','descendant_containment':'NOT_ESTABLISHED','exactly_once_external':False,'application_integration_claim':False}
 write('result.json',result)
print(json.dumps({'event':'ELASTIC07_LIVE_FINISHED','cohort_id':seal['cohort_id'],'all_succeeded':result['all_succeeded'],'tasks':result['tasks'],'receipt_files':[str(p.relative_to(output)) for p in sorted((output/'receipts').glob('*'))]}),flush=True)
raise SystemExit(0 if result['all_succeeded'] else 2)
