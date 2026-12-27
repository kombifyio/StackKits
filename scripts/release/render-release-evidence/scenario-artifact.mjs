import { readFile } from 'node:fs/promises';
import {
  HOST_SECURITY_ENFORCED_CONTROLS,
  HOST_SECURITY_SCHEMA_VERSION,
  REQUIRED_SECURITY_BASELINE_CONTROLS,
  SECURITY_BASELINE_MODE,
  SECURITY_BASELINE_SCENARIOS,
  SECURITY_BASELINE_SCHEMA_VERSION,
} from './constants.mjs';

function normalizeScenarioArtifactStatus(value) {
  const status = String(value || '').trim().toLowerCase();
  if (['pass', 'passed', 'success', 'succeeded'].includes(status)) return 'pass';
  if (['fail', 'failed', 'failure', 'error'].includes(status)) return 'fail';
  if (status === 'pending') return 'pending';
  if (status === 'not_applicable') return 'not_applicable';
  return '';
}

export async function loadScenarioArtifactEvidence(artifactPath) {
  let artifact;
  try {
    artifact = JSON.parse(await readFile(artifactPath, 'utf8'));
  } catch (error) {
    return {
      scenarioId: 'unknown',
      status: 'fail',
      summary: `scenario artifact is unreadable; ${error.code || error.message}.`,
      url: artifactPath,
    };
  }

  const scenarioId = String(artifact.scenarioId || '').trim() || 'unknown';
  const status = normalizeScenarioArtifactStatus(artifact.status);
  const simulation = artifact.simulation || {};
  const expectedHealthChecks = Array.isArray(simulation.healthChecks)
    ? simulation.healthChecks.map((item) => String(item || '').trim()).filter(Boolean)
    : [];
  const expectedSetupActions = Array.isArray(simulation.setupActions)
    ? simulation.setupActions.map((item) => String(item || '').trim()).filter(Boolean)
    : [];
  const simulationStatus = artifact.simulationStatus;
  const platformAppRefCount = [
    ...(Array.isArray(artifact.platformSystemApps) ? artifact.platformSystemApps : []),
    ...(Array.isArray(artifact.platformApps) ? artifact.platformApps : []),
  ].filter((app) => String(app?.externalId || '').trim()).length;
  const issues = [];
  if (scenarioId === 'unknown') {
    issues.push('scenarioId is missing');
  }
  if (!status) {
    issues.push(`status is ${artifact.status || 'missing'}`);
  }
  if (!String(artifact.runId || '').trim()) {
    issues.push('runId is missing');
  }
  if (expectedHealthChecks.length > 0 || expectedSetupActions.length > 0) {
    if (!simulationStatus || typeof simulationStatus !== 'object' || Array.isArray(simulationStatus)) {
      issues.push('simulationStatus is missing');
    } else {
      const simulationStatusValue = String(simulationStatus.status || '').trim();
      const observedSetupActions = Array.isArray(simulationStatus.observedSetupActions)
        ? simulationStatus.observedSetupActions.map((item) => String(item || '').trim()).filter(Boolean)
        : [];
      const missingSetupActions = Array.isArray(simulationStatus.missingSetupActions)
        ? simulationStatus.missingSetupActions.map((item) => String(item || '').trim()).filter(Boolean)
        : [];
      const observedHealthChecks = Array.isArray(simulationStatus.observedHealthChecks)
        ? simulationStatus.observedHealthChecks.map((item) => String(item || '').trim()).filter(Boolean)
        : [];
      const missingHealthChecks = Array.isArray(simulationStatus.missingHealthChecks)
        ? simulationStatus.missingHealthChecks.map((item) => String(item || '').trim()).filter(Boolean)
        : [];
      const onDemandSetupActions = onDemandSetupActionEvidence(artifact);
      const acceptedSetupActions = new Set([...observedSetupActions, ...onDemandSetupActions]);
      const blockingMissingSetupActions = missingSetupActions.filter((action) => !onDemandSetupActions.has(action));
      const unobservedSetupActions = expectedSetupActions.filter((action) => !acceptedSetupActions.has(action));
      const observed = new Set(observedHealthChecks);
      const unobserved = expectedHealthChecks.filter((check) => !observed.has(check));
      const incompleteOnlyForOnDemandSetup =
        simulationStatusValue === 'incomplete' &&
        blockingMissingSetupActions.length === 0 &&
        missingHealthChecks.length === 0 &&
        unobservedSetupActions.length === 0 &&
        unobserved.length === 0;
      if (simulationStatusValue !== 'pass' && !incompleteOnlyForOnDemandSetup) {
        issues.push(`simulationStatus is ${simulationStatusValue || 'missing'}`);
      }
      if (blockingMissingSetupActions.length > 0) {
        issues.push(`missingSetupActions=${blockingMissingSetupActions.join(',')}`);
      }
      if (missingHealthChecks.length > 0) {
        issues.push(`missingHealthChecks=${missingHealthChecks.join(',')}`);
      }
      if (unobservedSetupActions.length > 0) {
        issues.push(`observedSetupActions missing ${unobservedSetupActions.join(',')}`);
      }
      if (unobserved.length > 0) {
        issues.push(`observedHealthChecks missing ${unobserved.join(',')}`);
      }
    }
  }
  issues.push(...scenarioSecurityBaselineIssues(scenarioId, artifact.securityBaseline));
  issues.push(...scenarioHostSecurityIssues(artifact.hostSecurity));

  const passed = status === 'pass' && issues.length === 0;
  const securityBaselineSummary = SECURITY_BASELINE_SCENARIOS.has(scenarioId) ? ', and security baseline evidence' : '';
  return {
    scenarioId,
    source: 'homelab-artifact',
    status: passed ? 'pass' : 'fail',
    summary: passed
      ? `${scenarioId} Homelab artifact passed with ${expectedHealthChecks.length} observed simulation health checks, ${expectedSetupActions.length} setup action evidence entries, ${platformAppRefCount} platform app refs${securityBaselineSummary}.`
      : `${scenarioId} Homelab artifact is incomplete or failing; ${issues.join('; ')}.`,
    url: artifactPath,
  };
}

