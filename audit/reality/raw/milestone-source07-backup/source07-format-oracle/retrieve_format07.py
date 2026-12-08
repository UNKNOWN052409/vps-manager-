import base64,hashlib,json,pathlib,shlex,subprocess,sys
from distribute_snapshot import registered_targets
root=pathlib.Path(__file__).resolve().parent
target=next(x for x in registered_targets() if x['name']=='node-19')
code="import base64,json,pathlib; roots=[pathlib.Path('/tmp/mscompute'),pathlib.Path.home()/'projects',pathlib.Path.home(),pathlib.Path('/tmp')]; rels=['reality-format07-20261207-01/format-output.json','reality-format07-20261207-01/source/format-output.json','format-output.json']; found=[];\nfor r in roots:\n for rel in rels:\n  p=r/rel\n  if p.is_file() and p.stat().st_size<1024*1024 and p not in found:found.append(p)\nprint(json.dumps({'found':[str(p) for p in found],'files':{str(p):base64.b64encode(p.read_bytes()).decode() for p in found}}))"
p=subprocess.run(['ssh','-p','2222','-o','BatchMode=yes','-o','ConnectTimeout=8','ms-terminal@'+target['host'],'python3 -c '+shlex.quote(code)],capture_output=True,timeout=25)
(root/'retrieve-format.stderr').write_bytes(p.stderr)
if p.returncode:raise RuntimeError('SSH_'+str(p.returncode))
data=json.loads(p.stdout)
(root/'retrieve-format-location.json').write_text(json.dumps({'found':data['found']},indent=2))
assert len(data['found'])==1, data['found']
b=base64.b64decode(data['files'][data['found'][0]],validate=True)
assert json.loads(b)['status']=='PASS'
(root/'format-output.json').write_bytes(b)
print(json.dumps({'found':data['found'],'bytes':len(b),'sha256':hashlib.sha256(b).hexdigest()}))
