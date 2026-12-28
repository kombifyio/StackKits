#!/usr/bin/env node
import { mkdir, writeFile } from 'node:fs/promises';
import path from 'node:path';
import process from 'node:process';
import { createRequire } from 'node:module';
import { fileURLToPath } from 'node:url';
import {
  MAX_TIMEOUT_MS,
  MAX_TIMEOUT_SECONDS,
  DEFAULT_TOTAL_TIMEOUT_MS,
  DEFAULT_PER_CHECK_TIMEOUT_MS,
  SETUP_ACTION_PER_SERVICE_TIMEOUT_MS,
  DEFAULT_VIEWPORT,
  REQUIRED_CHECKS,
} from './capture-basekit-browser-evidence/constants.mjs';
import {
  defaultConfig,
  parseArgs,
  normalizeBrowserChannel,
  browserChannelLabel,
  buildChecks,
  relativeEvidencePath,
  usage,
  ownerUsernameFromEmail,
  ownerDisplayNameFromUsername,
  normalizeOwnerUsername,
} from './capture-basekit-browser-evidence/config.mjs';
import {
  withLocalPortMappedBrowserOrigins,
  mapLocalPortURL,
  unmapLocalPortURL,
  browserRedirectLocationForRoute,
  browserRedirectBridgeHTML,
  browserScreenshotURL,
} from './capture-basekit-browser-evidence/local-urls.mjs';
import {
  installLocalPortMappingRoutes,
  cookieFromSetCookieHeader,
  collectBrowserRuntimeDiagnostics,
  installVirtualAuthenticator,
} from './capture-basekit-browser-evidence/browser-context.mjs';
import {
  collectSetupStateDiagnostics,
} from './capture-basekit-browser-evidence/setup-state.mjs';
import {
  runOwnerActivatedSetupActions,
  mergeSetupActionDiagnostics,
  assertOwnerSetupActions,
} from './capture-basekit-browser-evidence/setup-actions.mjs';
import {
  runCheck,
  canVerifyWithoutVisibleText,
  returnToEvidenceRoute,
  settleEvidenceRoute,
  checkTextMatches,
} from './capture-basekit-browser-evidence/run-check.mjs';
import {
  driveOwnerLoginFlow,
  dismissTinyAuthInvalidDomainWarning,
  clickThrough,
} from './capture-basekit-browser-evidence/interaction.mjs';
import {
  verifyTinyAuthOwnerSession,
  probeTinyAuthForwardAuthViaFreshVM,
  parseHTTPStatus,
} from './capture-basekit-browser-evidence/verify-tinyauth.mjs';
import {
  verifyOwnerPasskeyCredential,
  verifyVaultAuthBoundary,
} from './capture-basekit-browser-evidence/verify-evidence.mjs';
import {
  verifyCloudreveDemoFile,
} from './capture-basekit-browser-evidence/verify-cloudreve.mjs';
import {
  verifyImmichDemoAssets,
} from './capture-basekit-browser-evidence/verify-immich.mjs';

async function run(config) {
  const checks = buildChecks(config);
  const evidence = {
    scenarioId: config.scenarioId,
    runId: config.runId,
    status: 'pass',
    generatedAt: new Date().toISOString(),
    ownerEmail: config.ownerEmail,
    ownerUsername: config.ownerUsername,
    browserChannel: browserChannelLabel(config.browserChannel),
    browserUrl: config.browserUrl,
    checks: [],
    screenshots: [],
    diagnostics: await collectDiagnostics(config),
  };
  const deadline = Date.now() + config.totalTimeoutMs;
  let browser;
  let page;

  try {
    const { chromium } = await loadPlaywright();
    const launchOptions = { headless: config.headless, slowMo: config.slowMoMs };
    if (config.browserChannel) launchOptions.channel = config.browserChannel;
    browser = await chromium.launch(launchOptions);
    const contextOptions = {
      ignoreHTTPSErrors: true,
      viewport: DEFAULT_VIEWPORT,
    };
    if (config.storageState) contextOptions.storageState = config.storageState;
    const context = await browser.newContext(contextOptions);
    await installLocalPortMappingRoutes(context, config);
    page = await context.newPage();
    const webAuthn = await installVirtualAuthenticator(page);
    evidence.diagnostics.browser = await collectBrowserRuntimeDiagnostics(page, config, webAuthn);

    for (const check of checks) {
      const result = await runCheck(page, config, check, deadline, { webAuthn });
      evidence.checks.push(result.check);
      evidence.screenshots.push(result.screenshot);
      if (result.check.status !== 'pass') {
        evidence.status = 'fail';
        break;
      }
      if (check.name === 'tinyauth-owner-session') {
        const setupActions = await runOwnerActivatedSetupActions(page, config, deadline);
        evidence.diagnostics = mergeSetupActionDiagnostics(evidence.diagnostics, setupActions);
        assertOwnerSetupActions(evidence.diagnostics.setupActions);
      }
    }
  } catch (error) {
    evidence.status = 'fail';
    if (evidence.checks.length === 0) {
      evidence.checks.push({
        name: 'pocketid-owner-passkey',
        serviceKey: 'id',
        status: 'fail',
        url: config.ownerSetupUrl,
        expectedText: 'Playwright browser automation starts successfully',
        observedText: String(error?.message || error),
        durationSeconds: 1,
      });
    }
    throw await writeAndRethrow(config, evidence, error);
  } finally {
    await writeEvidence(config, evidence);
    if (page && config.keepBrowserOpenMs > 0) {
      await page.waitForTimeout(config.keepBrowserOpenMs).catch(() => {});
    }
    if (browser) await browser.close().catch(() => {});
  }

  if (evidence.status !== 'pass') {
    throw new Error(`browser evidence failed at ${evidence.checks.find((check) => check.status !== 'pass')?.name || 'unknown check'}`);
  }
  return evidence;
}

