import base64,hashlib,json,platform,subprocess,tempfile,time,zlib
result={'schema':1,'node':platform.node(),'started_unix':time.time(),'scope':'Isolated remote revision comparison; no workspace mutation, merge or credential output','commands':[]}
with tempfile.TemporaryDirectory(prefix='reality-origin-') as temporary:
 def run(args):
  p=subprocess.run(args,capture_output=True,text=True,timeout=180)
  result['commands'].append({'argv':args,'exit_code':p.returncode,'stderr':p.stderr[:3000]})
  if p.returncode:raise RuntimeError('git read failed: '+str(p.returncode))
  return p.stdout
 run(['git','init','--bare',temporary])
 run(['git','-C',temporary,'fetch','--filter=blob:none','--depth=300','https://github.com/UNKNOWN052409/vps-manager-.git','+refs/heads/*:refs/heads/*'])
 result['refs']=run(['git','-C',temporary,'for-each-ref','--format=%(refname) %(objectname)'])
 result['trees']={}
 for name in ['master','auto-backup/daily/vps-manager']:
  result['trees'][name]=run(['git','-C',temporary,'ls-tree','-r','--full-tree',name])
 result['delta']=run(['git','-C',temporary,'diff','--no-renames','--name-status','master','auto-backup/daily/vps-manager'])
result['finished_unix']=time.time()
print('REALITY_REVISIONS_Z '+base64.b64encode(zlib.compress(json.dumps(result).encode())).decode(),flush=True)
