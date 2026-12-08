import os,platform,pathlib,json,hashlib,time
h=platform.node()
result={'schema':1,'head':h,'uid':os.geteuid(),'cwd':os.getcwd(),'at_unix':time.time(),'expected_head':'vps-5a8c6940','processes':[],'project_dirs':[],'tmp_dirs':[]}
if h!='vps-5a8c6940' or os.geteuid()!=0: print(json.dumps(result));raise SystemExit(73)
for p in pathlib.Path('/proc').iterdir():
 if not p.name.isdigit() or int(p.name)==os.getpid(): continue
 try:
  cmd=(p/'cmdline').read_bytes().replace(bytes([0]),b' ').decode('utf-8','replace')
  if any(s in cmd for s in ['run_application09','application09-20261208-0302e2af','APPLICATION-09-REGRESSION','APPLICATION09-','regression09-shard']): result['processes'].append({'pid':int(p.name),'cmdline':cmd,'cwd':os.readlink(p/'cwd')})
 except (OSError,PermissionError): pass
for base,key in [(pathlib.Path('/root/projects'),'project_dirs'),(pathlib.Path('/tmp'),'tmp_dirs')]:
 for p in base.iterdir():
  if 'application09' not in p.name: continue
  row={'path':str(p),'is_dir':p.is_dir(),'is_symlink':p.is_symlink()}
  if p.is_dir() and not p.is_symlink():
   row['files']=[{'name':q.name,'bytes':q.stat().st_size,'mtime':q.stat().st_mtime} for q in p.iterdir() if q.is_file() and not q.is_symlink()]
  result[key].append(row)
print(json.dumps(result,sort_keys=True))
