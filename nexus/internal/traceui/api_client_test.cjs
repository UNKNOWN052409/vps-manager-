// Run with Node's built-in test runner against the checked-in shared client.
// These are transport/state regressions, not a substitute for master's real browser/API smoke.
'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const UI = require('./static/api-client.js');

const response = (status, body, type = 'application/json', hooks = {}) => ({
  status, ok: status >= 200 && status < 300,
  headers: {get: () => type},
  async json() { if (hooks.json) hooks.json(); if (body instanceof Error) throw body; return body; }
});
const statBody = () => ({total_traces: 2, planned: 1, planning_failed: 0, running: 0, completed: 1, failed: 0, cancelled: 0, unverified: 0, cost_samples: 0, unpriced_outcomes: 1, total_cost_usd: null, total_cost: 'Unknown'});

function resourceFor(fetcher, validator = UI.validators.traceStats) {
  const session = UI.createSession(fetcher);
  const states = [];
  const resource = UI.createResource(session, signal => session.requestJSON('/api/trace/stats',validator,signal), state => states.push(state), {now: () => 123456});
  return {session, resource, states};
}

test('missing auth makes no API request and cannot create a zero success', async () => {
  let calls = 0;
  const {resource} = resourceFor(async () => { calls++; return response(200,statBody()); });
  await resource.refresh();
  assert.equal(calls,0);
  assert.equal(resource.state().value,null);
  assert.equal(resource.state().lastSuccess,null);
  assert.equal(resource.state().phase,'auth_required');
  assert.match(UI.statusText(resource.state()),/Last success: never/);
});

test('all HTTP failure classes reject before JSON or success commitment', async () => {
  for (const status of [301,302,400,401,403,404,408,429,500,502,503]) {
    let reads = 0;
    const {session,resource} = resourceFor(async () => response(status,{},'application/json',{json: () => { reads++; }}));
    session.setToken('unit-test-token');
    await resource.refresh();
    assert.equal(reads,0,'HTTP ' + status + ' must be checked before body');
    assert.equal(resource.state().lastSuccess,null);
    assert.equal(resource.state().value,null);
    assert.equal(resource.state().phase,status === 401 || status === 403 ? 'auth_required' : 'error');
    assert.notEqual(resource.state().phase,'ready');
    if (status === 401 || status === 403) assert.equal(session.hasToken(),false);
  }
});

test('network, non JSON, invalid JSON and malformed shapes never become empty success', async () => {
  const scenarios = [
    async () => { throw new Error('untrusted transport diagnostics'); },
    async () => response(200,'<html>login</html>','text/html'),
    async () => response(200,new SyntaxError('bad JSON')),
    async () => response(200,{}),
    async () => response(200,{error:'unauthorized'}),
    async () => response(200,{...statBody(),total_cost_usd: 0/0}),
    async () => response(200,{...statBody(),completed: '0'})
  ];
  for (const fetcher of scenarios) {
    const {session,resource} = resourceFor(fetcher); session.setToken('unit-test-token');
    await resource.refresh();
    assert.equal(resource.state().phase,'error'); assert.equal(resource.state().value,null); assert.equal(resource.state().lastSuccess,null);
    assert.doesNotMatch(UI.statusText(resource.state()),/untrusted transport diagnostics/);
  }
});

test('failed or unauthorized refresh preserves prior values and success time as stale', async () => {
  for (const failure of [401,403,500,'shape','network']) {
    let calls = 0;
    const good = statBody();
    const {session,resource} = resourceFor(async () => {
      if (calls++ === 0) return response(200,good);
      if (failure === 'network') throw new Error('secret response body');
      return response(failure === 'shape' ? 200 : failure,{});
    });
    session.setToken('unit-test-token'); await resource.refresh();
    assert.equal(resource.state().phase,'ready');
    await resource.refresh();
    assert.equal(resource.state().value,good);
    assert.equal(resource.state().lastSuccess,123456);
    assert.match(UI.statusText(resource.state()),/Stale data/);
    assert.match(UI.statusText(resource.state()),/Last success:/);
    assert.equal(resource.state().value.completed,1);
    assert.doesNotMatch(UI.statusText(resource.state()),/secret response body/);
  }
});

