import { readFile } from 'node:fs/promises';
import {
  MAX_BROWSER_CHECK_DURATION_SECONDS,
  REQUIRED_OWNER_SETUP_DROPS_BY_SERVICE,
  REQUIRED_OWNER_SETUP_SERVICES,
  REQUIRED_SETUP_DROPS,
} from './constants.mjs';
import {
  resolveEvidenceRelativePath,
  validateBrowserSetupRunAuditTrail,
  validateBrowserSetupRunReference,
} from './browser-common.mjs';

export function validateBrowserSetupDiagnostics(evidence) {
  const setupState = evidence?.diagnostics?.setupState;
  if (!setupState) {
    return 'missing SetupRun diagnostics';
  }
  if (setupState.status !== 'present') {
    return `SetupRun diagnostics status is ${setupState.status || 'missing'}, want present`;
  }
  const drops = setupState.drops && typeof setupState.drops === 'object' ? setupState.drops : {};
  for (const dropName of REQUIRED_SETUP_DROPS) {
    const drop = drops[dropName];
    if (!drop || drop.status === 'missing') {
      return `SetupRun diagnostics missing ${dropName}`;
    }
    if (drop.status !== 'completed') {
      return `SetupRun ${dropName} status is ${drop.status || 'missing'}, want completed`;
    }
    if (drop.phase !== 'verified') {
      return `SetupRun ${dropName} phase is ${drop.phase || 'missing'}, want verified`;
    }
    const setupRunIssue = validateBrowserSetupRunReference(`SetupRun ${dropName}`, drop);
    if (setupRunIssue) return setupRunIssue;
    const auditTrailIssue = validateBrowserSetupRunAuditTrail(`SetupRun ${dropName}`, drop);
    if (auditTrailIssue) return auditTrailIssue;
    const evidenceIssue = validateBrowserSetupStateEvidence(`SetupRun ${dropName}`, dropName, drop.evidence || {});
    if (evidenceIssue) return evidenceIssue;
  }
  return '';
}

export function validateBrowserSetupActions(evidence) {
  const actions = Array.isArray(evidence?.diagnostics?.setupActions) ? evidence.diagnostics.setupActions : [];
  const actionsByService = new Map();
  for (const action of actions) {
    const service = String(action?.service || '').trim();
    if (!service) {
      return 'setupActions contains an action without service';
    }
    if (actionsByService.has(service)) {
      return `setupActions contains duplicate service ${service}`;
    }
    actionsByService.set(service, action);
  }
  for (const service of REQUIRED_OWNER_SETUP_SERVICES) {
    const action = actionsByService.get(service);
    if (!action) {
      return `setupActions missing owner-activated service ${service}`;
    }
    if (String(action.ok || '').trim().toLowerCase() !== 'true') {
      return `setupAction ${service} ok is ${action.ok || 'missing'}, want true`;
    }
    const httpStatus = Number(action.httpStatus || 0);
    if (!Number.isInteger(httpStatus) || httpStatus < 200 || httpStatus > 299) {
      return `setupAction ${service} httpStatus is ${action.httpStatus || 'missing'}, want 2xx`;
    }
    const duration = Number(action.durationSeconds || 0);
    if (!Number.isInteger(duration) || duration <= 0) {
      return `setupAction ${service} must record durationSeconds`;
    }
    if (duration > MAX_BROWSER_CHECK_DURATION_SECONDS) {
      return `setupAction ${service} durationSeconds ${duration} exceeds 15 minute budget`;
    }
    if (String(action.status || '').trim() !== 'completed') {
      return `setupAction ${service} status is ${action.status || 'missing'}, want completed`;
    }
    const expectedDropName = REQUIRED_OWNER_SETUP_DROPS_BY_SERVICE[service];
    if (String(action.dropName || '').trim() !== expectedDropName) {
      return `setupAction ${service} dropName is ${action.dropName || 'missing'}, want ${expectedDropName}`;
    }
    if (String(action.dropStatus || '').trim() !== 'completed') {
      return `setupAction ${service} dropStatus is ${action.dropStatus || 'missing'}, want completed`;
    }
    if (String(action.dropPhase || '').trim() !== 'verified') {
      return `setupAction ${service} dropPhase is ${action.dropPhase || 'missing'}, want verified`;
    }
    const setupRunIssue = validateBrowserSetupRunReference(`setupAction ${service}`, action);
    if (setupRunIssue) return setupRunIssue;
    const logCount = Number(action.logCount || 0);
    if (!Number.isInteger(logCount) || logCount < 1) {
      return `setupAction ${service} logCount is ${action.logCount || 'missing'}, want >= 1`;
    }
    const rollbackNoteCount = Number(action.rollbackNoteCount || 0);
    if (!Number.isInteger(rollbackNoteCount) || rollbackNoteCount < 1) {
      return `setupAction ${service} rollbackNoteCount is ${action.rollbackNoteCount || 'missing'}, want >= 1`;
    }
  }
  return '';
}

