import path from 'node:path';
import process from 'node:process';
import {
  SCENARIO_ID,
  MAX_TIMEOUT_MS,
  DEFAULT_TOTAL_TIMEOUT_MS,
  DEFAULT_PER_CHECK_TIMEOUT_MS,
  REQUIRED_CHECKS,
} from './constants.mjs';
import {
  withLocalPortMappedBrowserOrigins,
} from './local-urls.mjs';

export function defaultConfig({ env = process.env, cwd = process.cwd() } = {}) {
  const domain = env.STACKKIT_BROWSER_DOMAIN || 'home';
  const scheme = env.STACKKIT_BROWSER_SCHEME || 'https';
  const serviceURL = (subdomain, suffix = '') => `${scheme}://${subdomain}.${domain}${suffix}`;
  const evidenceRoot = path.resolve(cwd);
  const screenshotDir = path.join(evidenceRoot, 'artifacts', 'scenarios', SCENARIO_ID, 'screenshots');
  return {
    scenarioId: SCENARIO_ID,
    runId: env.STACKKIT_BROWSER_EVIDENCE_RUN_ID || `browser-${new Date().toISOString().replace(/[:.]/g, '-')}`,
    ownerEmail: env.STACKKIT_OWNER_EMAIL || env.STACKKIT_ADMIN_EMAIL || 'admin@example.com',
    ownerUsername: env.STACKKIT_OWNER_USERNAME || '',
    ownerDisplayName: env.STACKKIT_OWNER_DISPLAY_NAME || '',
    browserUrl: env.STACKKIT_BROWSER_URL || serviceURL('base'),
    ownerSetupUrl: env.STACKKIT_OWNER_SETUP_URL || serviceURL('id', '/setup'),
    authUrl: env.STACKKIT_AUTH_URL || serviceURL('auth'),
    photosUrl: env.STACKKIT_PHOTOS_URL || serviceURL('photos', '/photos'),
    filesUrl: env.STACKKIT_FILES_URL || serviceURL('files'),
    vaultUrl: env.STACKKIT_VAULT_URL || serviceURL('vault'),
    output: env.STACKKIT_BROWSER_EVIDENCE_PATH || path.join(evidenceRoot, 'artifacts', 'scenarios', SCENARIO_ID, 'browser-evidence.json'),
    screenshotDir: env.STACKKIT_BROWSER_SCREENSHOT_DIR || screenshotDir,
    setupStatePath: env.STACKKIT_SETUP_STATE_PATH || '',
    setupServices: splitList(env.STACKKIT_BROWSER_SETUP_SERVICES || 'photos,files,vault'),
    browserChannel: env.STACKKIT_BROWSER_CHANNEL || '',
    evidenceRoot,
    headless: env.STACKKIT_BROWSER_HEADED === '1' ? false : true,
    perCheckTimeoutMs: DEFAULT_PER_CHECK_TIMEOUT_MS,
    totalTimeoutMs: DEFAULT_TOTAL_TIMEOUT_MS,
    slowMoMs: 0,
    storageState: env.STACKKIT_BROWSER_STORAGE_STATE || '',
    freshVMContainerName: env.STACKKIT_FRESH_VM_CONTAINER || '',
    keepBrowserOpenMs: 0,
    demoData: env.STACKKIT_BROWSER_DEMO_DATA || 'enabled',
    immichOwnerPassword: env.STACKKIT_IMMICH_OWNER_PASSWORD || '',
  };
}

