#!/usr/bin/env python3
"""Run isolated localhost red/green then infrastructure04 on retained05 binaries."""
import hashlib,json,os,platform,pwd,shutil,signal,stat,subprocess,sys,tarfile,tempfile,time
from pathlib import Path
RUN="infrastructure04b-20261207-e84278c3"
EXPECTED_BUNDLE="0d14a909447407ecd4a3d50535df061dddc3d8aa2e2dbc3c6a9a532b6080ee71"
EXPECTED_ORACLE="888b8f335dc5e6ea5bbab583b86e9f61ca0758b84d7475f8fadd2f1a11d84292"
EXPECTED_OLD_HELPER="8c08761b8a037799567ef1b5f76b49641ca939c5557e53a36afec9f31046efc8"
EXPECTED_HELPER="a697ab8dbc0cbcfce8a32fb4abc1f852d66f43bfcf552f3579c5325fa163a91a"
EXPECTED_TEST="5a4785822af735c6732f83db0352c6eb657d23ccac6d0f59816ed559cc77a13d"
EXPECTED_BUILD_RECEIPT="392de7f4df0ade18af73f40c3783c4afee750794bf7b1af8252129229a074d56"
EXPECTED_BWRAP="523da3e7399044be5163aee6f57a77a6bef7454376e28f0a0627920bae1b76b6"
EXPECTED_BINARIES={"nexus":{"bytes":31491897,"sha256":"d33edace13cd83867b895785029da4533ff0e4f2c04b656c799b6e31c17ad323"},"sentry":{"bytes":12454427,"sha256":"d8410e29319fded0cb9f8c4e88b5f9031a08459ee910819d6fe14cdd576947cd"}}
ROOT=Path.cwd()
result={"schema":1,"run_id":RUN,"status":"STARTED","actual_head":platform.node(),"started_unix":time.time(),"steps":[],"application_probe_started":False,"source_writes":False,"builds":False,"downloads":False,"installs":False,"policy_changes":False}
staging=None
staging_id=None

def sha(path):
    h=hashlib.sha256()
    with path.open("rb") as stream:
        for block in iter(lambda:stream.read(1048576),b""):h.update(block)
    return h.hexdigest()

def writej(name,value):
    with (ROOT/name).open("x") as stream:
        json.dump(value,stream,indent=2,sort_keys=True);stream.write("\n")

def progress(name,value):
    writej(RUN+"-"+name+".json",value)
    print(json.dumps({"run_id":RUN,"step":name,**value}),flush=True)

def drop():
    os.umask(0o077)
    os.setgroups([])
    os.setresgid(account.pw_gid,account.pw_gid,account.pw_gid)
    os.setresuid(account.pw_uid,account.pw_uid,account.pw_uid)
    if len(os.sched_getaffinity(0))>2:os.sched_setaffinity(0,set(sorted(os.sched_getaffinity(0))[:2]))
    fields=dict(line.split(":",1) for line in Path("/proc/self/status").read_text().splitlines() if ":" in line)
    if os.getuid()!=account.pw_uid or os.geteuid()!=account.pw_uid or os.getgroups() or int(fields["CapEff"],16) or int(fields["CapPrm"],16):
        raise RuntimeError("NONPRIVILEGED_ZERO_CAPS_REQUIRED")

def run_unprivileged(label,argv,evidence_path,timeout):
    started=time.monotonic()
    proc=subprocess.Popen(argv,cwd=str(staging),env=environment,stdin=subprocess.DEVNULL,stdout=subprocess.PIPE,stderr=subprocess.PIPE,preexec_fn=drop,start_new_session=True)
    timed_out=False
    try:stdout,stderr=proc.communicate(timeout=timeout)
    except subprocess.TimeoutExpired:
        timed_out=True
        os.killpg(proc.pid,signal.SIGKILL);stdout,stderr=proc.communicate(timeout=3)
    step={"label":label,"argv":argv,"exit_code":proc.returncode,"seconds":time.monotonic()-started,"timed_out":timed_out,"parent_reaped":proc.poll() is not None}
    for kind,value in (("stdout",stdout),("stderr",stderr)):
        with (ROOT/(RUN+"-"+label+"-"+kind+".log")).open("xb") as stream:stream.write(value)
        step[kind+"_bytes"]=len(value);step[kind+"_sha256"]=hashlib.sha256(value).hexdigest()
    result["steps"].append(step)
    if evidence_path.is_file():
        data=evidence_path.read_bytes()
        with (ROOT/(RUN+"-"+label+"-evidence.json")).open("xb") as stream:stream.write(data)
        step["evidence_sha256"]=hashlib.sha256(data).hexdigest()
        evidence=json.loads(data)
    else:raise RuntimeError(label+"_NO_EVIDENCE")
    if timed_out:raise RuntimeError(label+"_WRAPPER_TIMEOUT")
    return proc.returncode,evidence

