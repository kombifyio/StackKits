import {
  isLocalPortMappedOrigin,
  originOf,
  sameOrigin,
} from './local-urls.mjs';
import {
  pageText,
  ensureTimeRemaining,
  remaining,
} from './page-utils.mjs';

export async function driveFlow(page, config, check, deadline) {
  if (check.interaction === 'owner-passkey') {
    await fillOwnerFields(page, config);
    await clickThrough(page, [
      /set up/i,
      /setup/i,
      /create owner/i,
      /create account/i,
      /sign up/i,
      /register/i,
      /add passkey/i,
      /passkey/i,
      /continue/i,
      /next/i,
      /submit/i,
    ], deadline);
    return;
  }

  await fillOwnerFields(page, config);
  await dismissTinyAuthInvalidDomainWarning(page, config, deadline);
  await driveOwnerLoginFlow(page, config, deadline);
  await dismissTinyAuthInvalidDomainWarning(page, config, deadline);
}

export async function driveOwnerLoginFlow(page, config, deadline) {
  let idlePolls = 0;
  let providerClicked = false;
  for (let i = 0; i < 24; i += 1) {
    await ensureTimeRemaining(deadline, 'Owner login interaction');
    const currentURL = page.url?.() || '';
    if (isPocketIDAuthorizeURL(currentURL, config)) {
      const consentClicked = await clickPocketIDAuthorizeConsent(page);
      if (consentClicked) {
        idlePolls = 0;
        await waitForOAuthProviderTransition(page, config, currentURL, deadline);
        continue;
      }
    }
    const onTinyAuth = sameOrigin(currentURL, config.authUrl);
    const patterns = onTinyAuth && providerClicked
      ? [/continue/i, /authorize/i, /allow/i, /accept/i]
      : loginPatternsForURL(currentURL, config);
    const clicked = await clickFirst(page, patterns);
    if (!clicked) {
      idlePolls += 1;
      if (idlePolls >= 6) break;
      await page.waitForLoadState('domcontentloaded', { timeout: Math.min(3000, remaining(deadline)) }).catch(() => {});
      await page.waitForTimeout(500);
      continue;
    }

    idlePolls = 0;
    if (onTinyAuth && !providerClicked) {
      providerClicked = true;
      await waitForOAuthProviderTransition(page, config, currentURL, deadline);
      continue;
    }
    await page.waitForLoadState('domcontentloaded', { timeout: Math.min(3000, remaining(deadline)) }).catch(() => {});
    await page.waitForTimeout(500);
  }
}

function isPocketIDAuthorizeURL(currentURL, config) {
  try {
    const parsed = new URL(String(currentURL || ''));
    if (parsed.pathname !== '/authorize') return false;
    if (sameOrigin(currentURL, config.ownerSetupUrl)) return true;
    return parsed.hostname.toLowerCase().startsWith('id.');
  } catch {
    return false;
  }
}

async function clickPocketIDAuthorizeConsent(page) {
  const autofocus = page.locator?.('button[autofocus], button[type="submit"]').first?.();
  if (autofocus && (await autofocus.count?.().catch(() => 0)) > 0 && (await autofocus.isVisible?.({ timeout: 250 }).catch(() => false))) {
    try {
      await autofocus.click({ timeout: 1000 });
      return true;
    } catch {
      // Fall through to text-based consent controls.
    }
  }
  return clickFirst(page, [
    /continue/i,
    /authorize/i,
    /allow/i,
    /accept/i,
    /approve/i,
    /use.*account/i,
  ]);
}

function loginPatternsForURL(currentURL, config) {
  if (sameOrigin(currentURL, config.authUrl)) {
    return [/pocket.?id/i, /sign in/i, /log in/i];
  }
  return [
    /passkey/i,
    /security key/i,
    /sign in/i,
    /log in/i,
    /continue/i,
    /authorize/i,
    /allow/i,
    /accept/i,
  ];
}

async function waitForOAuthProviderTransition(page, config, startURL, deadline) {
  const timeoutAt = Date.now() + Math.min(10000, remaining(deadline));
  while (Date.now() < timeoutAt) {
    const currentURL = page.url?.() || '';
    if (oauthProviderTransitioned(currentURL, startURL, config)) return true;
    await page.waitForLoadState('domcontentloaded', { timeout: Math.min(3000, remaining(deadline)) }).catch(() => {});
    await page.waitForTimeout(500);
  }
  return false;
}

