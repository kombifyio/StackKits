import { readFile } from 'node:fs/promises';
import {
  MAX_BROWSER_CHECK_DURATION_SECONDS,
  REQUIRED_BROWSER_PREFLIGHT_CHECKS,
} from './constants.mjs';
import {
  browserChannelLabel,
  sameStringList,
} from './browser-common.mjs';

export async function loadBrowserPreflight(browserPreflightPath) {
  if (!browserPreflightPath) return null;
  let evidence;
  try {
    evidence = JSON.parse(await readFile(browserPreflightPath, 'utf8'));
  } catch (error) {
    return {
      path: browserPreflightPath,
      scenarioId: 'SK-S1',
      status: 'fail',
      browserChannel: '',
      evidenceRoot: '',
      runId: '',
      summary: `SK-S1 browser preflight report is unreadable; ${error.code || error.message}.`,
    };
  }
  const issues = validateBrowserPreflightEvidence(evidence);
  const scenarioId = evidence?.scenarioId || 'unknown';
  const browserChannel = browserChannelLabel(evidence?.browserChannel);
  const evidenceRoot = String(evidence?.evidenceRoot || '').trim();
  const runId = String(evidence?.runId || '').trim();
  if (issues.length > 0) {
    return {
      path: browserPreflightPath,
      scenarioId,
      status: 'fail',
      browserChannel,
      evidenceRoot,
      runId,
      summary: `SK-S1 browser preflight report is incomplete or invalid; ${issues.join('; ')}.`,
    };
  }
  const status = String(evidence.status || '').trim();
  if (status === 'pass') {
    return {
      path: browserPreflightPath,
      scenarioId,
      status: 'pass',
      browserChannel,
      evidenceRoot,
      runId,
      summary: `SK-S1 browser preflight confirms Docker Desktop, Node/npm, isolated Playwright package, and ${browserChannel} launch prerequisites are ready.`,
    };
  }
  const failedChecks = Array.isArray(evidence.failedChecks) ? evidence.failedChecks.join(', ') : '';
  const nativeCommandSummary = browserPreflightNativeCommandSummary(evidence.checks || []);
  return {
    path: browserPreflightPath,
    scenarioId,
    status: 'fail',
    browserChannel,
    evidenceRoot,
    runId,
    summary: `SK-S1 browser preflight failed${failedChecks ? `; failedChecks=${failedChecks}` : ''}${
      nativeCommandSummary ? `; ${nativeCommandSummary}` : ''
    }.`,
  };
}

function browserPreflightNativeCommandSummary(checks) {
  const values = [];
  for (const check of Array.isArray(checks) ? checks : []) {
    if (String(check?.status || '').trim() !== 'fail') continue;
    const nativeCommand = check?.nativeCommand;
    if (!nativeCommand || typeof nativeCommand !== 'object' || Array.isArray(nativeCommand)) continue;
    const name = String(nativeCommand.name || check?.name || 'unnamed').trim();
    const filePath = String(nativeCommand.filePath || '').trim();
    const failureClass = String(nativeCommand.failureClass || '').trim();
    const hostIssue = String(nativeCommand.hostIssue || '').trim();
    const timeoutSeconds = Number(nativeCommand.timeoutSeconds || 0);
    const timeout = Number.isInteger(timeoutSeconds) && timeoutSeconds > 0 ? ` timeout=${timeoutSeconds}s` : '';
    values.push(
      `${name || 'unnamed'}${filePath ? ` (${filePath})` : ''}${failureClass ? ` class=${failureClass}` : ''}${
        hostIssue ? ` hostIssue=${hostIssue}` : ''
      }${timeout}`,
    );
  }
  return values.length ? `nativeCommands=${values.join(', ')}` : '';
}