async function loadPlaywright() {
  const moduleDir = String(process.env.STACKKIT_PLAYWRIGHT_MODULE_DIR || '').trim();
  if (moduleDir) {
    try {
      const requireFromDir = createRequire(path.join(path.resolve(moduleDir), 'package.json'));
      return requireFromDir('playwright');
    } catch (error) {
      throw new Error(`Playwright package is not available from STACKKIT_PLAYWRIGHT_MODULE_DIR=${moduleDir}. Install it with: npm install --prefix ${moduleDir} --no-save --package-lock=false playwright. Import error: ${error.message}`);
    }
  }

  try {
    return await import('playwright');
  } catch (packageImportError) {
    throw new Error(`Playwright package is not available. Install it in the runner environment, for example: npm install --no-save --package-lock=false playwright && npx playwright install chromium. For isolated installs, set STACKKIT_PLAYWRIGHT_MODULE_DIR. Import error: ${packageImportError.message}`);
  }
}

async function collectDiagnostics(config) {
  const setupState = await collectSetupStateDiagnostics(config);
  const localPortMappings = Object.keys(config.localPortMappings || {}).length > 0 ? config.localPortMappings : null;
  return {
    ...(setupState ? { setupState } : {}),
    ...(localPortMappings ? { localPortMappings } : {}),
  };
}

async function writeEvidence(config, evidence) {
  await mkdir(path.dirname(config.output), { recursive: true });
  await writeFile(config.output, `${JSON.stringify(evidence, null, 2)}\n`);
}

async function writeAndRethrow(config, evidence, error) {
  await writeEvidence(config, evidence).catch(() => {});
  return error;
}

async function main() {
  const config = parseArgs(process.argv.slice(2));
  if (config.help) {
    console.log(usage());
    return;
  }
  await run(config);
  console.log(`Browser evidence written to ${config.output}`);
}

if (process.argv[1] && fileURLToPath(import.meta.url) === path.resolve(process.argv[1])) {
  main().catch((error) => {
    console.error(error?.message || error);
    process.exit(1);
  });
}

export {
  DEFAULT_PER_CHECK_TIMEOUT_MS,
  DEFAULT_TOTAL_TIMEOUT_MS,
  MAX_TIMEOUT_MS,
  MAX_TIMEOUT_SECONDS,
  REQUIRED_CHECKS,
  SETUP_ACTION_PER_SERVICE_TIMEOUT_MS,
  assertOwnerSetupActions,
  buildChecks,
  browserChannelLabel,
  browserRedirectBridgeHTML,
  browserRedirectLocationForRoute,
  browserScreenshotURL,
  canVerifyWithoutVisibleText,
  checkTextMatches,
  clickThrough,
  collectSetupStateDiagnostics,
  collectBrowserRuntimeDiagnostics,
  cookieFromSetCookieHeader,
  defaultConfig,
  dismissTinyAuthInvalidDomainWarning,
  driveOwnerLoginFlow,
  loadPlaywright,
  mapLocalPortURL,
  mergeSetupActionDiagnostics,
  normalizeOwnerUsername,
  normalizeBrowserChannel,
  ownerDisplayNameFromUsername,
  ownerUsernameFromEmail,
  parseArgs,
  parseHTTPStatus,
  probeTinyAuthForwardAuthViaFreshVM,
  relativeEvidencePath,
  returnToEvidenceRoute,
  runOwnerActivatedSetupActions,
  settleEvidenceRoute,
  unmapLocalPortURL,
  usage,
  verifyCloudreveDemoFile,
  verifyImmichDemoAssets,
  verifyOwnerPasskeyCredential,
  verifyTinyAuthOwnerSession,
  verifyVaultAuthBoundary,
  withLocalPortMappedBrowserOrigins,
};
