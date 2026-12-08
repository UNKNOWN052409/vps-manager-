import base64,hashlib,json,os,pathlib,platform,subprocess,sys,time
root=pathlib.Path(__file__).resolve().parent
sha=lambda b:hashlib.sha256(b).hexdigest()
raw=(root/'format-input.json').read_bytes();data=json.loads(raw)
receipt={'schema':1,'started_unix':time.time(),'node':platform.node(),'input_sha256':sha(raw),'files':{},'status':'STARTED'}
try:
 go=pathlib.Path.home()/'.cache/codex-go-1.26.3/go/bin/go';gofmt=go.parent/'gofmt'
 pins={'go_binary_sha256':'d68b7abbc40d0844f673f6cf06ae3cded225c50437c6454fa37ef178d079fe65','gofmt_binary_sha256':'f5b77505ba58bdbf60725592b1499c55f50c89b28757a02227165532a73f8545'}
 assert sha(go.read_bytes())==pins['go_binary_sha256'] and sha(gofmt.read_bytes())==pins['gofmt_binary_sha256'],'pinned cached toolchain unavailable'
 receipt['provenance']={**pins,'format_paths':list(data['files']),'go_path':str(go),'gofmt_path':str(gofmt)}
 for rel,b64 in data['files'].items():
  b=base64.b64decode(b64,validate=True);assert sha(b)==data['sha256'][rel]
  p=subprocess.run([str(gofmt)],input=b,capture_output=True,timeout=15)
  assert p.returncode==0,(rel,p.stderr.decode()[:300])
  receipt['files'][rel]={'preimage_sha256':sha(b),'sha256':sha(p.stdout),'base64':base64.b64encode(p.stdout).decode(),'changed':b!=p.stdout}
 receipt['status']='PASS'
except Exception as error:receipt.update(status='FAIL',error_type=type(error).__name__,error=str(error)[:400])
receipt['finished_unix']=time.time()
with (root/'format-output.json').open('x') as f:json.dump(receipt,f,indent=2)
print(json.dumps({k:v for k,v in receipt.items() if k!='files'}),flush=True)
sys.exit(0 if receipt['status']=='PASS' else 1)
