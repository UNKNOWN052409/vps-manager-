import argparse,os,pathlib,subprocess,sys,tempfile
p=argparse.ArgumentParser()
p.add_argument('--cases',required=True)
p.add_argument('--before',action='store_true')
a=p.parse_args()
root=pathlib.Path(__file__).resolve().parents[4]
case_rows=[row.split(':') for row in a.cases.split(',')]
exit_code=0
with tempfile.TemporaryDirectory(prefix='scanner29-') as temporary:
 for variant in sorted({row[0] for row in case_rows}):
  name=['scanner','scanner_v2','scanner_v3'][int(variant)]
  source=root/('audit/reality/raw/scanner29/preimage' if a.before else 'vault/audit')/(name+'.go')
  binary=pathlib.Path(temporary)/name
  built=subprocess.run(['go','build','-o',str(binary),str(source)],env={**os.environ,'GOWORK':'off'},capture_output=True,text=True,timeout=180)
  print('COMPILER_EXIT',name,built.returncode,flush=True)
  print(built.stdout+built.stderr,flush=True)
  if built.returncode:raise SystemExit(3)
  env={**os.environ,'SCANNER_BINARY':str(binary),'PYTHONPATH':str(root/'scripts/reality')}
  methods=['test_audit_scanners.ScannerContracts.'+method for v,method in case_rows if v==variant]
  run=subprocess.run([sys.executable,'-m','unittest','-v',*methods],env=env,capture_output=True,text=True,timeout=120)
  sys.stdout.write(run.stdout);sys.stdout.flush();sys.stderr.write(run.stderr);sys.stderr.flush()
  if run.returncode:exit_code=run.returncode
raise SystemExit(exit_code)
