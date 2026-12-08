import hashlib,json,pathlib,platform,shutil
assert platform.node()=='vps-5a8c6940', 'unexpected head; no fallback'
r=pathlib.Path('/root/mscompute/gradio-terminal/studios.json')
assert hashlib.sha256(r.read_bytes()).hexdigest()=='ba5242df8d20a70a5cf7576e0c7da8e699ae7dd5eb413135d84a610e9240b0e6', 'registry changed'
p=shutil.which('ms-sync')
print(json.dumps({'command_path':p,'head_hostname':platform.node()}),flush=True)
if p:
 f=pathlib.Path(p);b=f.read_bytes();assert len(b)<50000,'helper too large'
 print(b.decode(),flush=True)
