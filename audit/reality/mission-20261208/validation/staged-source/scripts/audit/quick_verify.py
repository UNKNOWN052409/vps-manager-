import json,subprocess,sys,os,time,base64,zlib
from pathlib import Path
sys.path.insert(0,str(Path('scripts/audit').resolve()))
from cluster_bootstrap import ensure_go
go=ensure_go()
r={}
for name,args,cwd in [('python',[sys.executable,'-m','unittest','discover','-s','scripts/tests','-v'],'.'),('policy',[sys.executable,'scripts/check.py','policy'],'.'),('properties',[go,'test','-count=1','./internal/auth','./internal/adapter','./internal/lb','./internal/ddos','./internal/gpumanager','./internal/evolution'],'nexus'),('protocol386',[go,'test','-count=1','./...'],'protocol')]:
 env=dict(os.environ)
 if name=='protocol386':env.update(GOARCH='386',CGO_ENABLED='0')
 start=time.monotonic();v=subprocess.run(args,cwd=cwd,env=env,text=True,stdout=subprocess.PIPE,stderr=subprocess.STDOUT,timeout=240)
 r[name]={'exit_code':v.returncode,'seconds':round(time.monotonic()-start,3),'output':v.stdout[-13000:]}
 print(name,json.dumps(r[name]),flush=True)
v=subprocess.run([sys.executable,'-m','pip','install','--quiet','z3-solver==4.13.3'],text=True,stdout=subprocess.PIPE,stderr=subprocess.STDOUT)
if v.returncode==0:
 v=subprocess.run([sys.executable,'scripts/audit/invariants.py'],text=True,stdout=subprocess.PIPE,stderr=subprocess.STDOUT);r['invariants']={'exit_code':v.returncode,'output':v.stdout}
else:r['invariants']={'exit_code':v.returncode,'output':v.stdout}
print('AUDIT_QUICK_JSON '+json.dumps(r,separators=(',',':')),flush=True)
raise SystemExit(int(any(v['exit_code'] for v in r.values())))
