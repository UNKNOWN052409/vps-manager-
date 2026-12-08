import os,platform,pathlib,json,hashlib,time
r={'schema':1,'head':platform.node(),'expected_head':'vps-5a8c6940','uid':os.geteuid(),'cwd':os.getcwd(),'at_unix':time.time(),'active':[]}
assert r['head']==r['expected_head'] and r['uid']==0,'AUTHENTICATED_EXPECTED_HEAD_REQUIRED'
for p in pathlib.Path('/proc').iterdir():
 if not p.name.isdigit() or int(p.name)==os.getpid():continue
 try:
  cmd=(p/'cmdline').read_bytes().replace(b'\0',b' ').decode('utf-8','replace')
  if any(s in cmd for s in ('run_application09.py','run_application09_regressions.py','certificate34','infrastructure_probe.py')) and 'python3 -c' not in cmd:r['active'].append({'pid':int(p.name),'cmdline':cmd[:1000]})
 except OSError:pass
b=pathlib.Path('/root/projects/source09-r26-recovery-20261208-a550ca72/application/application09-20261208-0302e2af-compiled-bundle.tar.gz')
r['bundle']={'path':str(b),'exists':b.is_file(),'bytes':b.stat().st_size if b.is_file() else None,'sha256':hashlib.sha256(b.read_bytes()).hexdigest() if b.is_file() else None}
print(json.dumps(r,sort_keys=True))
