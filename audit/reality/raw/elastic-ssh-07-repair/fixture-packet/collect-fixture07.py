import sys
sys.dont_write_bytecode=True
import base64,hashlib,json,pathlib,shlex,subprocess
root=pathlib.Path(__file__).resolve().parent
sys.path.insert(0,str(root/'scripts/reality'))
import distribute_snapshot as distribution
label,peer_name=sys.argv[1:]
if label not in ('red','green','green-attempt02'):raise SystemExit('bad label')
rows=distribution.registered_targets()
matching=[r for r in rows if r['name']==peer_name]
if len(matching)!=1:raise SystemExit('authoritative target absent/ambiguous')
row=matching[0]
names=[label+'-receipt.json',label+'-unittest.log']
if label=='red':names+=['scripts/reality/elastic_ssh.py','scripts/reality/test_elastic_ssh.py']
program="import base64,json,pathlib; root=pathlib.Path('/tmp/mscompute/fixture-packet'); names="+repr(names)+"; paths=[root/n for n in names]; assert all(p.is_file() and p.stat().st_size<=512*1024 for p in paths); print(json.dumps({n:base64.b64encode(p.read_bytes()).decode() for n,p in zip(names,paths)}))"
args=['ssh','-T','-p','2222','-o','BatchMode=yes','-o','ConnectTimeout=8','-o','StrictHostKeyChecking=yes','-o','ServerAliveInterval=5','-o','ServerAliveCountMax=2','ms-terminal@'+row['host'],shlex.join(['python3','-B','-c',program])]
result=subprocess.run(args,capture_output=True,timeout=30)
if result.returncode:raise RuntimeError('receipt collection failed: '+result.stderr.decode(errors='replace')[:2048])
if len(result.stdout)>1400000:raise ValueError('receipt collection exceeds bound')
value=json.loads(result.stdout)
if set(value)!=set(names):raise ValueError('unexpected artifact set')
output=root/'collected'/('green-attempt01' if label=='green' else label)
output.mkdir(parents=True,exist_ok=True)
for name,data in value.items():
 blob=base64.b64decode(data,validate=True); path=output/pathlib.Path(name).name
 if path.exists() and path.read_bytes()!=blob:raise ValueError('artifact conflict')
 if not path.exists():path.write_bytes(blob)
 print(json.dumps({'artifact':str(path.relative_to(root)),'bytes':len(blob),'sha256':hashlib.sha256(blob).hexdigest(),'peer':row}),flush=True)
