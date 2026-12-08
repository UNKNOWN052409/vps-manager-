import base64,hashlib,json,os,pathlib,platform,resource,socket,subprocess,sys,tempfile,time,zlib
phase=sys.argv[1]
files=json.loads((pathlib.Path(__file__).parent/'source-packet.json').read_text())
source_hashes={k:hashlib.sha256(v.encode()).hexdigest() for k,v in files.items()}
started=time.time()
cpus=sorted(os.sched_getaffinity(0))[:2]
os.sched_setaffinity(0,cpus)
root=pathlib.Path(tempfile.mkdtemp(prefix='cli-retry30-'+phase+'-'))
for relative,encoded in files.items():
 target=root/relative
 target.parent.mkdir(parents=True,exist_ok=True)
 target.write_bytes(encoded.encode())
if phase=='baseline-existing':
 (root/'nexus/cmd/fabric/retry_safety30_test.go').unlink()
go=pathlib.Path.home()/'.cache/codex-go-1.26.3/go/bin/go'
if not go.is_file():
 print('R30_INFRA_ERROR cached Go toolchain missing: '+str(go),flush=True)
 sys.exit(2)
env=dict(os.environ)
env.update({'GOTOOLCHAIN':'local','GOWORK':'off','GOFLAGS':'','GOPROXY':'off','GOSUMDB':'off','GOMAXPROCS':'2','CGO_ENABLED':'1','FABRIC_TLS_INSECURE':'','OMEGAVPS_TLS_INSECURE':'','HTTP_PROXY':'','HTTPS_PROXY':'','ALL_PROXY':'','NO_PROXY':'127.0.0.1,localhost','OMP_NUM_THREADS':'2','OPENBLAS_NUM_THREADS':'2'})
version=subprocess.check_output([str(go),'version'],env=env,text=True).strip()
cmd=[str(go),'test','-p','2','-parallel','2','-mod=readonly','-count=1','-timeout=120s','-v']
if phase in ('red-regressions','green-regressions'):
 cmd+=['-run','^TestRetrySafety30']
if phase=='green-race':
 cmd.insert(2,'-race')
 cmd+=['-run','^TestRetrySafety30']
cmd+=['./cmd/fabric']
try:
 result=subprocess.run(cmd,cwd=root/'nexus',env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE,text=True,timeout=165)
 code=result.returncode; out=result.stdout; err=result.stderr
except subprocess.TimeoutExpired as e:
 code=124;out=(e.stdout or b'').decode() if isinstance(e.stdout,bytes) else e.stdout or '';err=(e.stderr or b'').decode() if isinstance(e.stderr,bytes) else e.stderr or ''
record={'schema':1,'phase':phase,'host':socket.gethostname(),'platform':platform.platform(),'cpu_affinity':cpus,'cpu_limit':2,'go':str(go),'go_version':version,'go_sha256':hashlib.sha256(go.read_bytes()).hexdigest(),'source_hashes':source_hashes,'cwd':str(root/'nexus'),'command':cmd,'env':{k:env[k] for k in ['GOTOOLCHAIN','GOWORK','GOFLAGS','GOPROXY','GOSUMDB','GOMAXPROCS','CGO_ENABLED']},'started_unix':started,'finished_unix':time.time(),'exit_code':code,'stdout':out,'stderr':err}
if phase.startswith('green'):
 fmt=str(go.parent/'gofmt')
 # Preserve each gofmt result separately without changing the frozen source.
 record['gofmt']={}
 for rel in ['nexus/cmd/fabric/main.go','nexus/cmd/fabric/retry_safety30_test.go']:
  f=subprocess.run([fmt,rel],cwd=root,env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE)
  record['gofmt'][rel]={'exit_code':f.returncode,'base64':base64.b64encode(f.stdout).decode(),'sha256':hashlib.sha256(f.stdout).hexdigest()}
print('R30_RECEIPT '+base64.b64encode(zlib.compress(json.dumps(record,separators=(',',':')).encode())).decode(),flush=True)
for line in out.splitlines():
 if line.startswith(('--- FAIL','--- PASS: TestRetrySafety30','FAIL','ok\t')):
  print(line,flush=True)
print(json.dumps({'phase':phase,'host':record['host'],'cpu_limit':2,'go_version':version,'exit_code':code,'duration':record['finished_unix']-started}),flush=True)
# Test verdicts live in the receipt; do not ask MSC to replay a known red test.
sys.exit(0)
