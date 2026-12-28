import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import {
  mapLocalPortURL,
  localPortMappedRequestHeaders,
} from './local-urls.mjs';
import {
  ensureTimeRemaining,
  remaining,
} from './page-utils.mjs';

const execFileAsync = promisify(execFile);

export async function verifyTinyAuthOwnerSession(page, config, observedText, deadline) {
  let lastError = '';
  while (Date.now() < deadline) {
    const sessionURL = page.url() || config.authUrl;
    const cookieURLs = uniqueHTTPURLs([config.authUrl, config.browserUrl, sessionURL]);
    const cookies = await page.context().cookies(cookieURLs);
    const sessionCookies = cookies.filter((cookie) => isTinyAuthSessionCookie(cookie, config.authUrl));
    const forwardAuth = await probeTinyAuthForwardAuth(page, config, deadline);
    const signal = tinyAuthOwnerSessionSignal(sessionURL, observedText, forwardAuth);

    if (sessionCookies.length > 0 && forwardAuth.ok && signal) {
      return {
        verification: 'tinyauth-forwardauth-session',
        authBoundary: 'tinyauth-pocketid',
        ownerSessionSignal: signal,
        sessionUrl: sessionURL,
        authUrl: config.authUrl,
        forwardAuthEndpoint: forwardAuth.url,
        forwardAuthProbe: forwardAuth.probe || 'browser-context-request',
        forwardAuthStatus: String(forwardAuth.status),
        sessionCookieCount: String(sessionCookies.length),
        sessionCookieNames: uniqueSorted(sessionCookies.map((cookie) => cookie.name)).join(','),
        sessionCookieDomains: uniqueSorted(sessionCookies.map((cookie) => cookie.domain)).join(','),
      };
    }

    lastError = [
      sessionCookies.length > 0 ? '' : 'no TinyAuth-like session cookie was present',
      forwardAuth.ok ? '' : `forwardauth probe failed${forwardAuth.status ? ` with HTTP ${forwardAuth.status}` : ''}${forwardAuth.error ? `: ${forwardAuth.error}` : ''}`,
      signal ? '' : 'no authenticated TinyAuth Owner-session signal was present',
    ].filter(Boolean).join('; ');
    await page.waitForTimeout(500);
  }
  throw new Error(lastError || 'TinyAuth Owner session was not provable from the browser context');
}

async function probeTinyAuthForwardAuth(page, config, deadline) {
  const endpoints = ['/api/auth/traefik', '/api/auth'];
  let last = { ok: false, status: 0, url: '', error: '' };
  for (const endpoint of endpoints) {
    await ensureTimeRemaining(deadline, `TinyAuth ${endpoint}`);
    const url = new URL(endpoint, config.authUrl).toString();
    const requestURL = mapLocalPortURL(config, url);
    try {
      const browserURL = new URL(config.browserUrl);
      const cookieHeader = await browserContextCookieHeader(page.context(), [config.authUrl, url]);
      if (config.freshVMContainerName) {
        const direct = await probeTinyAuthForwardAuthViaFreshVM(config, endpoint, cookieHeader, deadline);
        last = direct;
        if (direct.ok) return direct;
      }
      const response = await page.context().request.get(requestURL, {
        timeout: Math.min(30000, remaining(deadline)),
        maxRedirects: 0,
        headers: localPortMappedRequestHeaders(config, url, {
          'X-Forwarded-Host': browserURL.host,
          'X-Forwarded-Proto': browserURL.protocol.replace(':', ''),
          'X-Forwarded-Uri': '/',
          ...(cookieHeader ? { Cookie: cookieHeader } : {}),
        }),
      });
      last = { ok: response.ok(), status: response.status(), url, error: '', probe: 'browser-context-request' };
      if (response.ok()) return last;
    } catch (error) {
      last = { ok: false, status: 0, url, error: String(error?.message || error).slice(0, 300), probe: 'browser-context-request' };
    }
  }
  return last;
}

