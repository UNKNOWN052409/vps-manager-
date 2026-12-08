#!/usr/bin/env python3
"""One listener-free head namespace evidence run; no application execution."""
import errno, hashlib, json, os, platform, pwd, selectors, shutil, signal, stat, subprocess, sys, tempfile, time
from pathlib import Path
RUN_ID = 'head-isolation-20261207-612cb99a42'
EXPECTED = 'c488d2661d7c5bb74d7112e7b59706613a836f68ff3ff2e678e0cb311ddafedc'
MAX_OUTPUT = 131072
MAX_ERROR = 16384
DEADLINE = 25.0
OUT = Path.cwd()
result = {'schema': 1, 'run_id': RUN_ID, 'status': 'BLOCKED', 'started_unix': time.time(),
 'execution_target': 'authoritative head via ms-offload; msc status success required by invoking shell',
 'actual_hostname': platform.node(), 'system': platform.system(), 'architecture': platform.machine(),
 'parent_uid': os.getuid(), 'parent_euid': os.geteuid(), 'parent_gid': os.getgid(),
 'source_sha256_expected': EXPECTED, 'probe_target_label_is_not_attestation': True,
 'corrected_target_label': 'head', 'application_listener_authorized': False,
 'application_launches': 0, 'socket_binds': 0, 'installs_performed': False,
 'policy_changes': False, 'probe_gate_unchanged': True, 'helper_run_count': 0}
staging = None
staging_identity = None
process = None
probe_data = None
probe_bytes = b''