test('logout and token replacement cannot commit an obsolete in flight response', async () => {
  let finish;
  const {session,resource} = resourceFor(() => new Promise(resolve => { finish = resolve; }));
  session.setToken('old-unit-token');
  const pending = resource.refresh();
  session.clear(); resource.reset();
  finish(response(200,statBody())); await pending;
  assert.equal(resource.state().value,null); assert.equal(resource.state().lastSuccess,null);
  assert.equal(resource.state().phase,'auth_required');
});

test('token is sent only as same origin bearer header and never echoed in errors', async () => {
  let request;
  const token = 'test-only-sensitive-fixture';
  const session = UI.createSession(async (url,options) => { request = {url,options}; return response(401,{token}); });
  session.setToken('Bearer ' + token);
  await assert.rejects(session.requestJSON('/api/trace',UI.validators.traceList), error => !error.message.includes(token) && error.kind === 'auth');
  assert.equal(request.url,'/api/trace'); assert.equal(request.options.headers.Authorization,'Bearer ' + token);
  assert.equal(request.options.credentials,'omit'); assert.equal(request.options.cache,'no-store'); assert.equal(request.options.redirect,'error');
  for (const url of ['https://other.invalid/api/trace','//other.invalid/api/trace','/\\other.invalid/api/trace']) {
    await assert.rejects(session.requestJSON(url,UI.validators.traceList),error => error.kind === 'request');
  }
  assert.doesNotMatch(JSON.stringify(session),new RegExp(token));
});

test('overview only commits when both API bodies validate', async () => {
  const session = UI.createSession(async url => response(200,url.endsWith('/stats') ? {} : []));
  session.setToken('unit-test-token');
  const resource = UI.createResource(session,signal => Promise.all([
    session.requestJSON('/api/trace',UI.validators.traceList,signal),
    session.requestJSON('/api/trace/stats',UI.validators.traceStats,signal)
  ]),() => {});
  await resource.refresh();
  assert.equal(resource.state().phase,'error'); assert.equal(resource.state().value,null); assert.equal(resource.state().lastSuccess,null);
});

test('valid empty collection and known zero remain successful data', async () => {
  const {session,resource} = resourceFor(async () => response(200,[]),UI.validators.traceList);
  session.setToken('unit-test-token'); await resource.refresh();
  assert.equal(resource.state().phase,'ready'); assert.deepEqual(resource.state().value,[]);
  assert.equal(UI.validators.traceStats({...statBody(),cost_samples: 1,total_cost_usd: 0}),true);
});

test('terminal trace requires a typed measured outcome; estimates remain separate', () => {
  const trace = {intent_id:'i',label:'plan',goal:'placement',submitted_at:'2026-12-07T00:00:00Z',status:'planned',decisions:[],candidates:[],estimate:{cost_usd:12,duration_ms:1000}};
  assert.equal(UI.validators.trace(trace),true);
  assert.equal(UI.validators.trace({...trace,status:'completed'}),false);
  assert.equal(UI.validators.trace({...trace,status:'completed',outcome:{status:'completed',elapsed_ms:1234,cost_usd:null,completed_at:'2026-12-07T00:00:02Z'}}),true);
  assert.equal(UI.validators.trace({...trace,status:'completed',outcome:{status:'completed',elapsed_ms:1234,cost_usd:'12',completed_at:'2026-12-07T00:00:02Z'}}),false);
});

test('served forms clear entered credentials, disconnect and pagehide clear session', async () => {
  const handlers = {};
  const element = key => ({value:'',textContent:'',addEventListener: (event,fn) => { handlers[key + ':' + event] = fn; }});
  const form = element('form'), input = element('input'), clear = element('clear'), status = element('status');
  let resets = 0, refreshes = 0;
  const session = UI.createSession(async () => response(200,[]));
  const resources = [{reset() { resets++; },refresh() { refreshes++; }}];
  const prior = globalThis.addEventListener;
  globalThis.addEventListener = (event,fn) => { handlers['page:' + event] = fn; };
  try { UI.bindSession(session,resources,{form,input,clear,status}); } finally { if (prior) globalThis.addEventListener = prior; else delete globalThis.addEventListener; }
  input.value = 'test-token'; handlers['form:submit']({preventDefault() {}});
  assert.equal(input.value,''); assert.equal(session.hasToken(),true); assert.equal(refreshes,1);
  handlers['clear:click'](); assert.equal(session.hasToken(),false); assert.equal(resets,2);
  session.setToken('test-token'); input.value = 'not-retained'; handlers['page:pagehide']();
  assert.equal(session.hasToken(),false); assert.equal(input.value,''); assert.equal(resets,3);
});