function validateBrowserPreflightEvidence(evidence) {
  const issues = [];
  if (!evidence || typeof evidence !== 'object') {
    return ['report must be a JSON object'];
  }
  if (String(evidence.scenarioId || '').trim() !== 'SK-S1') {
    issues.push(`scenarioId is ${evidence.scenarioId || 'missing'}, want SK-S1`);
  }
  if (!String(evidence.runId || '').trim()) {
    issues.push('runId is missing');
  }
  if (String(evidence.kind || '').trim() !== 'browser-evidence-preflight') {
    issues.push(`kind is ${evidence.kind || 'missing'}, want browser-evidence-preflight`);
  }
  const status = String(evidence.status || '').trim();
  if (!['pass', 'fail'].includes(status)) {
    issues.push(`status is ${status || 'missing'}, want pass or fail`);
  }
  if (!Number.isFinite(Date.parse(String(evidence.generatedAt || '').trim()))) {
    issues.push('generatedAt must be RFC3339');
  }
  if (!String(evidence.evidenceRoot || '').trim()) {
    issues.push('evidenceRoot is missing');
  }
  if (!String(evidence.playwrightModuleDir || '').trim()) {
    issues.push('playwrightModuleDir is missing');
  }
  if (!String(evidence.browserChannel || '').trim()) {
    issues.push('browserChannel is missing');
  }
  const phaseTimeoutSeconds = Number(evidence.phaseTimeoutSeconds || 0);
  if (!Number.isInteger(phaseTimeoutSeconds) || phaseTimeoutSeconds <= 0) {
    issues.push('phaseTimeoutSeconds must be positive');
  } else if (phaseTimeoutSeconds > MAX_BROWSER_CHECK_DURATION_SECONDS) {
    issues.push(`phaseTimeoutSeconds ${phaseTimeoutSeconds} exceeds 15 minute budget`);
  }
  const browserChannel = browserChannelLabel(evidence.browserChannel);
  const checkIssues = validateBrowserPreflightChecks(evidence.checks || [], browserChannel);
  issues.push(...checkIssues.issues);
  const failedChecks = checkIssues.failedChecks;
  const reportedFailedChecks = Array.isArray(evidence.failedChecks)
    ? evidence.failedChecks.map((value) => String(value || '').trim()).filter(Boolean)
    : [];
  if (status === 'pass') {
    if (failedChecks.length > 0) issues.push(`status is pass but failed checks are present: ${failedChecks.join(', ')}`);
    if (reportedFailedChecks.length > 0) issues.push('status is pass but failedChecks is not empty');
    if (String(evidence.error || '').trim()) issues.push('status is pass but error is set');
  }
  if (status === 'fail') {
    if (failedChecks.length === 0) issues.push('status is fail but no checks failed');
    if (!String(evidence.error || '').trim()) issues.push('status is fail but error is empty');
    if (!sameStringList(reportedFailedChecks, failedChecks)) {
      issues.push(`failedChecks = [${reportedFailedChecks.join(', ')}], want [${failedChecks.join(', ')}]`);
    }
  }
  return issues;
}

function validateBrowserPreflightChecks(checks, browserChannel = '') {
  const issues = [];
  const failedChecks = [];
  if (!Array.isArray(checks) || checks.length === 0) {
    return { issues: ['checks are missing'], failedChecks };
  }
  const checksByName = new Map();
  for (const check of checks) {
    const name = String(check?.name || '').trim();
    if (!name) {
      issues.push('contains a check without name');
      continue;
    }
    if (checksByName.has(name)) {
      issues.push(`contains duplicate check ${name}`);
      continue;
    }
    const status = String(check?.status || '').trim();
    if (!['pass', 'fail', 'skipped'].includes(status)) {
      issues.push(`${name} status is ${status || 'missing'}, want pass, fail, or skipped`);
    }
    const timeoutSeconds = Number(check?.timeoutSeconds ?? -1);
    if (!Number.isInteger(timeoutSeconds) || timeoutSeconds < 0) {
      issues.push(`${name} timeoutSeconds must be non-negative`);
    } else if (timeoutSeconds > MAX_BROWSER_CHECK_DURATION_SECONDS) {
      issues.push(`${name} timeoutSeconds ${timeoutSeconds} exceeds 15 minute budget`);
    }
    if (status === 'fail') {
      if (!String(check?.error || '').trim()) {
        issues.push(`${name} failed without error`);
      }
      for (const issue of validateBrowserPreflightNativeCommandDiagnostics(check?.nativeCommand)) {
        issues.push(`${name}: ${issue}`);
      }
      failedChecks.push(name);
    }
    checksByName.set(name, check);
  }
  for (const required of REQUIRED_BROWSER_PREFLIGHT_CHECKS) {
    if (!checksByName.has(required)) {
      issues.push(`missing required check ${required}`);
      continue;
    }
    const skippedIssue = validateBrowserPreflightRequiredStatus(checksByName.get(required), browserChannel);
    if (skippedIssue) {
      issues.push(skippedIssue);
    }
    const evidenceIssue = validateBrowserPreflightRequiredEvidence(checksByName.get(required), browserChannel);
    if (evidenceIssue) {
      issues.push(evidenceIssue);
    }
  }
  return { issues, failedChecks };
}