export async function validateBrowserSetupStateFile(root, evidence) {
  const setupState = evidence?.diagnostics?.setupState;
  const sourcePath = String(setupState?.sourcePath || '').trim();
  if (!sourcePath) {
    return 'SetupRun diagnostics must include sourcePath';
  }
  const resolved = resolveEvidenceRelativePath(root, sourcePath);
  if (resolved.issue) {
    return `SetupRun diagnostics sourcePath ${sourcePath}: ${resolved.issue}`;
  }
  let content;
  try {
    content = await readFile(resolved.path, 'utf8');
  } catch (error) {
    return `SetupRun diagnostics sourcePath ${sourcePath}: file missing (${error.code || error.message})`;
  }
  if (!content.trim()) {
    return `SetupRun diagnostics sourcePath ${sourcePath}: empty file`;
  }
  const drops = parseSetupRunDrops(content);
  for (const dropName of REQUIRED_SETUP_DROPS) {
    const drop = drops.get(dropName);
    if (!drop) {
      return `SetupRun diagnostics sourcePath ${sourcePath}: missing ${dropName}`;
    }
    if (drop.status !== 'completed') {
      return `SetupRun diagnostics sourcePath ${sourcePath}: ${dropName} status is ${drop.status || 'missing'}, want completed`;
    }
    if (drop.phase !== 'verified') {
      return `SetupRun diagnostics sourcePath ${sourcePath}: ${dropName} phase is ${drop.phase || 'missing'}, want verified`;
    }
    const setupRunIssue = validateBrowserSetupRunReference(`SetupRun diagnostics sourcePath ${sourcePath}: ${dropName}`, drop);
    if (setupRunIssue) return setupRunIssue;
    const auditTrailIssue = validateBrowserSetupRunAuditTrail(`SetupRun diagnostics sourcePath ${sourcePath}: ${dropName}`, drop);
    if (auditTrailIssue) return auditTrailIssue;
    const evidenceIssue = validateBrowserSetupStateEvidence(`SetupRun diagnostics sourcePath ${sourcePath}: ${dropName}`, dropName, drop.evidence || {});
    if (evidenceIssue) return evidenceIssue;
  }
  return '';
}

function validateBrowserSetupStateEvidence(label, dropName, evidence) {
  const required = {
    'cloudreve-owner-bootstrap': {
      credentialRole: 'technical-admin-bootstrap',
      appLocalAccount: 'stackkit-admin-created',
      demoData: 'seeded-when-enabled',
      outerAuthBoundary: 'tinyauth-pocketid',
      ownerLogin: 'pocketid-passkey',
      identityBridge: 'stackkit-cloudreve-local-session',
      appLocalSessionHandoff: 'stackkit-session-bridge-prepared',
      readyToUseContentStatus: 'pending-browser-evidence',
    },
    'vaultwarden-admin-handoff': {
      credentialRole: 'break-glass-admin-token',
      ownerLogin: 'pocketid-passkey',
      adminTokenPosture: 'verified-break-glass',
      adminTokenStorage: 'argon2id-phc-runtime',
      appLocalSignups: 'disabled',
      plaintextAdminTokenEnv: 'absent',
      outerAuthBoundary: 'tinyauth-pocketid',
      appLocalOwner: 'pocketid-owner-preprovisioned',
      appLocalSessionHandoff: 'vaultwarden-invite-prepared',
      readyToUseContentStatus: 'owner-completes-vaultwarden-invite',
    },
    'immich-owner-bootstrap': {
      credentialRole: 'technical-admin-bootstrap',
      technicalAdmin: 'stackkit-admin-created',
      appLocalOwner: 'pocketid-owner-preprovisioned',
      demoData: 'seeded-when-enabled',
      outerAuthBoundary: 'tinyauth-pocketid',
      ownerLogin: 'pocketid-passkey',
      pocketidOAuth: 'enabled',
      oidcClientId: 'stackkit-immich',
      autoRegister: 'false',
      autoLaunch: 'true',
      appLocalSessionHandoff: 'oidc-email-link-prepared',
    },
  };
  for (const [key, want] of Object.entries(required[dropName] || {})) {
    if (String(evidence[key] || '').trim() !== want) {
      return `${label} evidence[${key}] is ${evidence[key] || 'missing'}, want ${want}`;
    }
  }
  if (dropName === 'immich-owner-bootstrap' || dropName === 'vaultwarden-admin-handoff') {
    if (!String(evidence.ownerEmail || '').trim() || !String(evidence.ownerProvisioning || '').trim()) {
      return `${label} must include Owner handoff evidence`;
    }
  }
  if (dropName === 'immich-owner-bootstrap') {
    if (!String(evidence.oidcIssuer || '').trim().startsWith('http')) {
      return `${label} evidence[oidcIssuer] is ${evidence.oidcIssuer || 'missing'}, want URL evidence`;
    }
  }
  if (dropName === 'vaultwarden-admin-handoff') {
    const provisioning = String(evidence.ownerProvisioning || '').trim();
    if (!['vaultwarden-admin-invite-created', 'vaultwarden-admin-invite-already-exists'].includes(provisioning)) {
      return `${label} evidence[ownerProvisioning] is ${evidence.ownerProvisioning || 'missing'}, want Vaultwarden admin invite evidence`;
    }
  }
  return '';
}

