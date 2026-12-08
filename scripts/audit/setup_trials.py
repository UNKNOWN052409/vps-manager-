"""Prepare clean protocol snapshots; text is the only varying input."""
import hashlib,json,shutil,subprocess
from pathlib import Path
ROOT=Path(__file__).resolve().parents[2]
out=ROOT/'audit/context/results';out.mkdir(parents=True,exist_ok=True)
rows={}
for name in ('A','B','C'):
 p=ROOT/'audit/trial-bases'/name
 def git(*a):return subprocess.check_output(['git','-C',str(p),*a],text=True).strip()
 git('init','--quiet');git('config','user.name','Context experiment');git('config','user.email','context@example.invalid')
 git('add','--all')
 if subprocess.run(['git','-C',str(p),'diff','--cached','--quiet']).returncode or not (p/'.git/refs/heads/master').exists():
  git('commit','--quiet','-m','Input snapshot')
 files={x.relative_to(p).as_posix():hashlib.sha256(x.read_bytes()).hexdigest() for x in p.rglob('*') if x.is_file() and '.git' not in x.parts}
 code={k:v for k,v in files.items() if k.startswith('protocol/')}
 rows[name]={'commit':git('rev-parse','HEAD'),'clean':git('status','--porcelain')=='','code':code,'files':files}
assert all(rows[x]['code']==rows['A']['code'] for x in ('B','C'))
(out/'trial-baselines.json').write_text(json.dumps(rows,indent=2)+'\n')
print('TRIAL_BASELINES '+json.dumps({k:{'commit':v['commit'],'clean':v['clean'],'code':v['code'],'text_files':len(v['files'])-len(v['code'])} for k,v in rows.items()}))
