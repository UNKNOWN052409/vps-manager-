import hashlib,json,os,platform,time
from pathlib import Path
ROOT=Path(__file__).resolve().parent;assert platform.node()=='vps-5a8c6940' and os.geteuid()==0
BASE=ROOT.parent;names=["source09-certificate34-20261208-be7152e4","source09-certificate34-20261208-be7152e4"+'-verify',"source09-certificate34-20261208-be7152e4"+'-application'];files=[]
for name in names:
 directory=BASE/name;assert directory.is_dir() and not directory.is_symlink()
 for p in sorted(directory.rglob('*')):
  assert not p.is_symlink(),'UNEXPECTED_LINK'
  if not p.is_file() or p.name=='remote-artifacts-manifest.json':continue
  data=p.read_bytes();files.append({'path':str(p.relative_to(BASE)),'bytes':len(data),'sha256':hashlib.sha256(data).hexdigest()})
active=[]
for p in Path('/proc').iterdir():
 if not p.name.isdigit() or int(p.name)==os.getpid():continue
 try:
  cmd=(p/'cmdline').read_bytes().replace(b'\0',b' ').decode('utf8','replace')
  if any(tag in cmd for tag in ('/tmp/'+"source09-certificate34-20261208-be7152e4",'/packet/nexus','/packet/sentry')):active.append({'pid':int(p.name),'cmdline':cmd[:600]})
 except OSError:pass
r={'schema':1,'head':platform.node(),'files':files,'file_count':len(files),'active_owned_application_processes':active,'finished_unix':time.time()}
with (ROOT/'remote-artifacts-manifest.json').open('x') as f:json.dump(r,f,indent=2,sort_keys=True);f.write('\n')
print(json.dumps({'manifest':str(ROOT/'remote-artifacts-manifest.json'),'files':len(files),'active':active},sort_keys=True))
