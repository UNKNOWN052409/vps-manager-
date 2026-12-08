"""Replay three public behavior properties against immutable pre-repair agent source."""
from pathlib import Path
import hashlib,os,shutil,subprocess,sys,tempfile
root=Path(__file__).resolve().parents[2]
old=root/'audit/reality/fixtures/source02-agent-main.go.txt'
if hashlib.sha256(old.read_bytes()).hexdigest()!='a3fd59575d8fe72d212b4331f6ac9cdf591e5ee4fa6fb87ed65c14e11568e6c7':raise ValueError('old source mismatch')
with tempfile.TemporaryDirectory(prefix='reality-exec-old-') as tmp:
 p=Path(tmp)
 for module in ('sentry','protocol'):shutil.copytree(root/module,p/module)
 shutil.copyfile(old,p/'sentry/cmd/agent/main.go')
 for name in ('exec_process.go','exec_process_unix.go','exec_process_other.go','exec_process_buffer_test.go'):
  (p/'sentry/cmd/agent'/name).unlink()
 env=dict(os.environ,GOWORK='off',GOFLAGS='-p=2',GOMAXPROCS='2')
 result=subprocess.run(['go','test','-json','-race','./cmd/agent','-run','^TestExec(LargeOutputBounded|TimeoutProcessGroup|NormalChildrenTerminated)Property$','-count=1','-timeout=90s'],cwd=p/'sentry',env=env,capture_output=True,text=True,timeout=150)
 sys.stdout.write(result.stdout);sys.stderr.write(result.stderr)
 raise SystemExit(result.returncode)