export function parseArgs(argv, options = {}) {
  const config = defaultConfig(options);
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    const next = () => {
      const value = argv[i + 1];
      if (!value || value.startsWith('--')) {
        throw new Error(`${arg} requires a value`);
      }
      i += 1;
      return value;
    };
    if (arg === '--browser-url') config.browserUrl = next();
    else if (arg === '--owner-setup-url') config.ownerSetupUrl = next();
    else if (arg === '--auth-url') config.authUrl = next();
    else if (arg === '--photos-url') config.photosUrl = next();
    else if (arg === '--files-url') config.filesUrl = next();
    else if (arg === '--vault-url') config.vaultUrl = next();
    else if (arg === '--owner-email') config.ownerEmail = next();
    else if (arg === '--owner-username') config.ownerUsername = next();
    else if (arg === '--owner-display-name') config.ownerDisplayName = next();
    else if (arg === '--output') config.output = next();
    else if (arg === '--screenshot-dir') config.screenshotDir = next();
    else if (arg === '--evidence-root') config.evidenceRoot = next();
    else if (arg === '--setup-state-path') config.setupStatePath = next();
    else if (arg === '--setup-services') config.setupServices = splitList(next());
    else if (arg === '--storage-state') config.storageState = next();
    else if (arg === '--fresh-vm-container') config.freshVMContainerName = next();
    else if (arg === '--demo-data') config.demoData = next();
    else if (arg === '--browser-channel') config.browserChannel = normalizeBrowserChannel(next());
    else if (arg === '--per-check-timeout-ms') config.perCheckTimeoutMs = parseBoundedTimeout(next(), arg);
    else if (arg === '--total-timeout-ms') config.totalTimeoutMs = parseBoundedTimeout(next(), arg);
    else if (arg === '--slow-mo-ms') config.slowMoMs = parseNonNegativeInteger(next(), arg);
    else if (arg === '--keep-browser-open-ms') config.keepBrowserOpenMs = parseBoundedTimeout(next(), arg);
    else if (arg === '--headed') config.headless = false;
    else if (arg === '--headless') config.headless = true;
    else if (arg === '--help' || arg === '-h') {
      config.help = true;
    } else {
      throw new Error(`unknown argument: ${arg}`);
    }
  }

  config.output = path.resolve(config.output);
  config.screenshotDir = path.resolve(config.screenshotDir);
  config.evidenceRoot = path.resolve(config.evidenceRoot);
  config.setupStatePath = config.setupStatePath ? path.resolve(config.setupStatePath) : '';
  config.storageState = config.storageState ? path.resolve(config.storageState) : '';
  config.freshVMContainerName = String(config.freshVMContainerName || '').trim();
  config.demoData = String(config.demoData || 'enabled').trim().toLowerCase();
  if (config.demoData !== 'enabled' && config.demoData !== 'disabled') {
    throw new Error('--demo-data must be enabled or disabled');
  }
  config.browserChannel = normalizeBrowserChannel(config.browserChannel);
  if (config.perCheckTimeoutMs > config.totalTimeoutMs) {
    throw new Error('--per-check-timeout-ms must not exceed --total-timeout-ms');
  }
  requireHTTPURL('browserUrl', config.browserUrl);
  for (const check of REQUIRED_CHECKS) {
    requireHTTPURL(check.urlField, config[check.urlField]);
  }
  if (!config.ownerEmail.includes('@')) {
    throw new Error('--owner-email must be email-shaped');
  }
  config.ownerUsername = normalizeOwnerUsername(config.ownerUsername || ownerUsernameFromEmail(config.ownerEmail));
  config.ownerDisplayName = String(config.ownerDisplayName || ownerDisplayNameFromUsername(config.ownerUsername)).trim();
  return withLocalPortMappedBrowserOrigins(config);
}

function parseBoundedTimeout(raw, flag) {
  const value = parseNonNegativeInteger(raw, flag);
  if (value <= 0) throw new Error(`${flag} must be greater than 0`);
  if (value > MAX_TIMEOUT_MS) throw new Error(`${flag} must be <= ${MAX_TIMEOUT_MS}ms`);
  return value;
}

function parseNonNegativeInteger(raw, flag) {
  const value = Number(raw);
  if (!Number.isInteger(value) || value < 0) {
    throw new Error(`${flag} must be a non-negative integer`);
  }
  return value;
}

function splitList(raw) {
  return String(raw || '')
    .split(',')
    .map((item) => item.trim())
    .filter(Boolean);
}

export function normalizeBrowserChannel(raw) {
  const value = String(raw || '').trim().toLowerCase();
  if (value === 'default' || value === 'playwright-chromium' || value === 'chromium') {
    return '';
  }
  return value;
}

export function browserChannelLabel(channel) {
  return normalizeBrowserChannel(channel) || 'playwright-chromium';
}