function oauthProviderTransitioned(currentURL, startURL, config) {
  if (!currentURL || currentURL === startURL) return false;
  if (!sameOrigin(currentURL, startURL)) return true;
  if (!sameOrigin(currentURL, config.authUrl)) return true;
  try {
    const current = new URL(currentURL);
    return /\/api\/oauth\/callback|\/authorize/i.test(current.pathname) || current.searchParams.has('state');
  } catch {
    return false;
  }
}

export async function dismissTinyAuthInvalidDomainWarning(page, config, deadline) {
  await ensureTimeRemaining(deadline, 'TinyAuth local domain warning');
  if (!isLocalPortMappedOrigin(page.url(), config.authUrl)) return false;

  const text = await pageText(page).catch(() => '');
  const currentOrigin = originOf(page.url());
  const expectedOrigin = originOf(config.authUrl);
  if (
    !/invalid\s+domain/i.test(text) ||
    !text.includes(expectedOrigin) ||
    !text.includes(currentOrigin)
  ) {
    return false;
  }

  const clicked = await clickFirst(page, [/^ignore$/i]);
  if (!clicked) return false;
  await page.waitForLoadState('domcontentloaded', { timeout: Math.min(3000, remaining(deadline)) }).catch(() => {});
  await page.waitForTimeout(500);
  return true;
}

async function fillOwnerFields(page, config) {
  await fillFirstVisible(page, [
    'input[type="email"]',
    'input[name="email"]',
    'input[id*="email" i]',
    'input[autocomplete="email"]',
  ], config.ownerEmail);
  await fillFirstVisible(page, [
    'input[name="username"]',
    'input[id*="username" i]',
    'input[autocomplete="username"]',
  ], config.ownerUsername);
  await fillFirstVisible(page, [
    'input[name="displayName"]',
    'input[name="display_name"]',
    'input[id*="display" i]',
    'input[name="name"]',
  ], config.ownerDisplayName);
  await fillFirstVisible(page, [
    'input[name="firstName"]',
    'input[name="first_name"]',
    'input[id*="first" i]',
  ], config.ownerDisplayName.split(/\s+/)[0] || config.ownerUsername);
  await fillFirstVisible(page, [
    'input[name="lastName"]',
    'input[name="last_name"]',
    'input[id*="last" i]',
  ], config.ownerDisplayName.split(/\s+/).slice(1).join(' ') || 'Owner');
}

async function fillFirstVisible(page, selectors, value) {
  const text = String(value || '').trim();
  if (!text) return false;
  for (const selector of selectors) {
    const locator = page.locator(selector).first();
    if ((await locator.count().catch(() => 0)) === 0) continue;
    if (!(await locator.isVisible({ timeout: 250 }).catch(() => false))) continue;
    try {
      await locator.fill(text, { timeout: 1000 });
      return true;
    } catch {
      // Try the next selector.
    }
  }
  return false;
}

export async function clickThrough(page, patterns, deadline) {
  let idlePolls = 0;
  for (let i = 0; i < 12; i += 1) {
    await ensureTimeRemaining(deadline, 'browser interaction');
    const clicked = await clickFirst(page, patterns);
    if (!clicked) {
      idlePolls += 1;
      if (idlePolls >= 6) break;
      await page.waitForLoadState('domcontentloaded', { timeout: Math.min(3000, remaining(deadline)) }).catch(() => {});
      await page.waitForTimeout(500);
      continue;
    }
    idlePolls = 0;
    await page.waitForLoadState('domcontentloaded', { timeout: Math.min(3000, remaining(deadline)) }).catch(() => {});
    await page.waitForTimeout(500);
  }
}

async function clickFirst(page, patterns) {
  for (const pattern of patterns) {
    for (const role of ['button', 'link']) {
      const locator = page.getByRole(role, { name: pattern }).first();
      if ((await locator.count().catch(() => 0)) > 0 && (await locator.isVisible({ timeout: 250 }).catch(() => false))) {
        try {
          await locator.click({ timeout: 1000 });
          return true;
        } catch {
          // Try the next matching control.
        }
      }
    }
    const textLocator = page.locator('button, a, input[type="submit"]').filter({ hasText: pattern }).first();
    if ((await textLocator.count().catch(() => 0)) > 0 && (await textLocator.isVisible({ timeout: 250 }).catch(() => false))) {
      try {
        await textLocator.click({ timeout: 1000 });
        return true;
      } catch {
        // Try the next pattern.
      }
    }
  }
  return false;
}
