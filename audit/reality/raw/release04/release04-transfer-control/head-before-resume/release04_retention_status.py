import json,pathlib,platform,subprocess,time
root=pathlib.Path('/root/projects/release04')
if not pathlib.Path('/root/mscompute/gradio-terminal/studios.json').is_file(): raise RuntimeError('head marker absent')
out={'head_hostname':platform.node(),'observed_unix':time.time(),'files':{},'receipts':{}}
for folder in ('dist','retained'):
 p=root/folder;out['files'][folder]=[{'name':f.name,'bytes':f.stat().st_size,'mtime_ns':f.stat().st_mtime_ns,'header':f.open('rb').read(32).hex()} for f in sorted(p.iterdir()) if f.is_file()] if p.is_dir() else []
for name in ('final-controller-v2-receipt.json','final-controller-receipt.json','collection-final.json','strict-checksums-final.json'):
 p=root/name;out['receipts'][name]=json.loads(p.read_text()) if p.is_file() else None
out['logs']={name:(root/name).read_text()[-3000:] for name in ('final-collector-v2.log','final-collector.log') if (root/name).is_file()}
p=subprocess.run(['ps','-eo','pid,ppid,etime,args'],capture_output=True,text=True);out['transfer_processes']=[line for line in p.stdout.splitlines() if any(w in line for w in ('release04_collect','release04_finalize','scp -q'))]
print(json.dumps(out),flush=True)
