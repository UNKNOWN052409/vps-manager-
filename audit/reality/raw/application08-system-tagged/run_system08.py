import hashlib,json,os,pathlib,signal,subprocess,sys,time
stage=pathlib.Path(__file__).resolve().parent
os.chdir(stage)
sys.path.insert(0,str(stage))
from distribute_snapshot import distribute
from seal_source_jobs import seal_jobs
from collect_source_results import collect
started=time.time()
blob=stage/"source08-packet.json.z"
archive=hashlib.sha256(blob.read_bytes()).hexdigest()
assert archive=="79e85ff118b59f0a7752babe17021f814715c98c527d09519f78f4541df09022"
jobs,tasks=seal_jobs(json.loads((stage/"jobs-unsealed.json").read_text()),archive)
distribution=distribute(str(blob))
with (stage/"jobs.json").open("x") as f:f.write(json.dumps(jobs,indent=2)+chr(10))
with (stage/"tasks.txt").open("x") as f:f.write(tasks)
with (stage/"msc.stdout").open("xb") as out,(stage/"msc.stderr").open("xb") as err:
 p=subprocess.Popen(["msc","rs","batch","--tasks-file",str(stage/"tasks.txt")],stdout=out,stderr=err,start_new_session=True)
 try:code=p.wait(timeout=420);timed_out=False
 except subprocess.TimeoutExpired:timed_out=True;os.killpg(p.pid,signal.SIGKILL);code=p.wait()
collection=collect(archive,str(stage/"receipts"))
result={"schema":1,"cohort_id":"application08-system-build-tagged","archive_sha256":archive,"jobs":len(jobs),"selected_roots":11,"distribution_all_targets_ok":distribution,"batch_exit_code":code,"batch_timed_out":timed_out,"collection_all_targets_ok":collection,"started_unix":started,"finished_unix":time.time(),"claim":"Transport only; master must reconcile every requested root terminal pass and exact source/job hashes."}
with (stage/"execution.json").open("x") as f:f.write(json.dumps(result,indent=2)+chr(10))
print(json.dumps(result),flush=True)
raise SystemExit(0 if code==0 and not timed_out else 2)
