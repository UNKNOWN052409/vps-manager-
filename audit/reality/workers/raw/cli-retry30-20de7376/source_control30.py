import hashlib,json,os,pathlib,subprocess
stage=pathlib.Path(__file__).resolve().parent
control=stage/'source-control'
control.mkdir()
files=json.loads((stage/'source-packet.json').read_text())
for rel,text in files.items():
 p=control/rel;p.parent.mkdir(parents=True,exist_ok=True);p.write_bytes(text.encode())
main='nexus/cmd/fabric/main.go'
(control/main).write_bytes((stage/'preimages/main.go').read_bytes())
env=dict(os.environ,GIT_CONFIG_NOSYSTEM='1',GIT_CONFIG_GLOBAL='/dev/null',GIT_AUTHOR_NAME='R30 Source Control',GIT_AUTHOR_EMAIL='r30@example.invalid',GIT_COMMITTER_NAME='R30 Source Control',GIT_COMMITTER_EMAIL='r30@example.invalid')
def git(*args):
 return subprocess.check_output(['git','-C',str(control),'-c','core.autocrlf=false','-c','commit.gpgsign=false',*args],env=env,stderr=subprocess.STDOUT)
git('init','-q');git('add','--all');git('commit','-qm','R30 red: frozen preimage with regression tests')
red=git('rev-parse','HEAD').decode().strip()
(control/main).write_bytes(files[main].encode())
git('add','--',main);git('commit','-qm','R30 green: safe reads only and bounded retry delays')
green=git('rev-parse','HEAD').decode().strip()
out=stage/'evidence';out.mkdir(exist_ok=True)
(out/'red-green.patch').write_bytes(git('diff','--binary',red,green))
check=git('diff','--check',red,green).decode()
record={'red_commit':red,'green_commit':green,'changed_paths':git('diff','--name-only',red,green).decode().splitlines(),'diff_check':check,'status':git('status','--porcelain').decode(),'red_main_sha256':hashlib.sha256((stage/'preimages/main.go').read_bytes()).hexdigest(),'green_main_sha256':hashlib.sha256(files[main].encode()).hexdigest(),'regression_sha256':hashlib.sha256(files['nexus/cmd/fabric/retry_safety30_test.go'].encode()).hexdigest()}
(out/'source-controls.json').write_text(json.dumps(record,indent=2)+'\n')
print(json.dumps(record,indent=2))
