import contextlib, hashlib, json, pathlib, subprocess, sys, time, zlib
stage=pathlib.Path(__file__).resolve().parent
sys.path.insert(0,str(stage))
from distribute_snapshot import INSTALL
from seal_source_jobs import seal_jobs
manifest=json.loads((stage/'source-manifest.json').read_text())
blob=(stage/'source-packet.json.z').read_bytes()
assert hashlib.sha256(blob).hexdigest()==manifest['archive_sha256']
with (stage/'focused-summary.json').open() as stream: focused=json.load(stream)
assert focused['all_expected'] is True and focused['runner_exit_code']==0,'adapter focused tests must pass first'
root=pathlib.Path('/tmp/omegavps-reality-'+manifest['archive_sha256'][:20])
assert (root/'scripts/reality/elastic_ssh.py').is_file()
for name in ('elastic_ssh.py','elastic_scheduler.py','packet_worker.py','distribute_snapshot.py','run_source_job.py'):
 assert hashlib.sha256((root/'scripts/reality'/name).read_bytes()).hexdigest()==manifest['source_sha256']['scripts/reality/'+name]
state=stage/'elastic-live-attempt-01'
state.mkdir(mode=0o700,exist_ok=False)
jobs,tasks=seal_jobs(json.loads((stage/'live-jobs-unsealed.json').read_text()),manifest['archive_sha256'])
with (state/'jobs.json').open('x') as stream:json.dump(jobs,stream,indent=2)
objects=[{'id':job['id'],'job':job,'archive_sha256':manifest['archive_sha256'],'source_files':manifest['source_sha256'],'cpu_millis':1000,'memory_bytes':268435456,'timeout_seconds':120,'max_attempts':1,'retry_safe':False} for job in jobs]
with (state/'tasks.json').open('x') as stream:json.dump(objects,stream,indent=2)
argv=[sys.executable,str(root/'scripts/reality/elastic_ssh.py'),'--archive',str(stage/'source-packet.json.z'),'--tasks',str(state/'tasks.json'),'--checkpoint',str(state/'checkpoint.json'),'--receipts',str(state/'receipts'),'--output',str(state/'result.json'),'--cpu-millis','10000','--memory-bytes','2684354560','--worker-memory-bytes','536870912','--parallel','10','--deadline','300']
started=time.time()
with (state/'controller.stdout').open('xb') as stdout,(state/'controller.stderr').open('xb') as stderr:
 p=subprocess.run(argv,stdout=stdout,stderr=stderr,timeout=450)
receipt={'schema':1,'archive_sha256':manifest['archive_sha256'],'argv':argv,'started_unix':started,'finished_unix':time.time(),'exit_code':p.returncode,'head_local_only':True,'live_result_exists':(state/'result.json').is_file()}
with (state/'execution.json').open('x') as stream:json.dump(receipt,stream,indent=2)
print(json.dumps(receipt),flush=True)
if (state/'result.json').is_file():
 result=json.loads((state/'result.json').read_text())
 print(json.dumps({'all_succeeded':result['all_succeeded'],'tasks':result['tasks'],'workers':len(result['workers']),'inspection_count':len(result['inspections']),'discovery_error':result['discovery_error']}),flush=True)
print((state/'controller.stderr').read_text(errors='replace')[-12000:])
raise SystemExit(p.returncode)
