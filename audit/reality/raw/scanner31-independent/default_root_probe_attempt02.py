import base64, contextlib, hashlib, importlib.util, io, json, os, pathlib, shutil, signal, socket, subprocess, tempfile, time, unittest, zlib
h=lambda b:hashlib.sha256(b).hexdigest()
r={"schema":1,"task":"R31-default-root-and-setup-cleanup","node":socket.gethostname(),"started_unix":time.time(),"calls":[],"sources":{},"processes":[]}
if hasattr(os,"sched_getaffinity"):
    os.sched_setaffinity(0, sorted(os.sched_getaffinity(0))[:2]); r["affinity"]=sorted(os.sched_getaffinity(0))
env=dict(os.environ,GOWORK="off",GOMAXPROCS="2",GOFLAGS="-p=2")
go=pathlib.Path.home()/".cache/codex-go-1.26.3/go/bin/go"
go=str(go) if go.exists() else shutil.which("go")
payload=pathlib.Path("source-inputs.json.z").read_bytes(); r["input_packet_sha256"]=h(payload)
files=json.loads(zlib.decompress(payload))
root=None
try:
    with tempfile.TemporaryDirectory(prefix="scanner31-default-") as td:
        root=pathlib.Path(td); r["temporary_root"]=td
        for rel,data in files.items():
            target=root/rel; target.parent.mkdir(parents=True,exist_ok=True); target.write_bytes(base64.b64decode(data));r["sources"][rel]=h(target.read_bytes())
        fixture=root/"fixture"; fixture.mkdir();(fixture/"finding.go").write_text("package fixture\nvar callback = func() {}\n")
        def run(argv,cwd):
            with subprocess.Popen(argv,cwd=cwd,env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE,text=True,start_new_session=True) as p:
                out,err=p.communicate(timeout=90); code=p.returncode
            try:os.killpg(p.pid,0);gone=False
            except ProcessLookupError:gone=True
            r["processes"].append({"pid":p.pid,"leader_reaped":p.returncode is not None,"group_gone":gone})
            c={"argv":list(map(str,argv)),"cwd":str(cwd),"exit_code":code,"stdout":out,"stderr":err};r["calls"].append(c);return c
        for kind,rel in [("original","audit/reality/raw/scanner29/preimage/scanner.go"),("current","vault/audit/scanner.go")]:
            binary=root/(kind+"-scanner");c=run([go,"build","-o",str(binary),str(root/rel)],root)
            if c["exit_code"]:raise RuntimeError("compile failed")
            c["binary_sha256"]=h(binary.read_bytes());c["source_sha256"]=r["sources"][rel]
            c=run([str(binary)],fixture);c["case"]="no_argument_default_root";c["kind"]=kind
        spec=importlib.util.spec_from_file_location("scanner31_setup_contract",root/"scripts/reality/test_audit_scanners.py");mod=importlib.util.module_from_spec(spec);spec.loader.exec_module(mod)
        real_temp=tempfile.TemporaryDirectory;created=[]
        class ObserveTemp(real_temp):
            def __init__(self,*a,**kw):
                super().__init__(*a,**kw);created.append(self.name)
        try:
            tempfile.TemporaryDirectory=ObserveTemp
            os.environ["SCANNER_BINARY"]=str(root/"missing-binary")
            stream=io.StringIO();result=unittest.TextTestRunner(stream=stream,verbosity=2).run(unittest.defaultTestLoader.loadTestsFromTestCase(mod.ScannerContracts))
            r["invalid_binary_setup"]={"tests_run":result.testsRun,"errors":len(result.errors),"failures":len(result.failures),"skips":len(result.skipped),"output":stream.getvalue(),"temp_before_explicit_cleanup":[{"path":x,"exists":pathlib.Path(x).exists()} for x in created]}
        finally:
            tempfile.TemporaryDirectory=real_temp;os.environ.pop("SCANNER_BINARY",None)
            if hasattr(mod.ScannerContracts,"build_directory"):mod.ScannerContracts.build_directory.cleanup()
            if hasattr(mod.ScannerContracts,"temp"):mod.ScannerContracts.temp.cleanup()
            for x in created:
                if pathlib.Path(x).exists():shutil.rmtree(x)
        r["invalid_binary_setup"]["temp_after_explicit_cleanup"]=[{"path":x,"exists":pathlib.Path(x).exists()} for x in created]
        r["final_sources"]={rel:h((root/rel).read_bytes()) for rel in files}
    r["temporary_root_absent"]=not root.exists();r["observer_completed"]=True
except Exception as e:
    import traceback
    r["observer_error"]=repr(e);r["traceback"]=traceback.format_exc()
r["finished_unix"]=time.time()
print("R31_DEFAULT_RESULT_Z "+base64.b64encode(zlib.compress(json.dumps(r,sort_keys=True).encode())).decode(),flush=True)
raise SystemExit(0 if r.get("observer_completed") else 2)
