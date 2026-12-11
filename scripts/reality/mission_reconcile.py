#!/usr/bin/env python3
"""Reconcile every registered returned receipt; retain all raw failure evidence."""
import hashlib
import json
from pathlib import Path
import re

ROOT = Path('/root/projects/vps-manager-latest/audit/reality/mission-20261208/validation-v2')


def main():
    plan = json.loads((ROOT/'plan.json').read_text())
    rows = []
    tests = {'pass': 0, 'fail': 0, 'skip': 0}
    failure_details = []
    for job in plan['jobs']:
        output = ROOT/'jobs'/job['id']
        worker = json.loads((output/'worker.json').read_text())
        raw_receipt_path = output/'result'/(job['id']+'.json')
        receipt = json.loads(raw_receipt_path.read_text()) if raw_receipt_path.is_file() else {}
        log = output/'result'/(job['id']+'.log')
        data = log.read_bytes() if log.is_file() else b''
        log_bound = bool(receipt) and hashlib.sha256(data).hexdigest() == receipt.get('log_sha256')
        source_bound = receipt.get('source_sha256_before') == receipt.get('source_sha256_after') == plan['source_manifest_sha256']
        passed = (worker['status']=='PASS' and worker.get('cleanup_confirmed') is True
                  and receipt.get('status')=='PASS' and log_bound and source_bound)
        events, failures, messages = [], [], []
        for line in data.decode(errors='replace').splitlines():
            try:
                value = json.loads(line)
            except ValueError:
                value = None
            if isinstance(value, dict):
                if value.get('Test') and value.get('Action') in tests and job.get('kind') == 'go-test':
                    tests[value['Action']] += 1
                    events.append({key:value.get(key) for key in ('Action','Package','Test')})
                if value.get('Action')=='fail':
                    failures.append({key:value.get(key) for key in ('Action','Package','Test')})
                if value.get('Output') and re.search(r'FAIL|panic|Error|fatal|race detected|expected|want|timed out', value['Output'], re.I):
                    messages.append(value['Output'].rstrip())
            elif line.startswith('MISSION_RED_GREEN '):
                events.append({'red_green':json.loads(line.partition(' ')[2])})
            elif re.search(r'FAIL|Error|Traceback|No such file|Permission|not found', line, re.I):
                messages.append(line)
        row={'id':job['id'],'accepted':passed,'worker_status':worker['status'],
            'command_exit':receipt.get('exit_code'),'log_hash_verified':log_bound,
            'source_bound_unchanged':source_bound,'counts':(receipt.get('go_events') or {}).get('counts'),
            'wall_seconds':worker.get('wall_seconds'),'driver_wall_seconds':receipt.get('wall_seconds'),
            'child_usage':receipt.get('child_usage'),'test_terminal_events':events,
            'receipt_path':str(raw_receipt_path.relative_to(ROOT)),
            'log_path':str(log.relative_to(ROOT))}
        rows.append(row)
        if not passed:
            failure_details.append({'id':job['id'],'fail_events':failures,'diagnostics':messages,
                'raw_log_sha256':hashlib.sha256(data).hexdigest(),
                'scope':'Diagnostic excerpts only; full unmodified raw log retained',
                'driver_output':worker.get('driver_output') if not receipt else None})
    result={'schema':1,'registered_jobs':len(plan['jobs']),'accepted_jobs':sum(r['accepted'] for r in rows),
        'all_returned':len(rows)==len(plan['jobs']), 'test_terminal_events':tests,
        'test_count_scope':'Named Go test/subtest completion events in Go-test jobs only; package events separate. Red-green command logs deliberately contain expected failing inherited controls and are not aggregated here.',
        'source_manifest_sha256':plan['source_manifest_sha256'],'jobs':rows,
        'failures':failure_details,'compiler_provenance':'SUPPLIED_CACHE_NOT_INDEPENDENTLY_ATTESTED',
        'physical_independence':'UNKNOWN','production_readiness':'NOT_ESTABLISHED'}
    (ROOT/'reconciliation.json').write_text(json.dumps(result,indent=2,sort_keys=True)+'\n')
    print(json.dumps({'registered_jobs':len(rows),'accepted_jobs':result['accepted_jobs'],
        'test_terminal_events':tests,'failures':failure_details},indent=2))


if __name__=='__main__':
    main()
