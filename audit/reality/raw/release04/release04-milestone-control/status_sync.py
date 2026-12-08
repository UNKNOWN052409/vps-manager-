import hashlib,json,os,pathlib,platform,time
C=pathlib.Path(__file__).resolve().parent
assert platform.node()=='vps-5a8c6940'
assert hashlib.sha256(pathlib.Path('/root/mscompute/gradio-terminal/studios.json').read_bytes()).hexdigest()=='ba5242df8d20a70a5cf7576e0c7da8e699ae7dd5eb413135d84a610e9240b0e6'
rows=[]
for p in pathlib.Path('/proc').iterdir():
 if not p.name.isdecimal() or int(p.name)==os.getpid():continue
 try:
  args=(p/'cmdline').read_bytes().decode(errors='replace').split(chr(0))
  if not any(a in ('rclone','/usr/local/bin/ms-sync','/root/projects/release04-milestone-control/sync_frozen.py') for a in args):continue
  if not any('release04-milestone-control' in a for a in args):continue
  rows.append({'pid':int(p.name),'argv':args,'io':(p/'io').read_text()})
 except OSError:pass
log=C/'ms-sync-resume01.log';receipt=C/'ms-sync-resume01-receipt.json'
print(json.dumps({'observed_unix':time.time(),'head_hostname':platform.node(),'processes':rows,'log_tail':log.read_text(errors='replace')[-8000:] if log.exists() else None,'receipt_exists':receipt.is_file()}),flush=True)