try:
    if platform.system()!="Linux" or os.geteuid()!=0 or platform.node()!="vps-5a8c6940":raise RuntimeError("AUTHORITATIVE_ROOT_HEAD_PARENT_REQUIRED")
    inputs={"retained05-bundle.tar.gz":EXPECTED_BUNDLE,"format-oracle-05.json":EXPECTED_ORACLE,"infrastructure_probe.py":EXPECTED_HELPER,"test_infrastructure_localhost.py":EXPECTED_TEST}
    for name,digest in inputs.items():
        if sha(ROOT/name)!=digest:raise RuntimeError("INPUT_HASH_MISMATCH_"+name)
    if sha(Path("/usr/bin/bwrap"))!=EXPECTED_BWRAP:raise RuntimeError("BWRAP_HASH_MISMATCH")
    account=pwd.getpwnam("nobody")
    if account.pw_uid<=0 or account.pw_gid<=0:raise RuntimeError("EXISTING_NONPRIVILEGED_ACCOUNT_REQUIRED")
    staging=Path(tempfile.mkdtemp(prefix=RUN+"-head-",dir="/tmp"));staging.chmod(0o700)
    current=staging.lstat();staging_id=(current.st_dev,current.st_ino)
    with tarfile.open(ROOT/"retained05-bundle.tar.gz","r:gz") as archive:
        members=archive.getmembers()
        if len(members)>2500 or sum(m.size for m in members)>256*1024*1024:raise RuntimeError("BUNDLE_SIZE_BOUND")
        for member in members:
            destination=(staging/member.name).resolve()
            if not destination.is_relative_to(staging) or destination==staging or not(member.isdir() or member.isfile()):raise RuntimeError("UNSAFE_BUNDLE_MEMBER")
        archive.extractall(staging,members=members,filter="data")
    source=staging/"source"
    oracle=json.loads((ROOT/"format-oracle-05.json").read_text())
    for rel,digest in oracle["final_source_sha256"].items():
        if sha(source/rel)!=digest:raise RuntimeError("RETAINED_SOURCE_ORACLE_MISMATCH")
    if sha(staging/"build-receipt.json")!=EXPECTED_BUILD_RECEIPT:raise RuntimeError("BUILD_RECEIPT_HASH_MISMATCH")
    receipt=json.loads((staging/"build-receipt.json").read_text())
    if receipt["formatted_source_sha256"]!=oracle["final_source_sha256"]:raise RuntimeError("BUILD_SOURCE_MAP_MISMATCH")
    if sha(source/"infra-build.json")!=receipt["manifest_sha256"]:raise RuntimeError("MANIFEST_HASH_MISMATCH")
    for name,info in EXPECTED_BINARIES.items():
        binary=source/"bin"/name
        if sha(binary)!=info["sha256"] or binary.stat().st_size!=info["bytes"]:raise RuntimeError("BINARY_HASH_OR_SIZE_MISMATCH")
    old_helper=source/"scripts/reality/infrastructure_probe.py"
    if sha(old_helper)!=EXPECTED_OLD_HELPER:raise RuntimeError("OLD_PROBE_HASH_MISMATCH")
    corrected=staging/"corrected-infrastructure_probe.py"
    test=staging/"test_infrastructure_localhost.py"
    shutil.copyfile(ROOT/"infrastructure_probe.py",corrected)
    shutil.copyfile(ROOT/"test_infrastructure_localhost.py",test)
    for item in sorted(staging.rglob("*"),key=lambda p:len(p.parts),reverse=True):
        if item.is_symlink():raise RuntimeError("UNEXPECTED_STAGING_LINK")
        os.chown(item,account.pw_uid,account.pw_gid)
        item.chmod(0o700 if item.is_dir() else 0o500 if item.parent==source/"bin" else 0o400)
    os.chown(staging,account.pw_uid,account.pw_gid);staging.chmod(0o700)
    environment={"PATH":"/usr/local/bin:/usr/bin:/bin","HOME":str(staging),"TMPDIR":str(staging),"LC_ALL":"C","PYTHONDONTWRITEBYTECODE":"1","GOMAXPROCS":"2"}
    python=str(Path(sys.executable).resolve())
    result.update(input_hashes=inputs,source_files=len(oracle["final_source_sha256"]),gofmt_inputs=108,binaries=EXPECTED_BINARIES,build_receipt_sha256=EXPECTED_BUILD_RECEIPT,manifest_sha256=receipt["manifest_sha256"],old_helper_sha256=EXPECTED_OLD_HELPER,corrected_helper_sha256=EXPECTED_HELPER,test_sha256=EXPECTED_TEST,bwrap_sha256=EXPECTED_BWRAP,unprivileged_identity={"uid":account.pw_uid,"gid":account.pw_gid,"groups":[],"CapEff":0,"CapPrm":0})
    for name,path in (("build-receipt.json",staging/"build-receipt.json"),("infra-build.json",source/"infra-build.json")):
        with (ROOT/(RUN+"-"+name)).open("xb") as stream:stream.write(path.read_bytes())
    progress("inputs-verified",{"head":platform.node(),"source_files":752,"bundle_sha256":EXPECTED_BUNDLE,"helper_sha256":EXPECTED_HELPER,"uid":account.pw_uid})
    old_out=staging/"focused-old.json"
    old_rc,old=run_unprivileged("focused-old",[python,"-I",str(test),"--probe",str(old_helper),"--bwrap","/usr/bin/bwrap","--output",str(old_out)],old_out,25)
    result["focused_old"]={"exit_code":old_rc,"status":old.get("status"),"checks":old.get("checks",{})}
    progress("focused-old",result["focused_old"])
    if old_rc!=1 or old.get("checks",{}).get("http_error_reporting",{}).get("status")!="FAIL" or old.get("checks",{}).get("localhost_resolution",{}).get("status")!="FAIL" or any(old.get("checks",{}).get(k,{}).get("status")!="PASS" for k in ("isolation","no_outward_route")) or not old.get("temporary_state_removed"):raise RuntimeError("OLD_REPLAY_DID_NOT_SHOW_EXPECTED_ISOLATED_RESOLUTION_FAILURE")
    fixed_out=staging/"focused-fixed.json"
    fixed_rc,fixed=run_unprivileged("focused-fixed",[python,"-I",str(test),"--probe",str(corrected),"--bwrap","/usr/bin/bwrap","--output",str(fixed_out)],fixed_out,25)
    result["focused_fixed"]={"exit_code":fixed_rc,"status":fixed.get("status"),"checks":fixed.get("checks",{})}
    progress("focused-fixed",result["focused_fixed"])
    if fixed_rc!=0 or fixed.get("status")!="PASS" or not fixed.get("temporary_state_removed") or len(fixed.get("checks",{}))!=5 or any(c.get("status")!="PASS" for c in fixed["checks"].values()):raise RuntimeError("CORRECTED_FOCUSED_REGRESSION_FAILED")
    result["application_probe_started"]=True
    evidence_path=staging/"live-evidence.json"
    argv=[python,"-I",str(corrected),"--nexus",str(source/"bin/nexus"),"--sentry",str(source/"bin/sentry"),"--manifest",str(source/"infra-build.json"),"--source-root",str(source),"--output",str(evidence_path),"--bwrap","/usr/bin/bwrap","--deadline","180"]
    progress("live-start",{"same_retained05_binaries":True,"corrected_helper_sha256":EXPECTED_HELPER})
    rc,live=run_unprivileged("live",argv,evidence_path,210)
    result.update(probe_exit_code=rc,probe_status=live.get("status"),checks={k:v.get("status") for k,v in live.get("checks",{}).items()},probe_temporary_state_removed=live.get("temporary_state_removed"),probe_supervisor_reaped=live.get("metadata",{}).get("supervisor",{}).get("reaped"),status="PROBE_"+str(live.get("status")))
    if rc!=live.get("exit_code"):raise RuntimeError("LIVE_EXIT_EVIDENCE_MISMATCH")
    for rel,digest in oracle["final_source_sha256"].items():
        if sha(source/rel)!=digest:raise RuntimeError("RETAINED_SOURCE_CHANGED_DURING_RUN")
    for name,info in EXPECTED_BINARIES.items():
        if sha(source/"bin"/name)!=info["sha256"]:raise RuntimeError("RETAINED_BINARY_CHANGED_DURING_RUN")
    result["retained_source_and_binaries_unchanged"]=True
    progress("live-finished",{"status":result["status"],"exit_code":rc,"checks":result["checks"]})
except Exception as exc:
    result.update(status="BLOCKED_OR_FAILED",exception_type=type(exc).__name__,error=str(exc)[:1000])
    progress("blocked",{"exception":type(exc).__name__,"error":result["error"]})
finally:
    if staging is not None:
        try:
            current=staging.lstat()
            if staging.parent!=Path("/tmp") or not staging.name.startswith(RUN+"-head-") or not stat.S_ISDIR(current.st_mode) or (current.st_dev,current.st_ino)!=staging_id or not shutil.rmtree.avoids_symlink_attacks:raise RuntimeError("STAGING_CLEANUP_IDENTITY_MISMATCH")
            shutil.rmtree(staging);result["head_temporary_state_removed"]=not staging.exists()
        except Exception as exc:result.update(head_temporary_state_removed=False,cleanup_error=type(exc).__name__)
    result["finished_unix"]=time.time()
    writej(RUN+"-result.json",result)
    print(json.dumps({"run_id":RUN,"step":"complete","status":result["status"],"probe_status":result.get("probe_status"),"error":result.get("error"),"head_cleanup":result.get("head_temporary_state_removed")}),flush=True)