function scenarioSecurityBaselineIssues(scenarioId, securityBaseline) {
  if (!SECURITY_BASELINE_SCENARIOS.has(scenarioId)) return [];
  const issues = [];
  if (!securityBaseline || typeof securityBaseline !== 'object' || Array.isArray(securityBaseline)) {
    return ['securityBaseline is missing'];
  }
  if (String(securityBaseline.schemaVersion || '').trim() !== SECURITY_BASELINE_SCHEMA_VERSION) {
    issues.push(`securityBaseline.schemaVersion=${securityBaseline.schemaVersion || 'missing'}`);
  }
  if (String(securityBaseline.mode || '').trim() !== SECURITY_BASELINE_MODE) {
    issues.push(`securityBaseline.mode=${securityBaseline.mode || 'missing'}`);
  }
  if (!Number.isFinite(Date.parse(String(securityBaseline.appliedAt || '').trim()))) {
    issues.push('securityBaseline.appliedAt is missing or invalid');
  }
  if (String(securityBaseline.status || '').trim() !== 'pass') {
    issues.push(`securityBaseline is ${securityBaseline.status || 'missing'}`);
  }
  const controls = securityBaseline.controls;
  if (!controls || typeof controls !== 'object' || Array.isArray(controls)) {
    issues.push('securityBaseline.controls is missing');
    return issues;
  }
  for (const [key, want] of REQUIRED_SECURITY_BASELINE_CONTROLS.entries()) {
    const got = String(controls[key] || '').trim();
    if (got !== want) {
      issues.push(`securityBaseline.controls.${key}=${got || 'missing'}`);
    }
  }
  return issues;
}

// hostSecurity is optional evidence (stackkit.host-security-evidence/v1 from
// `stackkit host security verify`); when attached it must prove every enforced
// control compliant or an approved exception. Unknown never counts.
function scenarioHostSecurityIssues(hostSecurity) {
  if (hostSecurity === undefined || hostSecurity === null) return [];
  if (typeof hostSecurity !== 'object' || Array.isArray(hostSecurity)) return ['hostSecurity is not an object'];
  if (String(hostSecurity.schema_version || '').trim() !== HOST_SECURITY_SCHEMA_VERSION) {
    return [`hostSecurity.schema_version=${hostSecurity.schema_version || 'missing'}`];
  }
  const issues = [];
  const observed = Date.parse(String(hostSecurity.observed_at || '').trim());
  const expires = Date.parse(String(hostSecurity.expires_at || '').trim());
  if (!Number.isFinite(observed) || !Number.isFinite(expires) || expires <= observed) {
    issues.push('hostSecurity.observed_at/expires_at are missing or invalid');
  }
  const states = new Map((Array.isArray(hostSecurity.controls) ? hostSecurity.controls : []).map((control) => [control?.id, control?.state]));
  for (const id of HOST_SECURITY_ENFORCED_CONTROLS) {
    const state = states.get(id);
    if (state !== 'compliant' && state !== 'exception') issues.push(`hostSecurity.controls[${id}]=${state || 'missing'}`);
  }
  return issues;
}

function onDemandSetupActionEvidence(artifact) {
  const actions = new Set();
  const apps = [
    ...(Array.isArray(artifact?.platformSystemApps) ? artifact.platformSystemApps : []),
    ...(Array.isArray(artifact?.platformApps) ? artifact.platformApps : []),
  ];
  for (const app of apps) {
    if (String(app?.setupPolicy || '').trim().toLowerCase() !== 'on_demand') continue;
    if (!String(app?.externalId || '').trim()) continue;
    if (!platformAppEvidenceAcceptable(String(app?.observedStatus || ''), 'on_demand')) continue;
    for (const drop of Array.isArray(app?.setupDrops) ? app.setupDrops : []) {
      const name = String(drop?.name || '').trim();
      if (name) actions.add(name);
    }
  }
  return actions;
}

function platformAppEvidenceAcceptable(status, setupPolicy) {
  const normalizedStatus = String(status || '').trim().toLowerCase();
  if (normalizedStatus.startsWith('running') || normalizedStatus === 'docker:running') {
    return true;
  }
  return setupPolicy === 'on_demand' && normalizedStatus === 'deploy:accepted';
}
