import base64, hashlib, json, os, shutil, subprocess, time, urllib.request, zlib
from pathlib import Path

def run(argv,timeout=150):
    start=time.monotonic()
    try:
        p=subprocess.run(argv,text=True,stdout=subprocess.PIPE,stderr=subprocess.STDOUT,timeout=timeout,env=dict(os.environ,GIT_TERMINAL_PROMPT='0'))
        return {'command':argv,'exit_code':p.returncode,'seconds':time.monotonic()-start,'output':p.stdout[-14000:]}
    except Exception as exc:
        return {'command':argv,'exit_code':1,'error':str(exc),'seconds':time.monotonic()-start}

out={'timestamp_unix':time.time(),'checks':[],'prior_art':[]}
repo='https://github.com/UNKNOWN052409/vps-manager-.git'
target=Path('/tmp/omegavps-reality-origin-20261207.git')
if not target.exists(): out['checks'].append(run(['git','init','--bare',str(target)]))
out['checks'].append(run(['git','-C',str(target),'fetch','--filter=blob:none','--depth=300',repo,'+refs/heads/*:refs/heads/*'],240))
out['checks'].append(run(['git','-C',str(target),'for-each-ref','--format=%(refname) %(objectname)']))
out['checks'].append(run(['git','-C',str(target),'log','--all','-8','--format=%H %aI %s']))
for url in ('https://docs.kernel.org/admin-guide/cgroup-v2.html','https://distributed.dask.org/en/stable/work-stealing.html','https://docs.ray.io/en/latest/ray-core/scheduling/index.html'):
    start=time.monotonic()
    try:
        with urllib.request.urlopen(url,timeout=45) as r: data=r.read(2000000); status=r.status
        decoded=data.decode('utf8','replace')
        terms=('cpu.max','memory.max','work stealing','locality','resources','scheduling','cpu.stat')
        excerpts=[]
        for term in terms:
            at=decoded.lower().find(term.lower())
            if at>=0: excerpts.append({'term':term,'html':decoded[max(0,at-160):at+700]})
        out['prior_art'].append({'url':url,'status':status,'bytes':len(data),'sha256':hashlib.sha256(data).hexdigest(),'seconds':time.monotonic()-start,'excerpts':excerpts})
    except Exception as exc: out['prior_art'].append({'url':url,'error':str(exc),'seconds':time.monotonic()-start})
print('REALITY_REMOTE_Z '+base64.b64encode(zlib.compress(json.dumps(out,separators=(',',':')).encode())).decode(),flush=True)
