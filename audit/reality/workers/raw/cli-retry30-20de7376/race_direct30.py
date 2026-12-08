import base64,hashlib,io,json,os,pathlib,shlex,subprocess,tarfile,time,zlib
stage=pathlib.Path(__file__).resolve().parent
remote='/tmp/cli-retry30-20de7376-race-direct'
n=next(n for n in json.loads(pathlib.Path('/root/mscompute/gradio-terminal/studios.json').read_text())['studios'] if n['name']=='node-13')
host=n['ts_host'];host=host if '.' in host else host+'.tail42abc9.ts.net'
ssh=['ssh','-T','-p','2222','-o','BatchMode=yes','-o','ConnectTimeout=8','ms-terminal@'+host]
mem=io.BytesIO()
with tarfile.open(fileobj=mem,mode='w:gz') as arc:
 for name in ['source-packet.json','worker30.py']:arc.add(stage/name,arcname=name)
blob=mem.getvalue()
distribution=subprocess.run(ssh+['mkdir -p '+remote+' && tar -xzf - -C '+remote],input=blob,capture_output=True,timeout=60)
if distribution.returncode:print(distribution.stderr.decode());raise SystemExit(2)
started=time.time()
r=subprocess.run(ssh+['python3 '+remote+'/worker30.py green-race'],capture_output=True,text=True,timeout=210)
(stage/'race-direct-transport.json').write_text(json.dumps({'node':n['name'],'packet_tar_sha256':hashlib.sha256(blob).hexdigest(),'exit':r.returncode,'started':started,'finished':time.time(),'stdout':r.stdout,'stderr':r.stderr},indent=2)+'\n')
for line in r.stdout.splitlines():
 if not line.startswith('R30_RECEIPT '):continue
 data=json.loads(zlib.decompress(base64.b64decode(line.split(' ',1)[1])))
 (stage/'evidence/green-race.json').write_text(json.dumps(data,indent=2)+'\n')
 print(json.dumps({k:data[k] for k in ['phase','host','cpu_affinity','go_version','exit_code','started_unix','finished_unix']}),flush=True)
 print(data['stdout'][-1800:],flush=True);print(data['stderr'][-1800:],flush=True)
 break
else:print(r.stdout[-4000:],r.stderr[-4000:]);raise SystemExit(2)
raise SystemExit(0 if r.returncode==0 and data['exit_code']==0 else 1)
