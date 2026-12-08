"""Preserve existing head evidence before retrieval recovery; no compilation."""
import hashlib,json,pathlib,shutil,time
C=pathlib.Path(__file__).resolve().parent;R=pathlib.Path('/root/projects/release04')
assert pathlib.Path('/root/mscompute/gradio-terminal/studios.json').is_file()
O=C/'head-before-resume';O.mkdir(exist_ok=True);rows=[];total=0
for f in sorted(R.rglob('*')):
 if not f.is_file() or f.is_symlink() or '__pycache__' in f.parts:continue
 rel=f.relative_to(R);size=f.stat().st_size
 assert size<=30000000 and total+size<=200000000, 'bounded evidence copy exceeded'
 dst=O/rel;dst.parent.mkdir(parents=True,exist_ok=True)
 raw=f.read_bytes();digest=hashlib.sha256(raw).hexdigest()
 if dst.exists():assert hashlib.sha256(dst.read_bytes()).hexdigest()==digest,'preserved evidence conflict'
 else:dst.write_bytes(raw)
 total+=size;rows.append({'path':str(rel),'bytes':size,'sha256':digest})
(O/'preserved-manifest.json').write_text(json.dumps({'created_unix':time.time(),'files':rows,'total_bytes':total},sort_keys=True,indent=2)+'\n')
errors=[]
for f in sorted((R/'retrieval03-parts').glob('*.transport.json')):
 data=json.loads(f.read_text());errors.append({'file':f.name,'attempts':[{'attempt':r.get('attempt'),'exit_code':r.get('exit_code'),'stderr':r.get('stderr'),'bytes_after':r.get('bytes_after')} for r in data]})
print(json.dumps({'preserved_files':len(rows),'preserved_bytes':total,'transport_errors':errors}),flush=True)
