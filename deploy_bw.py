#!/usr/bin/env python3
"""Upload bandwidth-test-server to Studio and deploy."""
import base64
import subprocess as sp
import sys
import time
import os

API_KEY = os.environ.get("LIGHTNING_API_KEY", "")
BASE_CMD = [
    "python3", 
    r"C:\Users\Unkno\Videos\New folder\vps manager\sentry\cmd\manager\studio_mgr.py",
    "--api-key", API_KEY,
    "exec", "--force", "--"
]

def exec_cmd(cmd, timeout=30):
    full = BASE_CMD + [cmd]
    r = sp.run(full, capture_output=True, text=True, timeout=timeout)
    out = r.stdout.strip()
    # Strip [Exit: N] and leading lines
    lines = [l for l in out.split('\n') if not l.startswith('[Exit:')]
    return '\n'.join(lines), r.returncode

def write_chunks(b64_str, remote_path, chunk_size=3000):
    """Write b64 string to remote file using printf chunks."""
    total = len(b64_str)
    written = 0
    idx = 0
    
    while written < total:
        chunk = b64_str[written:written+chunk_size]
        # Escape single quotes for shell
        escaped = chunk.replace("'", "'\\''")
        cmd = f"printf '%s' '{escaped}' >> {remote_path}"
        out, rc = exec_cmd(cmd, timeout=20)
        if rc != 0:
            print(f"  Chunk {idx} FAILED: {out[:100]}")
            return False
        written += len(chunk)
        idx += 1
        if idx % 20 == 0:
            print(f"  Chunk {idx}: {written}/{total} ({100*written//total}%)")
    
    # Verify
    out, _ = exec_cmd(f"wc -c {remote_path}")
    remote_size = int(out.strip().split()[0]) if out.strip() else 0
    expected_size = len(base64.b64decode(b64_str))
    print(f"  Written: {remote_size} bytes (expected decoded: {expected_size})")
    return remote_size > 0

def decode_file(remote_b64, output_path):
    """Decode b64 file to binary on studio."""
    cmd = f"python3 -c \"import base64; f=open('{remote_b64}'); d=base64.b64decode(f.read()); open('{output_path}','wb').write(d); import os; os.chmod('{output_path}',0o755); print(f'DECODED:{{len(d)}}bytes')\""
    out, rc = exec_cmd(cmd, timeout=30)
    print(f"  Decode: {out[:100]}")
    return rc == 0

if __name__ == '__main__':
    b64_path = r"C:\Users\Unkno\Videos\New folder\vps manager\bwtest\server.b64"
    b64_data = open(b64_path).read().strip()
    print(f"B64 data: {len(b64_data)} chars")
    
    remote_b64 = "/teamspace/studios/this_studio/fabric-test/server.b64"
    output_bin = "/teamspace/studios/this_studio/fabric-test/bandwidth-test-server"
    
    print("Step 1: Uploading b64 to Studio...")
    ok = write_chunks(b64_data, remote_b64)
    if not ok:
        print("FAILED to upload b64")
        sys.exit(1)
    
    print("Step 2: Decoding to binary...")
    ok = decode_file(remote_b64, output_bin)
    if not ok:
        print("FAILED to decode")
        sys.exit(1)
    
    print("Step 3: Verifying...")
    out, _ = exec_cmd(f"ls -la {output_bin} && file {output_bin}")
    print(f"  {out}")
    
    print("Step 4: Running server test...")
    out, _ = exec_cmd(f"cd /teamspace/studios/this_studio/fabric-test && timeout 3 ./bandwidth-test-server 2>&1 || true")
    print(f"  {out[:500]}")
    
    print("DONE")
