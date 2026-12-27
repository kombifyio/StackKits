import path from 'node:path';
import {
  ALLOWED_BROWSER_FAILURE_PHASES,
  MAX_BROWSER_CHECK_DURATION_SECONDS,
} from './constants.mjs';
import {
  resolveEvidenceRelativePath,
  validateBrowserEvidenceRootMatch,
  validateBrowserURL,
} from './browser-common.mjs';

export function validateBrowserFailureEvidenceContract(evidence, checks, screenshots, browserEvidenceRoot) {
  const issues = [];
  if (String(evidence.scenarioId || '').trim() !== 'SK-S1') {
    issues.push(`scenarioId is ${evidence.scenarioId || 'missing'}, want SK-S1`);
  }
  if (String(evidence.status || '').trim() !== 'fail') {
    issues.push(`status is ${evidence.status || 'missing'}, want fail`);
  }
  if (!String(evidence.error || '').trim() && !hasFailedBrowserEvidenceCheck(checks)) {
    issues.push('must include error or at least one failed check');
  }
  if (checks.length === 0 && !String(evidence.failurePhase || '').trim()) {
    issues.push('failurePhase must be recorded when checks are empty');
  }
  const failurePhase = String(evidence.failurePhase || '').trim();
  if (failurePhase && !ALLOWED_BROWSER_FAILURE_PHASES.has(failurePhase)) {
    issues.push(
      `failurePhase is ${failurePhase}, want one of ${Array.from(ALLOWED_BROWSER_FAILURE_PHASES).join(', ')}`,
    );
  }
  issues.push(...validateBrowserFailureWrapperDiagnostics(evidence?.diagnostics?.wrapper, failurePhase, browserEvidenceRoot));
  const seenChecks = new Set();
  for (const check of checks) {
    if (!check || typeof check !== 'object') {
      issues.push('contains a non-object check');
      continue;
    }
    const name = String(check.name || '').trim();
    if (!name) {
      issues.push('contains a check without name');
      continue;
    }
    if (seenChecks.has(name)) {
      issues.push(`contains duplicate check ${name}`);
    }
    seenChecks.add(name);
    const checkIssues = validateBrowserFailureCheckContract(check);
    for (const issue of checkIssues) {
      issues.push(`${name}: ${issue}`);
    }
  }
  for (const screenshot of screenshots) {
    if (!screenshot || typeof screenshot !== 'object') {
      issues.push('contains a non-object screenshot');
      continue;
    }
    const screenshotIssues = validateBrowserFailureScreenshotContract(screenshot);
    for (const issue of screenshotIssues) {
      issues.push(`screenshot ${String(screenshot.name || 'unknown').trim() || 'unknown'}: ${issue}`);
    }
  }
  return issues;
}

function validateBrowserFailureWrapperDiagnostics(wrapper, failurePhase, browserEvidenceRoot) {
  const phase = String(failurePhase || '').trim();
  if (!phase) return [];
  const issues = [];
  if (!wrapper || typeof wrapper !== 'object') {
    return [`failurePhase ${phase} must include wrapper diagnostics`];
  }
  if (String(wrapper.phase || '').trim() !== phase) {
    issues.push(`wrapper phase is ${wrapper.phase || 'missing'}, want ${phase}`);
  }
  const evidenceRoot = String(wrapper.evidenceRoot || '').trim();
  if (!evidenceRoot) {
    issues.push('wrapper diagnostics must include evidenceRoot');
  } else if (validateBrowserEvidenceRootMatch(browserEvidenceRoot, evidenceRoot)) {
    issues.push(`wrapper evidenceRoot ${evidenceRoot} does not match browser evidence root ${browserEvidenceRoot || 'missing'}`);
  }
  for (const field of ['preflightReportPath', 'homelabPath']) {
    if (!String(wrapper[field] || '').trim()) {
      issues.push(`wrapper diagnostics must include ${field}`);
    }
  }
  const nativeCommandIssues = validateBrowserFailureNativeCommandDiagnostics(wrapper.nativeCommand);
  issues.push(...nativeCommandIssues);
  return issues;
}

function validateBrowserFailureNativeCommandDiagnostics(nativeCommand) {
  if (nativeCommand === undefined || nativeCommand === null) return [];
  const issues = [];
  if (!nativeCommand || typeof nativeCommand !== 'object' || Array.isArray(nativeCommand)) {
    return ['wrapper nativeCommand must be an object when present'];
  }
  if (!String(nativeCommand.name || '').trim()) {
    issues.push('wrapper nativeCommand must include name');
  }
  if (!String(nativeCommand.filePath || '').trim()) {
    issues.push('wrapper nativeCommand must include filePath');
  }
  const timeoutSeconds = Number(nativeCommand.timeoutSeconds || 0);
  if (!Number.isInteger(timeoutSeconds) || timeoutSeconds <= 0) {
    issues.push('wrapper nativeCommand must include positive timeoutSeconds');
  } else if (timeoutSeconds > MAX_BROWSER_CHECK_DURATION_SECONDS) {
    issues.push(`wrapper nativeCommand timeoutSeconds ${timeoutSeconds} exceeds 15 minute budget`);
  }
  const failureClass = String(nativeCommand.failureClass || '').trim();
  if (failureClass && !['start_failed', 'timeout', 'exit_nonzero'].includes(failureClass)) {
    issues.push(`wrapper nativeCommand failureClass is ${failureClass}, want start_failed, timeout, or exit_nonzero`);
  }
  const hostIssue = String(nativeCommand.hostIssue || '').trim();
  if (hostIssue) {
    if (hostIssue !== 'windows-createprocessasuser-access-denied') {
      issues.push(`wrapper nativeCommand hostIssue is ${hostIssue}, want windows-createprocessasuser-access-denied`);
    }
    if (failureClass !== 'start_failed') {
      issues.push(`wrapper nativeCommand hostIssue ${hostIssue} requires failureClass start_failed`);
    }
  }
  if ('exitCode' in nativeCommand) {
    const exitCode = Number(nativeCommand.exitCode);
    if (!Number.isInteger(exitCode) || exitCode < 0) {
      issues.push('wrapper nativeCommand exitCode must be a non-negative integer when present');
    }
  }
  if ('environment' in nativeCommand || 'env' in nativeCommand) {
    issues.push('wrapper nativeCommand must not include environment values');
  }
  if ('arguments' in nativeCommand && !Array.isArray(nativeCommand.arguments)) {
    issues.push('wrapper nativeCommand arguments must be an array when present');
  }
  return issues;
}

