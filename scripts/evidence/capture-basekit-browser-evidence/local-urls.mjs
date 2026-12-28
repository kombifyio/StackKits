import {
  LOCAL_PORT_MAPPED_URL_FIELDS,
} from './constants.mjs';

export function withLocalPortMappedBrowserOrigins(config) {
  const next = { ...config, localPortMappings: {} };
  for (const field of LOCAL_PORT_MAPPED_URL_FIELDS) {
    const normalized = normalizeLocalPortMappedURL(next[field]);
    next[field] = normalized.url;
    if (normalized.browserOrigin && normalized.networkOrigin) {
      next.localPortMappings[normalized.browserOrigin] = normalized.networkOrigin;
    }
  }
  return next;
}

function normalizeLocalPortMappedURL(raw) {
  const parsed = new URL(String(raw || ''));
  if (!isLocalEvidenceHostname(parsed.hostname) || effectivePort(parsed) === defaultPort(parsed.protocol)) {
    return { url: raw };
  }
  const canonical = new URL(parsed.toString());
  const networkOrigin = localLoopbackOrigin(parsed);
  canonical.port = '';
  return {
    url: canonical.toString(),
    browserOrigin: canonical.origin,
    networkOrigin,
  };
}

function localLoopbackOrigin(parsed) {
  const target = new URL(parsed.toString());
  target.hostname = '127.0.0.1';
  return target.origin;
}

function defaultPort(protocol) {
  if (protocol === 'https:') return '443';
  if (protocol === 'http:') return '80';
  return '';
}

export function mapLocalPortURL(config, rawURL) {
  const parsed = new URL(String(rawURL || ''));
  const networkOrigin = config.localPortMappings?.[parsed.origin];
  if (!networkOrigin) return parsed.toString();
  const target = new URL(parsed.toString());
  const mapped = new URL(networkOrigin);
  target.protocol = mapped.protocol;
  target.hostname = mapped.hostname;
  target.port = mapped.port;
  return target.toString();
}

export function unmapLocalPortURL(config, rawURL, preferredBrowserOrigin = '') {
  const parsed = new URL(String(rawURL || ''));
  if (preferredBrowserOrigin && config.localPortMappings?.[preferredBrowserOrigin] === parsed.origin) {
    return replaceURLOrigin(parsed, preferredBrowserOrigin);
  }
  const directBrowserOrigin = directBrowserOriginForMappedLocalURL(config, parsed);
  if (directBrowserOrigin) {
    return replaceURLOrigin(parsed, directBrowserOrigin);
  }
  const mappings = Object.entries(config.localPortMappings || {});
  const match = mappings.find(([, networkOrigin]) => networkOrigin === parsed.origin);
  if (!match) return parsed.toString();
  const [browserOrigin] = match;
  return replaceURLOrigin(parsed, browserOrigin);
}

function directBrowserOriginForMappedLocalURL(config, parsed) {
  if (!isLocalEvidenceHostname(parsed.hostname) || effectivePort(parsed) === defaultPort(parsed.protocol)) {
    return '';
  }
  const canonical = new URL(parsed.toString());
  canonical.port = '';
  const mappedOrigin = config.localPortMappings?.[canonical.origin];
  if (!mappedOrigin) return '';
  const mapped = new URL(mappedOrigin);
  if (mapped.protocol !== parsed.protocol || effectivePort(mapped) !== effectivePort(parsed)) {
    return '';
  }
  return canonical.origin;
}

function replaceURLOrigin(parsed, origin) {
  const target = new URL(parsed.toString());
  const mapped = new URL(origin);
  target.protocol = mapped.protocol;
  target.hostname = mapped.hostname;
  target.port = mapped.port;
  return target.toString();
}

export function browserRedirectLocationForRoute(config, requestURL, location, browserOrigin) {
  const resolved = new URL(String(location || ''), requestURL).toString();
  return unmapLocalPortURL(config, resolved, browserOrigin);
}

export function browserRedirectBridgeHTML(location) {
  const target = String(location || '');
  const scriptTarget = JSON.stringify(target);
  const escapedTarget = escapeHTMLAttribute(target);
  return `<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="refresh" content="0;url=${escapedTarget}"></head><body><a href="${escapedTarget}">Continue</a><script>window.location.replace(${scriptTarget});</script></body></html>`;
}

function escapeHTMLAttribute(value) {
  return String(value || '')
    .replaceAll('&', '&amp;')
    .replaceAll('"', '&quot;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;');
}

export function browserScreenshotURL(currentURL, fallbackURL) {
  return isHTTPURL(currentURL) ? currentURL : fallbackURL;
}

function isHTTPURL(value) {
  try {
    const parsed = new URL(String(value || ''));
    return parsed.protocol === 'http:' || parsed.protocol === 'https:';
  } catch {
    return false;
  }
}

export function localPortMappedRequestHeaders(config, rawURL, headers = {}) {
  const parsed = new URL(String(rawURL || ''));
  if (!config.localPortMappings?.[parsed.origin]) return headers;
  return {
    ...headers,
    host: parsed.host,
  };
}

export function isLocalPortMappedOrigin(currentURL, expectedURL) {
  try {
    const current = new URL(String(currentURL || ''));
    const expected = new URL(String(expectedURL || ''));
    if (!isLocalEvidenceHostname(expected.hostname)) return false;
    if (current.protocol !== expected.protocol || current.hostname !== expected.hostname) return false;
    return effectivePort(current) !== effectivePort(expected);
  } catch {
    return false;
  }
}

export function originOf(value) {
  try {
    return new URL(String(value || '')).origin;
  } catch {
    return '';
  }
}

export function sameOrigin(a, b) {
  const left = originOf(a);
  const right = originOf(b);
  return left && right && left === right;
}

export function sameEvidenceRoute(a, b) {
  if (!sameOrigin(a, b)) return false;
  try {
    const current = new URL(String(a || ''));
    const expected = new URL(String(b || ''));
    const currentPath = normalizeRoutePath(current.pathname);
    const expectedPath = normalizeRoutePath(expected.pathname);
    return currentPath === expectedPath || currentPath.startsWith(`${expectedPath}/`);
  } catch {
    return false;
  }
}

function normalizeRoutePath(value) {
  const pathValue = String(value || '/').replace(/\/+$/, '');
  return pathValue || '/';
}

function isLocalEvidenceHostname(hostname) {
  const host = String(hostname || '').toLowerCase();
  return host === 'localhost' || host.endsWith('.localhost') || host === '127.0.0.1' || host === '::1';
}

function effectivePort(url) {
  if (url.port) return url.port;
  if (url.protocol === 'https:') return '443';
  if (url.protocol === 'http:') return '80';
  return '';
}
