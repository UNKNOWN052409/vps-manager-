import base64,hashlib,io,json,os,pathlib,shlex,subprocess,sys,tarfile,time
stage=pathlib.Path(__file__).resolve().parent;os.chdir(stage)
phase=sys.argv[1];nodes=json.loads(pathlib.Path('/root/mscompute/gradio-terminal/studios.json').read_text())['studios'];node=next(n for n in nodes if n['name']=='node-12');host=node['ts_host']+'.tail42abc9.ts.net'
peer=['ssh','-T','-o','BatchMode=yes','-o','ConnectTimeout=8','-p','2222','ms-terminal@'+host];remote='/tmp/mscompute/storage38-20261208'
r={'phase':phase,'target':'node-12','started_unix':time.time(),'steps':[]}
def call(args,data=None,timeout=600):
 p=subprocess.run(args,input=data,capture_output=True,timeout=timeout);return p
# Preserve every setup failure, and retrieve the already-completed control without rerunning it.
if (stage/'receipt-format.json').exists() and not (stage/'attempt-format01-head-missing-toolchain.json').exists():(stage/'receipt-format.json').rename(stage/'attempt-format01-head-missing-toolchain.json')
for name in ['receipt-red02.json']:
 if not (stage/name).exists():
  p=call(peer+['cat '+shlex.quote(remote+'/'+name)],timeout=60);r['steps'].append({'step':'collect_existing','name':name,'exit_code':p.returncode,'stderr':p.stderr.decode()})
  if p.returncode==0:(stage/name).write_bytes(p.stdout)
if phase != 'collect':
 data=io.BytesIO()
 with tarfile.open(fileobj=data,mode='w:gz') as tar:
  for name in ['storage38_runner.py',('source-greenfinal.json.z' if phase=='greenfinal' else 'source-'+phase+'.json.z')]:tar.add(stage/name,arcname=name)
 p=call(peer+['mkdir -p '+shlex.quote(remote)+' && tar -xzf - -C '+shlex.quote(remote)],data.getvalue(),60);r['steps'].append({'step':'stage','exit_code':p.returncode,'stderr':p.stderr.decode()})
 if p.returncode==0:
  command='cd '+shlex.quote(remote)+' && python3 storage38_runner.py '+shlex.quote(phase)
  p=call(peer+[command]);(stage/('transport-'+phase+'.stdout')).write_bytes(p.stdout);(stage/('transport-'+phase+'.stderr')).write_bytes(p.stderr);r['steps'].append({'step':'execute','exit_code':p.returncode,'stdout':p.stdout.decode(),'stderr':p.stderr.decode()})
  q=call(peer+['cat '+shlex.quote(remote+'/receipt-'+phase+'.json')],timeout=60);r['steps'].append({'step':'collect','exit_code':q.returncode,'stderr':q.stderr.decode()})
  if q.returncode==0:(stage/('receipt-'+phase+'.json')).write_bytes(q.stdout)
r['finished_unix']=time.time();r['ok']=all(s['exit_code']==0 for s in r['steps']);(stage/('transport-'+phase+'.json')).write_text(json.dumps(r,indent=2));print(json.dumps(r),flush=True);sys.exit(0 if r['ok'] else 2)