export async function probeTinyAuthForwardAuthViaFreshVM(
  config,
  endpoint,
  cookieHeader,
  deadline,
  execFileImpl = execFileAsync,
) {
  const url = new URL(endpoint, config.authUrl).toString();
  if (!String(cookieHeader || '').trim()) {
    return {
      ok: false,
      status: 0,
      url,
      error: 'missing browser Cookie header for direct TinyAuth ForwardAuth probe',
      probe: 'fresh-vm-container',
    };
  }
  await ensureTimeRemaining(deadline, `TinyAuth ${endpoint} direct fresh VM probe`);
  const authURL = new URL(config.authUrl);
  const browserURL = new URL(config.browserUrl);
  const timeout = Math.min(30000, remaining(deadline));
  const args = [
    'exec',
    config.freshVMContainerName,
    'docker',
    'exec',
    'tinyauth',
    'wget',
    '-S',
    '-O',
    '-',
    `--header=Host: ${authURL.host}`,
    `--header=X-Forwarded-Host: ${browserURL.host}`,
    `--header=X-Forwarded-Proto: ${browserURL.protocol.replace(':', '')}`,
    '--header=X-Forwarded-Uri: /',
    `--header=Cookie: ${cookieHeader}`,
    `http://127.0.0.1:3000${endpoint}`,
  ];
  try {
    const result = await execFileImpl('docker', args, {
      timeout,
      maxBuffer: 1024 * 1024,
      windowsHide: true,
    });
    const status = parseHTTPStatus(`${result?.stderr || ''}\n${result?.stdout || ''}`) || 200;
    return {
      ok: status >= 200 && status < 300,
      status,
      url,
      error: '',
      probe: 'fresh-vm-container',
    };
  } catch (error) {
    const output = `${error?.stderr || ''}\n${error?.stdout || ''}`;
    const status = parseHTTPStatus(output);
    return {
      ok: false,
      status,
      url,
      error: String(error?.message || error).slice(0, 300),
      probe: 'fresh-vm-container',
    };
  }
}

export function parseHTTPStatus(output) {
  const matches = [...String(output || '').matchAll(/HTTP\/\S+\s+(\d{3})/g)];
  if (matches.length === 0) return 0;
  return Number(matches[matches.length - 1][1]) || 0;
}

async function browserContextCookieHeader(context, urls) {
  const cookies = await context.cookies(uniqueHTTPURLs(urls));
  return cookies
    .filter((cookie) => cookie?.name)
    .map((cookie) => `${cookie.name}=${cookie.value || ''}`)
    .join('; ');
}

function uniqueHTTPURLs(values) {
  const urls = [];
  const seen = new Set();
  for (const value of values) {
    try {
      const parsed = new URL(String(value || ''));
      if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') continue;
      const normalized = parsed.toString();
      if (!seen.has(normalized)) {
        seen.add(normalized);
        urls.push(normalized);
      }
    } catch {
      // Ignore non-URL values.
    }
  }
  return urls;
}

function isTinyAuthSessionCookie(cookie, authURL) {
  if (!cookie || typeof cookie !== 'object') return false;
  const name = String(cookie.name || '').toLowerCase();
  const domain = String(cookie.domain || '').toLowerCase().replace(/^\./, '');
  let authHost = '';
  try {
    authHost = new URL(authURL).hostname.toLowerCase();
  } catch {
    authHost = '';
  }
  const nameLooksTinyAuth = /tinyauth/.test(name);
  const nameLooksAuthSession = /auth|session/.test(name);
  const domainIsAuthHost = domain === authHost;
  const scopedToAuth = authHost && (domain === authHost || authHost.endsWith(`.${domain}`) || domain.endsWith(`.${rootDomain(authHost)}`));
  return scopedToAuth && (nameLooksTinyAuth || (domainIsAuthHost && nameLooksAuthSession));
}

function rootDomain(hostname) {
  const parts = String(hostname || '').split('.').filter(Boolean);
  if (parts.length <= 2) return parts.join('.');
  return parts.slice(-2).join('.');
}

function tinyAuthOwnerSessionSignal(url, text, forwardAuth) {
  if (forwardAuth?.ok) return 'forwardauth-2xx';
  const value = `${url || ''}\n${text || ''}`;
  if (/log\s*out|logout/i.test(value)) return 'logout';
  if (/signed\s*in|authenticated/i.test(value)) return 'signed-in';
  if (/\bowner\b/i.test(value)) return 'owner';
  return '';
}

function uniqueSorted(values) {
  return [...new Set(values.map((value) => String(value || '').trim()).filter(Boolean))].sort();
}
