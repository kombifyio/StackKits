import { readFile } from 'node:fs/promises';
import {
  MAX_BROWSER_CHECK_DURATION_SECONDS,
  MIN_BROWSER_SCREENSHOT_HEIGHT,
  MIN_BROWSER_SCREENSHOT_WIDTH,
  REQUIRED_BROWSER_EVIDENCE_CHECKS,
} from './constants.mjs';
import {
  browserChannelLabel,
  validateBaseKitBrowserCheckURL,
  validateBaseKitBrowserURL,
  validateBrowserEvidenceRootMatch,
  validateBrowserURL,
} from './browser-common.mjs';
import { validateBrowserEvidenceCheckContent } from './browser-check-content.mjs';
import {
  browserFailureCause,
  browserFailureNativeCommandCause,
  validateBrowserFailureEvidenceContract,
} from './browser-failure.mjs';
import { validateBrowserEvidenceScreenshot } from './browser-screenshot.mjs';
import {
  validateBrowserSetupActions,
  validateBrowserSetupDiagnostics,
  validateBrowserSetupStateFile,
} from './browser-setup-state.mjs';

export async function loadBrowserEvidence(
  browserEvidencePath,
  browserEvidenceRoot,
  expectedBrowserChannel = '',
  expectedEvidenceRoot = '',
  expectedRunId = '',
) {
  if (!browserEvidencePath) return null;
  const data = await readFile(browserEvidencePath, 'utf8');
  const evidence = JSON.parse(data);
  const checks = Array.isArray(evidence.checks) ? evidence.checks : [];
  const screenshots = Array.isArray(evidence.screenshots) ? evidence.screenshots : [];
  const screenshotsByPath = new Map();
  for (const screenshot of screenshots) {
    const screenshotPath = String(screenshot?.path || '').trim();
    if (screenshotPath) {
      screenshotsByPath.set(screenshotPath, screenshot);
    }
  }
  const ownerUsername = String(evidence.ownerUsername || '').trim();
  const ownerEmail = String(evidence.ownerEmail || '').trim();
  const runId = String(evidence.runId || '').trim();
  const browserChannel = browserChannelLabel(evidence.browserChannel);
  const expectedChannel = browserChannelLabel(expectedBrowserChannel);
  const preflightRunId = String(expectedRunId || '').trim();
  const manifestError = String(evidence.error || '').trim();
  const failurePhase = String(evidence.failurePhase || '').trim();
  const status = String(evidence.status || '').trim();
  const issues = [];
  if (!runId) {
    issues.push('runId must be recorded');
  }
  if (!Number.isFinite(Date.parse(String(evidence.generatedAt || '').trim()))) {
    issues.push('generatedAt must be RFC3339');
  }
  if (runId && preflightRunId && runId !== preflightRunId) {
    issues.push(`browser evidence runId ${runId} does not match preflight runId ${preflightRunId}`);
  }
  if (!ownerEmail || !ownerEmail.includes('@')) {
    issues.push('ownerEmail must be email-shaped');
  }
  if (ownerUsername && ownerUsername.includes('@')) {
    issues.push('ownerUsername must be a username, not an email address');
  }
  if (!browserChannel) {
    issues.push('browserChannel must be recorded');
  }
  if (browserChannel && expectedChannel && browserChannel !== expectedChannel) {
    issues.push(`browserChannel ${browserChannel} does not match preflight browserChannel ${expectedChannel}`);
  }
  const rootMismatch = validateBrowserEvidenceRootMatch(browserEvidenceRoot, expectedEvidenceRoot);
  if (rootMismatch) {
    issues.push(rootMismatch);
  }
  const browserURLIssue = validateBaseKitBrowserURL(evidence.browserUrl);
  if (browserURLIssue) {
    issues.push(`browserUrl ${browserURLIssue}`);
  }
  if (status === 'fail') {
    issues.push(...validateBrowserFailureEvidenceContract(evidence, checks, screenshots, browserEvidenceRoot));
    if (issues.length > 0) {
      const failureCause = browserFailureCause(manifestError, checks);
      return {
        path: browserEvidencePath,
        scenarioId: evidence.scenarioId || 'unknown',
        status: 'fail',
        summary: `SK-S1 browser evidence failure manifest is incomplete or invalid; ${issues.join('; ')}${
          failureCause ? `; ${failureCause}` : ''
        }.`,
      };
    }
    return {
      path: browserEvidencePath,
      scenarioId: evidence.scenarioId || 'unknown',
      status: 'fail',
      summary: `SK-S1 browser evidence failed during ${failurePhase || 'browser evidence'}; ${browserFailureCause(
        manifestError,
        checks,
      )}${browserFailureNativeCommandCause(evidence)}.`,
    };
  }
  if (manifestError) {
    issues.push(`error: ${manifestError}`);
  }
  const missing = REQUIRED_BROWSER_EVIDENCE_CHECKS.filter(
    (name) => !checks.some((check) => check.name === name && check.status === 'pass' && check.screenshot),
  );
  for (const name of missing) {
    issues.push(`missing check ${name}`);
  }
  for (const check of checks.filter((item) => REQUIRED_BROWSER_EVIDENCE_CHECKS.includes(item.name))) {
    const screenshotPath = String(check.screenshot || '').trim();
    if (!screenshotPath) {
      issues.push(`${check.name} does not reference a screenshot`);
      continue;
    }
    if (!screenshotsByPath.has(screenshotPath)) {
      issues.push(`${check.name} references screenshot ${screenshotPath} missing from screenshots[]`);
      continue;
    }
    const screenshot = screenshotsByPath.get(screenshotPath);
    const checkIssue = validateBrowserCheckContract(check);
    if (checkIssue) {
      issues.push(`${check.name}: ${checkIssue}`);
    }
    const validation = await validateBrowserEvidenceScreenshot(browserEvidenceRoot, screenshotPath);
    if (validation) {
      issues.push(`${check.name} screenshot ${screenshotPath}: ${validation}`);
    }
    const screenshotURL = String(screenshot?.url || '').trim();
    if (screenshotURL) {
      const screenshotURLIssue = validateBrowserURL(screenshotURL);
      if (screenshotURLIssue) {
        issues.push(`${check.name} screenshot ${screenshotPath}: url ${screenshotURLIssue}`);
      } else {
        const screenshotRouteIssue = validateBaseKitBrowserCheckURL(check.name, screenshotURL);
        if (screenshotRouteIssue) {
          issues.push(`${check.name} screenshot ${screenshotPath}: url ${screenshotRouteIssue}`);
        }
      }
    }
    const contentValidation = validateBrowserEvidenceCheckContent(check, ownerEmail);
    if (contentValidation) {
      issues.push(`${check.name}: ${contentValidation}`);
    }
  }
  const setupDiagnosticsIssue = validateBrowserSetupDiagnostics(evidence);
  if (setupDiagnosticsIssue) {
    issues.push(setupDiagnosticsIssue);
  }
  const browserDiagnosticsIssue = validateBrowserRuntimeDiagnostics(evidence, browserChannel);
  if (browserDiagnosticsIssue) {
    issues.push(browserDiagnosticsIssue);
  }
  const setupActionsIssue = validateBrowserSetupActions(evidence);
  if (setupActionsIssue) {
    issues.push(setupActionsIssue);
  }
  const setupStateFileIssue = await validateBrowserSetupStateFile(browserEvidenceRoot, evidence);
  if (setupStateFileIssue) {
    issues.push(setupStateFileIssue);
  }
  const passed =
    evidence.scenarioId === 'SK-S1' &&
    evidence.status === 'pass' &&
    checks.length >= REQUIRED_BROWSER_EVIDENCE_CHECKS.length &&
    screenshots.length >= REQUIRED_BROWSER_EVIDENCE_CHECKS.length &&
    issues.length === 0;
  return {
    path: browserEvidencePath,
    scenarioId: evidence.scenarioId || 'unknown',
    status: passed ? 'pass' : 'fail',
    summary: passed
      ? `SK-S1 browser evidence proves PocketID/passkey Owner login reaches TinyAuth plus seeded Photos/Files content and Vault auth boundary with ${browserChannel}.`
      : `SK-S1 browser evidence manifest is incomplete or failing${issues.length ? `; ${issues.join('; ')}` : ''}.`,
  };
}

