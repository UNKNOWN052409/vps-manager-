import hashlib,json,os,pathlib,signal,subprocess,time
stage=pathlib.Path(__file__).resolve().parent
manifest=json.loads((stage/"manifest.json").read_text())
for x in manifest["files"]:
 p=stage/x["path"]
 assert p.stat().st_size==x["bytes"] and hashlib.sha256(p.read_bytes()).hexdigest()==x["sha256"],x["path"]
result={"schema":1,"attempt":"source07-backup-recovery02","started_unix":time.time(),"prior_attempt":{"script":"sync_milestone_v2.py","outcome":"TIMEOUT_180S_NO_SUCCESS_RECEIPT","sync_stdout_retained":True,"sync_stderr_retained":True},"manifest_sha256":hashlib.sha256((stage/"manifest.json").read_bytes()).hexdigest(),"whitelisted_files":len(manifest["files"]),"whitelisted_bytes":sum(x["bytes"] for x in manifest["files"]),"destination":"gdrive:mscompute-projects/"+stage.name,"operations":[],"status":"BACKUP_NOT_ACCEPTED"}
def active():
 found=[]
 for p in pathlib.Path("/proc").iterdir():
  if not p.name.isdigit():continue
  try:
   args=(p/"cmdline").read_bytes().split(bytes([0]))
   if args and pathlib.Path(os.fsdecode(args[0])).name=="rclone" and any(stage.name.encode() in a for a in args):found.append(int(p.name))
  except (OSError,ValueError):pass
 return found
def run(label,args,timeout):
 with (stage/(label+".stdout.txt")).open("xb") as out,(stage/(label+".stderr.txt")).open("xb") as err:
  p=subprocess.Popen(args,stdout=out,stderr=err,start_new_session=True);t=time.monotonic()
  try:code=p.wait(timeout=timeout);expired=False
  except subprocess.TimeoutExpired:
   expired=True
   try:os.killpg(p.pid,signal.SIGTERM)
   except ProcessLookupError:pass
   try:code=p.wait(timeout=5)
   except subprocess.TimeoutExpired:
    try:os.killpg(p.pid,signal.SIGKILL)
    except ProcessLookupError:pass
    code=p.wait()
 result["operations"].append({"label":label,"exit_code":code,"timed_out":expired,"seconds":time.monotonic()-t})
 return code==0 and not expired
try:
 deadline=time.monotonic()+90
 while active() and time.monotonic()<deadline:time.sleep(2)
 result["prior_transfer_pids_still_active"]=active()
 if result["prior_transfer_pids_still_active"]:raise RuntimeError("PRIOR_TRANSFER_STILL_ACTIVE_NO_DUPLICATE_COPY_STARTED")
 check=["rclone","check",str(stage),result["destination"],"--one-way","--checksum","--include","/manifest.json","--include","/reports/**","--include","/actual-source07-live-probe/**","--include","/source07-affected-regressions/**","--include","/source07-format-oracle/**","--exclude","*","--checkers","16","--log-level","INFO"]
 first=run("recovery02-check-before",check+["--combined",str(stage/"recovery02-check-before.combined.txt")],150)
 if first:result["status"]="REMOTE_WHITELIST_CHECK_PASS_PRIOR_COPY_RECOVERED"
 elif run("recovery02-ms-sync",["ms-sync",stage.name],240) and run("recovery02-check-after",check+["--combined",str(stage/"recovery02-check-after.combined.txt")],150):result["status"]="REMOTE_WHITELIST_CHECK_PASS_AFTER_RESUME"
except Exception as e:result["error"]={"type":type(e).__name__,"detail":str(e)[:500]}
finally:
 result["finished_unix"]=time.time()
 with (stage/"recovery02-receipt.json").open("x") as f:f.write(json.dumps(result,indent=2)+chr(10))
 print(json.dumps(result),flush=True)
raise SystemExit(0 if result["status"].startswith("REMOTE_WHITELIST_CHECK_PASS") else 2)