function requireHTTPURL(field, raw) {
  let parsed;
  try {
    parsed = new URL(raw);
  } catch (error) {
    throw new Error(`${field} must be an absolute URL: ${error.message}`);
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    throw new Error(`${field} must use http or https`);
  }
}

export function buildChecks(config) {
  return REQUIRED_CHECKS.map((check) => {
    const resolved = {
      ...check,
      url: config[check.urlField],
      screenshotPath: relativeEvidencePath(config.evidenceRoot, path.join(config.screenshotDir, `${check.name}.png`)),
    };
    if (config.demoData === 'disabled' && check.name === 'files-demo-content') {
      // Without seeded demo content the Cloudreve UI cannot show
      // StackKit Demo/README.txt; the bridge-session API proof still runs.
      delete resolved.requiredPatterns;
      resolved.expectedPatterns = [/cloudreve|files/i];
      resolved.expectedText = 'Files app opens through the Owner session bridge';
    }
    if (config.demoData === 'disabled' && check.name === 'photos-demo-content') {
      resolved.expectedText = 'Photos app renders for the authenticated Owner session';
    }
    return resolved;
  });
}

export function relativeEvidencePath(root, file) {
  const rel = path.relative(path.resolve(root), path.resolve(file));
  if (rel === '..' || rel.startsWith(`..${path.sep}`) || path.isAbsolute(rel)) {
    throw new Error(`screenshot path escapes evidence root: ${file}`);
  }
  return rel.replaceAll(path.sep, '/');
}

export function usage() {
  return `Usage: node scripts/evidence/capture-basekit-browser-evidence.mjs [options]

Captures the SK-S1 BaseKit v0.4 browser evidence manifest and screenshots.

Options:
  --owner-email <email>              PocketID Owner email
  --owner-username <username>        PocketID Owner username, default email local-part
  --owner-display-name <name>        PocketID Owner display name
  --browser-url <url>                Base Hub URL, default https://base.lab.home
  --owner-setup-url <url>            PocketID setup URL, default https://id.lab.home/setup
  --auth-url <url>                   TinyAuth URL
  --photos-url <url>                 Photos URL
  --files-url <url>                  Files session bridge URL
  --vault-url <url>                  Vault URL
  --output <path>                    Evidence JSON output
  --screenshot-dir <path>            Screenshot output directory
  --evidence-root <path>             Root used for relative screenshot paths
  --setup-state-path <path>          Optional exported .stackkit/state.yaml for SetupRun diagnostics
  --setup-services <csv>             Owner-activated setup actions to retry after passkey setup
  --storage-state <path>             Optional Playwright storage state to reuse
  --fresh-vm-container <name>        Optional retained Fresh VM container for direct TinyAuth ForwardAuth probes
  --demo-data <enabled|disabled>     Whether the rollout seeded StackKit beta demo content (default: enabled, the strict path)
  --browser-channel <channel>        Optional installed browser channel, for example msedge or chrome
  --headed                           Run a visible browser
  --headless                         Run a headless browser
  --per-check-timeout-ms <ms>        Default ${DEFAULT_PER_CHECK_TIMEOUT_MS}, max ${MAX_TIMEOUT_MS}
  --total-timeout-ms <ms>            Default ${DEFAULT_TOTAL_TIMEOUT_MS}, max ${MAX_TIMEOUT_MS}

Environment:
  STACKKIT_PLAYWRIGHT_MODULE_DIR      Optional directory containing node_modules/playwright
  STACKKIT_BROWSER_CHANNEL            Optional installed browser channel, for example msedge or chrome
`;
}

export function ownerUsernameFromEmail(email) {
  return normalizeOwnerUsername(String(email || '').split('@')[0] || 'owner');
}

export function ownerDisplayNameFromUsername(username) {
  const value = normalizeOwnerUsername(username);
  if (value === 'admin') return 'StackKit Owner';
  return value || 'owner';
}

export function normalizeOwnerUsername(value) {
  return String(value || '')
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9._-]+/g, '-')
    .replace(/^-+|-+$/g, '') || 'owner';
}
