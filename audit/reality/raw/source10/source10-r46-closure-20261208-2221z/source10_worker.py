"""SOURCE10 private-namespace command worker; never a standalone application runner."""
import hashlib, importlib.util, json, os, re, signal, subprocess, sys, threading, time
from pathlib import Path

def sha(data): return hashlib.sha256(data).hexdigest()
def writej(path, value):
    with Path(path).open('x', encoding='utf-8') as stream:
        json.dump(value, stream, indent=2, sort_keys=True); stream.write('\n')
def load_probe(path):
    spec=importlib.util.spec_from_file_location('source10_capture_probe', path)
    probe=importlib.util.module_from_spec(spec); spec.loader.exec_module(probe); return probe

def go_observations(data):
    roots, named, listed, packages = {}, {}, set(), {}
    for line in data.decode('utf-8', errors='replace').splitlines():
        try: event=json.loads(line)
        except (ValueError, TypeError): continue
        package, action, test = event.get('Package',''), event.get('Action'), event.get('Test')
        if action=='output' and re.fullmatch(r'Test\w+\n?',event.get('Output','')):
            listed.add(package+'::'+event['Output'].strip())
        if test and action in ('pass','fail','skip'):
            named[package+'::'+test]=action
            if '/' not in test: roots[package+'::'+test]=action
        elif not test and action in ('pass','fail','skip'): packages[package]=action
    def counts(values): return {k:sum(v==k for v in values) for k in ('pass','fail','skip')}
    return {'listed_tests':sorted(listed),'roots':roots,'root_counts':counts(roots.values()),'named_test_counts':counts(named.values()),'named_test_denominator':len(named),'packages':packages}

def identity(pid):
    try:
        text=Path('/proc',str(pid),'status').read_text()
        fields=dict(line.split(':',1) for line in text.splitlines() if ':' in line)
        stat=Path('/proc',str(pid),'stat').read_text().rsplit(')',1)[1].split()
        exe=os.readlink('/proc/'+str(pid)+'/exe')
        return {'pid':pid,'ppid':int(fields['PPid']),'uid':int(fields['Uid'].split()[1]),'gid':int(fields['Gid'].split()[1]),'CapEff':int(fields['CapEff'],16),'CapPrm':int(fields['CapPrm'],16),'state':fields['State'].strip().split()[0],'pgid':int(stat[2]),'session':int(stat[3]),'start_ticks':stat[19],'exe':exe}
    except (OSError,ValueError,KeyError): return None

def rootless_proof(job):
    own=identity(os.getpid()); assert own and own['uid']!=0 and own['CapEff']==own['CapPrm']==0 and not os.getgroups(),'ROOTLESS_GATE'
    interfaces=[line.split(':',1)[0].strip() for line in Path('/proc/net/dev').read_text().splitlines()[2:]]
    assert interfaces==['lo'],'LOOPBACK_ONLY_GATE'
    net,pid=os.readlink('/proc/self/ns/net'),os.readlink('/proc/self/ns/pid')
    assert net!=job['parent_netns'] and pid!=job['parent_pidns'],'PRIVATE_NAMESPACE_GATE'
    try: Path('/source/.source10-forbidden-write').write_bytes(b'forbidden')
    except OSError: pass
    else: raise AssertionError('SOURCE_NOT_READ_ONLY')
    return {**own,'groups':os.getgroups(),'netns':net,'pidns':pid,'interfaces':interfaces,'source_read_only':True,'cpu_affinity':sorted(os.sched_getaffinity(0))}

