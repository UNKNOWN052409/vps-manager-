"""Route one bounded DDoS07 Go-only validation to the authorized node04 identity."""
import base64, hashlib, json, os, pathlib, shlex, signal, subprocess, sys, time, zlib
root=pathlib.Path(__file__).resolve().parent
sha=lambda b:hashlib.sha256(b).hexdigest()
remote_code="import base64, hashlib, json, os, pathlib, signal, subprocess, sys, time, zlib\nsha=lambda b:hashlib.sha256(b).hexdigest()\nraw=sys.stdin.buffer.read(3*1024*1024+1)\nif len(raw)>3*1024*1024:raise ValueError('input bound exceeded')\ninput=json.loads(raw)\nroot=pathlib.Path('/tmp/mscompute/omegavps-ddos07-causal-20261207-d0d03ee8-attempt02')\nroot.mkdir(parents=True,exist_ok=False)\nfor name,entry in input['files'].items():\n if name not in ('source-packet.json.z','run_ddos07.py'):raise ValueError('unexpected input')\n data=base64.b64decode(entry['base64'],validate=True)\n if sha(data)!=entry['sha256']:raise ValueError('input pin mismatch')\n with (root/name).open('xb') as f:f.write(data)\nstarted=time.time();code=None;problem=None\nwith (root/'driver.stdout.jsonl').open('xb') as out,(root/'driver.stderr.txt').open('xb') as err:\n process=subprocess.Popen([sys.executable,str(root/'run_ddos07.py')],cwd=root,stdin=subprocess.DEVNULL,stdout=out,stderr=err,start_new_session=True)\n try:code=process.wait(timeout=690)\n except subprocess.TimeoutExpired:\n  problem='TIMEOUT';os.killpg(process.pid,signal.SIGTERM)\n  try:code=process.wait(timeout=5)\n  except subprocess.TimeoutExpired:\n   os.killpg(process.pid,signal.SIGKILL);code=process.wait(timeout=5)\nreceipt={'schema':1,'remote_directory':str(root),'started_unix':started,'finished_unix':time.time(),'driver_exit_code':code,'problem':problem,'input_sha256':{n:e['sha256'] for n,e in input['files'].items()}}\nfiles={};total=0\npaths=[root/'driver.stdout.jsonl',root/'driver.stderr.txt']\noutput=root/'output'\nif output.exists():paths+=sorted(output.iterdir())\nfor path in paths:\n if path.is_symlink() or not path.is_file():raise ValueError('unsafe output')\n if path.stat().st_size>8*1024*1024:raise ValueError('large output')\n data=path.read_bytes();total+=len(data)\n if total>16*1024*1024 or len(files)>=32:raise ValueError('output bound exceeded')\n name=path.relative_to(root).as_posix()\n files[name]={'sha256':sha(data),'bytes':len(data),'base64':base64.b64encode(data).decode()}\nbundle=zlib.compress(json.dumps({'receipt':receipt,'files':files},separators=(',',':')).encode())\nprint(base64.b64encode(bundle).decode(),flush=True)\n"
files={}
for name in ('source-packet.json.z','run_ddos07.py'):
 data=(root/name).read_bytes()
 files[name]={'sha256':sha(data),'base64':base64.b64encode(data).decode()}
if files['source-packet.json.z']['sha256']!='979a8002fb0eaaeae29dc409bdd0caced24b41c615c3b522cd5484a57fa9a198' or files['run_ddos07.py']['sha256']!='1d1a7364d874a4a259a55a8acd226d2e9f84c198da10a8526f488d5520687601':raise ValueError('head input mismatch')
output=root/'retrieved';output.mkdir(exist_ok=False)
argv=['ssh','-o','BatchMode=yes','-o','ConnectTimeout=10','-o','ServerAliveInterval=10','-o','ServerAliveCountMax=2','-p','2222','ms-terminal@ms-mw-4.tail42abc9.ts.net','python3 -c '+shlex.quote(remote_code)]
started=time.time();problem=None;code=None
print(json.dumps({'event':'ssh_validation_started','target':'node-04','source_packet_sha256':'979a8002fb0eaaeae29dc409bdd0caced24b41c615c3b522cd5484a57fa9a198','remote_directory':'/tmp/mscompute/omegavps-ddos07-causal-20261207-d0d03ee8-attempt02'}),flush=True)
process=subprocess.Popen(argv,stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=subprocess.PIPE,start_new_session=True)
try:
 stdout,stderr=process.communicate(json.dumps({'files':files},separators=(',',':')).encode(),timeout=720)
 code=process.returncode
except subprocess.TimeoutExpired:
 problem='SSH_TIMEOUT';os.killpg(process.pid,signal.SIGTERM)
 try:stdout,stderr=process.communicate(timeout=5)
 except subprocess.TimeoutExpired:
  os.killpg(process.pid,signal.SIGKILL);stdout,stderr=process.communicate(timeout=5)
 code=process.returncode
(output/'ssh.stderr.txt').write_bytes(stderr)
transport={'schema':1,'target':'node-04','endpoint':'ms-mw-4.tail42abc9.ts.net','username':'ms-terminal','port':2222,'started_unix':started,'finished_unix':time.time(),'ssh_exit_code':code,'problem':problem,'stderr_bytes':len(stderr),'packet_sha256':'979a8002fb0eaaeae29dc409bdd0caced24b41c615c3b522cd5484a57fa9a198','driver_sha256':'1d1a7364d874a4a259a55a8acd226d2e9f84c198da10a8526f488d5520687601'}
if code!=0 or problem:
 (output/'ssh.stdout.txt').write_bytes(stdout)
 (output/'transport.json').write_text(json.dumps(transport,indent=2)+'\n')
 print(json.dumps({'event':'ssh_validation_failed','ssh_exit_code':code,'problem':problem}),flush=True)
 sys.exit(2)
raw=base64.b64decode(stdout.strip(),validate=True)
if len(raw)>16*1024*1024:raise ValueError('compressed bundle bound')
result=json.loads(zlib.decompress(raw))
if len(result['files'])>32:raise ValueError('output count bound')
total=0;inventory=[]
for name,entry in result['files'].items():
 pure=pathlib.PurePosixPath(name)
 if pure.is_absolute() or '..' in pure.parts or ':' in name or '\\' in name:raise ValueError('unsafe artifact')
 data=base64.b64decode(entry['base64'],validate=True);total+=len(data)
 if total>16*1024*1024 or len(data)>8*1024*1024:raise ValueError('output bytes bound')
 if len(data)!=entry['bytes'] or sha(data)!=entry['sha256']:raise ValueError('artifact pin mismatch')
 target=output/name;target.parent.mkdir(parents=True,exist_ok=True)
 with target.open('xb') as f:f.write(data)
 inventory.append({'file':name,'bytes':len(data),'sha256':sha(data)})
(output/'retrieval-bundle.json.z').write_bytes(raw)
transport.update({'bundle_sha256':sha(raw),'files':inventory,'remote_receipt':result['receipt']})
(output/'transport.json').write_text(json.dumps(transport,indent=2)+'\n')
print(json.dumps({'event':'ssh_validation_retrieved','files':len(inventory),'driver_exit_code':result['receipt']['driver_exit_code'],'bundle_sha256':sha(raw)}),flush=True)
sys.exit(0 if result['receipt']['driver_exit_code']==0 else 2)
