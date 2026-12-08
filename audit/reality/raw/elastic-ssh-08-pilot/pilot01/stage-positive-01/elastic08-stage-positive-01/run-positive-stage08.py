import sys
sys.dont_write_bytecode=True
import base64,datetime,hashlib,json,pathlib,platform,time,traceback
ROOT=pathlib.Path(__file__).resolve().parent
contract_bytes=(ROOT/'stage-positive-contract.json').read_bytes();contract=json.loads(contract_bytes)
sha=lambda b:hashlib.sha256(b).hexdigest()
seal=json.loads((ROOT/'stage-positive-freeze.json').read_text())
if sha(contract_bytes)!=seal['contract_sha256'] or sha(pathlib.Path(__file__).read_bytes())!=seal['program_sha256']:raise ValueError('positive-stage exclusive freeze differs')
parent=pathlib.Path(contract['parent_remote_stage'])
if sha((parent/'exclusive-candidate.json').read_bytes())!=contract['parent_exclusive_candidate_sha256']:raise ValueError('parent source08 freeze differs')
for name,want in contract['controller_source_hashes'].items():
 if sha((parent/name).read_bytes())!=want:raise ValueError('parent controller differs: '+name)
sys.path.insert(0,str(parent/'scripts/reality'))
import elastic_ssh as repair
archive=repair.Archive(parent/'source08-packet.json.z')
if archive.sha256!=contract['archive_sha256'] or len(archive.files)!=761:raise ValueError('source08 archive differs')
prior=json.loads((parent/'outputs/result.json').read_text())
if not prior['all_succeeded'] or prior['cohort_id']!=contract['parent_cohort_id']:raise ValueError('prior positive tasks not accepted')
out=ROOT/'outputs';out.mkdir(mode=0o700)
def now():return datetime.datetime.now(datetime.timezone.utc).isoformat()
def write(name,value):
 with (out/name).open('x') as stream:json.dump(value,stream,indent=2);stream.write('\n')
rows=repair.distribution.registered_targets();write('registry-fresh.json',{'at_utc':now(),'targets':rows})
import inspect
operation=0
def capture(stdout,stderr,returncode,sent):
 for suffix,data in [('stdout.bin',stdout),('stderr.bin',stderr)]:
  (out/(str(operation).zfill(4)+'.'+suffix)).write_bytes(data)
 write(str(operation).zfill(4)+'-pipe.json',{'returncode':returncode,'stdout_sha256':sha(stdout),'stdout_bytes':len(stdout),'stderr_sha256':sha(stderr),'stderr_bytes':len(stderr),'stdin_sent_bytes':sent})
pipe=inspect.getsource(repair.bounded_process);anchor='    finally:\n        selector.close()'
if pipe.count(anchor)!=1:raise ValueError('frozen transport boundary differs')
namespace=dict(repair.__dict__,_capture=capture)
exec(compile(pipe.replace(anchor,'    finally:\n        _capture(bytes(captured),bytes(errors),process.returncode,sent)\n        selector.close()'),'<positive-stage-bounded-pipe-transcript>','exec'),namespace)
repair.bounded_process=namespace['bounded_process']
raw_ssh=repair.SSH()
def ssh(target,program,args=(),**kwargs):
 global operation
 operation+=1
 try:
  value=raw_ssh(target,program,args,**kwargs)
  write(str(operation).zfill(4)+'-ssh.json',{'target':{'name':target.name,'host':target.host},'program_sha256':sha(program.encode()),'at_utc':now(),'status':'RETURNED','result':value});return value
 except Exception as error:
  write(str(operation).zfill(4)+'-ssh.json',{'target':{'name':target.name,'host':target.host},'program_sha256':sha(program.encode()),'at_utc':now(),'status':'ERROR','error':repair.exception_evidence(error)});raise
adapter=repair.SSHAdapter(archive,out/'receipts-unused',ssh=ssh)
if adapter.head_runtime!=prior['controller_runtime_identity']:raise ValueError('controller runtime changed')
manifest={'archive_sha256':archive.sha256,'files_sha256':sha(repair.canonical(archive.files))}
b64=lambda value:base64.b64encode(repair.canonical(value)).decode()
records=[];started=now()
for name in contract['targets']:
 try:
  row=next(row for row in rows if row['name']==name);target=repair.Target(**row)
  prior_peer=prior['inspections'][name]
  identity=adapter.identity_contract(prior_peer['runtime_identity'],prior_peer['node'])
  observed=adapter.call(target,repair.INSPECT,[archive.remote_root,b64(manifest),536870912,identity],timeout=15)
  adapter.validate_peer(observed)
  if observed.get('source_ok') is not True or observed['runtime_identity']!=prior_peer['runtime_identity']:raise ValueError('fresh source/runtime differs')
  began=time.monotonic()
  staged=adapter.call(target,repair.STAGE,[archive.sha256,base64.b64encode(repair.distribution.INSTALL.encode()).decode(),observed['node'],identity],data=archive.blob,timeout=15)
  adapter.validate_peer(staged)
  if staged.get('source_ok') is not True or staged['archive_sha256']!=archive.sha256 or staged['runtime_identity']!=observed['runtime_identity']:raise ValueError('positive STAGE receipt differs')
  record={'target':row,'status':'PASS','at_utc':now(),'fresh_inspection':observed,'positive_stage':staged,'stage_seconds':time.monotonic()-began,'stage_program_sha256':sha(repair.STAGE.encode()),'branch':'EXISTING_VERIFIED_SNAPSHOT','new_task_executions':0}
  records.append(record);write(name+'-positive-stage.json',record)
  print(json.dumps({'event':'SOURCE08_POSITIVE_STAGE','target':name,'status':'PASS','archive_sha256':archive.sha256}),flush=True)
 except Exception as error:
  record={'target_name':name,'status':'FAILED','error':repair.exception_evidence(error),'traceback':traceback.format_exc()};records.append(record);write(name+'-positive-stage.json',record);raise
write('result.json',{'schema':1,'cohort_id':contract['cohort_id'],'parent_cohort_id':contract['parent_cohort_id'],'archive_sha256':archive.sha256,'started_utc':started,'finished_utc':now(),'all_passed':all(r['status']=='PASS' for r in records),'positive_stage_calls':len(records),'new_task_executions':0,'cached_root_branch_only':True,'records':records})