function hasFailedBrowserEvidenceCheck(checks) {
  return checks.some((check) => String(check.status || '').trim() === 'fail');
}

export function browserFailureCause(manifestError, checks) {
  const error = String(manifestError || '').trim();
  if (error) return `error: ${error}`;
  const failedChecks = checks
    .filter((check) => String(check.status || '').trim() === 'fail')
    .map((check) => String(check.name || '').trim() || 'unnamed')
    .join(', ');
  return failedChecks ? `failedChecks=${failedChecks}` : 'failed without recorded cause';
}

export function browserFailureNativeCommandCause(evidence) {
  const nativeCommand = evidence?.diagnostics?.wrapper?.nativeCommand;
  if (!nativeCommand || typeof nativeCommand !== 'object' || Array.isArray(nativeCommand)) return '';
  const name = String(nativeCommand.name || '').trim();
  const filePath = String(nativeCommand.filePath || '').trim();
  if (!name && !filePath) return '';
  const failureClass = String(nativeCommand.failureClass || '').trim();
  const hostIssue = String(nativeCommand.hostIssue || '').trim();
  const timeoutSeconds = Number(nativeCommand.timeoutSeconds || 0);
  const timeout = Number.isInteger(timeoutSeconds) && timeoutSeconds > 0 ? ` timeout=${timeoutSeconds}s` : '';
  return `; nativeCommand=${name || 'unnamed'}${filePath ? ` (${filePath})` : ''}${
    failureClass ? ` class=${failureClass}` : ''
  }${hostIssue ? ` hostIssue=${hostIssue}` : ''}${timeout}`;
}

function validateBrowserFailureCheckContract(check) {
  const issues = [];
  const status = String(check.status || '').trim();
  if (!['pass', 'fail'].includes(status)) {
    issues.push(`status is ${status || 'missing'}, want pass or fail`);
  }
  const rawURL = String(check.url || '').trim();
  if (rawURL) {
    const urlIssue = validateBrowserURL(rawURL);
    if (urlIssue) issues.push(`url ${urlIssue}`);
  }
  const rawDuration = String(check.durationSeconds ?? '').trim();
  if (rawDuration) {
    const duration = Number(rawDuration);
    if (!Number.isInteger(duration) || duration <= 0) {
      issues.push('durationSeconds must be positive when recorded');
    } else if (duration > MAX_BROWSER_CHECK_DURATION_SECONDS) {
      issues.push(`durationSeconds ${duration} exceeds 15 minute budget`);
    }
  }
  const screenshotPath = String(check.screenshot || '').trim();
  if (screenshotPath) {
    const pathIssue = validateBrowserFailureRelativePath(
      `screenshot ${screenshotPath}`,
      screenshotPath,
      ['.png', '.jpg', '.jpeg', '.webp'],
    );
    if (pathIssue) issues.push(pathIssue);
  }
  return issues;
}

function validateBrowserFailureScreenshotContract(screenshot) {
  const issues = [];
  if (!String(screenshot.name || '').trim()) {
    issues.push('must include name');
  }
  const screenshotPath = String(screenshot.path || '').trim();
  if (!screenshotPath) {
    issues.push('path must be recorded');
  } else {
    const pathIssue = validateBrowserFailureRelativePath(
      `path ${screenshotPath}`,
      screenshotPath,
      ['.png', '.jpg', '.jpeg', '.webp'],
    );
    if (pathIssue) issues.push(pathIssue);
  }
  const rawURL = String(screenshot.url || '').trim();
  if (rawURL) {
    const urlIssue = validateBrowserURL(rawURL);
    if (urlIssue) issues.push(`url ${urlIssue}`);
  }
  return issues;
}

function validateBrowserFailureRelativePath(label, rawPath, allowedExts = []) {
  const resolved = resolveEvidenceRelativePath(process.cwd(), rawPath);
  if (resolved.issue) return `${label}: ${resolved.issue}`;
  if (allowedExts.length > 0) {
    const ext = path.extname(resolved.clean).toLowerCase();
    if (!allowedExts.includes(ext)) {
      return `${label}: path must end with ${allowedExts.join(', ')}`;
    }
  }
  return '';
}
