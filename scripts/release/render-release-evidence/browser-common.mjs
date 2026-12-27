import path from 'node:path';
import { REQUIRED_BROWSER_CHECK_ROUTES } from './constants.mjs';

export function validateBrowserEvidenceRootMatch(browserEvidenceRoot, preflightEvidenceRoot) {
  const left = evidenceRootKey(browserEvidenceRoot);
  const right = evidenceRootKey(preflightEvidenceRoot);
  if (left === '.') return '';
  if (!left || !right || left === right) return '';
  return `browser evidence root ${browserEvidenceRoot || 'missing'} does not match preflight evidenceRoot ${preflightEvidenceRoot || 'missing'}`;
}

function evidenceRootKey(raw) {
  const value = String(raw || '').trim();
  if (!value) return '';
  return value.replace(/\\/g, '/').replace(/\/+$/g, '').toLowerCase();
}

export function browserChannelLabel(raw) {
  const value = String(raw || '').trim();
  if (!value) return '';
  const normalized = value.toLowerCase();
  if (normalized === 'default' || normalized === 'chromium' || normalized === 'playwright-chromium') {
    return 'playwright-chromium';
  }
  return normalized;
}

export function sameStringList(left, right) {
  if (left.length !== right.length) return false;
  return left.every((value, index) => value === right[index]);
}

export function validateBrowserSetupRunReference(label, item) {
  if (!String(item?.runId || '').trim()) {
    return `${label} must include runId`;
  }
  const attempts = Number(item?.attempts || 0);
  if (!Number.isInteger(attempts) || attempts < 1) {
    return `${label} attempts is ${item?.attempts || 'missing'}, want >= 1`;
  }
  for (const field of ['lastRequested', 'lastStarted', 'lastFinished']) {
    if (Number.isNaN(Date.parse(String(item?.[field] || '')))) {
      return `${label} must include RFC3339 ${field}`;
    }
  }
  return '';
}

export function validateBrowserSetupRunAuditTrail(label, item) {
  const logCount = Number(item?.logCount || 0);
  if (!Number.isInteger(logCount) || logCount < 1) {
    return `${label} logCount is ${item?.logCount || 'missing'}, want >= 1`;
  }
  const rollbackNoteCount = Number(item?.rollbackNoteCount || 0);
  if (!Number.isInteger(rollbackNoteCount) || rollbackNoteCount < 1) {
    return `${label} rollbackNoteCount is ${item?.rollbackNoteCount || 'missing'}, want >= 1`;
  }
  return '';
}

export function validateBrowserURL(raw) {
  let parsed;
  try {
    parsed = new URL(String(raw || '').trim());
  } catch {
    return 'must be an absolute URL';
  }
  if (!['http:', 'https:'].includes(parsed.protocol)) {
    return `scheme is ${parsed.protocol.replace(/:$/, '') || 'missing'}, want http or https`;
  }
  if (!parsed.host) {
    return 'must include a host';
  }
  return '';
}

export function validateBaseKitBrowserURL(raw) {
  const urlIssue = validateBrowserURL(raw);
  if (urlIssue) return urlIssue;
  const parsed = new URL(String(raw || '').trim());
  if (parsed.protocol !== 'http:') {
    return `scheme is ${parsed.protocol.replace(/:$/, '') || 'missing'}, want http for SK-S1 local Base Hub`;
  }
  if (parsed.hostname !== 'base.lab.home') {
    return `host is ${parsed.hostname || 'missing'}, want base.lab.home`;
  }
  if (parsed.pathname && parsed.pathname !== '/') {
    return `path is ${parsed.pathname}, want /`;
  }
  return '';
}

export function validateBaseKitBrowserCheckURL(checkName, raw) {
  const route = REQUIRED_BROWSER_CHECK_ROUTES[String(checkName || '').trim()];
  if (!route) return '';
  const parsed = new URL(String(raw || '').trim());
  if (parsed.protocol !== 'http:') {
    return `scheme is ${parsed.protocol.replace(/:$/, '') || 'missing'}, want http`;
  }
  if (parsed.hostname !== route.host) {
    return `host is ${parsed.hostname || 'missing'}, want ${route.host}`;
  }
  const expectedPaths = Array.isArray(route.paths) && route.paths.length > 0 ? route.paths : ['/'];
  const gotPath = parsed.pathname || '/';
  if (!expectedPaths.includes(gotPath)) {
    return `path is ${gotPath}, want ${expectedPaths.join(' or ')}`;
  }
  return '';
}

export function resolveEvidenceRelativePath(root, rawPath) {
  const raw = String(rawPath || '').trim();
  if (!raw) return { issue: 'empty path' };
  if (path.isAbsolute(raw) || raw.startsWith('/') || raw.startsWith('\\') || /^[A-Za-z]:[\\/]/.test(raw)) {
    return { issue: 'path must be relative' };
  }
  const clean = path.normalize(raw);
  if (clean === '..' || clean.startsWith(`..${path.sep}`)) {
    return { issue: 'path escapes evidence root' };
  }
  const rootDir = path.resolve(root || process.cwd());
  const full = path.resolve(rootDir, clean);
  const rel = path.relative(rootDir, full);
  if (rel === '..' || rel.startsWith(`..${path.sep}`) || path.isAbsolute(rel)) {
    return { issue: 'path escapes evidence root' };
  }
  return { path: full, clean };
}
