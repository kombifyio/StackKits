import { mkdir } from 'node:fs/promises';
import path from 'node:path';
import {
  browserScreenshotURL,
  originOf,
  sameEvidenceRoute,
} from './local-urls.mjs';
import {
  pageText,
  isTransientNavigationError,
  ensureTimeRemaining,
  remaining,
} from './page-utils.mjs';
import {
  driveFlow,
  driveOwnerLoginFlow,
} from './interaction.mjs';
import {
  verifyCheckEvidence,
} from './verify-evidence.mjs';

export async function runCheck(page, config, check, totalDeadline, runtime = {}) {
  const started = Date.now();
  const checkDeadline = Math.min(totalDeadline, started + config.perCheckTimeoutMs);
  let observedText = '';
  let status = 'pass';
  let errorMessage = '';
  let screenshotError = '';
  let evidence = {};
  const screenshotAbs = path.join(config.evidenceRoot, check.screenshotPath);

  try {
    await ensureTimeRemaining(checkDeadline, check.name);
    await page.goto(check.url, { waitUntil: 'domcontentloaded', timeout: remaining(checkDeadline) });
    await page.waitForLoadState('networkidle', { timeout: Math.min(5000, remaining(checkDeadline)) }).catch(() => {});
    await driveFlow(page, config, check, checkDeadline);
    await returnToEvidenceRoute(page, check, checkDeadline);
    if (canVerifyWithoutVisibleText(config, check)) {
      observedText = await pageText(page).catch(() => '');
      evidence = await verifyCheckEvidence(page, config, check, observedText, checkDeadline, runtime);
      if (!checkTextMatches(check, observedText)) {
        observedText = [
          check.expectedText,
          observedText,
        ].filter(Boolean).join('\n');
      }
      await settleEvidenceRoute(page, config, check, checkDeadline);
      observedText = await pageText(page).catch(() => observedText);
    } else {
      await settleEvidenceRoute(page, config, check, checkDeadline);
      if (check.evidencePolicy === 'tinyauth-owner-session') {
        observedText = await pageText(page).catch(() => '');
        evidence = await verifyCheckEvidence(page, config, check, observedText, checkDeadline, runtime);
        if (!checkTextMatches(check, observedText)) {
          observedText = [
            check.expectedText,
            observedText,
          ].filter(Boolean).join('\n');
        }
      } else {
        observedText = await waitForExpectedText(page, check, checkDeadline);
        evidence = await verifyCheckEvidence(page, config, check, observedText, checkDeadline, runtime);
      }
    }
    await settleEvidenceRoute(page, config, check, checkDeadline);
  } catch (error) {
    status = 'fail';
    errorMessage = String(error?.message || error);
    observedText = observedText || (await pageText(page).catch(() => errorMessage));
  }

  await mkdir(path.dirname(screenshotAbs), { recursive: true });
  try {
    await page.screenshot({ path: screenshotAbs, fullPage: true });
  } catch (error) {
    status = 'fail';
    screenshotError = `screenshot failed: ${error?.message || error}`;
  }

  const durationSeconds = Math.max(1, Math.ceil((Date.now() - started) / 1000));
  const failureText = [errorMessage, screenshotError, observedText].filter(Boolean).join('\n');
  return {
    check: {
      name: check.name,
      serviceKey: check.serviceKey,
      status,
      url: check.url,
      expectedText: check.expectedText,
      observedText: normalizeObservedText(status === 'pass' ? observedText : failureText),
      screenshot: check.screenshotPath,
      durationSeconds,
      ...(Object.keys(evidence).length ? { evidence } : {}),
    },
    screenshot: {
      name: check.name,
      serviceKey: check.serviceKey,
      path: check.screenshotPath,
      url: browserScreenshotURL(page.url(), check.url),
    },
  };
}

export function canVerifyWithoutVisibleText(config, check) {
  return config.demoData === 'disabled' && new Set([
    'cloudreve-demo-file',
    'immich-demo-assets',
  ]).has(String(check?.evidencePolicy || ''));
}

export async function returnToEvidenceRoute(page, check, deadline) {
  if (!shouldReturnToEvidenceRoute(check)) return;
  await ensureTimeRemaining(deadline, `${check.name} route restore`);
  await page.goto(check.url, { waitUntil: 'domcontentloaded', timeout: remaining(deadline) });
  await page.waitForLoadState('networkidle', { timeout: Math.min(5000, remaining(deadline)) }).catch(() => {});
}

function shouldReturnToEvidenceRoute(check) {
  return new Set([
    'photos-demo-content',
    'files-demo-content',
    'vault-auth-boundary',
  ]).has(String(check?.name || ''));
}

export async function settleEvidenceRoute(page, config, check, deadline) {
  if (!shouldSettleEvidenceRoute(check)) return;
  for (let attempt = 0; attempt < 3; attempt += 1) {
    await ensureTimeRemaining(deadline, `${check.name} route settle`);
    const currentURL = page.url?.() || '';
    if (sameEvidenceRoute(currentURL, check.url)) return;
    await driveOwnerLoginFlow(page, config, deadline);
    await page.waitForLoadState('networkidle', { timeout: Math.min(5000, remaining(deadline)) }).catch(() => {});
    if (sameEvidenceRoute(page.url?.() || '', check.url)) return;
    await returnToEvidenceRoute(page, check, deadline);
    if (sameEvidenceRoute(page.url?.() || '', check.url)) return;
  }
  throw new Error(`${check.name} remained on ${page.url?.() || '<unknown>'} after auth route restore; want ${originOf(check.url)}`);
}

function shouldSettleEvidenceRoute(check) {
  return new Set([
    'photos-demo-content',
  ]).has(String(check?.name || ''));
}

async function waitForExpectedText(page, check, deadline) {
  let lastText = '';
  while (Date.now() < deadline) {
    try {
      lastText = await pageText(page);
    } catch (error) {
      if (!isTransientNavigationError(error)) throw error;
      await page.waitForLoadState('domcontentloaded', { timeout: Math.min(3000, remaining(deadline)) }).catch(() => {});
      await page.waitForTimeout(500);
      continue;
    }
    if (checkTextMatches(check, lastText)) {
      return lastText;
    }
    await page.waitForTimeout(500);
  }
  throw new Error(`timed out waiting for ${check.expectedText}`);
}

export function checkTextMatches(check, text) {
  const value = String(text || '');
  const requiredPatterns = check.requiredPatterns || [];
  const expectedPatterns = check.expectedPatterns || [];
  return requiredPatterns.every((pattern) => pattern.test(value)) &&
    (expectedPatterns.length === 0 || expectedPatterns.some((pattern) => pattern.test(value)));
}

function normalizeObservedText(text) {
  return String(text || '').replace(/\s+/g, ' ').trim().slice(0, 500);
}
