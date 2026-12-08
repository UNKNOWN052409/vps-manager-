import base64,hashlib,json,os,platform,shlex,signal,subprocess,sys,time,zlib
from pathlib import Path
ROOT=Path(__file__).resolve().parent;mode=sys.argv[1];assert mode in ('legacy','fixed');assert platform.node()=='vps-5a8c6940' and os.geteuid()==0,'EXPECTED_AUTHENTICATED_HEAD'
files={'infrastructure_probe.py':(ROOT/('frozen_probe.py' if mode=='legacy' else 'logging-overlay.py')).read_bytes(),'test_infrastructure_certificate34.py':(ROOT/'test_infrastructure_certificate34.py').read_bytes(),'test_infrastructure_probe.py':(ROOT/'test_infrastructure_probe.py').read_bytes()}
payload=base64.b64encode(zlib.compress(json.dumps({'files':{k:base64.b64encode(v).decode() for k,v in files.items()}}).encode())).decode();runner=base64.b64encode((ROOT/'batch_runner.py').read_bytes()).decode();task=ROOT/('tasks-'+mode+'.txt')
commands=[]
for index in range(20):commands.append('python3 -c '+shlex.quote("exec(__import__('base64').b64decode('"+runner+"'))")+' '+shlex.quote(payload)+' '+str(index)+' '+mode)
with task.open('x') as f:f.write('\n'.join(commands)+'\n')
argv=['msc','rs','batch','--tasks-file',str(task),'--count','20','--per-node','1','--retries','0','--json'];start=time.time()
proc=subprocess.Popen(argv,cwd=ROOT,stdin=subprocess.DEVNULL,stdout=subprocess.PIPE,stderr=subprocess.PIPE,start_new_session=True)
try:out,err=proc.communicate(timeout=160)
except subprocess.TimeoutExpired:os.killpg(proc.pid,signal.SIGKILL);out,err=proc.communicate(timeout=5)
for label,data in [('stdout',out),('stderr',err)]:
 with (ROOT/(mode+'-batch.'+label+'.log')).open('xb') as f:f.write(data)
r={'schema':1,'mode':mode,'argv':argv,'exit_code':proc.returncode,'tasks':20,'helper_sha256':hashlib.sha256(files['infrastructure_probe.py']).hexdigest(),'started_unix':start,'finished_unix':time.time(),'stdout_sha256':hashlib.sha256(out).hexdigest(),'stderr_sha256':hashlib.sha256(err).hexdigest()}
with (ROOT/(mode+'-batch-receipt.json')).open('x') as f:json.dump(r,f,indent=2);f.write('\n')
print(json.dumps(r,sort_keys=True));print(out.decode('utf8','replace'));print(err.decode('utf8','replace'),file=sys.stderr);sys.exit(proc.returncode)
