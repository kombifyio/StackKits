import {
  MAX_TIMEOUT_SECONDS,
  SETUP_ACTION_PER_SERVICE_TIMEOUT_MS,
  SETUP_ACTION_RETRY_DELAY_MS,
  REQUIRED_OWNER_SETUP_DROPS_BY_SERVICE,
} from './constants.mjs';
import {
  mapLocalPortURL,
  localPortMappedRequestHeaders,
} from './local-urls.mjs';
import {
  ensureTimeRemaining,
  remaining,
} from './page-utils.mjs';

export async function runOwnerActivatedSetupActions(page, config, deadline) {
  const services = Array.isArray(config.setupServices) ? config.setupServices : [];
  if (services.length === 0) return [];
  const results = [];
  for (const service of services) {
    await ensureTimeRemaining(deadline, `setup action ${service}`);
    const serviceDeadline = Math.min(deadline, Date.now() + SETUP_ACTION_PER_SERVICE_TIMEOUT_MS);
    let lastResult = null;
    let requestAttempts = 0;
    while (Date.now() < serviceDeadline) {
      requestAttempts += 1;
      lastResult = await postOwnerActivatedSetupAction(page, config, service, serviceDeadline, requestAttempts);
      if (setupActionResultCompleted(lastResult, service) || !setupActionResultRetryable(lastResult, service)) {
        break;
      }
      await page.waitForTimeout(Math.min(setupActionRetryDelayMs(config), remaining(serviceDeadline)));
    }
    results.push(lastResult || {
      service,
      httpStatus: 'request_not_started',
      ok: false,
      requestAttempts: String(requestAttempts),
      durationSeconds: '1',
      error: 'setup action did not start before the browser evidence deadline',
    });
  }
  return results;
}

async function postOwnerActivatedSetupAction(page, config, service, deadline, requestAttempts) {
  const url = new URL(`/api/v1/setup/services/${encodeURIComponent(service)}/run`, config.browserUrl).toString();
  const requestURL = mapLocalPortURL(config, url);
  const started = Date.now();
  try {
    const response = await page.context().request.post(requestURL, {
      timeout: Math.min(120000, remaining(deadline)),
      headers: localPortMappedRequestHeaders(config, url),
    });
    const text = await response.text();
    let body = {};
    try {
      body = text ? JSON.parse(text) : {};
    } catch {
      body = { raw: text.slice(0, 500) };
    }
    return {
      service,
      httpStatus: String(response.status()),
      ok: response.ok(),
      requestAttempts: String(requestAttempts),
      durationSeconds: String(Math.max(1, Math.ceil((Date.now() - started) / 1000))),
      data: body?.data || body,
    };
  } catch (error) {
    return {
      service,
      httpStatus: 'request_failed',
      ok: false,
      requestAttempts: String(requestAttempts),
      durationSeconds: String(Math.max(1, Math.ceil((Date.now() - started) / 1000))),
      error: String(error?.message || error).slice(0, 500),
    };
  }
}

function setupActionResultCompleted(result, service) {
  const expectedDropName = REQUIRED_OWNER_SETUP_DROPS_BY_SERVICE[service] || '';
  const drops = Array.isArray(result?.data?.drops) ? result.data.drops : [];
  const drop = drops.find((candidate) => candidate?.name === expectedDropName) || drops[0] || {};
  return Boolean(result?.ok) &&
    Number(result?.httpStatus || 0) >= 200 &&
    Number(result?.httpStatus || 0) <= 299 &&
    String(result?.data?.status || '') === 'completed' &&
    String(drop.status || '') === 'completed' &&
    String(drop.phase || '') === 'verified';
}

function setupActionResultRetryable(result, service) {
  if (setupActionResultCompleted(result, service)) return false;
  const status = Number(result?.httpStatus || 0);
  if (!Number.isInteger(status) || status <= 0) return true;
  if ([408, 409, 423, 425, 429, 500, 502, 503, 504].includes(status)) return true;
  if (status >= 200 && status <= 299) {
    const value = `${result?.data?.status || ''} ${result?.data?.message || ''}`.toLowerCase();
    return /pending|waiting|starting|not ready|retry/.test(value);
  }
  return false;
}

function setupActionRetryDelayMs(config) {
  const value = Number(config?.setupActionRetryDelayMs ?? SETUP_ACTION_RETRY_DELAY_MS);
  if (!Number.isFinite(value) || value < 0) return SETUP_ACTION_RETRY_DELAY_MS;
  return Math.min(value, SETUP_ACTION_RETRY_DELAY_MS);
}