function parseSetupRunDrops(content) {
  const drops = new Map();
  const lines = String(content || '').split(/\r?\n/);
  let inSetupRuns = false;
  let setupIndent = 0;
  let current = null;
  let currentFieldIndent = null;
  let currentListKey = '';
  let currentMapKey = '';

  const flush = () => {
    if (current?.dropName) {
      drops.set(current.dropName, {
        runId: current.runId || '',
        status: current.status || '',
        phase: current.phase || '',
        serviceKey: current.serviceKey || '',
        failureClass: current.failureClass || '',
        attempts: current.attempts || '',
        lastRequested: current.lastRequested || '',
        lastStarted: current.lastStarted || '',
        lastFinished: current.lastFinished || '',
        logCount: current.logCount || '',
        rollbackNoteCount: current.rollbackNoteCount || '',
        evidence: current.evidence || {},
      });
    }
    current = null;
    currentFieldIndent = null;
    currentListKey = '';
    currentMapKey = '';
  };

  for (const rawLine of lines) {
    const trimmed = rawLine.trim();
    if (!trimmed || trimmed.startsWith('#')) continue;
    const indent = rawLine.length - rawLine.trimStart().length;
    if (!inSetupRuns) {
      if (/^setupRuns\s*:/.test(trimmed)) {
        inSetupRuns = true;
        setupIndent = indent;
      }
      continue;
    }
    if (indent <= setupIndent && !trimmed.startsWith('- ')) {
      flush();
      break;
    }
    if (current && currentListKey && currentFieldIndent !== null && indent >= currentFieldIndent && trimmed.startsWith('- ')) {
      current[`${currentListKey}Count`] = String(Number(current[`${currentListKey}Count`] || 0) + 1);
      continue;
    }
    if (trimmed.startsWith('- ') && (currentFieldIndent === null || indent < currentFieldIndent)) {
      flush();
      current = {};
      currentFieldIndent = null;
      const inline = trimmed.slice(2).trim();
      const inlinePair = parseYAMLScalarPair(inline);
      if (inlinePair) {
        assignSetupRunField(current, inlinePair.key, inlinePair.value);
      }
      continue;
    }
    if (!current) continue;
    if (currentFieldIndent === null) currentFieldIndent = indent;
    if (currentMapKey && indent > currentFieldIndent) {
      const pair = parseYAMLScalarPair(trimmed);
      if (pair) {
        current[currentMapKey] = current[currentMapKey] || {};
        current[currentMapKey][pair.key] = pair.value;
      }
      continue;
    }
    if (indent !== currentFieldIndent) continue;
    const pair = parseYAMLScalarPair(trimmed);
    if (pair) {
      assignSetupRunField(current, pair.key, pair.value);
      currentListKey = current._currentListKey || '';
      currentMapKey = current._currentMapKey || '';
      delete current._currentListKey;
      delete current._currentMapKey;
    }
  }
  flush();
  return drops;
}

function parseYAMLScalarPair(line) {
  const index = line.indexOf(':');
  if (index < 0) return null;
  const key = line.slice(0, index).trim();
  const value = cleanYAMLScalar(line.slice(index + 1));
  if (!key) return null;
  return { key, value };
}

function assignSetupRunField(target, key, value) {
  if (['logs', 'rollbackNotes'].includes(key) && value === '') {
    const countKey = key === 'logs' ? 'logCount' : 'rollbackNoteCount';
    target[countKey] = '0';
    target._currentListKey = key === 'logs' ? 'log' : 'rollbackNote';
    return;
  }
  if (key === 'evidence' && value === '') {
    target.evidence = {};
    target._currentMapKey = 'evidence';
    return;
  }
  if (['runId', 'dropName', 'status', 'phase', 'serviceKey', 'failureClass', 'attempts', 'lastRequested', 'lastStarted', 'lastFinished'].includes(key)) {
    target[key] = value;
  }
}

function cleanYAMLScalar(value) {
  return String(value || '').trim().replace(/^['"]|['"]$/g, '').trim();
}
