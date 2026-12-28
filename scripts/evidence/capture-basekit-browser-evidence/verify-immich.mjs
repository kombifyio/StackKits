import {
  originOf,
  sameOrigin,
} from './local-urls.mjs';
import {
  isTransientNavigationError,
  remaining,
} from './page-utils.mjs';

export async function verifyImmichDemoAssets(page, deadline, ownerEmail = '', demoEnabled = true, expectedURL = '', ownerPassword = '') {
  let lastError = '';
  while (Date.now() < deadline) {
    if (expectedURL && !sameOrigin(page.url?.() || '', expectedURL)) {
      lastError = `Immich browser session is on ${page.url?.() || '<unknown>'}, want ${originOf(expectedURL)}`;
      await page.waitForLoadState('domcontentloaded', { timeout: Math.min(3000, remaining(deadline)) }).catch(() => {});
      await page.waitForTimeout(500);
      continue;
    }
    let result;
    try {
      result = await page.evaluate(async ({ expectedOwnerEmail, ownerPasswordValue, demoDeviceId, demoDeviceAssetId, demoFileName, requireDemoAsset }) => {
      const tokenCandidates = [];
      const seen = new Set();
      const addToken = (value) => {
        if (typeof value !== 'string' || !value.trim()) return;
        const matches = value.match(/eyJ[A-Za-z0-9_-]+?\.[A-Za-z0-9_-]+?\.[A-Za-z0-9_-]+/g) || [];
        for (const token of matches) {
          if (!seen.has(token)) {
            seen.add(token);
            tokenCandidates.push(token);
          }
        }
      };
      const visitValue = (value, depth = 0) => {
        if (depth > 3 || value == null) return;
        if (typeof value === 'string') {
          addToken(value);
          const trimmed = value.trim();
          if ((trimmed.startsWith('{') && trimmed.endsWith('}')) || (trimmed.startsWith('[') && trimmed.endsWith(']'))) {
            try {
              visitValue(JSON.parse(trimmed), depth + 1);
            } catch {
              // Plain strings are fine; only JSON-shaped values are decoded.
            }
          }
          return;
        }
        if (Array.isArray(value)) {
          for (const item of value) visitValue(item, depth + 1);
          return;
        }
        if (typeof value === 'object') {
          for (const item of Object.values(value)) visitValue(item, depth + 1);
        }
      };
      for (const storage of [window.localStorage, window.sessionStorage]) {
        for (let index = 0; index < storage.length; index += 1) {
          const key = storage.key(index);
          if (!key) continue;
          visitValue(key);
          visitValue(storage.getItem(key));
        }
      }
      async function fetchJSON(url, options) {
        const response = await fetch(url, options);
        if (!response.ok) {
          throw new Error(`${url} returned HTTP ${response.status}`);
        }
        return response.json();
      }
      function assetItems(body) {
        if (Array.isArray(body?.assets?.items)) return body.assets.items;
        if (Array.isArray(body?.assets)) return body.assets;
        if (Array.isArray(body?.items)) return body.items;
        if (Array.isArray(body?.data?.assets?.items)) return body.data.assets.items;
        return [];
      }
      function matchesDemoAsset(asset) {
        return String(asset?.deviceId || '') === demoDeviceId &&
          String(asset?.deviceAssetId || '') === demoDeviceAssetId &&
          String(asset?.originalFileName || asset?.fileName || '') === demoFileName;
      }
      const expectedEmail = String(expectedOwnerEmail || '').trim().toLowerCase();
      let lastFailure = '';
      // Current Immich web sessions are HttpOnly-cookie based, so the
      // same-origin cookie session is a first-class auth mode beside any
      // JWT-shaped tokens still found in web storage.
      const authModes = [{ label: 'cookie-session', headers: {} }];
      const credentialLoginPassword = String(ownerPasswordValue || '');
      if (expectedEmail && credentialLoginPassword) {
        try {
          const login = await fetchJSON('/api/auth/login', {
            method: 'POST',
            headers: { 'content-type': 'application/json' },
            body: JSON.stringify({
              email: expectedOwnerEmail,
              password: credentialLoginPassword,
            }),
          });
          const accessToken = String(login?.accessToken || '').trim();
          if (accessToken) {
            authModes.push({ label: 'browser-credential-login', headers: { authorization: `Bearer ${accessToken}` } });
          } else {
            lastFailure = 'Immich credential login did not return an access token';
          }
        } catch (error) {
          lastFailure = `Immich credential login failed: ${error.message || error}`;
        }
      }
      for (const token of tokenCandidates) {
        authModes.push({ label: 'bearer-token', headers: { authorization: `Bearer ${token}` } });
      }
      for (const mode of authModes) {
        try {
          const me = await fetchJSON('/api/users/me', {
            headers: { ...mode.headers },
          });
          const sessionEmail = String(me?.email || '').trim();
          if (expectedEmail && sessionEmail.toLowerCase() !== expectedEmail) {
            lastFailure = `Immich browser session email ${sessionEmail || '<missing>'} did not match Owner ${expectedOwnerEmail}`;
            continue;
          }
          if (!requireDemoAsset) {
            return {
              ok: true,
              method: 'immich-users-me',
              sessionAuth: mode.label,
              ownerEmail: sessionEmail,
              ownerId: String(me?.id || ''),
            };
          }
          const body = await fetchJSON('/api/search/metadata', {
            method: 'POST',
            headers: {
              ...mode.headers,
              'content-type': 'application/json',
            },
            body: JSON.stringify({
              deviceId: demoDeviceId,
              deviceAssetId: demoDeviceAssetId,
              originalFileName: demoFileName,
            }),
          });
          const assets = assetItems(body);
          const demoAsset = assets.find(matchesDemoAsset);
          if (demoAsset) {
            return {
              ok: true,
              total: assets.length,
              method: 'immich-search-metadata',
              sessionAuth: mode.label,
              ownerEmail: sessionEmail,
              ownerId: String(me?.id || ''),
              demoAssetDeviceId: String(demoAsset.deviceId || ''),
              demoAssetDeviceAssetId: String(demoAsset.deviceAssetId || ''),
              demoAssetFile: String(demoAsset.originalFileName || demoAsset.fileName || ''),
            };
          }
          lastFailure = `${demoFileName} was not returned by /api/search/metadata`;
        } catch (error) {
          // Try the next browser auth mode.
          lastFailure = error.message;
        }
      }
      return {
        ok: false,
        tokenCandidates: tokenCandidates.length,
        reason: lastFailure,
        text: typeof document === 'undefined' ? '' : document.body?.innerText || document.documentElement?.innerText || '',
      };
      }, {
        expectedOwnerEmail: ownerEmail,
        ownerPasswordValue: ownerPassword,
        demoDeviceId: 'stackkit-demo',
        demoDeviceAssetId: 'stackkit-demo-photo-1',
        demoFileName: 'stackkit-demo-photo.png',
        requireDemoAsset: demoEnabled,
      });
    } catch (error) {
      if (!isTransientNavigationError(error)) throw error;
      lastError = `Immich browser session was still navigating: ${error.message || error}`;
      await page.waitForLoadState('domcontentloaded', { timeout: Math.min(3000, remaining(deadline)) }).catch(() => {});
      await page.waitForTimeout(500);
      continue;
    }
    if (result.ok) {
      if (!demoEnabled) {
        return {
          demoData: 'disabled',
          demoContent: 'immich-owner-session',
          verification: result.method,
          ownerVerification: 'immich-users-me',
          immichSessionAuth: String(result.sessionAuth || ''),
          immichOwnerEmail: String(result.ownerEmail || ''),
          immichOwnerId: String(result.ownerId || ''),
        };
      }
      return {
        demoData: 'enabled',
        demoContent: 'immich-demo-assets',
        immichDemoAssets: String(result.total),
        verification: result.method,
        ownerVerification: 'immich-users-me',
        immichSessionAuth: String(result.sessionAuth || ''),
        immichOwnerEmail: String(result.ownerEmail || ''),
        immichOwnerId: String(result.ownerId || ''),
        demoAssetDeviceId: String(result.demoAssetDeviceId || ''),
        demoAssetDeviceAssetId: String(result.demoAssetDeviceAssetId || ''),
        demoAssetFile: String(result.demoAssetFile || ''),
      };
    }
    lastError = demoEnabled
      ? `Immich StackKit demo asset was not provable from the Owner browser session (tokenCandidates=${result.tokenCandidates || 0}${result.reason ? `, lastError=${result.reason}` : ''})`
      : `Immich Owner browser session was not provable through /api/users/me (tokenCandidates=${result.tokenCandidates || 0}${result.reason ? `, lastError=${result.reason}` : ''})`;
    await page.waitForTimeout(500);
  }
  throw new Error(lastError || 'Immich Owner browser session evidence was not provable');
}