function validateBrowserRuntimeDiagnostics(evidence, browserChannel) {
  const browser = evidence?.diagnostics?.browser;
  if (!browser || typeof browser !== 'object') {
    return 'missing browser runtime diagnostics';
  }
  if (String(browser.channel || '').trim() !== browserChannel) {
    return `browser runtime channel ${browser.channel || 'missing'} does not match browserChannel ${browserChannel || 'missing'}`;
  }
  if (!String(browser.requestedChannel || '').trim()) {
    return 'browser runtime requestedChannel is missing';
  }
  if (!['true', 'false'].includes(String(browser.headless || '').trim())) {
    return `browser runtime headless ${browser.headless || 'missing'} must be true or false`;
  }
  const viewport = String(browser.viewport || '').trim();
  const match = viewport.match(/^(\d+)x(\d+)$/);
  if (!match) {
    return `browser runtime viewport ${viewport || 'missing'} must be WIDTHxHEIGHT`;
  }
  const width = Number(match[1]);
  const height = Number(match[2]);
  if (width < MIN_BROWSER_SCREENSHOT_WIDTH || height < MIN_BROWSER_SCREENSHOT_HEIGHT) {
    return `browser runtime viewport ${viewport} is smaller than ${MIN_BROWSER_SCREENSHOT_WIDTH}x${MIN_BROWSER_SCREENSHOT_HEIGHT}`;
  }
  if (!String(browser.userAgent || '').trim()) {
    return 'browser runtime userAgent is missing';
  }
  if (!String(browser.browserVersion || '').trim()) {
    return 'browser runtime browserVersion is missing';
  }
  if (String(browser.webAuthnVirtualAuthenticator || '').trim() !== 'enabled') {
    return `browser runtime webAuthnVirtualAuthenticator ${browser.webAuthnVirtualAuthenticator || 'missing'} must be enabled`;
  }
  return '';
}

function validateBrowserCheckContract(check) {
  const urlIssue = validateBrowserURL(check.url);
  if (urlIssue) {
    return `url ${urlIssue}`;
  }
  const routeIssue = validateBaseKitBrowserCheckURL(check.name, check.url);
  if (routeIssue) {
    return `url ${routeIssue}`;
  }
  const duration = Number(check.durationSeconds || 0);
  if (!Number.isInteger(duration) || duration <= 0) {
    return 'must record durationSeconds';
  }
  if (duration > MAX_BROWSER_CHECK_DURATION_SECONDS) {
    return `durationSeconds ${duration} exceeds 15 minute budget`;
  }
  if (!String(check.expectedText || '').trim()) {
    return 'must record expectedText';
  }
  if (!String(check.observedText || '').trim()) {
    return 'must record observedText';
  }
  return '';
}
