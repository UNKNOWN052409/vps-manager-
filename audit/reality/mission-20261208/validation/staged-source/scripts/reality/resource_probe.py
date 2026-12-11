"""Read-only node capacity probe. No provider credentials or environment are printed."""
import base64, json, os, platform, resource, shutil, time, zlib
from pathlib import Path

def read(p):
    try:
        return Path(p).read_text().strip()
    except (OSError, UnicodeError):
        return None

def main():
    now=time.time()
    limits={}
    for name in ('RLIMIT_AS','RLIMIT_NOFILE','RLIMIT_NPROC'):
        key=getattr(resource,name,None)
        if key is not None: limits[name]=resource.getrlimit(key)
    cgroup=read('/proc/self/cgroup')
    mountinfo=read('/proc/self/mountinfo')
    cg={}
    mounts=[]
    for entry in (mountinfo or '').splitlines():
        before, sep, after=entry.partition(' - ')
        fields, extra=before.split(),after.split()
        if sep and len(fields)>4 and len(extra)>2 and extra[0] in ('cgroup','cgroup2'):
            mounts.append({'root':fields[3],'mountpoint':fields[4],'type':extra[0],'controllers':extra[2].split(',')})
    if cgroup:
        for row in cgroup.splitlines():
            hierarchy, controllers, relative=row.split(':',2)
            for mount in mounts:
                matching=(hierarchy=='0' and not controllers and mount['type']=='cgroup2') or (mount['type']=='cgroup' and bool(set(controllers.split(',')) & set(mount['controllers'])))
                if not matching: continue
                mount_root=mount['root'].rstrip('/') or '/'
                if mount_root=='/': suffix=relative.lstrip('/')
                elif relative==mount_root: suffix=''
                elif relative.startswith(mount_root+'/'): suffix=relative[len(mount_root)+1:]
                else: suffix=''
                boundary=Path(mount['mountpoint'])
                candidate=boundary/suffix
                roots=[]
                while candidate.is_relative_to(boundary):
                    roots.append(candidate)
                    if candidate==boundary: break
                    candidate=candidate.parent
                for root in roots:
                    for name in ('cpu.max','cpu.cfs_quota_us','cpu.cfs_period_us','cpu.stat','cpuset.cpus','cpuset.cpus.effective','memory.max','memory.current','memory.limit_in_bytes','memory.usage_in_bytes','memory.events','memory.pressure','cpu.pressure','io.pressure','pids.max','pids.current'):
                        value=read(root/name)
                        if value is not None: cg[str(root/name)]=value
    mem={}
    raw=read('/proc/meminfo') or ''
    for line in raw.splitlines():
        if line.split(':',1)[0] in ('MemTotal','MemAvailable','SwapTotal','SwapFree'):
            k,v=line.split(':',1); mem[k]=v.strip()
    d=shutil.disk_usage('.')
    cpu=read('/proc/stat')
    result={'schema':1,'node':platform.node(),'timestamp_unix':now,'method':'read-only procfs/cgroup/rlimit/statvfs','scope':'this process namespace; shared vCPU ownership UNKNOWN','os':platform.platform(),'architecture':platform.machine(),'python':platform.python_version(),'visible_cpus':os.cpu_count(),'affinity_cpus':len(os.sched_getaffinity(0)) if hasattr(os,'sched_getaffinity') else None,'loadavg':os.getloadavg(),'memory':mem,'disk':{'total_bytes':d.total,'free_bytes':d.free},'limits':limits,'cgroup_membership':cgroup,'cgroup_mounts':mounts,'hidden_ancestors':'UNKNOWN outside visible cgroup mounts','cgroup_measurements':cg,'cpu_ticks':(cpu.splitlines()[0] if cpu else None),'pressure':{n:read('/proc/pressure/'+n) for n in ('cpu','memory','io')},'tools':{n:bool(shutil.which(n)) for n in ('go','gcc','git','gh','node','python3','msc','ms-offload','agent-reach','codex','mcporter','docker','systemd-run')},'dedicated_physical_cores':None,'provider_billing_limits':'UNKNOWN'}
    print('REALITY_RESOURCE_Z '+base64.b64encode(zlib.compress(json.dumps(result,separators=(',',':')).encode())).decode(),flush=True)

if __name__=='__main__': main()
