import {
  DEFAULT_VIEWPORT,
} from './constants.mjs';
import {
  pageText,
  remaining,
} from './page-utils.mjs';
import {
  installLocalPortMappingRoutes,
} from './browser-context.mjs';
import {
  verifyTinyAuthOwnerSession,
} from './verify-tinyauth.mjs';
import {
  verifyCloudreveDemoFile,
} from './verify-cloudreve.mjs';
import {
  verifyImmichDemoAssets,
} from './verify-immich.mjs';

export async function verifyCheckEvidence(page, config, check, observedText, deadline, runtime = {}) {
  if (check.evidencePolicy === 'pocketid-passkey-credential') {
    return verifyOwnerPasskeyCredential(runtime.webAuthn);
  }
  if (check.evidencePolicy === 'tinyauth-owner-session') {
    return verifyTinyAuthOwnerSession(page, config, observedText, deadline);
  }
  if (check.evidencePolicy === 'cloudreve-demo-file') {
    const demoEnabled = config.demoData !== 'disabled';
    if (demoEnabled && (!/stackkit demo/i.test(observedText) || !/readme\.txt/i.test(observedText))) {
      throw new Error('Files demo evidence did not show StackKit Demo/README.txt');
    }
    return verifyCloudreveDemoFile(page, deadline, demoEnabled);
  }
  if (check.evidencePolicy === 'immich-demo-assets') {
    return verifyImmichDemoAssets(
      page,
      deadline,
      config.ownerEmail,
      config.demoData !== 'disabled',
      check.url,
      config.immichOwnerPassword,
    );
  }
  if (check.evidencePolicy === 'vault-auth-boundary') {
    return verifyVaultAuthBoundary(page, config, check, deadline);
  }
  return {};
}

export async function verifyOwnerPasskeyCredential(webAuthn) {
  if (!webAuthn?.enabled || !webAuthn.session || !webAuthn.authenticatorId) {
    throw new Error(`PocketID passkey evidence requires a Chromium WebAuthn virtual authenticator${webAuthn?.error ? `: ${webAuthn.error}` : ''}`);
  }
  const result = await webAuthn.session.send('WebAuthn.getCredentials', {
    authenticatorId: webAuthn.authenticatorId,
  });
  const credentials = Array.isArray(result?.credentials) ? result.credentials : [];
  if (credentials.length < 1) {
    throw new Error('PocketID Owner passkey setup did not create a WebAuthn credential in the virtual authenticator');
  }
  const residentCredentials = credentials.filter((credential) => credential?.isResidentCredential).length;
  const rpIds = [...new Set(credentials.map((credential) => String(credential?.rpId || '').trim()).filter(Boolean))];
  return {
    verification: 'webauthn-virtual-authenticator',
    authenticatorProtocol: webAuthn.protocol,
    authenticatorTransport: webAuthn.transport,
    passkeyCredentials: String(credentials.length),
    residentCredentials: String(residentCredentials),
    relyingParties: rpIds.join(','),
  };
}

export async function verifyVaultAuthBoundary(page, config, check, deadline) {
  const browser = page.context().browser();
  if (!browser) {
    throw new Error('Vault auth-boundary proof requires a browser-backed Playwright context');
  }

  let context;
  try {
    context = await browser.newContext({
      ignoreHTTPSErrors: true,
      viewport: DEFAULT_VIEWPORT,
    });
    // The anonymous context needs the same local-port bridge as the Owner
    // context, otherwise Docker-allocated Fresh-VM ports make the canonical
    // vault URL unreachable instead of proving the auth boundary.
    await installLocalPortMappingRoutes(context, config);
    const anonymousPage = await context.newPage();
    const response = await anonymousPage.goto(check.url, {
      waitUntil: 'domcontentloaded',
      timeout: remaining(deadline),
    });
    await anonymousPage.waitForLoadState('networkidle', { timeout: Math.min(5000, remaining(deadline)) }).catch(() => {});
    const anonymousURL = anonymousPage.url() || check.url;
    const anonymousStatus = response?.status?.() || 0;
    const anonymousText = await pageText(anonymousPage).catch(() => '');
    const boundarySignal = vaultBoundarySignal(anonymousURL, anonymousText, anonymousStatus);
    if (!boundarySignal) {
      throw new Error('Vault anonymous route did not show TinyAuth/PocketID boundary or an HTTP 401/403 rejection');
    }
    return {
      verification: 'anonymous-vault-route-check',
      authBoundary: 'tinyauth-pocketid',
      anonymousAccess: 'rejected',
      anonymousStatus: String(anonymousStatus),
      anonymousUrl: anonymousURL,
      anonymousBoundarySignal: boundarySignal,
    };
  } finally {
    if (context) await context.close().catch(() => {});
  }
}

function vaultBoundarySignal(url, text, status) {
  const value = `${url || ''}\n${text || ''}`;
  if (Number(status) === 401) return 'http-401';
  if (Number(status) === 403) return 'http-403';
  if (/tinyauth/i.test(value)) return 'tinyauth';
  if (/pocket.?id/i.test(value)) return 'pocketid';
  try {
    const parsed = new URL(String(url || ''));
    const host = parsed.hostname.toLowerCase();
    if (host.startsWith('auth.') || host.startsWith('id.')) return 'auth-host';
  } catch {
    // Non-URL values cannot be host-boundary evidence.
  }
  return '';
}
