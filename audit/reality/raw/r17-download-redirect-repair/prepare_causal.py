import contextlib,hashlib,json,os,pathlib,sys
stage=pathlib.Path(__file__).resolve().parent
os.chdir(stage)
sys.path.insert(0,str(stage))
from distribute_snapshot import distribute
from seal_source_jobs import seal_jobs
contracts=json.loads((stage/'contracts-unsealed.json').read_text())
all_jobs=[]
all_tasks=''
for row in contracts:
 folder=stage/row['variant']
 blob=folder/'source-packet.json.z'
 assert hashlib.sha256(blob.read_bytes()).hexdigest()==row['archive_sha256']
 os.chdir(folder)
 with contextlib.redirect_stdout(sys.stderr):
  ok=distribute(str(blob))
 if not ok:raise RuntimeError('registered snapshot distribution incomplete')
 sealed,tasks=seal_jobs([row['job']],row['archive_sha256'])
 all_jobs.extend(sealed)
 all_tasks+=tasks
os.chdir(stage)
with (stage/'jobs.json').open('x') as f:f.write(json.dumps(all_jobs,indent=2)+chr(10))
with (stage/'tasks.txt').open('x') as f:f.write(all_tasks)
print(str(stage/'tasks.txt'),flush=True)
