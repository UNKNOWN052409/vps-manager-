#!/usr/bin/env python3
"""Probe the existing strict rootless namespace contract; launch no app.

Runs one time on the authorized scheduler worker. A pass proves that this worker
can start the required user/mount/PID/network/IPC/UTS namespaces with dropped
capabilities. It does not prove application success or physical host independence.
"""
import ctypes
import datetime
import json
import os
from pathlib import Path
import platform
import shutil
import subprocess
import sys
import time


CHILD = r'''
import json,os,sys
expected_uid,expected_gid=map(int,sys.argv[1:3])
fields=dict(line.split(':',1) for line in open('/proc/self/status') if ':' in line)
names={name:os.readlink('/proc/self/ns/'+name) for name in ('user','mnt','pid','net','ipc','uts')}
r={'uid':list(os.getresuid()),'gid':list(os.getresgid()),'groups':os.getgroups(),
   'capabilities':{key:int(fields.get(key,'0'),16) for key in ('CapEff','CapPrm','CapInh','CapAmb')},
   'no_new_privs':int(fields.get('NoNewPrivs','0')),
   'namespaces':names,'pid':os.getpid(),'ppid':os.getppid()}
r['identity_ok']=r['uid']==[expected_uid]*3 and r['gid']==[expected_gid]*3 and not r['groups'] and all(v==0 for v in r['capabilities'].values()) and r['no_new_privs']==1
print('STRICT_NAMESPACE_CHILD '+json.dumps(r,separators=(',',':')),flush=True)
sys.exit(0 if r['identity_ok'] else 42)
'''


def read(path):
    try:
        return Path(path).read_text().strip()
    except OSError as error:
        return {'unavailable': type(error).__name__}


def main():
    started = time.monotonic()
    parent = {name: os.readlink('/proc/self/ns/'+name) for name in
              ('user','mnt','pid','net','ipc','uts')}
    bwrap = shutil.which('bwrap')
    result = {'schema':1,'observed_utc':datetime.datetime.now(datetime.timezone.utc).isoformat(),
        'host':platform.node(),'attempts':1,'scope':'namespace prerequisite only; no app or service launched',
        'parent_uid':os.getuid(),'parent_gid':os.getgid(),'parent_groups':os.getgroups(),
        'parent_capabilities':{key:int(value,16) for key,value in
            (line.split(':',1) for line in Path('/proc/self/status').read_text().splitlines() if
             line.split(':',1)[0] in ('CapEff','CapPrm','CapInh','CapAmb'))},
        'parent_namespaces':parent,'bwrap_path':bwrap,
        'cgroup':read('/proc/self/cgroup'),'cgroup_mounts':[line for line in
            str(read('/proc/self/mountinfo')).splitlines() if ' - cgroup' in line],
        'status':'BLOCKED'}
    if not bwrap:
        result['reason']='bubblewrap executable unavailable; no install attempted'
    elif os.getuid()==0 or os.getgid()==0 or os.getgroups():
        result['reason']='scheduler command did not run as an unprivileged account with cleared supplementary groups'
    else:
        libc=ctypes.CDLL(None,use_errno=True)
        if libc.prctl(38,1,0,0,0)!=0:
            result['status']='BLOCKED'
            result['reason']='could not set no-new-privileges before namespace launch'
            result['errno']=ctypes.get_errno()
            result['wall_seconds']=time.monotonic()-started
            print('STRICT_NAMESPACE_RESULT '+json.dumps(result,separators=(',',':')),flush=True)
            return 0
        command=[bwrap,'--unshare-all','--unshare-user','--uid',str(os.getuid()),
            '--gid',str(os.getgid()),'--cap-drop','ALL','--die-with-parent','--new-session','--tmpfs','/']
        for directory in ('/usr','/bin','/sbin','/lib','/lib64'):
            path=Path(directory)
            if path.is_symlink():
                command += ['--symlink',os.readlink(path),directory]
            elif path.is_dir():
                command += ['--ro-bind',directory,directory]
        command += ['--dir','/etc','--dir','/run','--dir','/sys','--proc','/proc','--dev','/dev',
                    '--tmpfs','/tmp','--chdir','/tmp',sys.executable,'-I','-c',CHILD,
                    str(os.getuid()),str(os.getgid())]
        result['argv']=command
        try:
            proc=subprocess.run(command,stdin=subprocess.DEVNULL,stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,timeout=15,check=False)
            output=proc.stdout.decode(errors='replace')[:8192]
            stderr=proc.stderr.decode(errors='replace')[:8192]
            result['exit_code']=proc.returncode
            result['stdout']=output
            result['stderr']=stderr
            marker='STRICT_NAMESPACE_CHILD '
            child=next((json.loads(line.split(marker,1)[1]) for line in output.splitlines()
                        if marker in line),None)
            result['child']=child
            result['private_namespace_checks']={name:bool(child and name in child['namespaces'] and
                child['namespaces'][name]!=parent[name]) for name in parent}
            result['status']='PASS' if proc.returncode==0 and child and child['identity_ok'] and all(result['private_namespace_checks'].values()) else 'BLOCKED' if any(token in stderr.lower() for token in ('permission denied','operation not permitted','no permissions to create a new namespace','not supported')) else 'FAIL'
            if result['status']!='PASS':
                result['reason']='Required strict namespace/identity contract did not pass; no fallback or reduced isolation used'
        except subprocess.TimeoutExpired:
            result['status']='FAIL'
            result['reason']='namespace preflight exceeded its 15-second bound'
    result['wall_seconds']=time.monotonic()-started
    print('STRICT_NAMESPACE_RESULT '+json.dumps(result,separators=(',',':')),flush=True)
    # BLOCKED is a valid, explicitly recorded environment observation, not a pass
    # for the namespace. The outer receipt acceptance counts only transport.
    return 0 if result['status'] in ('PASS','BLOCKED') else 1


if __name__=='__main__':
    raise SystemExit(main())
