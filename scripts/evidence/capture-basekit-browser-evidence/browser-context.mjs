import {
  DEFAULT_VIEWPORT,
} from './constants.mjs';
import {
  browserChannelLabel,
} from './config.mjs';
import {
  mapLocalPortURL,
  browserRedirectLocationForRoute,
  browserRedirectBridgeHTML,
  localPortMappedRequestHeaders,
} from './local-urls.mjs';

export async function installLocalPortMappingRoutes(context, config) {
  for (const [browserOrigin] of Object.entries(config.localPortMappings || {})) {
    await context.route(`${browserOrigin}/**`, async (route, request) => {
      try {
        const requestURL = request.url();
        const networkURL = mapLocalPortURL(config, requestURL);
        const headers = localPortMappedRequestHeaders(config, requestURL, request.headers());
        const response = await route.fetch({
          url: networkURL,
          headers,
          maxRedirects: 0,
        });
        const responseHeaders = { ...response.headers() };
        await applySetCookieHeaders(context, response, browserOrigin);
        delete responseHeaders['set-cookie'];
        delete responseHeaders['set-cookie2'];
        if (responseHeaders.location) {
          try {
            responseHeaders.location = browserRedirectLocationForRoute(config, requestURL, responseHeaders.location, browserOrigin);
          } catch {
            // Relative redirects and non-URL locations can pass through unchanged.
          }
        }
        if (response.status() >= 300 && response.status() < 400 && responseHeaders.location) {
          await route.fulfill({
            status: 200,
            contentType: 'text/html; charset=utf-8',
            headers: {
              'cache-control': 'no-store',
              'x-stackkit-browser-evidence-redirect-status': String(response.status()),
            },
            body: browserRedirectBridgeHTML(responseHeaders.location),
          });
          return;
        }
        await route.fulfill({
          response,
          headers: responseHeaders,
        });
      } catch {
        await route.abort('failed').catch(() => {});
        return;
      }
    });
  }
}

async function applySetCookieHeaders(context, response, browserOrigin) {
  const headers = typeof response.headersArray === 'function'
    ? await response.headersArray()
    : Object.entries(response.headers() || {}).map(([name, value]) => ({ name, value }));
  const cookies = headers
    .filter((header) => String(header.name || '').toLowerCase() === 'set-cookie')
    .map((header) => cookieFromSetCookieHeader(header.value, browserOrigin))
    .filter(Boolean);
  if (cookies.length > 0) {
    await context.addCookies(cookies);
  }
  return cookies.length;
}

export function cookieFromSetCookieHeader(headerValue, browserOrigin) {
  const segments = String(headerValue || '').split(';').map((segment) => segment.trim()).filter(Boolean);
  if (segments.length === 0) return null;
  const firstEquals = segments[0].indexOf('=');
  if (firstEquals <= 0) return null;
  const cookie = {
    name: segments[0].slice(0, firstEquals),
    value: segments[0].slice(firstEquals + 1),
  };
  let domain = '';
  let cookiePath = '/';
  for (const segment of segments.slice(1)) {
    const equals = segment.indexOf('=');
    const rawName = equals >= 0 ? segment.slice(0, equals) : segment;
    const rawValue = equals >= 0 ? segment.slice(equals + 1) : '';
    const name = rawName.trim().toLowerCase();
    const value = rawValue.trim();
    if (name === 'domain') {
      domain = value.replace(/^\./, '');
    } else if (name === 'path') {
      cookiePath = value || '/';
    } else if (name === 'max-age') {
      const seconds = Number(value);
      if (Number.isFinite(seconds)) cookie.expires = Math.floor(Date.now() / 1000) + seconds;
    } else if (name === 'expires' && !Object.hasOwn(cookie, 'expires')) {
      const millis = Date.parse(value);
      if (!Number.isNaN(millis)) cookie.expires = Math.floor(millis / 1000);
    } else if (name === 'secure') {
      cookie.secure = true;
    } else if (name === 'httponly') {
      cookie.httpOnly = true;
    } else if (name === 'samesite') {
      const normalized = value.toLowerCase();
      if (normalized === 'strict') cookie.sameSite = 'Strict';
      else if (normalized === 'lax') cookie.sameSite = 'Lax';
      else if (normalized === 'none') cookie.sameSite = 'None';
    }
  }
  if (domain) {
    // RFC 6265 treats a Set-Cookie Domain attribute as subdomain-inclusive, but
    // Playwright addCookies only matches subdomains when the domain is
    // dot-prefixed; without it Chromium stores a host-only cookie and never
    // sends it to app subdomains (e.g. the TinyAuth OAuth state cookie with
    // Domain=lab.home must reach auth.lab.home through the enrolled client profile).
    cookie.domain = `.${domain}`;
    cookie.path = cookiePath;
  } else {
    cookie.url = browserOrigin;
  }
  return cookie;
}

export async function collectBrowserRuntimeDiagnostics(page, config, webAuthn) {
  const browser = page.context().browser();
  const viewport = page.viewportSize() || DEFAULT_VIEWPORT;
  const userAgent = await page.evaluate(() => navigator.userAgent).catch(() => '');
  return {
    channel: browserChannelLabel(config.browserChannel),
    requestedChannel: config.browserChannel || 'playwright-chromium',
    headless: String(Boolean(config.headless)),
    viewport: `${viewport.width}x${viewport.height}`,
    userAgent: String(userAgent || ''),
    browserVersion: browser?.version ? String(browser.version() || '') : '',
    webAuthnVirtualAuthenticator: webAuthn?.enabled ? 'enabled' : 'unavailable',
  };
}

export async function installVirtualAuthenticator(page) {
  try {
    const session = await page.context().newCDPSession(page);
    await session.send('WebAuthn.enable');
    const result = await session.send('WebAuthn.addVirtualAuthenticator', {
      options: {
        protocol: 'ctap2',
        transport: 'usb',
        hasResidentKey: true,
        hasUserVerification: true,
        isUserVerified: true,
        automaticPresenceSimulation: true,
      },
    });
    return {
      enabled: true,
      session,
      authenticatorId: String(result?.authenticatorId || ''),
      protocol: 'ctap2',
      transport: 'usb',
    };
  } catch (error) {
    // Non-Chromium browser engines or older Playwright builds can still capture
    // diagnostic screenshots; the passkey check will fail if WebAuthn is needed.
    return {
      enabled: false,
      error: String(error?.message || error),
    };
  }
}
