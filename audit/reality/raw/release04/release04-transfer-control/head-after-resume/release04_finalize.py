import json,pathlib,platform,subprocess,time
import release04_head as h
root=h.ROOT;argv=['python3',str(root/'release04_collect_final_v2.py'),'collect'];start=time.time(); helper_sha=h.digest(root/'release04_collect_final_v2.py')
with (root/'final-collector-v2.log').open('wb') as f:p=subprocess.Popen(argv,stdout=f,stderr=subprocess.STDOUT);code=p.wait()
h.save(root/'final-controller-v2-receipt.json',{'argv':argv,'head_hostname':platform.node(),'helper_sha256':helper_sha,'started_unix':start,'finished_unix':time.time(),'exit_code':code,'log_sha256':h.digest(root/'final-collector-v2.log'),'log_bytes':(root/'final-collector-v2.log').stat().st_size,'scope':'final recovery/retention/checksum controller exit; not original compiler exits'});print((root/'final-collector-v2.log').read_text(),flush=True);raise SystemExit(code)
