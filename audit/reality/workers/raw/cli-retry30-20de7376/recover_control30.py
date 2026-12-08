import hashlib,json,os,pathlib,subprocess
stage=pathlib.Path(__file__).resolve().parent;control=stage/'source-control'
env=dict(os.environ,GIT_CONFIG_NOSYSTEM='1',GIT_CONFIG_GLOBAL='/dev/null')
def git(*args):return subprocess.check_output(['git','-C',str(control),'-c','core.autocrlf=false','-c','core.whitespace=cr-at-eol',*args],env=env,stderr=subprocess.STDOUT)
red=git('rev-parse','HEAD~1').decode().strip();green=git('rev-parse','HEAD').decode().strip()
record={'red_commit':red,'green_commit':green,'changed_paths':git('diff','--name-only',red,green).decode().splitlines(),'diff_check':git('diff','--check',red,green).decode(),'status':git('status','--porcelain').decode(),'red_main_sha256':hashlib.sha256(git('show',red+':nexus/cmd/fabric/main.go')).hexdigest(),'green_main_sha256':hashlib.sha256(git('show',green+':nexus/cmd/fabric/main.go')).hexdigest(),'regression_sha256':hashlib.sha256(git('show',green+':nexus/cmd/fabric/retry_safety30_test.go')).hexdigest()}
out=stage/'evidence';(out/'source-controls.json').write_text(json.dumps(record,indent=2)+'\n')
git('bundle','create',str(out/'source-controls.bundle'),'--all')
print(json.dumps(record,indent=2))