function validateBrowserPreflightNativeCommandDiagnostics(nativeCommand) {
  if (nativeCommand === undefined || nativeCommand === null) return [];
  const issues = [];
  if (!nativeCommand || typeof nativeCommand !== 'object' || Array.isArray(nativeCommand)) {
    return ['nativeCommand must be an object when present'];
  }
  if (!String(nativeCommand.name || '').trim()) {
    issues.push('nativeCommand must include name');
  }
  if (!String(nativeCommand.filePath || '').trim()) {
    issues.push('nativeCommand must include filePath');
  }
  const timeoutSeconds = Number(nativeCommand.timeoutSeconds || 0);
  if (!Number.isInteger(timeoutSeconds) || timeoutSeconds <= 0) {
    issues.push('nativeCommand must include positive timeoutSeconds');
  } else if (timeoutSeconds > MAX_BROWSER_CHECK_DURATION_SECONDS) {
    issues.push(`nativeCommand timeoutSeconds ${timeoutSeconds} exceeds 15 minute budget`);
  }
  const failureClass = String(nativeCommand.failureClass || '').trim();
  if (failureClass && !['start_failed', 'timeout', 'exit_nonzero'].includes(failureClass)) {
    issues.push(`nativeCommand failureClass is ${failureClass}, want start_failed, timeout, or exit_nonzero`);
  }
  const hostIssue = String(nativeCommand.hostIssue || '').trim();
  if (hostIssue) {
    if (hostIssue !== 'windows-createprocessasuser-access-denied') {
      issues.push(`nativeCommand hostIssue is ${hostIssue}, want windows-createprocessasuser-access-denied`);
    }
    if (failureClass !== 'start_failed') {
      issues.push(`nativeCommand hostIssue ${hostIssue} requires failureClass start_failed`);
    }
  }
  if ('exitCode' in nativeCommand) {
    const exitCode = Number(nativeCommand.exitCode);
    if (!Number.isInteger(exitCode) || exitCode < 0) {
      issues.push('nativeCommand exitCode must be a non-negative integer when present');
    }
  }
  if ('environment' in nativeCommand || 'env' in nativeCommand) {
    issues.push('nativeCommand must not include environment values');
  }
  if ('arguments' in nativeCommand && !Array.isArray(nativeCommand.arguments)) {
    issues.push('nativeCommand arguments must be an array when present');
  }
  return issues;
}

function validateBrowserPreflightRequiredStatus(check, browserChannel = '') {
  const status = String(check?.status || '').trim();
  if (status !== 'skipped') return '';
  if (check.name === 'Install isolated Playwright Chromium' && browserChannel !== 'playwright-chromium') {
    return '';
  }
  return `${check.name} is skipped; only Install isolated Playwright Chromium may be skipped when browserChannel is an installed browser channel`;
}

function validateBrowserPreflightRequiredEvidence(check, browserChannel = '') {
  if (String(check?.status || '').trim() !== 'pass') return '';
  const evidence = check?.evidence && typeof check.evidence === 'object' ? check.evidence : {};
  // Docker Desktop reports desktop-linux; plain Docker Engine hosts (CI
  // runners, Linux servers) report default. Both are usable Linux engines.
  const dockerContext = String(evidence.output || '').trim();
  if (check.name === 'Docker Desktop context' && dockerContext !== 'desktop-linux' && dockerContext !== 'default') {
    return `${check.name} output ${evidence.output || 'missing'}, want desktop-linux or default`;
  }
  if (check.name === 'Playwright package availability' && String(evidence.output || '').trim() !== 'playwright=available') {
    return `${check.name} output ${evidence.output || 'missing'}, want playwright=available`;
  }
  if (check.name === 'Playwright Chromium availability') {
    const want = browserChannel === 'playwright-chromium' ? 'chromium=available' : `browser-channel=${browserChannel}`;
    if (String(evidence.output || '').trim() !== want) {
      return `${check.name} output ${evidence.output || 'missing'}, want ${want}`;
    }
  }
  return '';
}