export function mergeSetupActionDiagnostics(diagnostics, setupActions) {
  const next = diagnostics && typeof diagnostics === 'object' ? structuredClone(diagnostics) : {};
  if (!Array.isArray(setupActions) || setupActions.length === 0) return next;
  next.setupActions = setupActions.map((action) => {
    const drops = Array.isArray(action.data?.drops) ? action.data.drops : [];
    const expectedDropName = REQUIRED_OWNER_SETUP_DROPS_BY_SERVICE[action.service] || '';
    const drop = drops.find((candidate) => candidate?.name === expectedDropName) || drops[0] || {};
    return {
      service: action.service,
      httpStatus: action.httpStatus,
      ok: String(Boolean(action.ok)),
      durationSeconds: action.durationSeconds,
      requestAttempts: String(action.requestAttempts || ''),
      runId: String(drop.runId || ''),
      attempts: String(drop.attempts || ''),
      status: String(action.data?.status || ''),
      dropName: String(drop.name || expectedDropName || ''),
      dropStatus: String(drop.status || ''),
      dropPhase: String(drop.phase || ''),
      failureClass: String(drop.failureClass || ''),
      lastRequested: String(drop.lastRequested || ''),
      lastStarted: String(drop.lastStarted || ''),
      lastFinished: String(drop.lastFinished || ''),
      logCount: String(Array.isArray(drop.logs) ? drop.logs.length : 0),
      rollbackNoteCount: String(Array.isArray(drop.rollbackNotes) ? drop.rollbackNotes.length : 0),
      message: String(action.data?.message || action.error || '').slice(0, 500),
    };
  });
  const setupState = next.setupState && typeof next.setupState === 'object'
    ? next.setupState
    : { status: 'missing', drops: {} };
  setupState.drops = setupState.drops && typeof setupState.drops === 'object' ? setupState.drops : {};
  for (const action of setupActions) {
    const drops = Array.isArray(action.data?.drops) ? action.data.drops : [];
    for (const drop of drops) {
      if (!drop?.name) continue;
      // On-demand drops first run during browser capture, after the wrapper's
      // pre-capture setup-state export. The action response is the only source
      // for their audit trail, so it must carry the same fields as the
      // file-based parser: log/rollback counts and the evidence map.
      setupState.drops[drop.name] = {
        runId: String(drop.runId || ''),
        status: String(drop.status || ''),
        phase: String(drop.phase || ''),
        serviceKey: String(action.data?.serviceKey || action.service || ''),
        failureClass: String(drop.failureClass || ''),
        attempts: String(drop.attempts || ''),
        lastRequested: String(drop.lastRequested || ''),
        lastStarted: String(drop.lastStarted || ''),
        lastFinished: String(drop.lastFinished || ''),
        logCount: String(Array.isArray(drop.logs) ? drop.logs.length : 0),
        rollbackNoteCount: String(Array.isArray(drop.rollbackNotes) ? drop.rollbackNotes.length : 0),
        evidence: drop.evidence && typeof drop.evidence === 'object' ? drop.evidence : {},
      };
    }
  }
  if (Object.keys(setupState.drops).length > 0 && setupState.status !== 'present') {
    setupState.status = 'present';
    setupState.source = 'node-local-setup-api';
  }
  next.setupState = setupState;
  return next;
}

export function assertOwnerSetupActions(setupActions) {
  const actions = Array.isArray(setupActions) ? setupActions : [];
  const byService = new Map(actions.map((action) => [String(action.service || '').trim(), action]));
  for (const [service, expectedDropName] of Object.entries(REQUIRED_OWNER_SETUP_DROPS_BY_SERVICE)) {
    const action = byService.get(service);
    if (!action) {
      throw new Error(`owner setup action ${service} is missing`);
    }
    if (String(action.ok || '').toLowerCase() !== 'true') {
      throw new Error(`owner setup action ${service} failed: ${action.message || action.httpStatus || 'unknown error'}`);
    }
    const httpStatus = Number(action.httpStatus || 0);
    if (!Number.isInteger(httpStatus) || httpStatus < 200 || httpStatus > 299) {
      throw new Error(`owner setup action ${service} returned HTTP ${action.httpStatus || 'missing'}`);
    }
    const durationSeconds = Number(action.durationSeconds || 0);
    if (!Number.isInteger(durationSeconds) || durationSeconds <= 0) {
      throw new Error(`owner setup action ${service} must record durationSeconds`);
    }
    if (durationSeconds > MAX_TIMEOUT_SECONDS) {
      throw new Error(`owner setup action ${service} durationSeconds ${durationSeconds} exceeds 15 minute budget`);
    }
    if (String(action.status || '') !== 'completed') {
      throw new Error(`owner setup action ${service} status is ${action.status || 'missing'}, want completed`);
    }
    if (String(action.dropName || '') !== expectedDropName) {
      throw new Error(`owner setup action ${service} dropName is ${action.dropName || 'missing'}, want ${expectedDropName}`);
    }
    if (String(action.dropStatus || '') !== 'completed' || String(action.dropPhase || '') !== 'verified') {
      throw new Error(`owner setup action ${service} drop ${expectedDropName} is ${action.dropStatus || 'missing'}/${action.dropPhase || 'missing'}, want completed/verified`);
    }
    if (!String(action.runId || '').trim()) {
      throw new Error(`owner setup action ${service} must include runId`);
    }
    const attempts = Number(action.attempts || 0);
    if (!Number.isInteger(attempts) || attempts < 1) {
      throw new Error(`owner setup action ${service} attempts is ${action.attempts || 'missing'}, want >= 1`);
    }
    for (const field of ['lastRequested', 'lastStarted', 'lastFinished']) {
      if (Number.isNaN(Date.parse(String(action[field] || '')))) {
        throw new Error(`owner setup action ${service} must include RFC3339 ${field}`);
      }
    }
    const logCount = Number(action.logCount || 0);
    if (!Number.isInteger(logCount) || logCount < 1) {
      throw new Error(`owner setup action ${service} logCount is ${action.logCount || 'missing'}, want >= 1`);
    }
    const rollbackNoteCount = Number(action.rollbackNoteCount || 0);
    if (!Number.isInteger(rollbackNoteCount) || rollbackNoteCount < 1) {
      throw new Error(`owner setup action ${service} rollbackNoteCount is ${action.rollbackNoteCount || 'missing'}, want >= 1`);
    }
  }
}
