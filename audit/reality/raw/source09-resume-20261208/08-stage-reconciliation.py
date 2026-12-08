import os,platform,pathlib,json,hashlib,shutil,time
assert platform.node()=="vps-5a8c6940" and os.geteuid()==0
src=pathlib.Path('/root/projects')/"source09-r26-recovery-20261208-a550ca72"
dest=pathlib.Path('/root/projects')/"source09-r26-reconciled-20261208-9690b583"
assert src.is_dir() and not src.is_symlink() and not dest.exists() and dest.parent==pathlib.Path('/root/projects')
dest.mkdir(mode=0o700); rows=[]
for original in [src/'reconciled-result.json']+sorted((src/'analysis-command-outputs').iterdir()):
 assert original.is_file() and not original.is_symlink()
 relative=original.relative_to(src);target=dest/relative;target.parent.mkdir(parents=True,exist_ok=True,mode=0o700)
 data=original.read_bytes()
 with target.open('xb') as f:f.write(data)
 rows.append({'path':relative.as_posix(),'bytes':len(data),'sha256':hashlib.sha256(data).hexdigest()})
manifest={'schema':1,'head':platform.node(),'task':'R26-SOURCE09-VALIDATION','mode':'NEW_RECONCILIATION_OUTPUTS_ONLY','copied_at_unix':time.time(),'source':str(src),'files':rows}
with (dest/'reconciled-artifact-manifest.json').open('x') as f:json.dump(manifest,f,indent=2);f.write(chr(10))
result=json.loads((dest/'reconciled-result.json').read_bytes())
python_rows=[j for j in result['regressions']['job_results'] if j['id']=='APPLICATION09-HANDOFF-VALIDATOR']
print(json.dumps({'path':str(dest),'files':len(rows),'bytes':sum(r['bytes'] for r in rows),'analysis_sha256':hashlib.sha256((dest/'reconciled-result.json').read_bytes()).hexdigest(),'python_case_reconciliation':python_rows},sort_keys=True))
