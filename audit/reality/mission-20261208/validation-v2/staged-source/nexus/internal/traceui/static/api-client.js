(function (root) {
  'use strict';
  class APIError extends Error {
    constructor(kind, message, status) { super(message); this.name = 'APIError'; this.kind = kind; this.status = status || 0; }
  }
  const record = v => v !== null && typeof v === 'object' && !Array.isArray(v);
  const number = v => typeof v === 'number' && Number.isFinite(v) && v >= 0;
  const count = v => number(v) && Number.isInteger(v);
  const nullable = (v, check) => v === null || check(v);
  function createSession(fetcher) {
    let token = '', revision = 0;
    return {
      setToken(value) {
        const next = typeof value === 'string' ? value.trim().replace(/^Bearer\s+/i, '') : '';
        if (!next || next.length > 8192 || /[\x00-\x20\x7f]/.test(next)) throw new APIError('auth', 'Enter a valid bearer token.');
        token = next; revision++;
      },
      clear() { token = ''; revision++; },
      hasToken() { return token.length > 0; },
      revision() { return revision; },
      async requestJSON(url, validate, signal) {
        if (!token) throw new APIError('auth', 'Sign in with a bearer token.');
        if (typeof url !== 'string' || !url.startsWith('/') || url.startsWith('//') || /[\\\r\n]/.test(url)) throw new APIError('request', 'Invalid API path.');
        let response;
        try {
          response = await fetcher(url, {method: 'GET', headers: {Accept: 'application/json', Authorization: 'Bearer ' + token}, credentials: 'omit', cache: 'no-store', redirect: 'error', signal});
        } catch (_) { throw new APIError('network', 'Request failed or timed out. Check the connection and retry.'); }
        if (response.status === 401 || response.status === 403) throw new APIError('auth', response.status === 401 ? 'Authentication expired or rejected. Enter a bearer token.' : 'Access denied. Use a token with permission for this view.', response.status);
        if (!response.ok) throw new APIError('http', 'API request failed (HTTP ' + response.status + ').', response.status);
        const type = (response.headers.get('content-type') || '').split(';')[0].trim().toLowerCase();
        if (!(type === 'application/json' || /^application\/[a-z0-9.+-]+\+json$/.test(type))) throw new APIError('body', 'API returned a non-JSON response.');
        let data;
        try { data = await response.json(); } catch (_) { throw new APIError('body', 'API returned invalid JSON.'); }
        let valid = false;
        try { valid = validate(data); } catch (_) { /* Invalid shapes are never rendered. */ }
        if (!valid) throw new APIError('body', 'API returned an unexpected response format.');
        return data;
      }
    };
  }
  function createResource(session, load, onChange, options) {
    const config = options || {}, now = config.now || Date.now;
    let state = {phase: 'auth_required', value: null, lastSuccess: null, error: 'Sign in with a bearer token.'};
    let epoch = 0, active = null;
    const notify = () => onChange({...state});
    return {
      state() { return {...state}; },
      reset() {
        epoch++;
        if (active) active.abort();
        active = null;
        state = {phase: 'auth_required', value: null, lastSuccess: null, error: 'Sign in with a bearer token.'};
        notify();
      },
      async refresh() {
        if (active) return;
        if (!session.hasToken()) {
          state = {...state, phase: 'auth_required', error: 'Sign in with a bearer token.'}; notify(); return;
        }
        const attempt = ++epoch, revision = session.revision();
        const controller = new AbortController(); active = controller;
        const timer = setTimeout(() => controller.abort(), config.timeoutMs || 10000);
        state = {...state, phase: 'loading', error: null}; notify();
        try {
          const value = await load(controller.signal);
          if (attempt !== epoch || revision !== session.revision()) return;
          state = {phase: 'ready', value, lastSuccess: now(), error: null};
          notify();
        } catch (error) {
          if (attempt !== epoch || revision !== session.revision()) return;
          const safe = error instanceof APIError ? error : new APIError('network', 'Unable to refresh data.');
          if (safe.kind === 'auth') session.clear();
          state = {...state, phase: safe.kind === 'auth' ? 'auth_required' : state.lastSuccess === null ? 'error' : 'stale', error: safe.message};
          notify();
        } finally {
          clearTimeout(timer);
          if (attempt === epoch) active = null;
        }
      }
    };
  }
  function statusText(state) {
    const last = state.lastSuccess === null ? 'Last success: never.' : 'Last success: ' + new Date(state.lastSuccess).toLocaleString() + '.';
    if (state.phase === 'ready') return 'Live. ' + last;
    if (state.phase === 'loading') return 'Refreshing. ' + last;
    return (state.lastSuccess === null ? '' : 'Stale data. ') + (state.error || 'Data unavailable.') + ' ' + last;
  }
  function bindSession(session, resources, elements) {
    const form = elements.form, input = elements.input;
    form.addEventListener('submit', event => {
      event.preventDefault();
      const value = input.value; input.value = '';
      session.clear(); resources.forEach(r => r.reset());
      try { session.setToken(value); } catch (_) { elements.status.textContent = 'Enter a valid bearer token. Last success: never.'; return; }
      resources.forEach(r => r.refresh());
    });
    elements.clear.addEventListener('click', () => {
      input.value = ''; session.clear(); resources.forEach(r => r.reset());
    });
    // A restored/bfcache page must request a token again.
    if (root.addEventListener) root.addEventListener('pagehide', () => {
      input.value = ''; session.clear(); resources.forEach(r => r.reset());
    });
  }
  function fleetStats(v) {
    return record(v) && ['total','alive','crashed','overloaded','recovering','user_shutdown','quarantined','unknown','cpu_samples','ram_samples','cpu_unknown','ram_unknown','traffic_samples','traffic_unknown'].every(k => count(v[k])) &&
      nullable(v.cpu_avg, n => number(n) && n <= 100) && nullable(v.ram_avg, number) && nullable(v.traffic_total, number) && v.traffic_kind === 'reported_bytes' && v.ram_unit === 'MiB' && v.disk_unit === 'MiB';
  }
  function fleetNodes(v) {
    return Array.isArray(v) && v.every(n => record(n) && typeof n.id === 'string' && typeof n.status === 'string' &&
      ['cpu_usage','ram_usage','ram_total','net_sent','net_recv','disk_free','disk_total','uptime'].every(k => number(n[k])) &&
      ['cpu_available','ram_available','disk_available','traffic_available'].every(k => typeof n[k] === 'boolean') &&
      ['group','platform','arch','last_seen'].every(k => typeof n[k] === 'string') && n.ram_unit === 'MiB' && n.disk_unit === 'MiB' && n.traffic_kind === 'reported_bytes' &&
      (!n.cpu_available || n.cpu_usage <= 100) && (!n.ram_available || n.ram_total > 0 && n.ram_usage <= n.ram_total) && (!n.disk_available || n.disk_total > 0 && n.disk_free <= n.disk_total));
  }
  function outcome(v) {
    return record(v) && ['completed','failed','cancelled'].includes(v.status) && count(v.elapsed_ms) && nullable(v.cost_usd, number) && typeof v.completed_at === 'string' && Number.isFinite(Date.parse(v.completed_at));
  }
  function estimate(v) { return record(v) && nullable(v.cost_usd, number) && nullable(v.duration_ms, count); }
  function trace(v) {
    return record(v) && typeof v.intent_id === 'string' && typeof v.label === 'string' && typeof v.goal === 'string' &&
      ['planned','planning_failed','running','completed','failed','cancelled','unverified'].includes(v.status) && typeof v.submitted_at === 'string' && Number.isFinite(Date.parse(v.submitted_at)) &&
      Array.isArray(v.decisions) && v.decisions.every(d => record(d) && ['step','description','chosen','reason'].every(k => typeof d[k] === 'string') && typeof d.score === 'number' && Number.isFinite(d.score) && typeof d.cost_impact === 'number' && Number.isFinite(d.cost_impact) && (!d.alternatives || Array.isArray(d.alternatives) && d.alternatives.every(a => typeof a === 'string'))) &&
      Array.isArray(v.candidates) && v.candidates.every(c => record(c) && typeof c.cell_id === 'string' && typeof c.score === 'number' && Number.isFinite(c.score) && number(c.cost_usd) && number(c.latency_ms) && typeof c.selected === 'boolean') &&
      (!v.recoveries || Array.isArray(v.recoveries) && v.recoveries.every(r => record(r) && ['trigger','action','from_node','description'].every(k => typeof r[k] === 'string') && typeof r.success === 'boolean' && count(r.duration_ms))) &&
      (!v.output_ids || Array.isArray(v.output_ids) && v.output_ids.every(id => typeof id === 'string')) &&
      (!v.estimate || estimate(v.estimate)) && (!v.outcome || outcome(v.outcome) && v.status === v.outcome.status) &&
      (!['completed','failed','cancelled'].includes(v.status) || outcome(v.outcome));
  }
  function traceStats(v) {
    return record(v) && ['total_traces','planned','planning_failed','running','completed','failed','cancelled','unverified','cost_samples','unpriced_outcomes'].every(k => count(v[k])) &&
      nullable(v.total_cost_usd, number) && typeof v.total_cost === 'string';
  }
  root.OmegaUI = {APIError, createSession, createResource, statusText, bindSession, validators: {fleetStats, fleetNodes, trace, traceList: v => Array.isArray(v) && v.every(trace), traceStats}};
  if (typeof module !== 'undefined' && module.exports) module.exports = root.OmegaUI;
})(typeof globalThis !== 'undefined' ? globalThis : this);
