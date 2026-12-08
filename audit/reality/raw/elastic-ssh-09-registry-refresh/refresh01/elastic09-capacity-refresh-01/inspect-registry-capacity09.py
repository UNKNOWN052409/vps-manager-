import sys
sys.dont_write_bytecode=True
import base64,datetime,hashlib,inspect,json,pathlib,platform,time
ROOT=pathlib.Path(__file__).resolve().parent
SHA=lambda b:hashlib.sha256(b).hexdigest()
NOW=lambda:datetime.datetime.now(datetime.timezone.utc).isoformat()
SEAL=json.loads((ROOT/'refresh-input-seal.json').read_bytes())
for name,expected in SEAL['files'].items():
 if SHA((ROOT/name).read_bytes())!=expected:raise ValueError('sealed refresh input changed: '+name)
sys.path.insert(0,str(ROOT/'scripts/reality'))
import elastic_ssh as repair
BASE=json.loads((ROOT/'resource-refresh-baseline.json').read_bytes())
OUT=ROOT/'outputs';OUT.mkdir(mode=0o700)
(OUT/'transcripts').mkdir(mode=0o700)
def write(name,value):
 with (OUT/name).open('x') as f:json.dump(value,f,indent=2);f.write(chr(10))
def journal(name,value):
 with (OUT/name).open('a') as f:f.write(json.dumps(value,separators=(',',':'))+chr(10))
OPERATION=None
PIPE_COUNT=0
def capture(stdout,stderr,code,sent):
 global PIPE_COUNT
 if OPERATION is None:raise RuntimeError('unattributed SSH pipe')
 for suffix,data in [('stdout.bin',stdout),('stderr.bin',stderr)]:
  with (OUT/'transcripts'/(OPERATION+'.'+suffix)).open('xb') as f:f.write(data)
 journal('pipe-transcripts.jsonl',{'operation':OPERATION,'at_utc':NOW(),'returncode':code,'stdout_bytes':len(stdout),'stdout_sha256':SHA(stdout),'stderr_bytes':len(stderr),'stderr_sha256':SHA(stderr),'stdin_sent_bytes':sent})
 PIPE_COUNT+=1
PIPE_SOURCE=inspect.getsource(repair.bounded_process)
NL=chr(10)
ANCHOR='    finally:'+NL+'        selector.close()'
if PIPE_SOURCE.count(ANCHOR)!=1:raise ValueError('frozen capture boundary differs')
PIPE_OBSERVED=PIPE_SOURCE.replace(ANCHOR,'    finally:'+NL+'        _capture(bytes(captured), bytes(errors), process.returncode, sent)'+NL+'        selector.close()')
NS=dict(repair.__dict__,_capture=capture)
exec(compile(PIPE_OBSERVED,'<refresh09-frozen-pipe-transcript-only>','exec'),NS)
repair.bounded_process=NS['bounded_process']
PROGRAM='import sys'+NL+'sys.dont_write_bytecode=True'+NL+repair.REMOTE_COMMON+repair.CAPACITY_PROBE+r'''
import datetime
now=lambda:datetime.datetime.now(datetime.timezone.utc).isoformat()
contract=json.loads(base64.b64decode(sys.argv[1]));began=now()
try:
 guard=peer_identity(contract,phase='capacity-only discovery')
 row={'node':identity(),**guard,'observed_started_utc':began}
 row.update(measure_capacity(int(sys.argv[2])))
 row['raw_cgroup_membership']=read_bound('/proc/self/cgroup')
 affinity=sorted(os.sched_getaffinity(0))
 if len(affinity)>4096:raise ValueError('affinity observation exceeds bound')
 row['full_affinity_cpu_ids']=affinity
 row['allowed_status_lines']=[x for x in read_bound('/proc/self/status').splitlines() if x.startswith(('Cpus_allowed_list:','Mems_allowed_list:'))]
 final=peer_identity({'controller':contract['controller'],'peer':guard['runtime_identity'],'node':row['node']},expected_node=row['node'],require_peer=True,phase='capacity-only completion')
 row['runtime_revalidated_at_completion']=final['runtime_identity']==guard['runtime_identity']
 row['observed_finished_utc']=now();output(row)
except Exception as error:
 observed={}
 try:observed['runtime_identity']=runtime_fingerprint()
 except Exception as identity_error:observed['runtime_error']={'type':type(identity_error).__name__,'message':str(identity_error)[:1024]}
 try:observed['head_marker']=head_marker()
 except Exception as marker_error:observed['marker_error']={'type':type(marker_error).__name__,'message':str(marker_error)[:1024]}
 output({'probe_error':{'type':type(error).__name__,'message':str(error)[:2048]},'observed_identity_after_denial':observed,'observed_started_utc':began,'observed_finished_utc':now()})
'''
registry_count=0
def registry():
 global registry_count
 before=repair.distribution.REGISTRY.read_bytes();rows=repair.distribution.registered_targets();after=repair.distribution.REGISTRY.read_bytes()
 repair.require(before==after,'authoritative registry changed during sample')
 repair.require(len(rows)<=256 and len({x['name'] for x in rows})==len(rows) and len({x['host'] for x in rows})==len(rows),'ambiguous authoritative registry')
 registry_count+=1
 journal('registry-observations.jsonl',{'at_utc':NOW(),'sequence':registry_count,'registry_sha256':SHA(before),'targets':rows})
 return rows