def run_job(job_path):
    job=json.loads(Path(job_path).read_text()); work=Path('/work'); result={'schema':1,'job':job['id'],'started_unix':time.time(),'argv':job['argv'],'status':'FAIL'}
    probe=load_probe('/runner/infrastructure_probe.py'); buffers=[bytearray(),bytearray()]; hashes=[hashlib.sha256(),hashlib.sha256()]; bytecounts=[0,0]
    stop=threading.Event(); overflow=threading.Event(); captured={}; lock=threading.Lock(); process=None; threads=[]; samples={}
    def snapshot(phase):
        directory=work/'logs'/phase; directory.mkdir(parents=True)
        streams={}
        with lock:
            for index,name in enumerate(('stdout','stderr')):
                raw=bytes(buffers[index]); clean=probe.sanitize_process_log(raw)
                target=directory/(name+'.log'); target.write_bytes(clean)
                streams[name]={'path':str(target.relative_to(work)),'bytes':len(clean),'sha256':sha(clean),'raw_bytes':bytecounts[index],'raw_sha256':hashes[index].hexdigest(),'sanitized':True,'truncated':bytecounts[index]>len(raw)}
        captured[phase]={'monotonic':time.monotonic(),'streams':streams}
    def drain(index, stream):
        while True:
            data=stream.read1(4096)
            if not data: return
            with lock:
                hashes[index].update(data); bytecounts[index]+=len(data)
                room=max(0,job['output_limit']-len(buffers[index])); buffers[index].extend(data[:room])
                if len(data)>room: overflow.set()
    def sample():
        while not stop.is_set():
            for entry in Path('/proc').iterdir():
                if entry.name.isdigit() and int(entry.name)>1 and int(entry.name)!=os.getpid():
                    item=identity(int(entry.name))
                    if item:
                        key=str(item['pid'])+':'+item['start_ticks']; samples[key]=item
                        if item['uid']==0 or item['CapEff'] or item['CapPrm']: result['child_privilege_violation']=True
            stop.wait(0.05)
    try:
        result['rootless']=rootless_proof(job)
        process=subprocess.Popen(job['argv'],cwd=job['cwd'],env=os.environ.copy(),stdin=subprocess.DEVNULL,stdout=subprocess.PIPE,stderr=subprocess.PIPE,start_new_session=True)
        result['child_pid']=process.pid
        threads=[threading.Thread(target=drain,args=(i,s),daemon=True) for i,s in enumerate((process.stdout,process.stderr))]
        for thread in threads: thread.start()
        sampler=threading.Thread(target=sample,daemon=True); sampler.start()
        deadline=time.monotonic()+job['seconds']; expired=False
        while process.poll() is None:
            if overflow.is_set() or time.monotonic()>=deadline: expired=True; break
            time.sleep(0.05)
        # This immutable snapshot is written before signaling any remaining process.
        snapshot('before_process_cleanup')
        result['deadline_or_output_bound_hit']=expired; result['output_overflow']=overflow.is_set()
    except Exception as error: result['error']={'type':type(error).__name__,'message':str(error)[:1500]}
    finally:
        if 'before_process_cleanup' not in captured:
            try: snapshot('before_process_cleanup')
            except Exception as error: result['capture_error']=str(error)[:1000]
        if process is not None:
            for sig in (signal.SIGTERM,signal.SIGKILL):
                try: os.killpg(process.pid,sig)
                except ProcessLookupError: pass
                try: process.wait(timeout=2)
                except subprocess.TimeoutExpired: continue
            # All sampled children are in this already-verified private PID namespace.
            for item in list(samples.values()):
                live=identity(item['pid'])
                if live and live['pid']>1 and live['pid']!=os.getpid() and live['start_ticks']==item['start_ticks']:
                    try: os.kill(live['pid'],signal.SIGKILL)
                    except ProcessLookupError: pass
            for thread in threads: thread.join(timeout=2)
            result['returncode']=process.returncode
        stop.set()
        if 'sampler' in locals(): sampler.join(timeout=1)
        snapshot('after_process_reap'); result['log_snapshots']=captured
        result['child_inventory']=list(samples.values())
        result['remaining_live_sampled_children']=[item for item in (identity(x['pid']) for x in samples.values()) if item and item['state']!='Z']
        result['pipes_reaped']=not any(t.is_alive() for t in threads)
        result['go']=go_observations(bytes(buffers[0]))
        if process is not None and process.returncode==0 and result.get('pipes_reaped') and not result.get('deadline_or_output_bound_hit') and not result.get('error') and not result.get('capture_error') and not result.get('child_privilege_violation') and not result['remaining_live_sampled_children']: result['status']='PASS'
        result['finished_unix']=time.time(); writej(work/'worker-receipt.json',result)
    return 0 if result['status']=='PASS' else 1

if __name__=='__main__': sys.exit(run_job(sys.argv[1]))
