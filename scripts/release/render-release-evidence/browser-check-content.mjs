import { validateBrowserURL } from './browser-common.mjs';

export function validateBrowserEvidenceCheckContent(check, ownerEmail = '') {
  const evidence = check && typeof check.evidence === 'object' && check.evidence ? check.evidence : {};
  if (check.name === 'pocketid-owner-passkey') {
    const count = Number(evidence.passkeyCredentials || 0);
    if (evidence.verification !== 'webauthn-virtual-authenticator' || !Number.isInteger(count) || count < 1) {
      return 'missing PocketID WebAuthn passkey credential evidence';
    }
    if (evidence.authenticatorProtocol !== 'ctap2') {
      return `PocketID authenticatorProtocol ${evidence.authenticatorProtocol || 'missing'} must be ctap2`;
    }
    if (!String(evidence.authenticatorTransport || '').trim()) {
      return 'missing PocketID authenticator transport evidence';
    }
  }
  if (check.name === 'tinyauth-owner-session') {
    const cookieCount = Number(evidence.sessionCookieCount || 0);
    const forwardAuthStatus = Number(evidence.forwardAuthStatus || 0);
    if (
      evidence.verification !== 'tinyauth-forwardauth-session' ||
      evidence.authBoundary !== 'tinyauth-pocketid'
    ) {
      return 'missing TinyAuth/PocketID ForwardAuth Owner-session evidence';
    }
    if (!Number.isInteger(cookieCount) || cookieCount < 1) {
      return `TinyAuth sessionCookieCount ${evidence.sessionCookieCount || 'missing'} must be >= 1`;
    }
    if (!Number.isInteger(forwardAuthStatus) || forwardAuthStatus < 200 || forwardAuthStatus > 299) {
      return `TinyAuth forwardAuthStatus ${evidence.forwardAuthStatus || 'missing'} must be 2xx`;
    }
    if (!String(evidence.sessionCookieNames || '').trim()) {
      return 'missing TinyAuth session cookie names';
    }
    if (!String(evidence.sessionCookieDomains || '').trim()) {
      return 'missing TinyAuth session cookie domains';
    }
    if (!['forwardauth-2xx', 'logout', 'signed-in', 'owner'].includes(String(evidence.ownerSessionSignal || '').trim())) {
      return `TinyAuth ownerSessionSignal ${evidence.ownerSessionSignal || 'missing'} is not an authenticated Owner-session signal`;
    }
    for (const [label, value] of [
      ['authUrl', evidence.authUrl],
      ['sessionUrl', evidence.sessionUrl],
      ['forwardAuthEndpoint', evidence.forwardAuthEndpoint],
    ]) {
      const issue = validateBrowserURL(value);
      if (issue) return `TinyAuth ${label} ${issue}`;
    }
  }
  if (check.name === 'photos-demo-content') {
    const demoModeIssue = browserDemoDataModeIssue(evidence);
    if (demoModeIssue) return demoModeIssue;
    if (String(evidence.demoData || '').trim() === 'disabled') {
      if (evidence.demoContent !== 'immich-owner-session' || evidence.verification !== 'immich-users-me') {
        return 'missing Immich Owner-session evidence for the demoData=disabled rollout';
      }
      if (evidence.ownerVerification !== 'immich-users-me') {
        return 'missing Immich Owner browser-session evidence from /api/users/me';
      }
      const sessionOwnerEmail = String(evidence.immichOwnerEmail || '').trim();
      if (!sessionOwnerEmail || sessionOwnerEmail.toLowerCase() !== String(ownerEmail || '').trim().toLowerCase()) {
        return `Immich immichOwnerEmail ${sessionOwnerEmail || 'missing'} must match Owner ${ownerEmail || 'missing'}`;
      }
      for (const field of ['immichDemoAssets', 'demoAssetDeviceId', 'demoAssetDeviceAssetId', 'demoAssetFile']) {
        if (String(evidence[field] || '').trim()) {
          return `demoData=disabled Photos evidence must not carry demo-asset field ${field}`;
        }
      }
    } else {
      const count = Number(evidence.immichDemoAssets || 0);
      if (evidence.demoContent !== 'immich-demo-assets' || !Number.isInteger(count) || count < 1) {
        return 'missing Immich seeded demo asset evidence';
      }
      if (evidence.verification !== 'immich-search-metadata') {
        return 'missing Immich StackKit demo asset metadata-search evidence';
      }
      if (evidence.ownerVerification !== 'immich-users-me') {
        return 'missing Immich Owner browser-session evidence from /api/users/me';
      }
      const sessionOwnerEmail = String(evidence.immichOwnerEmail || '').trim();
      if (!sessionOwnerEmail || sessionOwnerEmail.toLowerCase() !== String(ownerEmail || '').trim().toLowerCase()) {
        return `Immich immichOwnerEmail ${sessionOwnerEmail || 'missing'} must match Owner ${ownerEmail || 'missing'}`;
      }
      if (
        evidence.demoAssetDeviceId !== 'stackkit-demo' ||
        evidence.demoAssetDeviceAssetId !== 'stackkit-demo-photo-1' ||
        evidence.demoAssetFile !== 'stackkit-demo-photo.png'
      ) {
        return 'missing StackKit Immich demo photo identity evidence';
      }
    }
  }
  if (check.name === 'files-demo-content') {
    const demoModeIssue = browserDemoDataModeIssue(evidence);
    if (demoModeIssue) return demoModeIssue;
    if (String(evidence.demoData || '').trim() === 'disabled') {
      if (
        evidence.demoContent !== 'cloudreve-owner-session' ||
        evidence.verification !== 'cloudreve-browser-session-api' ||
        evidence.identityBridge !== 'stackkit-cloudreve-local-session' ||
        evidence.bridgeVerification !== 'stackkit-cloudreve-session-bridge'
      ) {
        return 'missing Cloudreve Owner-session StackKit session-bridge evidence for the demoData=disabled rollout';
      }
      const bridgeUser = String(evidence.bridgeCurrentUser || '').trim();
      const sessionUser = String(evidence.cloudreveSessionUser || '').trim();
      if (!bridgeUser || !sessionUser || bridgeUser !== sessionUser) {
        return `Cloudreve StackKit bridgeCurrentUser ${bridgeUser || 'missing'} and cloudreveSessionUser ${sessionUser || 'missing'} must match`;
      }
      for (const field of ['seededFolder', 'seededFile']) {
        if (String(evidence[field] || '').trim()) {
          return `demoData=disabled Files evidence must not carry seeded-content field ${field}`;
        }
      }
    } else {
      if (
        evidence.demoContent !== 'cloudreve-demo-file' ||
        evidence.seededFolder !== 'StackKit Demo' ||
        evidence.seededFile !== 'README.txt' ||
        evidence.verification !== 'cloudreve-browser-session-api' ||
        evidence.identityBridge !== 'stackkit-cloudreve-local-session' ||
        evidence.bridgeVerification !== 'stackkit-cloudreve-session-bridge'
      ) {
        return 'missing Cloudreve StackKit Demo/README.txt StackKit session-bridge evidence';
      }
      const bridgeUser = String(evidence.bridgeCurrentUser || '').trim();
      const sessionUser = String(evidence.cloudreveSessionUser || '').trim();
      if (!bridgeUser || !sessionUser || bridgeUser !== sessionUser) {
        return `Cloudreve StackKit bridgeCurrentUser ${bridgeUser || 'missing'} and cloudreveSessionUser ${sessionUser || 'missing'} must match`;
      }
    }
  }
  if (check.name === 'vault-auth-boundary') {
    if (
      evidence.verification !== 'anonymous-vault-route-check' ||
      evidence.authBoundary !== 'tinyauth-pocketid' ||
      evidence.anonymousAccess !== 'rejected'
    ) {
      return 'missing anonymous Vault TinyAuth/PocketID boundary evidence';
    }
    const signal = String(evidence.anonymousBoundarySignal || '').trim();
    if (!['http-401', 'http-403', 'tinyauth', 'pocketid', 'auth-host'].includes(signal)) {
      return `anonymous Vault boundary signal ${signal || 'missing'} is not a TinyAuth/PocketID or HTTP rejection signal`;
    }
    if (!String(evidence.anonymousStatus || '').trim()) {
      return 'missing anonymous Vault status evidence';
    }
    const anonymousURLIssue = validateBrowserURL(evidence.anonymousUrl);
    if (anonymousURLIssue) {
      return `anonymous Vault url ${anonymousURLIssue}`;
    }
  }
  return '';
}

// A missing demoData value keeps the original strict seeded-content contract
// so older manifests cannot silently downgrade to owner-session-only proof.
function browserDemoDataModeIssue(evidence) {
  const mode = String(evidence.demoData || '').trim();
  if (mode === '' || mode === 'enabled' || mode === 'disabled') return '';
  return `browser evidence demoData ${mode} must be enabled or disabled`;
}
