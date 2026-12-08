import hashlib,json,os,pathlib,signal,subprocess,sys,time
stage=pathlib.Path(__file__).resolve().parent
os.chdir(stage)
sys.path.insert(0,str(stage))
from distribute_snapshot import distribute
from seal_source_jobs import seal_jobs
from collect_source_results import collect
blob=(stage/'source-packet.json.z').read_bytes()
archive=hashlib.sha256(blob).hexdigest()
manifest=json.loads((stage/'source-manifest.json').read_text())
assert archive==manifest['archive_sha256']
jobs,tasks=seal_jobs(json.loads((stage/'jobs-unsealed.json').read_text()),archive)
for name,data in [('jobs.json',json.dumps(jobs,indent=2)+'\n'),('tasks.txt',tasks)]:
 with (stage/name).open('x') as f:f.write(data)
started=time.time()
distribution_ok=distribute(str(stage/'source-packet.json.z'))
with (stage/'msc.stdout').open('xb') as out,(stage/'msc.stderr').open('xb') as err:
 p=subprocess.Popen(['msc','rs','batch','--tasks-file',str(stage/'tasks.txt')],stdout=out,stderr=err,start_new_session=True)
 try:code=p.wait(timeout=660);timed_out=False
 except subprocess.TimeoutExpired:
  timed_out=True;os.killpg(p.pid,signal.SIGKILL);code=p.wait()
collection_ok=collect(archive,str(stage/'receipts'))
result={'schema':1,'archive_sha256':archive,'cohort_id':'metrics39-scanner29-followup-20261208','jobs':len(jobs), 'expected_current_min_roots':25, 'expected_scanner_min_methods':11,'started_unix':started,'finished_unix':time.time(),'distribution_all_targets_ok':distribution_ok,'batch_exit_code':code,'batch_timed_out':timed_out,'collection_all_targets_ok':collection_ok,'claim':'Execution transport only; acceptance requires independent receipt reconciliation. This is not live elastic adapter success.'}
with (stage/'execution.json').open('x') as f:json.dump(result,f,indent=2)
print(json.dumps(result),flush=True)
raise SystemExit(0 if code==0 and not timed_out else 2)
