export async function pageText(page) {
  return page.evaluate(() => document.body?.innerText || document.documentElement?.innerText || '');
}

export function isTransientNavigationError(error) {
  const message = String(error?.message || error || '');
  return /execution context was destroyed/i.test(message) ||
    /most likely because of a navigation/i.test(message) ||
    /navigation failed because page was closed/i.test(message) ||
    /target page, context or browser has been closed/i.test(message);
}

export async function ensureTimeRemaining(deadline, label) {
  if (remaining(deadline) <= 0) {
    throw new Error(`${label} exceeded browser evidence time budget`);
  }
}

export function remaining(deadline) {
  return Math.max(1, deadline - Date.now());
}
