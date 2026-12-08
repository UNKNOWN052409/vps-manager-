import hashlib,json,os,pathlib,signal,subprocess,sys,time
stage=pathlib.Path(__file__).resolve().parent
os.chdir(stage)
sys.path.insert(0,str(stage))
from distribute_snapshot import distribute
from seal_source_jobs import seal_jobs
from collect_source_results import collect
started=time.time()
inputs=json.loads((stage/'jobs-unsealed.json').read_text())
manifests=json.loads((stage/'source-manifests.json').read_text())
all_jobs=[]; all_tasks=''; transports=[]
for condition in ['red','green','hb-red','hb-green']:
 blob=stage/(condition+'-source.json.z')
 archive=hashlib.sha256(blob.read_bytes()).hexdigest()
 assert archive==manifests[condition]['archive_sha256']
 jobs,tasks=seal_jobs(inputs[condition],archive)
 all_jobs.extend(jobs);all_tasks+=tasks
 sub=stage/condition;sub.mkdir(exist_ok=False);os.chdir(sub)
 ok=distribute(str(blob));transports.append({'condition':condition,'all_targets_ok':ok});os.chdir(stage)
for name,data in [('jobs.json',json.dumps(all_jobs,indent=2)+'\n'),('tasks.txt',all_tasks)]:
 with (stage/name).open('x') as f:f.write(data)
with (stage/'msc.stdout').open('xb') as out,(stage/'msc.stderr').open('xb') as err:
 p=subprocess.Popen(['msc','rs','batch','--tasks-file',str(stage/'tasks.txt')],stdout=out,stderr=err,start_new_session=True)
 try:code=p.wait(timeout=300);timed_out=False
 except subprocess.TimeoutExpired:timed_out=True;os.killpg(p.pid,signal.SIGKILL);code=p.wait()
collections=[]
for condition in ['red','green','hb-red','hb-green']:
 collections.append({'condition':condition,'all_targets_ok':collect(manifests[condition]['archive_sha256'],str(stage/'receipts'/condition))})
result={'schema':1,'cohort_id':'volume-and-heartbeat08-independent-causal-jobs','jobs':len(all_jobs),'distribution':transports,'batch_exit_code':code,'batch_timed_out':timed_out,'collection':collections,'started_unix':started,'finished_unix':time.time(),'claim':'Transport only. Reconcile exact required compiled failures, upward protection guard, full green suites, source maps and race results before accepting.'}
with (stage/'execution.json').open('x') as f:json.dump(result,f,indent=2)
print(json.dumps(result),flush=True)
raise SystemExit(0 if code==0 and not timed_out else 2)
