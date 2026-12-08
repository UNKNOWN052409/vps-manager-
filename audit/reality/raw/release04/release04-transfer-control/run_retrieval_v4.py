"""Run the retained existing-artifact transfer after terminal-state evidence."""
import hashlib,json,pathlib,shutil,subprocess,time
C=pathlib.Path(__file__).resolve().parent;R=pathlib.Path('/root/projects/release04');start=time.time()
assert pathlib.Path('/root/mscompute/gradio-terminal/studios.json').is_file()
snapshots=sorted(C.glob('status-*/snapshot.json'));assert snapshots
s=json.loads(snapshots[-1].read_text());assert not s['head_processes'] and len(s['workers'])==10
assert all('error' not in w and not w['observation']['processes'] for w in s['workers'])
assert s['documents']['final-controller-v3-receipt.json']['data']['exit_code']==2
p=subprocess.run(['python3',str(C/'retrieve_existing_v4.py')],stdout=(C/'retrieval04.log').open('wb'),stderr=subprocess.STDOUT)
receipt={'started_unix':start,'finished_unix':time.time(),'exit_code':p.returncode,'helper_sha256':hashlib.sha256((C/'retrieve_existing_v4.py').read_bytes()).hexdigest(),'log_sha256':hashlib.sha256((C/'retrieval04.log').read_bytes()).hexdigest(),'terminal_snapshot_sha256':hashlib.sha256(snapshots[-1].read_bytes()).hexdigest(),'scope':'existing artifact retrieval only; no compiler rerun or binary execution'}
(C/'retrieval04-launch-receipt.json').write_text(json.dumps(receipt,sort_keys=True,indent=2)+'\n')
O=C/'head-after-resume';O.mkdir(exist_ok=True)
for f in sorted(R.rglob('*')):
 if not f.is_file() or f.is_symlink() or '__pycache__' in f.parts:continue
 rel=f.relative_to(R)
 if any(x in rel.parts for x in ('dist','retrieval03-parts','retrieval03-quarantined')):continue
 assert f.stat().st_size<=30000000
 dst=O/rel;dst.parent.mkdir(parents=True,exist_ok=True)
 if dst.exists():assert dst.read_bytes()==f.read_bytes(),'after-state preservation conflict'
 else:shutil.copyfile(f,dst)
print(json.dumps(receipt),flush=True)
print((C/'retrieval04.log').read_text()[-8000:],flush=True)
raise SystemExit(p.returncode)