def exclusive_json(path, value):
 fd = os.open(str(path), os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
 with os.fdopen(fd, 'w', encoding='utf-8') as stream:
  json.dump(value, stream, indent=2, sort_keys=True)
  stream.write('\n')

def reaped_run(argv, child_identity, directory):
 def drop_identity():
  os.umask(0o077)
  if os.geteuid() == 0:
   os.setgroups([])
   os.setresgid(child_identity['gid'], child_identity['gid'], child_identity['gid'])
   os.setresuid(child_identity['uid'], child_identity['uid'], child_identity['uid'])
  if os.getuid() != child_identity['uid'] or os.geteuid() != child_identity['uid'] or os.getgid() != child_identity['gid'] or os.getegid() != child_identity['gid']:
   raise RuntimeError('identity drop mismatch')
  if os.geteuid() == 0 or os.getgroups():
   raise RuntimeError('privileged identity or supplementary groups remain')
 env = {'PATH': '/usr/local/bin:/usr/bin:/bin', 'LC_ALL': 'C', 'PYTHONDONTWRITEBYTECODE': '1',
        'HOME': str(directory), 'TMPDIR': str(directory)}
 started = time.monotonic()
 process = subprocess.Popen(argv, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
  cwd=str(directory), env=env, preexec_fn=drop_identity, start_new_session=True)
 output = {'stdout': bytearray(), 'stderr': bytearray()}
 sel = selectors.DefaultSelector()
 exceeded = False
 try:
  for name in output:
   sel.register(getattr(process, name), selectors.EVENT_READ, name)
  while sel.get_map():
   remaining = DEADLINE - (time.monotonic() - started)
   if remaining <= 0:
    exceeded = True
    break
   for key, _ in sel.select(min(0.1, remaining)):
    block = os.read(key.fileobj.fileno(), 4096)
    if not block:
     sel.unregister(key.fileobj)
     continue
    bound = MAX_OUTPUT if key.data == 'stdout' else MAX_ERROR
    room = max(0, bound - len(output[key.data]))
    output[key.data].extend(block[:room])
    if len(block) > room:
     exceeded = True
     break
   if exceeded:
    break
  if not exceeded:
   try:
    process.wait(timeout=max(0.001, DEADLINE - (time.monotonic() - started)))
   except subprocess.TimeoutExpired:
    exceeded = True
 finally:
  sel.close()
  if process.poll() is None or exceeded:
   try:
    os.killpg(process.pid, signal.SIGKILL)
   except ProcessLookupError:
    pass
  process.wait(timeout=2)
  process.stdout.close()
  process.stderr.close()
 return bytes(output['stdout']), {'exit_code': process.returncode, 'direct_child_reaped': True,
  'deadline_or_output_bound_hit': exceeded, 'elapsed_seconds': time.monotonic() - started,
  'stdout_bytes': len(output['stdout']), 'stderr_bytes': len(output['stderr']),
  'stderr_sha256': hashlib.sha256(output['stderr']).hexdigest()}

try:
 if platform.system() != 'Linux':
  raise RuntimeError('LINUX_HEAD_REQUIRED')
 account = pwd.getpwnam('nobody')
 identity = {'account': 'nobody', 'uid': account.pw_uid, 'gid': account.pw_gid}
 if identity['uid'] <= 0 or identity['gid'] <= 0:
  raise RuntimeError('EXISTING_UNPRIVILEGED_ACCOUNT_UNAVAILABLE')
 if os.geteuid() != 0 and (os.getuid() != identity['uid'] or os.geteuid() != identity['uid'] or os.getgid() != identity['gid'] or os.getegid() != identity['gid'] or os.getgroups()):
  raise RuntimeError('CANNOT_SWITCH_TO_EXISTING_UNPRIVILEGED_ACCOUNT')
 result['child_identity_requested'] = identity
 src = Path(__file__).resolve().parent / 'probe_isolation_capabilities.py'
 fd = os.open(str(src), os.O_RDONLY | os.O_NOFOLLOW)
 with os.fdopen(fd, 'rb') as stream:
  info = os.fstat(stream.fileno())
  if not stat.S_ISREG(info.st_mode) or info.st_size > 65536:
   raise RuntimeError('HELPER_MUST_BE_BOUNDED_REGULAR_FILE')
  helper = stream.read(65537)
 if hashlib.sha256(helper).hexdigest() != EXPECTED:
  raise RuntimeError('HELPER_HASH_MISMATCH')
 result['source_sha256_actual'] = hashlib.sha256(helper).hexdigest()
 staging = Path(tempfile.mkdtemp(prefix=RUN_ID+'-', dir='/tmp'))
 os.chmod(staging, 0o700)
 entry = staging.lstat()
 staging_identity = (entry.st_dev, entry.st_ino)
 target = staging / 'probe_isolation_capabilities.py'
 fd = os.open(str(target), os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o400)
 with os.fdopen(fd, 'wb') as stream:
  stream.write(helper)
  stream.flush()
  os.fchmod(stream.fileno(), 0o400)
  if os.geteuid() == 0:
   os.fchown(stream.fileno(), identity['uid'], identity['gid'])
  entry = os.fstat(stream.fileno())
  result['staged_helper'] = {'regular_file': stat.S_ISREG(entry.st_mode), 'mode': oct(stat.S_IMODE(entry.st_mode)),
   'uid': entry.st_uid, 'gid': entry.st_gid, 'bytes': entry.st_size, 'sha256': EXPECTED}
 if os.geteuid() == 0:
  os.chown(staging, identity['uid'], identity['gid'])
 result['staging_mode'] = oct(stat.S_IMODE(staging.lstat().st_mode))
 result['helper_run_count'] = 1
 probe_bytes, execution = reaped_run([str(Path(sys.executable).resolve()), '-I', str(target)], identity, staging)
 result['execution'] = execution
 if execution['deadline_or_output_bound_hit']:
  raise RuntimeError('HELPER_DEADLINE_OR_OUTPUT_BOUND_HIT')
 probe_data = json.loads(probe_bytes)
 result['probe_status'] = probe_data.get('status')
 result['probe_source_sha256'] = probe_data.get('source_sha256')
 result['original_probe_target_label'] = probe_data.get('target_label')
 parent = probe_data.get('parent', {})
 status = parent.get('status', {})
 result['child_principal_observed'] = {'uid': parent.get('uid'), 'euid': parent.get('euid'), 'CapEff': status.get('CapEff'), 'CapPrm': status.get('CapPrm')}
 nonprivileged = (parent.get('uid') == identity['uid'] and parent.get('euid') == identity['uid'] and status.get('CapEff') == 0 and status.get('CapPrm') == 0)
 result['unprivileged_gate_satisfied'] = nonprivileged
 if not nonprivileged:
  raise RuntimeError('NONPRIVILEGED_GATE_NOT_CONFIRMED')
 if probe_data.get('source_sha256') != EXPECTED:
  raise RuntimeError('CHILD_SOURCE_HASH_MISMATCH')
 if probe_data.get('application_listener_authorized') is not False or probe_data.get('application_gate_unchanged') is not True:
  raise RuntimeError('PROBE_CONTRACT_MISMATCH')
 expected_exit = 0 if probe_data.get('status') == 'BWRAP_PREREQUISITES_OBSERVED' else 3
 if execution['exit_code'] != expected_exit:
  raise RuntimeError('PROBE_STATUS_EXIT_MISMATCH')
 result['status'] = probe_data.get('status')
 result['conclusion'] = 'Listener-free namespace prerequisites only; infrastructure application gate remains mandatory.'
except Exception as error:
 result['status'] = 'BLOCKED'
 result['blocker'] = str(error)[:240] if isinstance(error, RuntimeError) else type(error).__name__
 result['exception_type'] = type(error).__name__
finally:
 if staging is not None:
  try:
   current = staging.lstat()
   if staging.parent != Path('/tmp') or not staging.name.startswith(RUN_ID+'-') or not stat.S_ISDIR(current.st_mode) or (current.st_dev, current.st_ino) != staging_identity:
    raise RuntimeError('STAGING_IDENTITY_CHANGED_NO_RECURSIVE_DELETE')
   if not shutil.rmtree.avoids_symlink_attacks:
    raise RuntimeError('SAFE_TEMPORARY_CLEANUP_UNAVAILABLE')
   shutil.rmtree(staging)
   result['temporary_state_removed'] = not staging.exists()
  except Exception as error:
   result.update(status='BLOCKED', cleanup_error=type(error).__name__, temporary_state_removed=False)
 else:
  result['temporary_state_removed'] = True
 result['finished_unix'] = time.time()
 if probe_data is not None:
  raw_name = RUN_ID+'-probe.json'
  fd = os.open(str(OUT/raw_name), os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
  with os.fdopen(fd, 'wb') as stream:
   stream.write(probe_bytes)
  result['probe_artifact'] = {'path': raw_name, 'bytes': len(probe_bytes), 'sha256': hashlib.sha256(probe_bytes).hexdigest()}
 sidecar_name = RUN_ID+'-execution.json'
 exclusive_json(OUT/sidecar_name, result)
 print(json.dumps({'run_id': RUN_ID, 'status': result['status'], 'sidecar': sidecar_name,
  'probe_artifact': result.get('probe_artifact'), 'actual_hostname': result['actual_hostname'],
  'unprivileged_gate_satisfied': result.get('unprivileged_gate_satisfied', False),
  'temporary_state_removed': result['temporary_state_removed'], 'application_launches': 0}, sort_keys=True), flush=True)