started=NOW();began=time.monotonic();results=[]
try:
 controller=repair.runtime_fingerprint()
 repair.require(controller==BASE['controller_runtime_identity'],'trusted controller runtime changed from sealed pilot; refresh refused')
 repair.require(repair.distribution.REGISTRY.is_file(),'trusted controller registry inaccessible')
 initial=registry();write('registry-initial.json',{'at_utc':NOW(),'registry_path':str(repair.distribution.REGISTRY),'targets':initial,'controller':controller})
 adapter=repair.SSHAdapter(None,OUT/'inspection-metadata',registry=registry,worker_memory_bytes=536870912)
 repair.require(adapter.head_runtime==controller,'controller runtime changed while starting refresh')
 write('refresh-start.json',{'started_utc':started,'controller_runtime_identity':controller,'cohort_id':SEAL['cohort_id'],'program_sha256':SHA(PROGRAM.encode()),'original_pipe_sha256':SHA(PIPE_SOURCE.encode()),'observed_pipe_sha256':SHA(PIPE_OBSERVED.encode()),'bounds':SEAL['bounds'],'task_executions':0,'stage_or_execute_calls':0})
 for number,target_row in enumerate(sorted(initial,key=lambda x:x['name'])[:20],1):
  remaining=150-(time.monotonic()-began)
  if remaining<=0:break
  target=repair.Target(**target_row);OPERATION='%04d'%number
  old=BASE['observations'].get(target.name)
  previous=old['observation'] if old and old['target']['host']==target.host else None
  item={'target':target_row,'operation':OPERATION,'started_utc':NOW(),'previous_binding_same':previous is not None,'scheduler_admission':'NOT_RUN','task_executions':0}
  journal('ssh-operations.jsonl',dict(item,event='STARTED'))
  tick=time.monotonic()
  try:
   row=adapter.call(target,PROGRAM,[adapter.identity_contract(previous['runtime_identity'] if previous else None,previous['node'] if previous else None),adapter.memory_cap],timeout=min(20,remaining))
   item['observation']=row
   if 'probe_error' in row:
    item.update(status='IDENTITY_OR_PROBE_DENIED',error=row['probe_error'],visible_capacity_eligible=False)
   else:
    adapter.validate_peer(row,previous)
    p=row.get('capacity_provenance',{});cpu=row.get('cpu_millis');memory=row.get('memory_bytes');ids=row.get('cpu_ids')
    mapped=all(isinstance(p.get(k),dict) and p[k].get('visible_reads_complete') is True and p[k].get('mapping_status') in ('resolved','namespace_relative_established') for k in ('cpu','memory'))
    known=(p.get('schema')==1 and p.get('basis')=='visible_cgroup_bounds' and p.get('ancestor_coverage')=='UNKNOWN' and p.get('effective_capacity')=='UNKNOWN' and mapped and type(cpu) is int and 0<=cpu<=2000 and type(memory) is int and 0<=memory<=adapter.memory_cap and isinstance(ids,list) and 0<len(ids)<=2 and all(type(x) is int and x>=0 for x in ids) and row.get('runtime_revalidated_at_completion') is True)
    item.update(status='IDENTITY_PROVEN_RESOURCE_SAMPLE_ONLY',identity_matches_previous=previous is not None,visible_capacity_known=known,visible_capacity_eligible=bool(known and cpu>0 and memory>0),fits_reference_1000mcpu_512MiB=bool(known and cpu>=1000 and memory>=536870912),eligibility_basis='Frozen inspector admission predicates only; no scheduler or task admission run')
  except Exception as error:item.update(status='SSH_OR_ADMISSION_UNAVAILABLE',error=repair.exception_evidence(error),visible_capacity_eligible=False)
  item['elapsed_seconds']=time.monotonic()-tick;item['finished_utc']=NOW();results.append(item)
  journal('peer-observations.jsonl',item);journal('ssh-operations.jsonl',dict(item,event='FINISHED'))
  print(json.dumps({'event':'CAPACITY_REFRESH','worker':target.name,'status':item['status'],'eligible':item.get('visible_capacity_eligible',False),'seconds':item['elapsed_seconds']}),flush=True)
  OPERATION=None
 final=registry();write('registry-final.json',{'at_utc':NOW(),'targets':final})
 old={r['name']:r for r in BASE['targets']};current={r['name']:r for r in final}
 for item in results:
  target=item['target'];item['still_authorized_at_completion']=current.get(target['name'])==target
  if not item['still_authorized_at_completion']:item['visible_capacity_eligible']=False
 unprobed=[r for r in initial if r['name'] not in {x['target']['name'] for x in results}]
 result={'schema':1,'status':'BOUNDED_REFRESH_COMPLETE','cohort_id':SEAL['cohort_id'],'started_utc':started,'finished_utc':NOW(),'elapsed_seconds':time.monotonic()-began,'registry_path':str(repair.distribution.REGISTRY),'controller_runtime_identity':controller,'controller_matches_sealed_pilot':True,'baseline_registry_count':len(old),'initial_targets':initial,'final_targets':final,'added':[r for n,r in current.items() if n not in old],'changed_bindings':[{'previous':old[n],'current':r} for n,r in current.items() if n in old and r['host']!=old[n]['host']],'removed':[r for n,r in old.items() if n not in current],'registry_changed_during_pass':initial!=final,'results':results,'unprobed':unprobed,'registry_observations':registry_count,'actual_ssh_calls':PIPE_COUNT,'new_task_executions':0,'source_stage_or_execute_calls':0,'capacity_policy':'Visible cgroup observation only; hidden ancestor/effective entitlement UNKNOWN; no physical independence or active worker total claim.'}
 write('result.json',result)
 print(json.dumps({'event':'REFRESH_COMPLETE','registered':len(final),'added':len(result['added']),'changed_bindings':len(result['changed_bindings']),'probed':len(results),'identity_proven':sum(x['status']=='IDENTITY_PROVEN_RESOURCE_SAMPLE_ONLY' for x in results),'visible_eligible':sum(x.get('visible_capacity_eligible',False) for x in results),'unavailable':sum(x['status']!='IDENTITY_PROVEN_RESOURCE_SAMPLE_ONLY' for x in results),'unprobed':len(unprobed),'task_executions':0}),flush=True)
except Exception as error:
 write('refresh-unavailable.json',{'schema':1,'status':'REFRESH_UNAVAILABLE','started_utc':started,'finished_utc':NOW(),'error':repair.exception_evidence(error),'partial_results':results,'actual_ssh_calls':PIPE_COUNT,'new_task_executions':0})
 raise
