import base64,concurrent.futures,hashlib,io,json,os,pathlib,shlex,subprocess,sys,tarfile,time,zlib
stage=pathlib.Path(__file__).resolve().parent
os.chdir(stage)
phase=sys.argv[1]
remote='/tmp/cli-retry30-20de7376-'+phase
studios=json.loads(pathlib.Path('/root/mscompute/gradio-terminal/studios.json').read_text())['studios']
nodes=[next(n for n in studios if n['name']==name) for name in (['node-19'] if phase=='red-only' else ['node-19','node-13'])]
mem=io.BytesIO()
with tarfile.open(fileobj=mem,mode='w:gz') as arc:
 for name in ['source-packet.json','worker30.py']:arc.add(stage/name,arcname=name)
blob=mem.getvalue()
log=[]
def send(n):
 host=n['ts_host']
 if '.' not in host:host+='.tail42abc9.ts.net'
 target='ms-terminal@'+host
 cmd=['ssh','-T','-p','2222','-o','BatchMode=yes','-o','ConnectTimeout=8',target,'mkdir -p '+remote+' && tar -xzf - -C '+remote]
 r=subprocess.run(cmd,input=blob,capture_output=True,timeout=60)
 item={'node':n['name'],'exit':r.returncode,'stderr':r.stderr.decode(errors='replace')}
 return item
with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:log=list(pool.map(send,nodes))
(stage/(phase+'-distribution.json')).write_text(json.dumps(log,indent=2)+'\n')
if any(x['exit'] for x in log):print(json.dumps(log));sys.exit(2)
phases=['red-regressions'] if phase=='red-only' else ['red-regressions','baseline-existing'] if phase=='red' else ['green-existing','green-race']
# Dispatch only to the selected 2-CPU nodes. Commands are tiny; source arrives as files.
tasks=[]
for n,job in zip(nodes,phases):
 host=n['ts_host']
 if '.' not in host:host+='.tail42abc9.ts.net'
 target='ms-terminal@'+host
 inner=shlex.join(['python3',remote+'/worker30.py',job])
 tasks.append(shlex.join(['ssh','-T','-p','2222','-o','BatchMode=yes','-o','ConnectTimeout=8',target,inner]))
(stage/'tasks.txt').write_text('\n'.join(tasks)+'\n')
batch=subprocess.run(['msc','rs','batch','--tasks-file','tasks.txt','--cpus','2','--per-node','1','--retries','0','--transport','ssh','--timeout','210','--json'],capture_output=True,text=True,timeout=240)
(stage/(phase+'-scheduler.stderr')).write_text(batch.stderr)
(stage/(phase+'-file-batch.json')).write_text(batch.stdout)
results=json.loads(batch.stdout)['results']
for r in results:
 found=False
 for line in r['output'].splitlines():
  if not line.startswith('R30_RECEIPT '):continue
  found=True
  data=json.loads(zlib.decompress(base64.b64decode(line.split(' ',1)[1])))
  out=stage/'evidence';out.mkdir(exist_ok=True)
  (out/(data['phase']+'.json')).write_text(json.dumps(data,indent=2)+'\n')
  print(json.dumps({k:data[k] for k in ['phase','host','cpu_affinity','go_version','exit_code','started_unix','finished_unix']}),flush=True)
  print('\n'.join(s for s in data['stdout'].splitlines() if s.startswith(('--- FAIL','FAIL','ok\t'))),flush=True)
  print(data['stderr'][-4000:] if data['exit_code'] else '',flush=True)
 if not found:print(json.dumps(r),flush=True)
sys.exit(0 if all(r['exit']==0 for r in results) else 2)
