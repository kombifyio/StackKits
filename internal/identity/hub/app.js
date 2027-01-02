'use strict';
// Homelab Hub: the device client of the homelab identity target (§6.1-§6.3).
// The device key is a WebCrypto P-256 key generated non-extractable and kept in
// IndexedDB; only its public half ever leaves this browser. Every identity
// request carries the device credential and a fresh DPoP proof (RFC 9449).

const enc = new TextEncoder();
const $ = (selector) => document.querySelector(selector);
const b64u = (bytes) => btoa(String.fromCharCode(...new Uint8Array(bytes))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
const fromB64u = (text) => Uint8Array.from(atob(text.replace(/-/g, '+').replace(/_/g, '/') + '==='.slice((text.length + 3) % 4)), (c) => c.charCodeAt(0));
const sha256 = async (text) => b64u(await crypto.subtle.digest('SHA-256', enc.encode(text)));
const random = () => b64u(crypto.getRandomValues(new Uint8Array(32)));
const paths = {
  renew: '/api/v1/identity/home/device/renew',
  devices: '/api/v1/identity/home/devices',
  notices: '/api/v1/identity/home/notices',
  push: '/api/v1/identity/home/push/subscription',
  recoveryNotices: '/api/v1/identity/recovery/device-notices',
  approvals: '/api/v1/identity/home/step-up/requests',
  services: '/api/v1/identity/home/service-routes',
  appPasses: '/api/v1/identity/home/app-passes',
  appOidcSessions: '/api/v1/identity/home/app-oidc-sessions',
  appHosts: '/api/v1/identity/home/app-hosts',
  appLogin: '/api/v1/identity/home/app-login',
  kombifyStart: '/api/v1/identity/hub/kombify/start',
  kombifyComplete: '/api/v1/identity/hub/kombify/complete',
};
const KOMBIFY_CLOUD_HANDOFF_ORIGIN = 'https://kombify.io';
const KOMBIFY_CLOUD_HANDOFF_PATH = '/auth/homelab-signin';
// What waits for a passkey user verification: a launch or an app pass.
let afterVerification = null;
// Pending user-tier launch eligible for optional kombify-account sign-in.
let pendingKombifyLaunch = null;
// The home checks every proof against its own clock. A computer or phone whose
// clock is off signs with the home's time instead of failing without a reason.
let clockSkew = 0;
const homeNow = () => Date.now() + clockSkew;

// ---- storage -------------------------------------------------------------
function openStore() {
  return new Promise((resolve, reject) => {
    const request = indexedDB.open('stackkit-hub', 1);
    request.onupgradeneeded = () => request.result.createObjectStore('state');
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error);
  });
}
async function stored(key, value) {
  const db = await openStore();
  try {
    return await new Promise((resolve, reject) => {
      const tx = db.transaction('state', value === undefined ? 'readonly' : 'readwrite');
      const store = tx.objectStore('state');
      const request = value === undefined ? store.get(key) : value === null ? store.delete(key) : store.put(value, key);
      tx.oncomplete = () => resolve(request.result);
      tx.onerror = () => reject(tx.error);
    });
  } finally {
    db.close();
  }
}

// ---- device key and proofs -----------------------------------------------
async function deviceKey() {
  let pair = await stored('deviceKey');
  if (!pair) {
    // extractable=false: the private key can sign but never be exported.
    pair = await crypto.subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, false, ['sign', 'verify']);
    await stored('deviceKey', pair);
  }
  return pair;
}
async function publicJWK(pair) {
  const jwk = await crypto.subtle.exportKey('jwk', pair.publicKey);
  return { crv: jwk.crv, kty: jwk.kty, x: jwk.x, y: jwk.y };
}
async function thumbprint(pair) {
  const jwk = await publicJWK(pair);
  return sha256(JSON.stringify({ crv: jwk.crv, kty: jwk.kty, x: jwk.x, y: jwk.y }));
}
async function signJWT(pair, header, claims) {
  const input = b64u(enc.encode(JSON.stringify(header))) + '.' + b64u(enc.encode(JSON.stringify(claims)));
  const signature = await crypto.subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, pair.privateKey, enc.encode(input));
  return input + '.' + b64u(signature);
}
async function proof(method, url, jti, credential) {
  const pair = await deviceKey();
  const claims = { jti: jti || random(), htm: method, htu: url, iat: Math.floor(homeNow() / 1000) };
  if (credential) claims.ath = await sha256(credential);
  return signJWT(pair, { typ: 'dpop+jwt', alg: 'ES256', jwk: await publicJWK(pair) }, claims);
}

// ---- server calls --------------------------------------------------------
let config;
async function loadConfig() {
  const response = await fetch('/api/v1/identity/hub/config', { cache: 'no-store', redirect: 'error' });
  if (!response.ok) throw new Error(copy.notReady);
  const served = Date.parse(response.headers.get('Date'));
  if (served) clockSkew = Math.abs(served - Date.now()) > 5000 ? served - Date.now() : 0;
  config = await response.json();
}
async function answer(response) {
  let body = {};
  try { body = await response.json(); } catch { /* empty */ }
  if (!response.ok) {
    const error = new Error(body.user_guidance || body.reason_code || (copy.requestFailed + ' ' + response.status));
    error.reason = body.reason_code;
    error.stepUp = body.stepUp;
    error.status = response.status;
    throw error;
  }
  return body;
}
// A second tab can sign out or switch devices while a handoff is pending.
function checkServiceDevice(credential, expected) {
  if (!expected?.id || !expected.accountSubject || credential?.device?.id !== expected.id ||
      credential.device.accountSubject !== expected.accountSubject) {
    throw Object.assign(new Error(copy.refreshAccess), { status: 401 });
  }
}
async function deviceRequest(method, path, body, signal, expected) {
  if (expected) checkServiceDevice(await stored('credential'), expected);
  const credential = await currentCredential();
  if (expected) checkServiceDevice(credential, expected);
  const url = config.hubOrigin + path;
  const headers = { Authorization: 'DPoP ' + credential.credential, DPoP: await proof(method, url, null, credential.credential) };
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  const result = await answer(await fetch(path, { method, headers, signal, redirect: 'error', body: body === undefined ? undefined : JSON.stringify(body), cache: 'no-store' }));
  if (expected) checkServiceDevice(await stored('credential'), expected);
  return result;
}
// A credential lives a day and is renewed once half of it is over.
const renewBefore = 12 * 60 * 60 * 1000;

async function currentCredential() {
  const credential = await stored('credential');
  if (!credential) throw new Error(copy.notConnected);
  const left = Date.parse(credential.expiresAt) - homeNow();
  if (left >= renewBefore) return credential;
  // With hours left the old one still opens everything while the server cannot
  // be asked; a refusal of the server itself counts.
  try {
    return await renew();
  } catch (error) {
    if (left > 5 * 60 * 1000 && (error instanceof TypeError || error.status >= 500)) return credential;
    throw error;
  }
}

// renew asks for a new one-day credential with a DPoP proof; after 30 days
// without a passkey sign-in the server asks for one first.
async function renew(userVerification, jti) {
  const url = config.hubOrigin + paths.renew;
  const response = await fetch(paths.renew, {
    method: 'POST', cache: 'no-store',
    headers: { DPoP: await proof('POST', url, jti), 'Content-Type': 'application/json' },
    body: userVerification ? JSON.stringify({ userVerification }) : '',
  });
  if (response.status === 401) {
    const body = await response.clone().json().catch(() => ({}));
    if (body.reason_code === 'user_verification_required') {
      await verifyUser();
      return new Promise(() => {});
    }
  }
  const credential = await answer(response);
  await stored('credential', credential);
  await stored('pending', null);
  return credential;
}

// verifyUser signs the person in with their passkey and renews with it; the
// step that waited (afterVerification) continues after the callback.
async function verifyUser() {
  const next = random();
  await signIn({ action: 'renew', jti: next, then: afterVerification }, await sha256('stackkit-device-user-verification/v1\0' + await thumbprint(await deviceKey()) + '\0' + next));
}

// ---- passkey sign-in (authorization code + PKCE at the Authority) --------
async function signIn(flow, nonce) {
  const verifier = random();
  const state = random();
  await stored('flow', { ...flow, verifier, state, at: Date.now() });
  const authorize = new URL('/authorize', config.issuer);
  authorize.search = new URLSearchParams({
    client_id: config.clientId, redirect_uri: config.redirectUri, response_type: 'code', scope: 'openid',
    state, nonce, code_challenge: await sha256(verifier), code_challenge_method: 'S256',
  }).toString();
  location.assign(authorize.toString());
}
async function finishSignIn() {
  const params = new URLSearchParams(location.search);
  const flow = await stored('flow');
  await stored('flow', null);
  history.replaceState(null, '', '/device/');
  // Whoever turns back on the sign-in page finds everything as it was.
  if (flow && params.get('state') === flow.state && params.get('error') === 'access_denied') throw new Error(copy.signInCancelled);
  if (!flow || params.get('state') !== flow.state || !params.get('code') || Date.now() - flow.at > 10 * 60 * 1000) {
    throw new Error(copy.signInMismatch);
  }
  const { idToken } = await answer(await fetch('/api/v1/identity/hub/token', {
    method: 'POST', cache: 'no-store', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ code: params.get('code'), verifier: flow.verifier }),
  }));
  if (flow.action === 'enroll') return submitEnrollment(flow, idToken);
  if (flow.action === 'renew') {
    await renew(idToken, flow.jti);
    if (flow.then && flow.then.launch) return launchInto(flow.then.launch.target, flow.then.launch.state, flow.then.launch.page);
    if (flow.then && flow.then.appPass) return createAppPass(flow.then.appPass.host, flow.then.appPass.name);
    if (flow.then && flow.then.phoneApp) return requestPhoneApp(flow.then.phoneApp);
    if (flow.then && flow.then.appLogin) return requestAppLogin(flow.then.appLogin);
    if (flow.then && flow.then.revoke) return revokeDevice(flow.then.revoke);
    if (flow.then && flow.then.undo) return undoNotice(flow.then.undo.id, flow.then.undo.deviceId);
    return status(copy.passkeyConfirmed);
  }
  if (flow.action === 'prepare-recovery') return ownerRecovery.prepared(flow, idToken);
  if (flow.action === 'approve') {
    await deviceRequest('POST', paths.approvals + '/' + encodeURIComponent(flow.id), { stepUp: idToken });
    return status(flow.agent ? copy.approvedAgent : copy.approved);
  }
  if (flow.action === 'revoke') {
    await deviceRequest('POST', paths.devices + '/' + encodeURIComponent(flow.deviceId) + '/revoke', { challenge: flow.challenge, stepUp: idToken });
    return undefined;
  }
  if (flow.action === 'confirm') {
    await deviceRequest('POST', '/api/v1/identity/home/enrollments/' + encodeURIComponent(flow.deviceId) + '/confirm', { challenge: flow.challenge, stepUp: idToken });
    return status(copy.otherConfirmed);
  }
  if (flow.action === 'app-oidc') {
    const { address, startsWithinSeconds } = await deviceRequest('POST', paths.appOidcSessions, { host: flow.host, name: flow.name, idToken, jti: flow.jti });
    return showPhoneApp(flow, address, startsWithinSeconds);
  }
  if (flow.action === 'app-host') {
    const { address } = await deviceRequest('POST', paths.appHosts, { host: flow.host, name: flow.name, idToken, jti: flow.jti });
    return showPhoneApp(flow, address);
  }
  if (flow.action === 'app-login') return openAppLogin(flow, idToken);
  throw new Error(copy.unknownStep);
}

// ---- enrollment ----------------------------------------------------------
async function enroll(name) {
  approvalDelay = 5000;
  const jti = random();
  const nonce = await sha256('stackkit-device-enrollment/v1\0' + await thumbprint(await deviceKey()) + '\0' + jti);
  await signIn({ action: 'enroll', name, jti }, nonce);
}
// The page that saves a person's first passkey leads here with #connect, so
// setting up a phone is one flow: this browser enrolls under its suggested name
// without a form. The passkey sign-in still decides, and a browser that is
// connected or already waits only shows its state.
async function connectNow() {
  history.replaceState(null, '', '/device/');
  if (await stored('credential') || await stored('pending')) return render();
  return enroll($('#name').value);
}
// At home the Hub reaches the Authority's LAN enrollment listener directly;
// only that listener decides home. Anywhere else (or when the listener
// refuses), the same sign-in is submitted away. From another network that
// listener never answers and the browser would try it for minutes, longer than
// the sign-in is valid, so it gets a few seconds. When the request itself
// arrived on the verified home LAN listener and the home's plain presence step
// is configured, the Hub continues straight into that step so connecting at
// home is one action with the passkey; away from home, the pending request
// waits for confirmation without unpromptedly navigating to the LAN address.
const homeAnswerLimit = 5000;
const homePresenceLimit = 2500;
async function submitEnrollment(flow, idToken) {
  status(copy.connecting);
  const body = JSON.stringify({ name: flow.name, custody: 'software', person: idToken });
  const post = async (url, signal) => fetch(url, { method: 'POST', cache: 'no-store', signal, headers: { 'Content-Type': 'application/json', DPoP: await proof('POST', url, flow.jti) }, body });
  let response;
  let late = false;
  let notAtHome = false;
  if (config.homeEnrollmentUrl) {
    try { response = await post(config.homeEnrollmentUrl, AbortSignal.timeout(homeAnswerLimit)); } catch (error) { late = error.name === 'TimeoutError'; }
    if (response && (response.status === 403 || response.status === 503)) {
      const reason = (await response.clone().json().catch(() => ({}))).reason_code;
      if (reason === 'not_at_home') notAtHome = true;
      if (reason === 'not_at_home' || reason === 'enrollment_listener_required' || reason === 'enrollment_unavailable') response = undefined;
    }
  }
  if (!response) response = await post(config.awayEnrollmentUrl);
  let outcome;
  try {
    outcome = await answer(response);
  } catch (error) {
    if (error.reason === 'device_key_revoked') await stored('deviceKey', null);
    // The answer to an earlier submission of this key was lost on its way, or
    // the listener at home took it but answered too late.
    if (error.reason !== 'device_conflict' && !(late && error.reason === 'enrollment_denied') || !await reclaimEnrollment(flow.name)) throw error;
    return openWaitingService();
  }
  await stored('name', flow.name);
  if (outcome.credential) {
    await stored('credential', outcome.credential);
    await stored('pending', null);
    if (await openWaitingService()) return;
    status(config.firstDevice ? copy.connected : copy.connectedOthers);
  } else {
    await stored('pending', {
      deviceId: outcome.device.id, name: flow.name, until: outcome.device.approval.pendingUntil,
      confirmer: outcome.notice?.confirmer || 'none', passkeyFrom: outcome.device.approval.passkeyFrom,
    });
    if (config.homePresenceUrl && !notAtHome && config.onHomeNetwork === true) {
      return await continueAtHome();
    }
    status('');
  }
}
// Most homes have no name a browser can open the TLS listener under. There this
// device proves home by opening the listener's plain address, which sends it
// back here with a proof of presence for exactly this device key.
async function connectAtHome() {
  location.assign(config.homePresenceUrl + await thumbprint(await deviceKey()));
}
// Automatically finish the at-home presence step inside the single passkey
// connect flow when the Hub is served over the verified home LAN listener.
// If the LAN listener stalls, the bounded timer cancels the pending navigation,
// clears the connecting status, and falls through to confirmation guidance.
async function continueAtHome() {
  status(copy.connecting);
  const deviceId = await thumbprint(await deviceKey());
  return new Promise((resolve) => {
    let settled = false;
    const done = () => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      window.removeEventListener('pagehide', onLeave);
      resolve();
    };
    const onLeave = () => done();
    const timer = setTimeout(() => {
      if (settled) return;
      try { window.stop(); } catch { /* empty */ }
      status('');
      done();
    }, homePresenceLimit);
    window.addEventListener('pagehide', onLeave, { once: true });
    location.assign(config.homePresenceUrl + deviceId);
  });
}
// This script can meet an older cached page, so it builds the step itself.
const atHomeGuidance = document.createElement('p');
const atHomeButton = document.createElement('button');
atHomeButton.type = 'button';
atHomeButton.addEventListener('click', () => connectAtHome().catch(fail));
let missedHome = false;
function showAtHome(offered) {
  if (!atHomeButton.isConnected) $('#approval-guidance').before(atHomeGuidance, atHomeButton);
  atHomeGuidance.hidden = atHomeButton.hidden = !offered;
  atHomeGuidance.textContent = missedHome ? copy.notAtHome : copy.atHome;
  atHomeButton.textContent = copy.atHomeButton;
}
async function finishAtHome(presence) {
  history.replaceState(null, '', '/device/');
  const connected = Boolean(await stored('credential'));
  missedHome = !presence;
  if (missedHome) {
    await render();
    if (connected) status(copy.notAtHome);
    return;
  }
  status(copy.connecting);
  const path = '/api/v1/identity/home/enrollments/' + await thumbprint(await deviceKey()) + '/at-home';
  let outcome;
  try {
    outcome = await answer(await fetch(path, {
      method: 'POST', cache: 'no-store', redirect: 'error',
      headers: { 'Content-Type': 'application/json', DPoP: await proof('POST', config.hubOrigin + path) },
      body: JSON.stringify({ presence }),
    }));
  } catch (error) {
    missedHome = error.reason === 'home_presence_expired';
    if (connected) {
      await render();
      // This device was connected at home before: there is nothing to do.
      return status(missedHome ? copy.notAtHome : error.reason === 'not_found' ? copy.connected : copy.unavailable);
    }
    // Another device can have confirmed this one on its way here.
    await render();
    if (missedHome || await stored('credential')) return;
    throw error;
  }
  await stored('credential', outcome.credential);
  await stored('pending', null);
  if (await openWaitingService()) return;
  await render();
  status(copy.connected);
}
// The Authority knows this key already: it is connected, or it still waits.
async function reclaimEnrollment(name) {
  try {
    await renew();
  } catch (error) {
    if (error.reason !== 'enrollment_pending') return false;
    if (!await stored('pending')) await stored('pending', { name, until: new Date(homeNow() + 24 * 60 * 60 * 1000).toISOString() });
  }
  await stored('name', name);
  return true;
}

// ---- the service a person came for ----------------------------------------
// It waits while this browser connects. Opening its address again makes the
// Gate start a fresh launch, so no launch state is kept.
function servedHost(host) {
  return (config.launchHosts || []).includes(host) || (config.launchDomains || []).some(domain => host.endsWith('.' + domain));
}
function isBareHubRoot(url) {
  return url.hostname === location.hostname && (url.pathname === '/' || url.pathname === '');
}
async function openWaitingService() {
  const waiting = await stored('service');
  await stored('service', null);
  if (!waiting || Date.now() - waiting.at > 60 * 60 * 1000) return false;
  const target = new URL(waiting.target);
  if (isBareHubRoot(target) || !servedHost(target.hostname)) return false;
  status(copy.opening + ' ' + target.hostname + ' …');
  location.replace(waiting.target);
  return true;
}

// ---- browser launch (homelab identity target §6.3) ------------------------
// The Access Gate sent this browser here for one URL of the homelab. The Hub
// signs a 60 second launch proof with the device key for exactly that host;
// the Gate exchanges it for a session of this browser on that host.
// The browser carries the part behind # through the Gate's redirects, never the
// Gate itself, so the Hub hands it on: it names the page inside the service.
async function launchInto(target, state, page = '', passkey = false) {
  if (!/^#\/[^\s]*$/.test(page)) page = '';
  const url = new URL(target);
  if (url.protocol !== 'https:' || url.port !== '') {
    throw new Error(copy.notYourService);
  }
  // Navigating to the bare Hub host (base.<home>/) opens the Hub itself and
  // its apps directly instead of bouncing back to the static fallback page.
  if (isBareHubRoot(url)) {
    history.replaceState(null, '', '/device/');
    return render();
  }
  if (!servedHost(url.hostname)) {
    throw new Error(copy.notYourService);
  }
  const canKombify = config.kombifySignInEnabled === true &&
    Array.isArray(config.kombifyLaunchHosts) &&
    config.kombifyLaunchHosts.includes(url.hostname);
  pendingKombifyLaunch = canKombify ? { host: url.hostname, target, state, page } : null;
  if (!await stored('credential')) {
    await stored('service', { target: target + page, at: Date.now() });
    await render();
    if (!$('#connect').hidden) status(copy.connectFirst + ' ' + url.hostname);
    return;
  }
  afterVerification = { launch: { target, state, page } };
  // The vault and the administration want a passkey of the last day.
  if (passkey) return verifyUser();
  const credential = await currentCredential();
  const launchURL = 'https://' + url.host + '/.well-known/stackkit/launch';
  const pair = await deviceKey();
  const proof = await signJWT(pair, { typ: 'stackkit-launch+jwt', alg: 'ES256', jwk: await publicJWK(pair) },
    { jti: random(), htm: 'GET', htu: launchURL, iat: Math.floor(homeNow() / 1000), ath: await sha256(credential.credential), state, target });
  status(copy.opening + ' ' + url.hostname + ' …');
  location.replace(launchURL + '?' + new URLSearchParams({ state, target, credential: credential.credential, proof }).toString() + page);
}

// ---- kombify-account sign-in (D-2026-12-16-08, user-tier forward-auth) ----
async function startKombifySignIn() {
  if (!pendingKombifyLaunch || config.kombifySignInEnabled !== true) {
    throw new Error(copy.kombifyUnavailable);
  }
  const { host, target, state, page = '' } = pendingKombifyLaunch;
  const startURL = config.hubOrigin + paths.kombifyStart;
  status(copy.kombifyRedirecting);
  const challenge = await answer(await fetch(paths.kombifyStart, {
    method: 'POST',
    cache: 'no-store',
    redirect: 'error',
    headers: { 'Content-Type': 'application/json', DPoP: await proof('POST', startURL) },
    body: JSON.stringify({ host, target, state }),
  }));
  await stored('kombifyFlow', {
    nonce: challenge.nonce,
    nodeId: challenge.nodeId,
    dkt: challenge.dkt,
    host,
    target,
    page,
    at: Date.now(),
  });
  const handoff = new URL(KOMBIFY_CLOUD_HANDOFF_PATH, KOMBIFY_CLOUD_HANDOFF_ORIGIN);
  handoff.search = new URLSearchParams({
    node: challenge.nodeId,
    nonce: challenge.nonce,
    dkt: challenge.dkt,
  }).toString();
  location.assign(handoff.toString());
}

async function finishKombifySignIn() {
  const hash = location.hash.startsWith('#') ? location.hash.slice(1) : '';
  history.replaceState(null, '', '/device/');
  const params = new URLSearchParams(hash);
  const assertion = params.get('assertion') || '';
  const nonce = params.get('nonce') || '';
  const flow = await stored('kombifyFlow');
  await stored('kombifyFlow', null);
  if (!flow || !assertion || !nonce || nonce !== flow.nonce || Date.now() - flow.at > 5 * 60 * 1000) {
    await render();
    throw new Error(copy.kombifyExpired);
  }
  const completeURL = config.hubOrigin + paths.kombifyComplete;
  const result = await answer(await fetch(paths.kombifyComplete, {
    method: 'POST',
    cache: 'no-store',
    redirect: 'error',
    headers: { 'Content-Type': 'application/json', DPoP: await proof('POST', completeURL) },
    body: JSON.stringify({ nonce, assertion }),
  }));
  const launch = new URL(result.launchUrl);
  if (launch.protocol !== 'https:' || launch.port !== '' ||
      launch.pathname !== '/.well-known/stackkit/kombify-launch' ||
      !(config.kombifyLaunchHosts || []).includes(launch.hostname)) {
    await render();
    throw new Error(copy.kombifyUnavailable);
  }
  const page = typeof flow.page === 'string' && /^#\/[^\s]*$/.test(flow.page) ? flow.page : '';
  if (page) launch.hash = page;
  status(copy.opening + ' ' + launch.hostname + ' …');
  location.replace(launch.toString());
}

// ---- app passes ------------------------------------------------------------
// An app (Immich, a WebDAV client) sends its pass in the Stackkit-App-Pass
// header. Issuing one needs a passkey sign-in on this device within 10 minutes.
async function createAppPass(host, name) {
  try {
    const { secret, header } = await deviceRequest('POST', paths.appPasses, { host, name });
    $('#app-pass-secret').value = header + ': ' + secret;
    $('#app-pass-created').hidden = false;
    return status(copy.passCreated);
  } catch (error) {
    if (error.reason !== 'user_verification_required') throw error;
    afterVerification = { appPass: { host, name } };
    await verifyUser();
    return undefined;
  }
}

// ---- phone and desktop apps -------------------------------------------------
// An application's own app is given one server address and nothing else. The
// address carries a credential bound to this person, this device and that one
// application; a fresh passkey sign-in whose nonce names all three makes it.
// Home Assistant's apps keep only the host of an address, so theirs is a name
// of its own (phoneHost). The passkey also opens its sign-in for 15 minutes.
async function requestPhoneApp(app) {
  afterVerification = { phoneApp: app };
  try {
    await currentCredential();
  } finally {
    if (afterVerification && afterVerification.phoneApp) afterVerification = null;
  }
  const jti = random();
  const [action, purpose] = app.phoneHost ? ['app-host', 'stackkit-app-host/v1'] : ['app-oidc', 'stackkit-app-oidc-session/v1'];
  const nonce = await sha256(purpose + '\0' + await thumbprint(await deviceKey()) + '\0' + app.host + '\0' + jti);
  await signIn({ action, host: app.host, name: app.service, phoneApp: app.phoneApp, jti }, nonce);
}
function showPhoneApp(app, address, startsWithinSeconds) {
  const section = document.createElement('section');
  section.id = 'phone-app';
  section.className = 'card';
  section.innerHTML = '<h2></h2><label for="phone-app-address"></label><input id="phone-app-address" dir="ltr" readonly><button type="button"></button>';
  section.querySelector('h2').textContent = appName(app.name) + ' · ' + app.phoneApp;
  section.querySelector('label').textContent = (app.action === 'app-host' ? copy.phoneHostHelp : copy.phoneAppHelp).replace('{app}', app.phoneApp);
  const field = section.querySelector('input');
  field.value = address;
  const button = section.querySelector('button');
  button.textContent = copy.copyAddress;
  button.addEventListener('click', () => {
    // Without the clipboard the selected address is still there to copy.
    field.select();
    navigator.clipboard?.writeText(address).then(() => { button.textContent = copy.copied; }, () => {});
  });
  // An application on another server of the home learns of the address with the
  // next exchange between the two.
  if (startsWithinSeconds > 0) {
    const start = document.createElement('p');
    start.textContent = copy.phoneAppStart.replace('{seconds}', startsWithinSeconds);
    section.querySelector('label').after(start);
  }
  // Jellyfin keeps no password for a person who signs in with the passkey; its
  // app shows a code instead, which that person confirms in Jellyfin.
  // Home Assistant's apps show a code too, for the passkey sign-in at its
  // normal address.
  const codePage = { Jellyfin: '/web/#/quickconnect', 'Home Assistant': '/auth/oidc/welcome' }[app.phoneApp];
  if (codePage) {
    const confirm = document.createElement('a');
    confirm.href = 'https://' + app.host + codePage;
    // The Hub stays open: Jellyfin forgets the code's page when the person
    // signs in there first.
    confirm.target = '_blank';
    confirm.rel = 'noreferrer';
    confirm.textContent = app.action === 'app-host' ? copy.phoneHostCode : copy.quickConnect;
    section.append(confirm);
  }
  $('#phone-app')?.remove();
  homeApps.before(section);
}

// ---- the logins the setup made -----------------------------------------------
// The password or key of an application, which the server's Owner custody holds.
// It leaves the server only sealed to a key pair of this one request
// (internal/identity/home_app_login.go). The passkey sign-in names the public
// half, so nobody on the way can put in another key. The private half cannot be
// exported and waits with the sign-in in IndexedDB.
const appLogin = {
  class: 'app-login',
  schema: 'stackkit.app-login-envelope/v1',
  firstAccount: 'first-account',
  hiddenLimit: 60 * 1000,
  shownLimit: 5 * 60 * 1000,
};
const appLoginLabel = (login) => ({ client: copy.appKeyShow, administration: copy.adminLoginShow, [appLogin.firstAccount]: copy.firstAccount }[login.use] || copy.passwordShow);
async function requestAppLogin(login) {
  afterVerification = { appLogin: login };
  try {
    await currentCredential();
  } finally {
    if (afterVerification && afterVerification.appLogin) afterVerification = null;
  }
  const pair = await crypto.subtle.generateKey({ name: 'ECDH', namedCurve: 'P-256' }, false, ['deriveBits']);
  const key = b64u(await crypto.subtle.exportKey('raw', pair.publicKey));
  const challenge = await sha256('stackkit-app-login/v1\0' + key);
  const action = JSON.stringify({ workload: login.workload, slot: login.slot });
  const digest = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256',
    enc.encode('stackkit.homelab-step-up-action/v1\0' + appLogin.class + '\0' + action))),
  (byte) => byte.toString(16).padStart(2, '0')).join('');
  const nonce = await sha256('stackkit.homelab-step-up/v1\0' + appLogin.class + '\0' + digest + '\0' + challenge);
  await signIn({ action: 'app-login', pair, key, login }, nonce);
}
async function openAppLogin(flow, idToken) {
  let sealed;
  try {
    sealed = await deviceRequest('POST', paths.appLogin, { key: flow.key, stepUp: idToken, workload: flow.login.workload, slot: flow.login.slot });
  } catch (error) {
    if (error.status === 503) throw new Error(copy.tryLater);
    throw error.reason === 'step_up_required' ? new Error(copy.wrong) : error;
  }
  let content;
  try {
    const { schema } = appLogin;
    if (sealed.schema !== schema) throw new Error();
    const sender = fromB64u(sealed.ephemeralKey);
    const shared = await crypto.subtle.deriveBits({ name: 'ECDH',
      public: await crypto.subtle.importKey('raw', sender, { name: 'ECDH', namedCurve: 'P-256' }, false, []) }, flow.pair.privateKey, 256);
    const salt = new Uint8Array([...sender, ...fromB64u(flow.key)]);
    const key = await crypto.subtle.deriveKey({ name: 'HKDF', hash: 'SHA-256', salt, info: enc.encode(schema) },
      await crypto.subtle.importKey('raw', shared, 'HKDF', false, ['deriveKey']), { name: 'AES-GCM', length: 256 }, false, ['decrypt']);
    content = JSON.parse(new TextDecoder().decode(await crypto.subtle.decrypt(
      { name: 'AES-GCM', iv: fromB64u(sealed.nonce), additionalData: enc.encode(schema + '\n') }, key, fromB64u(sealed.ciphertext))));
    if (typeof content.secret !== 'string' || !content.secret) throw new Error();
  } catch {
    throw new Error(copy.wrong);
  }
  showAppLogin(flow.login, content);
}
function showAppLogin(login, content) {
  const section = document.createElement('section');
  section.id = 'app-login';
  section.className = 'card';
  const title = document.createElement('h2');
  title.textContent = (typeof login.name === 'string' && login.name) || appName(login.service);
  const help = document.createElement('p');
  help.textContent = [{ client: copy.appKeyHelp, administration: copy.adminLoginHelp, [appLogin.firstAccount]: copy.firstAccountHelp }[login.use] || (login.passkey ? copy.passwordPasskeyHelp : copy.passwordHelp),
    login.use === appLogin.firstAccount ? '' : copy.loginGone].join(' ');
  section.append(title, help);
  const fields = [];
  const show = (id, label, value) => {
    const name = document.createElement('label');
    name.htmlFor = id;
    name.textContent = label;
    const field = document.createElement('input');
    Object.assign(field, { id, dir: 'ltr', readOnly: true, autocomplete: 'off', spellcheck: false, value });
    const button = document.createElement('button');
    button.type = 'button';
    button.textContent = copy.adminLoginCopy;
    button.setAttribute('aria-label', copy.adminLoginCopy + ' · ' + label);
    button.addEventListener('click', () => {
      field.select();
      navigator.clipboard?.writeText(field.value).then(() => { button.textContent = copy.copied; }, () => {});
    });
    fields.push(field);
    section.append(name, field, button);
  };
  if (typeof content.account === 'string' && content.account) show('app-login-account', copy.loginAccount, content.account);
  if (login.use === appLogin.firstAccount) {
    const url = URL.canParse(content.secret) ? new URL(content.secret) : null;
    if (url?.protocol !== 'https:' || !servedHost(url.hostname)) throw new Error(copy.wrong);
    const open = document.createElement('button');
    Object.assign(open, { id: 'app-first-account', type: 'button', textContent: copy.firstAccountOpen });
    open.addEventListener('click', () => window.open(url.href, '_blank', 'noopener,noreferrer'));
    section.append(open);
  } else show('app-login-secret', { client: copy.loginKey, administration: copy.adminLogin }[login.use] || copy.loginPassword, content.secret);
  // It goes with the page: on leaving, when the page stays hidden and after a few
  // minutes. A browser may stop the timer of a hidden page, so the return checks
  // the time as well.
  const shownAt = Date.now();
  let hiddenAt = 0;
  let timer;
  const over = setTimeout(() => forget(), appLogin.shownLimit);
  const forget = () => {
    clearTimeout(timer);
    clearTimeout(over);
    for (const field of fields) field.value = '';
    section.remove();
    window.removeEventListener('pagehide', forget);
    document.removeEventListener('visibilitychange', watch);
  };
  function watch() {
    clearTimeout(timer);
    if (document.hidden) {
      hiddenAt = Date.now();
      timer = setTimeout(forget, appLogin.hiddenLimit);
    } else if (Date.now() - shownAt >= appLogin.shownLimit || hiddenAt && Date.now() - hiddenAt >= appLogin.hiddenLimit) forget();
  }
  window.addEventListener('pagehide', forget);
  document.addEventListener('visibilitychange', watch);
  $('#app-login')?.remove();
  homeApps.before(section);
  section.scrollIntoView({ block: 'nearest' });
  if (document.hidden) watch();
}

// ---- notices and push ----------------------------------------------------
async function stepUpFor(action, deviceId, stepUp) {
  const challenge = random();
  const nonce = await sha256('stackkit.homelab-step-up/v1\0' + stepUp.class + '\0' + stepUp.digest + '\0' + challenge);
  await signIn({ action, deviceId, challenge }, nonce);
}
const confirmNotice = (notice) => stepUpFor('confirm', notice.deviceId, notice.stepUp);
// Revoking a device whose recovery is pending asks for the passkey first.
async function revokeDevice(id) {
  try {
    await deviceRequest('POST', paths.devices + '/' + encodeURIComponent(id) + '/revoke', {});
  } catch (error) {
    if (error.reason === 'user_verification_required') {
      afterVerification = { revoke: id };
      return verifyUser();
    }
    if (!error.stepUp) throw error;
    await stepUpFor('revoke', id, error.stepUp);
  }
}
async function undoNotice(id, deviceId) {
  try {
    await deviceRequest('POST', paths.notices + '/' + encodeURIComponent(id) + '/undo', {});
  } catch (error) {
    if (error.reason === 'user_verification_required') {
      afterVerification = { undo: { id, deviceId } };
      return verifyUser();
    }
    if (error.reason !== 'step_up_required') throw error;
    await revokeDevice(deviceId);
  }
}
// An Owner approval: a console action that changes identity custody waits
// for the Owner's passkey step-up bound to exactly its action digest.
async function approve(request) {
  // This one is asked for on this page alone. An approval would name a stranger's key.
  if (request.stepUp.class === appLogin.class) throw new Error(copy.wrong);
  const nonce = await sha256('stackkit.homelab-step-up/v1\0' + request.stepUp.class + '\0' + request.stepUp.digest + '\0' + request.challenge);
  await signIn({ action: 'approve', id: request.id, agent: asksForAgent(request) }, nonce);
}
const asksForAgent = (request) => request.stepUp?.class === 'agent-link';
// "Not now" ends the question on the server, which remembers it. It approves
// nothing, so it asks for no passkey.
async function decline(request) {
  await deviceRequest('POST', paths.approvals + '/' + encodeURIComponent(request.id), { decline: true });
  status(asksForAgent(request) ? copy.declinedAgent : copy.declined);
}
async function enablePush() {
  if (!('serviceWorker' in navigator) || !('PushManager' in window)) throw new Error(copy.noWebPush);
  if (!config.vapidPublicKey) throw new Error(copy.noPushServer);
  const registration = await navigator.serviceWorker.ready;
  if ((await Notification.requestPermission()) !== 'granted') throw new Error(copy.pushBlocked);
  const subscription = await registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: fromB64u(config.vapidPublicKey) });
  const json = subscription.toJSON();
  await deviceRequest('POST', paths.push, { endpoint: json.endpoint, keys: { p256dh: json.keys.p256dh, auth: json.keys.auth } });
  status(copy.pushOn);
}

// ---- view ----------------------------------------------------------------
function status(message) { $('#status').textContent = message; }
function fail(error) {
  const text = {
    enrollment_denied: copy.again, sign_in_failed: copy.again, device_key_revoked: copy.again, device_conflict: copy.nameTaken,
    device_cap_reached: copy.deviceLimit, registry_full: copy.deviceLimit, acting_device_in_undo_window: copy.undoWindow,
    rate_limited: copy.tooMany, not_found: copy.gone, already_answered: copy.alreadyAnswered, account_exists: copy.accountExists,
    registry_unavailable: copy.tryLater, hub_unavailable: copy.tryLater,
    workspace_unavailable: copy.tryLater, routes_unavailable: copy.tryLater, enrollment_unavailable: copy.noNewDevices, origin_refused: copy.wrongAddress,
    home_presence_expired: copy.notAtHome, not_at_home: copy.notAtHome, enrollment_listener_required: copy.notAtHome,
    enrollment_pending: copy.checkLater, renewal_denied: copy.ended, user_verification_required: copy.again,
    kombify_signin_disabled: copy.kombifyUnavailable, kombify_signin_refused: copy.kombifyExpired,
  }[error?.reason];
  // A TypeError is the browser's own English text for a connection that failed.
  // A server's reason comes with English words for a developer; they are never shown.
  status(text || (error instanceof TypeError ? copy.tryLater : error?.reason ? copy.wrong : error?.message) || copy.wrong);
}
// A name or host keeps its own direction inside a right-to-left sentence.
function own(text) {
  const element = document.createElement('bdi');
  element.textContent = text;
  return element;
}
const day = (value) => new Date(value).toLocaleDateString();
function item(parts, actions) {
  const li = document.createElement('li');
  const label = document.createElement('span');
  label.append(...parts);
  li.append(label);
  for (const [title, run] of actions) {
    const button = document.createElement('button');
    button.type = 'button';
    button.textContent = title;
    button.addEventListener('click', () => run().then(render).catch(fail));
    li.append(button);
  }
  return li;
}
const messages = {
  en: {
    restart: "Start over",
    denied: "This request could not be confirmed. Check its status on the other device or ask the Owner.",
    checkLater: "No confirmation yet. Check again or ask the Owner.",
    open: "Open service",
    openHelp: "Use the address in your app. Open the service to test sign-in.",
    lan: "Hub via home network (LAN)",
    remote: "Hub via remote access",
    unknownRoute: "Hub route unknown",
    checkConnection: "Check route",
    checking: "Checking route…",
    configured: "Route configured. Service availability and sign-in are unverified.",
    unverified: "No confirmed route on this connection.",
    recheckAccess: "Could not confirm app access. Refresh the Hub or try again.",
    refreshAccess: "App access is no longer confirmed. Refresh the Hub.",
    offline: "Offline. Reconnect and try again.",
    check: "Check again",
    ownDevice: "Open the Hub on one of your other connected devices and confirm this request in Notices.",
    askOwner: "The Owner confirms your first device: in their Hub, under Notices, they tap Confirm.",
    tellOwner: "Tell the Owner",
    tellOwnerText: "Please confirm my device “{name}”: open the Hub, go to Notices and tap Confirm.",
    unknown: "Check Notices on another device or ask the Owner.",
    deadline: "Confirm by",
    expired: "The request expired. Sign in again to start a new one.",
    unavailable: "Could not check the request. Check the connection to your home and try again.",
    connected: "Device connected.",
    homeAppsTitle: "Your apps",
    appHomeOnly: "only at home",
    appActivate: "Connect this device at home once",
    appNames: { photos: "Photos", files: "Files", vault: "Vault", media: "Media", "media-audiobooks": "Audiobooks", "media-music": "Music", "smart-home": "Smart home", documents: "Documents", mail: "Mail" },
    connecting: "Connecting this device…",
    atHome: "Connect it in your home network: join your Wi-Fi at home and tap the button. After that everything opens from everywhere.",
    atHomeButton: "Connect at home",
    fromAway: "From outside:",
    notAtHome: "This device did not reach your home network. Join your Wi-Fi at home and tap the button again.",
    reachTitle: "Ways to your services",
    homeDns: "To open apps in a browser without internet, set the DNS server for your home network (DHCP) to {ip} in your router. Then reconnect to Wi-Fi.",
    reachHome: "Home network",
    reachAway: "Internet",
    reachLast: "last request",
    reachNone: "no request since",
    reachPeople: "People and groups",
    reachOff: "off",
    reachVpnOn: "The VPN is on. Its devices connect as if at home.",
    reachVpnOff: "The VPN is off.",
    reachVpnUnknown: "Could not read whether the VPN is on.",
    lastUsed: "Last used",
    passHelp: "Only for apps that can send a custom header. Choose the matching service and keep your usual app login.",
    phoneApp: "Phone app",
    phoneAppHelp: "Enter this as the server address in the {app} app. It works at home and away. It is yours alone and is shown only once.",
    phoneAppStart: "The address starts to work within {seconds} seconds.",
    copyAddress: "Copy address",
    copied: "Copied.",
    adminLoginShow: "Show admin login",
    adminLogin: "Admin login",
    adminLoginHelp: "Enter this on the app’s administration page. Keep it to yourself: it opens the app’s settings and accounts.",
    passwordShow: "Show password",
    appKeyShow: "Show key",
    loginAccount: "User name",
    loginPassword: "Password",
    loginKey: "Key",
    passwordHelp: "The setup gave your account this password. If you changed it in the app, use the new one.",
    passwordPasskeyHelp: "You sign in with your passkey. This password is for programs and devices that cannot use a passkey. If you changed it in the app, use the new one.",
    appKeyHelp: "Other programs and devices use this key to reach the app. You do not sign in with it.",
    loginGone: "It disappears after five minutes, or when you leave this page.",
    firstAccount: "Create your account",
    firstAccountHelp: "Install this app’s browser extension in this browser, on a computer. Open the app once and sign in if it asks. Then open your one-time link. The app makes you its administrator and shows you a recovery kit: keep it safe, nobody can replace it. The link stays here for five minutes or until you leave this page. After that, get a new one here.",
    firstAccountOpen: "Open your link",
    accountExists: "This app already has its first account. Open the app and sign in with it.",
    adminLoginCopy: "Copy",
    phoneApps: "Phone and desktop apps",
    quickConnect: "Choose Quick Connect in the app and enter its code here",
    phoneHostHelp: "Enter this as the server address in the {app} app. It works at home and away. Sign in there within 15 minutes. Every person and phone needs its own.",
    phoneHostCode: "Enter the code the app shows here",
    phoneHostOpen: "Sign in again",
    connectHint: "This device connects with your homelab passkey, because that passkey protects administration, the vault and recovery.",
    connectHintFirst: "This first device connects at once with your homelab passkey, because that passkey protects administration, the vault and recovery. Each further device is confirmed on a connected one.",
    connectFirst: "Connect this device with your passkey to open",
    lostDevices: "If you have no other device any more, your passkey connects this one from",
    withPasskey: "Connect with my passkey",
    ended: "Your homelab no longer accepts this device. It was ended there, or not used for a long time. Check again, or start over and connect it with your passkey.",
    again: "This sign-in could not be used. Connect once more with your passkey.",
    nameTaken: "This name is already in use. Choose another device name and connect again.",
    kombifyTitle: "Or sign in with kombify",
    kombifyHint: "Opens this user service for up to 1 hour with your kombify account. Administration, Vault, secrets, recovery, and native Pocket ID apps always require your homelab passkey.",
    kombifyButton: "Sign in with kombify",
    kombifyRedirecting: "Opening kombify sign-in…",
    kombifyExpired: "The kombify sign-in expired or could not be matched. Try again or use your homelab passkey.",
    kombifyUnavailable: "Sign in with kombify is not available for this service. Use your homelab passkey.",
    approvals: "Owner approvals",
    approve: "Approve",
    approved: "Approved. Your server continues now.",
    approvedAgent: "Confirmed. Your server now sets up the link to your assistant. Homelab shows whether it worked.",
    notNow: "Not now",
    declinedAgent: "Nothing changes for now, and the question does not come back by itself. You can ask for it again in Homelab, in this server’s settings under “Your assistant”.",
    declined: "Nothing was changed. The request has ended.",
    signInCancelled: "You cancelled the sign-in. Nothing was changed.",
    approveFrom: "This device connected with the passkey alone. It can approve from",
    servedAway: "Your homelab's applications now also open away from home, with the same sign-in, on devices registered at home. Applications with sign-in that you added yourself follow with their next update.",
    servedAwaySeen: "Got it",
    newRecoveryCode: "Replace the recovery code. Your current code stops working.",
    newRecoveryKey: "Replace the recovery key and code. Your current code stops working, and new recovery sets need the new key.",
    approvalFor: { replaces: "This replaces the server {1}, which is part of your homelab now.", sameServer: "It has shown that it is the same server.", otherServer: "Careful: it has not shown that it is the same server. Continue only if you are joining this server again yourself.", phonesStay: "Its phone apps go on working.", phonesEnd: "Its phone apps have to be set up again.", joinAs: "Let the server {1} join your homelab as {2}. Request code: {3}", join: "Let the server {1} join your homelab. Request code: {2}", key: "Replace the key of the server {1}. Request code: {2}", apps: "Give the server {1} its own sign-in. Request code: {2}", client: "Register the sign-in of the server {1}. Identifier: {2}", kombifyOn: "Allow signing in to apps with a kombify account at {1}. Key: {2}", kombifyOff: "Turn off signing in to this homelab with kombify accounts. The agents’ access stays.", agentsLinked: "Your assistant may act for you on this server and use its apps as you, also apps you add later. In the apps it may: {1}. {2} linked people reach this server through their own accounts. Code: {3}", agents: "Your assistant may act for you on this server and use its apps as you, also apps you add later. In the apps it may: {1}. Code: {3}", may: { "photos-overview": "see albums and numbers in your photos", "files-change": "read and change files in your cloud storage", "documents-read": "read your documents", "media-read": "see your films and music", "code-read": "read your code projects", "hosting-read": "see the apps you run yourself" }, every: "all members", only: "only {1}", at: "at", for: "for", ends: "ends" },
    installHint: "On iPhone and iPad, add the Hub to your Home Screen (Share, then Add to Home Screen) so it keeps this device's key and can show notifications.",
    connectTitle: "Connect this device",
    setupBefore: "Adding a phone or laptop? Names on your own domain or kombify.me open this Hub directly. Connect each device here to reach your private apps. For names that work only at home, first ",
    setupLink: "open second-device setup",
    setupAfter: ". It shows the home address and the two steps that each device needs.",
    deviceName: "Device name",
    thisDevice: "This device:",
    refresh: "Refresh",
    renew: "Renew now",
    renewed: "Renewed.",
    push: "Turn on notifications",
    devices: "Devices",
    notices: "Notices",
    appsTitle: "Apps away from home",
    service: "Service",
    appName: "App name",
    createPass: "Create app pass",
    passHeader: "Add this header in the app (shown once)",
    passCreated: "App pass created. Enter it in the app now; it is shown only once.",
    self: "this device",
    revoked: "revoked",
    waiting: "waiting",
    until: "until",
    revoke: "Revoke",
    undo: "Undo",
    confirm: "Confirm",
    noticePending: "Waiting:",
    noticePasskey: "Connected with the Owner passkey:",
    noticeHome: "Connected at home:",
    opening: "Opening",
    notReady: "The Hub is not ready on this server yet.",
    requestFailed: "Request failed:",
    notConnected: "This device is not connected yet.",
    signInMismatch: "The sign-in could not be matched to this device. Try again.",
    passkeyConfirmed: "Your passkey is confirmed; this device stays connected.",
    otherConfirmed: "The other device is confirmed.",
    unknownStep: "This sign-in step is not known. Try again.",
    connectedOthers: "This device is connected. Your other devices and the Owner were told and can undo it within 24 hours.",
    notYourService: "This link does not lead to a service of your homelab.",
    noWebPush: "This browser cannot receive notifications. On iPhone and iPad, add the Hub to the Home Screen first.",
    noPushServer: "This server does not send notifications yet.",
    pushBlocked: "Notifications are blocked for the Hub. Allow them in your browser settings.",
    pushOn: "Notifications are on for this device.",
    wrong: "Something went wrong. Try again.",
    deviceLimit: "There is no room for another device. Revoke a device you no longer use first.",
    undoWindow: "This device is new. In its first 24 hours it can change only itself. Use an older device or ask the Owner.",
    wrongAddress: "This address of the Hub cannot sign you in. Open the Hub at the address you got when you set up your homelab.",
    noNewDevices: "This server does not take new devices yet. Whoever runs the homelab has to finish its setup first.",
    tooMany: "Too many attempts right now. Wait a moment and try again.",
    gone: "This is no longer there, or its time has run out. Refresh the Hub.",
    alreadyAnswered: "This was already answered on one of your devices. That answer stands.",
    tryLater: "Your homelab cannot answer right now. Try again shortly.",
  },
  de: {
    restart: "Neu beginnen",
    denied: "Diese Anfrage konnte nicht bestätigt werden. Prüfe ihren Status auf dem anderen Gerät oder frage den Owner.",
    checkLater: "Noch keine Bestätigung. Prüfe erneut oder frage den Owner.",
    open: "Dienst öffnen",
    openHelp: "Nutze die Adresse in deiner App. Öffne den Dienst, um die Anmeldung zu testen.",
    lan: "Hub über das Heimnetz (LAN)",
    remote: "Hub über den Fernzugang",
    unknownRoute: "Hub-Verbindung unbekannt",
    checkConnection: "Zugang prüfen",
    checking: "Zugang wird geprüft…",
    configured: "Zugang eingerichtet. Erreichbarkeit und Anmeldung sind ungeprüft.",
    unverified: "Kein bestätigter Zugang über diese Verbindung.",
    recheckAccess: "App-Zugriff nicht bestätigt. Aktualisiere den Hub oder versuche es erneut.",
    refreshAccess: "App-Zugriff nicht mehr bestätigt. Aktualisiere den Hub.",
    offline: "Offline. Verbinde dich erneut und versuche es noch einmal.",
    check: "Erneut prüfen",
    ownDevice: "Öffne den Hub auf einem deiner anderen verbundenen Geräte und bestätige die Anfrage unter „Hinweise“.",
    askOwner: "Der Owner bestätigt dein erstes Gerät: im eigenen Hub unter „Hinweise“ auf „Bestätigen“ tippen.",
    tellOwner: "Owner benachrichtigen",
    tellOwnerText: "Bitte bestätige mein Gerät „{name}“: Hub öffnen, zu „Hinweise“ gehen und auf „Bestätigen“ tippen.",
    unknown: "Prüfe „Hinweise“ auf einem anderen Gerät oder frage den Owner.",
    deadline: "Bestätigen bis",
    expired: "Die Anfrage ist abgelaufen. Melde dich für eine neue Anfrage erneut an.",
    unavailable: "Die Anfrage konnte nicht geprüft werden. Prüfe die Verbindung nach Hause und versuche es erneut.",
    connected: "Gerät verbunden.",
    homeAppsTitle: "Deine Apps",
    appHomeOnly: "nur zuhause",
    appActivate: "Verbinde dieses Gerät einmal zuhause",
    appNames: { photos: "Fotos", files: "Dateien", vault: "Tresor", media: "Medien", "media-audiobooks": "Hörbücher", "media-music": "Musik", "smart-home": "Smart Home", documents: "Dokumente", mail: "E-Mail" },
    connecting: "Dein Gerät wird verbunden …",
    atHome: "Verbinde es im Heimnetz: Geh zuhause ins WLAN und tippe auf den Knopf. Danach geht alles von überall auf.",
    atHomeButton: "Zuhause verbinden",
    fromAway: "Von unterwegs:",
    notAtHome: "Dieses Gerät hat dein Heimnetz nicht erreicht. Geh zuhause ins WLAN und tippe noch einmal auf den Knopf.",
    reachTitle: "Wege zu deinen Diensten",
    homeDns: "Damit Apps im Browser ohne Internet öffnen, stelle im Router für das Heimnetz (DHCP) {ip} als DNS-Server ein. Verbinde dich danach erneut mit dem WLAN.",
    reachHome: "Heimnetz",
    reachAway: "Internet",
    reachLast: "letzte Anfrage",
    reachNone: "keine Anfrage seit",
    reachPeople: "Personen und Gruppen",
    reachOff: "aus",
    reachVpnOn: "Das VPN ist an. Seine Geräte verbinden sich wie zuhause.",
    reachVpnOff: "Das VPN ist aus.",
    reachVpnUnknown: "Ob das VPN an ist, ließ sich nicht lesen.",
    lastUsed: "Zuletzt genutzt",
    passHelp: "Nur für Apps mit eigenen HTTP-Headern. Wähle den passenden Dienst. Deine übliche App-Anmeldung bleibt erforderlich, falls der Dienst sie verlangt.",
    phoneApp: "Handy-App",
    phoneAppHelp: "Trage das in der {app}-App als Serveradresse ein. Sie gilt zuhause und unterwegs. Sie gehört nur dir und wird nur einmal gezeigt.",
    phoneAppStart: "Die Adresse gilt in spätestens {seconds} Sekunden.",
    copyAddress: "Adresse kopieren",
    copied: "Kopiert.",
    adminLoginShow: "Admin-Zugang zeigen",
    adminLogin: "Admin-Zugang",
    adminLoginHelp: "Gib das auf der Admin-Seite der App ein. Behalte es für dich: Es öffnet die Einstellungen und Konten der App.",
    passwordShow: "Passwort zeigen",
    appKeyShow: "Schlüssel zeigen",
    loginAccount: "Benutzername",
    loginPassword: "Passwort",
    loginKey: "Schlüssel",
    passwordHelp: "Dieses Passwort hat die Einrichtung deinem Konto gegeben. Hast du es in der App geändert, gilt deins.",
    passwordPasskeyHelp: "Du meldest dich mit deinem Passkey an. Dieses Passwort ist für Programme und Geräte, die keinen Passkey nutzen können. Hast du es in der App geändert, gilt deins.",
    appKeyHelp: "Mit diesem Schlüssel erreichen andere Programme und Geräte die App. Du selbst meldest dich nicht damit an.",
    loginGone: "Es verschwindet nach fünf Minuten oder wenn du diese Seite verlässt.",
    firstAccount: "Konto anlegen",
    firstAccountHelp: "Installiere die Browser-Erweiterung dieser App in diesem Browser, an einem Computer. Öffne die App einmal und melde dich an, falls sie fragt. Öffne dann deinen Einmal-Link. Die App macht dich zum Administrator und zeigt dir ein Wiederherstellungs-Kit: Bewahre es gut auf, niemand kann es ersetzen. Der Link bleibt fünf Minuten hier, oder bis du diese Seite verlässt. Danach holst du dir hier einen neuen.",
    firstAccountOpen: "Link öffnen",
    accountExists: "Diese App hat schon ihr erstes Konto. Öffne die App und melde dich damit an.",
    adminLoginCopy: "Kopieren",
    phoneApps: "Apps auf Handy und Computer",
    quickConnect: "Wähle in der App Quick Connect und gib ihren Code hier ein",
    phoneHostHelp: "Trage das in der {app}-App als Serveradresse ein. Sie gilt zuhause und unterwegs. Melde dich dort innerhalb von 15 Minuten an. Jede Person und jedes Handy braucht eine eigene.",
    phoneHostCode: "Gib den Code aus der App hier ein",
    phoneHostOpen: "Neu anmelden",
    connectHint: "Dieses Gerät verbindet sich mit deinem Homelab-Passkey, weil dieser Passkey Verwaltung, Tresor und Wiederherstellung schützt.",
    connectHintFirst: "Dieses erste Gerät verbindet sich sofort mit deinem Homelab-Passkey, weil dieser Passkey Verwaltung, Tresor und Wiederherstellung schützt. Jedes weitere Gerät bestätigst du auf einem verbundenen.",
    connectFirst: "Verbinde dieses Gerät mit deinem Passkey und öffne",
    lostDevices: "Hast du kein anderes Gerät mehr, verbindet dein Passkey dieses hier ab",
    withPasskey: "Mit meinem Passkey verbinden",
    ended: "Dein Homelab nimmt dieses Gerät nicht mehr an. Es wurde dort beendet oder lange nicht genutzt. Prüfe erneut oder beginne neu und verbinde es mit deinem Passkey.",
    again: "Diese Anmeldung ließ sich nicht verwenden. Verbinde dich noch einmal mit deinem Passkey.",
    nameTaken: "Dieser Name ist schon vergeben. Wähle einen anderen Gerätenamen und verbinde dich erneut.",
    kombifyTitle: "Oder mit kombify anmelden",
    kombifyHint: "Öffnet diesen Nutzerdienst für bis zu 1 Stunde mit deinem kombify-Konto. Administration, Vault, Secrets, Wiederherstellung und native Pocket-ID-Apps verlangen immer den Homelab-Passkey.",
    kombifyButton: "Mit kombify anmelden",
    kombifyRedirecting: "kombify-Anmeldung wird geöffnet…",
    kombifyExpired: "Die kombify-Anmeldung ist abgelaufen oder konnte nicht zugeordnet werden. Versuche es erneut oder nutze den Homelab-Passkey.",
    kombifyUnavailable: "Die Anmeldung mit kombify ist für diesen Dienst nicht verfügbar. Nutze den Homelab-Passkey.",
    approvals: "Freigaben des Owners",
    approve: "Freigeben",
    approved: "Freigegeben. Dein Server macht jetzt weiter.",
    approvedAgent: "Bestätigt. Dein Server richtet jetzt die Verbindung zu deinem Assistenten ein. Homelab zeigt, ob es geklappt hat.",
    notNow: "Jetzt nicht",
    declinedAgent: "Vorerst ändert sich nichts, und die Frage kommt nicht von selbst wieder. Du kannst sie in Homelab neu stellen, in den Einstellungen dieses Servers unter „Dein Assistent“.",
    declined: "Es wurde nichts geändert. Die Anfrage ist beendet.",
    signInCancelled: "Du hast die Anmeldung abgebrochen. Es wurde nichts geändert.",
    approveFrom: "Dieses Gerät hat sich nur mit dem Passkey verbunden. Es kann freigeben ab",
    servedAway: "Die Anwendungen deines Homelabs öffnen sich jetzt auch unterwegs, mit derselben Anmeldung und auf Geräten, die zu Hause registriert sind. Selbst hinzugefügte Anwendungen mit Anmeldung folgen mit ihrem nächsten Update.",
    servedAwaySeen: "Verstanden",
    newRecoveryCode: "Wiederherstellungscode ersetzen. Dein bisheriger Code gilt dann nicht mehr.",
    newRecoveryKey: "Wiederherstellungsschlüssel und -code ersetzen. Dein bisheriger Code gilt dann nicht mehr, neue Sicherungen brauchen den neuen Schlüssel.",
    approvalFor: { replaces: "Er ersetzt den Server {1}, der jetzt zu deinem Homelab gehört.", sameServer: "Er hat sich als derselbe Server ausgewiesen.", otherServer: "Achtung: Er hat sich nicht als derselbe Server ausgewiesen. Mach nur weiter, wenn du diesen Server gerade selbst neu aufnimmst.", phonesStay: "Seine Handy-Apps funktionieren weiter.", phonesEnd: "Seine Handy-Apps müssen neu eingerichtet werden.", joinAs: "Den Server {1} als {2} in dein Homelab aufnehmen. Anfragecode: {3}", join: "Den Server {1} in dein Homelab aufnehmen. Anfragecode: {2}", key: "Den Schlüssel des Servers {1} ersetzen. Anfragecode: {2}", apps: "Dem Server {1} eine eigene Anmeldung geben. Anfragecode: {2}", client: "Die Anmeldung des Servers {1} registrieren. Kennung: {2}", kombifyOn: "Anmeldung an Apps mit einem kombify-Konto erlauben über {1}. Schlüssel: {2}", kombifyOff: "Anmeldung an diesem Homelab mit kombify-Konten ausschalten. Der Zugang der Agents bleibt.", agentsLinked: "Dein Assistent darf auf diesem Server für dich handeln und seine Apps in deinem Namen nutzen, auch Apps, die du später hinzufügst. In den Apps darf er: {1}. {2} verknüpfte Personen erreichen diesen Server über ihr eigenes Konto. Code: {3}", agents: "Dein Assistent darf auf diesem Server für dich handeln und seine Apps in deinem Namen nutzen, auch Apps, die du später hinzufügst. In den Apps darf er: {1}. Code: {3}", may: { "photos-overview": "Alben und Zahlen deiner Fotos sehen", "files-change": "Dateien in deinem Cloud-Speicher lesen und ändern", "documents-read": "deine Dokumente lesen", "media-read": "deine Filme und Musik sehen", "code-read": "deine Code-Projekte lesen", "hosting-read": "die Apps sehen, die du selbst betreibst" }, every: "alle Mitglieder", only: "nur {1}", at: "unter", for: "für", ends: "endet für" },
    installHint: "Füge den Hub auf iPhone und iPad zum Home-Bildschirm hinzu (Teilen, dann „Zum Home-Bildschirm“). So behält er den Schlüssel dieses Geräts und kann Benachrichtigungen zeigen.",
    connectTitle: "Dieses Gerät verbinden",
    setupBefore: "Du willst ein Handy oder einen Laptop hinzufügen? Namen mit deiner eigenen Domain oder kombify.me öffnen diesen Hub direkt. Verbinde hier jedes Gerät, um deine privaten Apps zu erreichen. Bei Namen, die nur zuhause gelten, ",
    setupLink: "öffne zuerst die Einrichtung für weitere Geräte",
    setupAfter: ". Sie zeigt die Adresse zuhause und die zwei Schritte, die jedes Gerät braucht.",
    deviceName: "Gerätename",
    thisDevice: "Dieses Gerät:",
    refresh: "Aktualisieren",
    renew: "Jetzt erneuern",
    renewed: "Erneuert.",
    push: "Benachrichtigungen einschalten",
    devices: "Geräte",
    notices: "Hinweise",
    appsTitle: "Apps unterwegs",
    service: "Dienst",
    appName: "Name der App",
    createPass: "App-Pass erstellen",
    passHeader: "Trage diesen Header in der App ein (wird nur einmal gezeigt)",
    passCreated: "App-Pass erstellt. Trage ihn jetzt in der App ein, er wird nur einmal gezeigt.",
    self: "dieses Gerät",
    revoked: "entfernt",
    waiting: "wartet",
    until: "bis",
    revoke: "Entfernen",
    undo: "Rückgängig",
    confirm: "Bestätigen",
    noticePending: "Wartet:",
    noticePasskey: "Mit dem Owner-Passkey verbunden:",
    noticeHome: "Zuhause verbunden:",
    opening: "Wird geöffnet:",
    notReady: "Der Hub ist auf diesem Server noch nicht bereit.",
    requestFailed: "Anfrage fehlgeschlagen:",
    notConnected: "Dieses Gerät ist noch nicht verbunden.",
    signInMismatch: "Die Anmeldung passt nicht zu diesem Gerät. Versuche es noch einmal.",
    passkeyConfirmed: "Dein Passkey ist bestätigt, dieses Gerät bleibt verbunden.",
    otherConfirmed: "Das andere Gerät ist bestätigt.",
    unknownStep: "Dieser Anmeldeschritt ist unbekannt. Versuche es noch einmal.",
    connectedOthers: "Dieses Gerät ist verbunden. Deine anderen Geräte und der Owner wissen Bescheid und können es 24 Stunden lang rückgängig machen.",
    notYourService: "Dieser Link führt zu keinem Dienst deines Homelabs.",
    noWebPush: "Dieser Browser kann keine Benachrichtigungen empfangen. Füge den Hub auf iPhone und iPad zuerst zum Home-Bildschirm hinzu.",
    noPushServer: "Dieser Server sendet noch keine Benachrichtigungen.",
    pushBlocked: "Benachrichtigungen sind für den Hub gesperrt. Erlaube sie in den Einstellungen deines Browsers.",
    pushOn: "Benachrichtigungen sind auf diesem Gerät an.",
    wrong: "Etwas ist schiefgegangen. Versuche es noch einmal.",
    deviceLimit: "Für ein weiteres Gerät ist kein Platz. Entferne zuerst ein Gerät, das du nicht mehr nutzt.",
    undoWindow: "Dieses Gerät ist neu. In den ersten 24 Stunden kann es nur sich selbst ändern. Nutze ein älteres Gerät oder frage den Owner.",
    wrongAddress: "Unter dieser Adresse kann dich der Hub nicht anmelden. Öffne den Hub unter der Adresse, die du beim Einrichten deines Homelabs bekommen hast.",
    noNewDevices: "Dieser Server nimmt noch keine neuen Geräte an. Wer das Homelab betreibt, muss zuerst die Einrichtung abschließen.",
    tooMany: "Gerade gibt es zu viele Versuche. Warte kurz und versuche es noch einmal.",
    gone: "Das gibt es nicht mehr oder die Zeit dafür ist abgelaufen. Aktualisiere den Hub.",
    alreadyAnswered: "Das wurde schon auf einem deiner Geräte beantwortet. Diese Antwort gilt.",
    tryLater: "Dein Homelab kann gerade nicht antworten. Versuche es gleich noch einmal.",
  },
  fr: {
    restart: "Recommencer",
    denied: "Confirmation impossible. Vérifiez la demande sur l’autre appareil ou contactez le propriétaire.",
    checkLater: "En attente. Réessayez ou contactez le propriétaire.",
    open: "Ouvrir le service",
    openHelp: "Utilisez l’adresse dans votre application. Ouvrez le service pour tester la connexion.",
    lan: "Hub via le réseau domestique (LAN)",
    remote: "Hub via un accès distant",
    unknownRoute: "Accès au Hub indéterminé",
    checkConnection: "Vérifier l’accès",
    checking: "Vérification…",
    configured: "Accès configuré. La disponibilité du service et la connexion restent à vérifier.",
    unverified: "Aucun accès confirmé sur ce réseau.",
    recheckAccess: "Accès non confirmé. Actualisez le Hub ou réessayez.",
    refreshAccess: "Accès non confirmé. Actualisez le Hub.",
    offline: "Hors ligne. Reconnectez-vous et réessayez.",
    check: "Vérifier à nouveau",
    ownDevice: "Ouvrez le Hub sur un autre appareil connecté et confirmez la demande sous « Avis ».",
    askOwner: "Le propriétaire confirme votre premier appareil : dans son Hub, sous « Avis », il touche « Confirmer ».",
    tellOwner: "Prévenir le propriétaire",
    tellOwnerText: "Merci de confirmer mon appareil « {name} » : ouvrez le Hub, allez dans « Avis » et touchez « Confirmer ».",
    unknown: "Consultez « Avis » sur un autre appareil ou contactez le propriétaire.",
    deadline: "Confirmer avant le",
    expired: "La demande a expiré. Reconnectez-vous pour en créer une autre.",
    unavailable: "Vérification impossible. Vérifiez la connexion au domicile et réessayez.",
    connected: "Appareil connecté.",
    homeAppsTitle: "Vos applications",
    appHomeOnly: "seulement à la maison",
    appActivate: "Connectez cet appareil une fois à la maison",
    appNames: { photos: "Photos", files: "Fichiers", vault: "Coffre", media: "Médias", "media-audiobooks": "Livres audio", "media-music": "Musique", "smart-home": "Maison connectée", documents: "Documents", mail: "E-mail" },
    connecting: "Connexion de cet appareil…",
    atHome: "Connectez-le sur votre réseau domestique : rejoignez votre Wi-Fi à la maison et touchez le bouton. Ensuite, tout s’ouvre de partout.",
    atHomeButton: "Connecter à la maison",
    fromAway: "De l’extérieur :",
    notAtHome: "Cet appareil n’a pas atteint votre réseau domestique. Rejoignez votre Wi-Fi à la maison et touchez à nouveau le bouton.",
    reachTitle: "Accès à vos services",
    homeDns: "Pour ouvrir les applications dans un navigateur sans Internet, indiquez {ip} comme serveur DNS du réseau local (DHCP) dans le routeur. Reconnectez-vous ensuite au Wi-Fi.",
    reachHome: "Réseau de la maison",
    reachAway: "Internet",
    reachLast: "dernière requête",
    reachNone: "aucune requête depuis le",
    reachPeople: "Personnes et groupes",
    reachOff: "désactivé",
    reachVpnOn: "Le VPN est activé. Ses appareils se connectent comme à la maison.",
    reachVpnOff: "Le VPN est désactivé.",
    reachVpnUnknown: "Impossible de lire si le VPN est activé.",
    lastUsed: "Dernière utilisation",
    passHelp: "Pour les applications acceptant un en-tête personnalisé. Sélectionnez le service et conservez votre connexion habituelle.",
    phoneApp: "Application mobile",
    phoneAppHelp: "Saisissez ceci comme adresse du serveur dans l’application {app}. Elle fonctionne à la maison et ailleurs. Elle n’est que pour vous et ne s’affiche qu’une fois.",
    phoneAppStart: "L’adresse fonctionne d’ici {seconds} secondes au plus.",
    copyAddress: "Copier l’adresse",
    copied: "Copiée.",
    adminLoginShow: "Afficher l’accès admin",
    adminLogin: "Accès admin",
    adminLoginHelp: "Saisissez ceci sur la page d’administration de l’application. Gardez-le pour vous : il ouvre ses réglages et ses comptes.",
    passwordShow: "Afficher le mot de passe",
    appKeyShow: "Afficher la clé",
    loginAccount: "Nom d’utilisateur",
    loginPassword: "Mot de passe",
    loginKey: "Clé",
    passwordHelp: "L’installation a donné ce mot de passe à votre compte. Si vous l’avez changé dans l’application, c’est le vôtre qui compte.",
    passwordPasskeyHelp: "Vous vous connectez avec votre clé d’accès. Ce mot de passe sert aux programmes et appareils qui ne peuvent pas l’utiliser. Si vous l’avez changé dans l’application, c’est le vôtre qui compte.",
    appKeyHelp: "D’autres programmes et appareils utilisent cette clé pour accéder à l’application. Vous ne vous connectez pas avec.",
    loginGone: "Il disparaît au bout de cinq minutes ou quand vous quittez cette page.",
    firstAccount: "Créer votre compte",
    firstAccountHelp: "Installez l’extension de cette application dans ce navigateur, sur un ordinateur. Ouvrez l’application une fois et connectez-vous si elle le demande. Ouvrez ensuite votre lien à usage unique. L’application vous nomme administrateur et vous montre un kit de récupération : gardez-le en lieu sûr, personne ne peut le remplacer. Le lien reste ici cinq minutes, ou jusqu’à ce que vous quittiez cette page. Ensuite, demandez-en un nouveau ici.",
    firstAccountOpen: "Ouvrir votre lien",
    accountExists: "Cette application a déjà son premier compte. Ouvrez-la et connectez-vous avec ce compte.",
    adminLoginCopy: "Copier",
    phoneApps: "Applications sur téléphone et ordinateur",
    quickConnect: "Choisissez Quick Connect dans l’application et saisissez son code ici",
    phoneHostHelp: "Saisissez ceci comme adresse du serveur dans l’application {app}. Elle fonctionne à la maison et ailleurs. Connectez-vous-y dans les 15 minutes. Chaque personne et chaque téléphone a besoin de la sienne.",
    phoneHostCode: "Saisissez ici le code affiché par l’application",
    phoneHostOpen: "Se reconnecter",
    connectHint: "Cet appareil se connecte avec la clé d’accès de votre homelab, car cette clé protège l’administration, le coffre et la récupération.",
    connectHintFirst: "Ce premier appareil se connecte aussitôt avec la clé d’accès de votre homelab, car cette clé protège l’administration, le coffre et la récupération. Chaque autre appareil est confirmé sur un appareil connecté.",
    connectFirst: "Connectez cet appareil avec votre clé d’accès pour ouvrir",
    lostDevices: "Si vous n’avez plus d’autre appareil, votre clé d’accès connecte celui-ci à partir du",
    withPasskey: "Se connecter avec ma clé d’accès",
    ended: "Votre homelab n’accepte plus cet appareil. Il y a été retiré ou n’a pas servi depuis longtemps. Vérifiez à nouveau, ou recommencez et connectez-le avec votre clé d’accès.",
    again: "Cette connexion n’a pas pu être utilisée. Connectez-vous encore une fois avec votre clé d’accès.",
    nameTaken: "Ce nom est déjà utilisé. Choisissez un autre nom d’appareil et reconnectez-vous.",
    kombifyTitle: "Ou se connecter avec kombify",
    kombifyHint: "Ouvre ce service utilisateur pendant 1 heure maximum avec votre compte kombify. L’administration, le coffre, les secrets, la récupération et les applications Pocket ID natives exigent toujours la clé d’accès du homelab.",
    kombifyButton: "Se connecter avec kombify",
    kombifyRedirecting: "Ouverture de la connexion kombify…",
    kombifyExpired: "La connexion kombify a expiré ou n’a pas pu être associée. Réessayez ou utilisez la clé d’accès du homelab.",
    kombifyUnavailable: "La connexion avec kombify n’est pas disponible pour ce service. Utilisez la clé d’accès du homelab.",
    approvals: "Approbations du propriétaire",
    approve: "Approuver",
    approved: "Approuvé. Votre serveur continue maintenant.",
    approvedAgent: "Confirmé. Votre serveur établit maintenant la connexion avec votre assistant. Homelab indique si elle a réussi.",
    notNow: "Pas maintenant",
    declinedAgent: "Rien ne change pour l’instant et la question ne revient pas d’elle-même. Vous pouvez la poser à nouveau dans Homelab, dans les réglages de ce serveur, sous « Votre assistant ».",
    declined: "Rien n’a été modifié. La demande est terminée.",
    signInCancelled: "Vous avez annulé la connexion. Rien n’a été modifié.",
    approveFrom: "Cet appareil s’est connecté avec la seule clé d’accès. Il peut approuver à partir du",
    servedAway: "Les applications de votre homelab s’ouvrent maintenant aussi hors de chez vous, avec la même connexion, sur les appareils enregistrés à la maison. Les applications avec connexion que vous avez ajoutées vous-même suivent à leur prochaine mise à jour.",
    servedAwaySeen: "Compris",
    newRecoveryCode: "Remplacer le code de récupération. Le code actuel ne fonctionnera plus.",
    newRecoveryKey: "Remplacer la clé et le code de récupération. Le code actuel ne fonctionnera plus et les nouvelles sauvegardes exigeront la nouvelle clé.",
    approvalFor: { replaces: "Il remplace le serveur {1}, qui fait actuellement partie de votre homelab.", sameServer: "Il a prouvé qu’il s’agit du même serveur.", otherServer: "Attention : il n’a pas prouvé qu’il s’agit du même serveur. Continuez seulement si vous êtes en train d’ajouter à nouveau ce serveur.", phonesStay: "Ses applications mobiles continuent de fonctionner.", phonesEnd: "Ses applications mobiles doivent être configurées à nouveau.", joinAs: "Ajouter le serveur {1} à votre homelab sous {2}. Code de la demande : {3}", join: "Ajouter le serveur {1} à votre homelab. Code de la demande : {2}", key: "Remplacer la clé du serveur {1}. Code de la demande : {2}", apps: "Donner au serveur {1} sa propre connexion. Code de la demande : {2}", client: "Enregistrer la connexion du serveur {1}. Identifiant : {2}", kombifyOn: "Autoriser la connexion aux applications avec un compte kombify via {1}. Clé : {2}", kombifyOff: "Désactiver la connexion à ce homelab avec un compte kombify. L’accès des agents reste actif.", agentsLinked: "Votre assistant peut agir pour vous sur ce serveur et utiliser ses applications en votre nom, y compris celles que vous ajouterez plus tard. Dans les applications, il peut : {1}. {2} personnes liées accèdent à ce serveur avec leur propre compte. Code : {3}", agents: "Votre assistant peut agir pour vous sur ce serveur et utiliser ses applications en votre nom, y compris celles que vous ajouterez plus tard. Dans les applications, il peut : {1}. Code : {3}", may: { "photos-overview": "voir les albums et les chiffres de vos photos", "files-change": "lire et modifier les fichiers de votre espace de stockage", "documents-read": "lire vos documents", "media-read": "voir vos films et votre musique", "code-read": "lire vos projets de code", "hosting-read": "voir les applications que vous hébergez vous-même" }, every: "tous les membres", only: "seulement {1}", at: "sous", for: "pour", ends: "prend fin pour" },
    installHint: "Sur iPhone et iPad, ajoutez le Hub à l’écran d’accueil (Partager, puis Sur l’écran d’accueil) pour qu’il garde la clé de cet appareil et puisse afficher des notifications.",
    connectTitle: "Connecter cet appareil",
    setupBefore: "Vous ajoutez un téléphone ou un ordinateur ? Les noms de votre propre domaine ou de kombify.me ouvrent directement ce Hub. Connectez ici chaque appareil pour accéder à vos applications privées. Pour les noms valables seulement à la maison, ",
    setupLink: "ouvrez d’abord la configuration des autres appareils",
    setupAfter: ". Elle montre l’adresse à la maison et les deux étapes nécessaires sur chaque appareil.",
    deviceName: "Nom de l’appareil",
    thisDevice: "Cet appareil :",
    refresh: "Actualiser",
    renew: "Renouveler maintenant",
    renewed: "Renouvelé.",
    push: "Activer les notifications",
    devices: "Appareils",
    notices: "Avis",
    appsTitle: "Applications hors de la maison",
    service: "Service",
    appName: "Nom de l’application",
    createPass: "Créer un pass d’application",
    passHeader: "Ajoutez cet en-tête dans l’application (affiché une seule fois)",
    passCreated: "Pass d’application créé. Saisissez-le maintenant dans l’application, il n’est affiché qu’une fois.",
    self: "cet appareil",
    revoked: "retiré",
    waiting: "en attente",
    until: "jusqu’au",
    revoke: "Retirer",
    undo: "Annuler",
    confirm: "Confirmer",
    noticePending: "En attente :",
    noticePasskey: "Connecté avec la clé d’accès du propriétaire :",
    noticeHome: "Connecté à la maison :",
    opening: "Ouverture de",
    notReady: "Le Hub n’est pas encore prêt sur ce serveur.",
    requestFailed: "Échec de la demande :",
    notConnected: "Cet appareil n’est pas encore connecté.",
    signInMismatch: "La connexion ne correspond pas à cet appareil. Réessayez.",
    passkeyConfirmed: "Votre clé d’accès est confirmée ; cet appareil reste connecté.",
    otherConfirmed: "L’autre appareil est confirmé.",
    unknownStep: "Cette étape de connexion est inconnue. Réessayez.",
    connectedOthers: "Cet appareil est connecté. Vos autres appareils et le propriétaire ont été prévenus et peuvent annuler pendant 24 heures.",
    notYourService: "Ce lien ne mène à aucun service de votre homelab.",
    noWebPush: "Ce navigateur ne peut pas recevoir de notifications. Sur iPhone et iPad, ajoutez d’abord le Hub à l’écran d’accueil.",
    noPushServer: "Ce serveur n’envoie pas encore de notifications.",
    pushBlocked: "Les notifications sont bloquées pour le Hub. Autorisez-les dans les réglages du navigateur.",
    pushOn: "Les notifications sont activées sur cet appareil.",
    wrong: "Une erreur s’est produite. Réessayez.",
    deviceLimit: "Il n’y a plus de place pour un autre appareil. Retirez d’abord un appareil que vous n’utilisez plus.",
    undoWindow: "Cet appareil est nouveau. Pendant ses premières 24 heures, il ne peut modifier que lui-même. Utilisez un appareil plus ancien ou demandez au propriétaire.",
    wrongAddress: "Le Hub ne peut pas vous connecter à cette adresse. Ouvrez le Hub à l’adresse reçue lors de la configuration de votre homelab.",
    noNewDevices: "Ce serveur n’accepte pas encore de nouveaux appareils. La personne qui gère le homelab doit d’abord terminer sa configuration.",
    tooMany: "Trop de tentatives pour le moment. Attendez un peu et réessayez.",
    gone: "Cet élément n’existe plus ou son délai est écoulé. Actualisez le Hub.",
    alreadyAnswered: "Une réponse a déjà été donnée sur l’un de vos appareils. C’est elle qui compte.",
    tryLater: "Votre homelab ne peut pas répondre pour le moment. Réessayez bientôt.",
  },
  es: {
    restart: "Empezar de nuevo",
    denied: "No se pudo confirmar. Revisa la solicitud en el otro dispositivo o pregunta al propietario.",
    checkLater: "Sin confirmar. Vuelve a comprobarlo o pregunta al propietario.",
    open: "Abrir servicio",
    openHelp: "Usa la dirección en tu aplicación. Abre el servicio para probar el inicio de sesión.",
    lan: "Hub por la red de casa (LAN)",
    remote: "Hub por acceso remoto",
    unknownRoute: "Ruta al Hub desconocida",
    checkConnection: "Comprobar ruta",
    checking: "Comprobando…",
    configured: "Ruta configurada. La disponibilidad y el inicio de sesión están sin verificar.",
    unverified: "No hay una ruta confirmada en esta conexión.",
    recheckAccess: "Acceso sin confirmar. Actualiza el Hub o inténtalo de nuevo.",
    refreshAccess: "No se pudo confirmar el acceso. Actualiza el Hub.",
    offline: "Sin conexión. Vuelve a conectarte e inténtalo otra vez.",
    check: "Comprobar de nuevo",
    ownDevice: "Abre el Hub en otro dispositivo conectado y confirma la solicitud en «Avisos».",
    askOwner: "El propietario confirma tu primer dispositivo: en su Hub, en «Avisos», toca «Confirmar».",
    tellOwner: "Avisar al propietario",
    tellOwnerText: "Confirma mi dispositivo «{name}», por favor: abre el Hub, ve a «Avisos» y toca «Confirmar».",
    unknown: "Revisa «Avisos» en otro dispositivo o pregunta al propietario.",
    deadline: "Confirmar antes de",
    expired: "La solicitud ha caducado. Inicia sesión para crear otra.",
    unavailable: "No se pudo comprobar. Revisa la conexión con tu hogar y vuelve a intentarlo.",
    connected: "Dispositivo conectado.",
    homeAppsTitle: "Tus apps",
    appHomeOnly: "solo en casa",
    appActivate: "Conecta este dispositivo una vez en casa",
    appNames: { photos: "Fotos", files: "Archivos", vault: "Bóveda", media: "Multimedia", "media-audiobooks": "Audiolibros", "media-music": "Música", "smart-home": "Casa inteligente", documents: "Documentos", mail: "Correo" },
    connecting: "Conectando este dispositivo…",
    atHome: "Conéctalo en la red de tu casa: únete a tu wifi en casa y toca el botón. Después todo se abre desde cualquier lugar.",
    atHomeButton: "Conectar en casa",
    fromAway: "Desde fuera:",
    notAtHome: "Este dispositivo no llegó a la red de tu casa. Únete a tu wifi en casa y toca el botón otra vez.",
    reachTitle: "Accesos a tus servicios",
    homeDns: "Para abrir las apps en el navegador sin Internet, configura {ip} como servidor DNS de la red local (DHCP) en el router. Luego vuelve a conectarte a la red wifi.",
    reachHome: "Red de casa",
    reachAway: "Internet",
    reachLast: "última solicitud",
    reachNone: "sin solicitudes desde",
    reachPeople: "Personas y grupos",
    reachOff: "desactivado",
    reachVpnOn: "La VPN está activada. Sus dispositivos se conectan como en casa.",
    reachVpnOff: "La VPN está desactivada.",
    reachVpnUnknown: "No se pudo leer si la VPN está activada.",
    lastUsed: "Último uso",
    passHelp: "Solo para aplicaciones que permiten encabezados personalizados. Elige el servicio y conserva tu inicio de sesión habitual.",
    phoneApp: "App del móvil",
    phoneAppHelp: "Escribe esto como dirección del servidor en la aplicación {app}. Funciona en casa y fuera. Es solo tuya y se muestra una sola vez.",
    phoneAppStart: "La dirección empieza a funcionar en {seconds} segundos como máximo.",
    copyAddress: "Copiar dirección",
    copied: "Copiada.",
    adminLoginShow: "Mostrar acceso de administrador",
    adminLogin: "Acceso de administrador",
    adminLoginHelp: "Introdúcelo en la página de administración de la aplicación. No lo compartas: abre sus ajustes y sus cuentas.",
    passwordShow: "Mostrar contraseña",
    appKeyShow: "Mostrar clave",
    loginAccount: "Nombre de usuario",
    loginPassword: "Contraseña",
    loginKey: "Clave",
    passwordHelp: "La instalación dio esta contraseña a tu cuenta. Si la cambiaste en la aplicación, vale la tuya.",
    passwordPasskeyHelp: "Tú inicias sesión con tu clave de acceso. Esta contraseña es para programas y dispositivos que no pueden usarla. Si la cambiaste en la aplicación, vale la tuya.",
    appKeyHelp: "Otros programas y dispositivos usan esta clave para acceder a la aplicación. Tú no inicias sesión con ella.",
    loginGone: "Desaparece a los cinco minutos o al salir de esta página.",
    firstAccount: "Crear tu cuenta",
    firstAccountHelp: "Instala la extensión de esta aplicación en este navegador, en un ordenador. Abre la aplicación una vez e inicia sesión si lo pide. Luego abre tu enlace de un solo uso. La aplicación te hace administrador y te muestra un kit de recuperación: guárdalo bien, nadie puede reemplazarlo. El enlace permanece aquí cinco minutos o hasta que salgas de esta página. Después, pide uno nuevo aquí.",
    firstAccountOpen: "Abrir tu enlace",
    accountExists: "Esta aplicación ya tiene su primera cuenta. Ábrela e inicia sesión con ella.",
    adminLoginCopy: "Copiar",
    phoneApps: "Aplicaciones en el móvil y el ordenador",
    quickConnect: "Elige Quick Connect en la aplicación y escribe su código aquí",
    phoneHostHelp: "Escribe esto como dirección del servidor en la aplicación {app}. Funciona en casa y fuera. Inicia sesión allí en 15 minutos. Cada persona y cada móvil necesita la suya.",
    phoneHostCode: "Escribe aquí el código que muestra la aplicación",
    phoneHostOpen: "Volver a iniciar sesión",
    connectHint: "Este dispositivo se conecta con la clave de acceso de tu homelab, porque esa clave protege la administración, la bóveda y la recuperación.",
    connectHintFirst: "Este primer dispositivo se conecta al momento con la clave de acceso de tu homelab, porque esa clave protege la administración, la bóveda y la recuperación. Cada dispositivo más se confirma en uno conectado.",
    connectFirst: "Conecta este dispositivo con tu clave de acceso para abrir",
    lostDevices: "Si ya no tienes otro dispositivo, tu clave de acceso conecta este a partir del",
    withPasskey: "Conectar con mi clave de acceso",
    ended: "Tu homelab ya no acepta este dispositivo. Se retiró allí o no se usó durante mucho tiempo. Compruébalo de nuevo, o empieza otra vez y conéctalo con tu clave de acceso.",
    again: "No se pudo usar este inicio de sesión. Conéctate otra vez con tu clave de acceso.",
    nameTaken: "Este nombre ya está en uso. Elige otro nombre de dispositivo y vuelve a conectarte.",
    kombifyTitle: "O inicia sesión con kombify",
    kombifyHint: "Abre este servicio de usuario hasta 1 hora con tu cuenta de kombify. La administración, Vault, los secretos, la recuperación y las apps nativas de Pocket ID siempre requieren la clave de acceso del homelab.",
    kombifyButton: "Iniciar sesión con kombify",
    kombifyRedirecting: "Abriendo el inicio de sesión de kombify…",
    kombifyExpired: "El inicio de sesión de kombify ha caducado o no se pudo asociar. Inténtalo de nuevo o usa la clave de acceso del homelab.",
    kombifyUnavailable: "El inicio de sesión con kombify no está disponible para este servicio. Usa la clave de acceso del homelab.",
    approvals: "Aprobaciones del propietario",
    approve: "Aprobar",
    approved: "Aprobado. Tu servidor continúa ahora.",
    approvedAgent: "Confirmado. Tu servidor está creando ahora la conexión con tu asistente. Homelab muestra si ha funcionado.",
    notNow: "Ahora no",
    declinedAgent: "Por ahora no cambia nada y la pregunta no vuelve por sí sola. Puedes volver a hacerla en Homelab, en los ajustes de este servidor, en «Tu asistente».",
    declined: "No se ha cambiado nada. La solicitud ha terminado.",
    signInCancelled: "Has cancelado el inicio de sesión. No se ha cambiado nada.",
    approveFrom: "Este dispositivo se conectó solo con la clave de acceso. Puede aprobar a partir del",
    servedAway: "Las aplicaciones de tu homelab ahora también se abren fuera de casa, con el mismo inicio de sesión, en los dispositivos registrados en casa. Las aplicaciones con inicio de sesión que añadiste tú se abrirán con su próxima actualización.",
    servedAwaySeen: "Entendido",
    newRecoveryCode: "Sustituir el código de recuperación. El código actual dejará de funcionar.",
    newRecoveryKey: "Sustituir la clave y el código de recuperación. El código actual dejará de funcionar y las copias nuevas necesitarán la clave nueva.",
    approvalFor: { replaces: "Sustituye al servidor {1}, que ahora forma parte de tu homelab.", sameServer: "Ha demostrado que es el mismo servidor.", otherServer: "Atención: no ha demostrado que es el mismo servidor. Continúa solo si tú mismo estás añadiendo de nuevo este servidor.", phonesStay: "Sus aplicaciones del móvil siguen funcionando.", phonesEnd: "Sus aplicaciones del móvil deben configurarse de nuevo.", joinAs: "Añadir el servidor {1} a tu homelab como {2}. Código de la solicitud: {3}", join: "Añadir el servidor {1} a tu homelab. Código de la solicitud: {2}", key: "Sustituir la clave del servidor {1}. Código de la solicitud: {2}", apps: "Dar al servidor {1} su propio inicio de sesión. Código de la solicitud: {2}", client: "Registrar el inicio de sesión del servidor {1}. Identificador: {2}", kombifyOn: "Permitir iniciar sesión en las aplicaciones con una cuenta de kombify en {1}. Clave: {2}", kombifyOff: "Desactivar el inicio de sesión en este homelab con cuentas de kombify. El acceso de los agentes se mantiene.", agentsLinked: "Tu asistente puede actuar por ti en este servidor y usar sus aplicaciones en tu nombre, también las que añadas más adelante. En las aplicaciones puede: {1}. {2} personas vinculadas acceden a este servidor con su propia cuenta. Código: {3}", agents: "Tu asistente puede actuar por ti en este servidor y usar sus aplicaciones en tu nombre, también las que añadas más adelante. En las aplicaciones puede: {1}. Código: {3}", may: { "photos-overview": "ver los álbumes y las cifras de tus fotos", "files-change": "leer y cambiar archivos en tu almacenamiento", "documents-read": "leer tus documentos", "media-read": "ver tus películas y tu música", "code-read": "leer tus proyectos de código", "hosting-read": "ver las aplicaciones que alojas tú" }, every: "todos los miembros", only: "solo {1}", at: "en", for: "para", ends: "termina para" },
    installHint: "En iPhone y iPad, añade el Hub a la pantalla de inicio (Compartir y luego Añadir a pantalla de inicio) para que conserve la clave de este dispositivo y pueda mostrar notificaciones.",
    connectTitle: "Conectar este dispositivo",
    setupBefore: "¿Vas a añadir un móvil o un portátil? Los nombres de tu propio dominio o de kombify.me abren este Hub directamente. Conecta aquí cada dispositivo para llegar a tus aplicaciones privadas. Con nombres que solo funcionan en casa, ",
    setupLink: "abre primero la configuración de otros dispositivos",
    setupAfter: ". Muestra la dirección de casa y los dos pasos que necesita cada dispositivo.",
    deviceName: "Nombre del dispositivo",
    thisDevice: "Este dispositivo:",
    refresh: "Actualizar",
    renew: "Renovar ahora",
    renewed: "Renovado.",
    push: "Activar notificaciones",
    devices: "Dispositivos",
    notices: "Avisos",
    appsTitle: "Aplicaciones fuera de casa",
    service: "Servicio",
    appName: "Nombre de la aplicación",
    createPass: "Crear pase de aplicación",
    passHeader: "Añade este encabezado en la aplicación (se muestra una sola vez)",
    passCreated: "Pase de aplicación creado. Escríbelo ahora en la aplicación; se muestra una sola vez.",
    self: "este dispositivo",
    revoked: "retirado",
    waiting: "en espera",
    until: "hasta el",
    revoke: "Retirar",
    undo: "Deshacer",
    confirm: "Confirmar",
    noticePending: "En espera:",
    noticePasskey: "Conectado con la clave de acceso del propietario:",
    noticeHome: "Conectado en casa:",
    opening: "Abriendo",
    notReady: "El Hub aún no está listo en este servidor.",
    requestFailed: "La solicitud ha fallado:",
    notConnected: "Este dispositivo aún no está conectado.",
    signInMismatch: "El inicio de sesión no corresponde a este dispositivo. Inténtalo de nuevo.",
    passkeyConfirmed: "Tu clave de acceso está confirmada; este dispositivo sigue conectado.",
    otherConfirmed: "El otro dispositivo está confirmado.",
    unknownStep: "Este paso de inicio de sesión no se reconoce. Inténtalo de nuevo.",
    connectedOthers: "Este dispositivo está conectado. Tus otros dispositivos y el propietario han recibido un aviso y pueden deshacerlo durante 24 horas.",
    notYourService: "Este enlace no lleva a ningún servicio de tu homelab.",
    noWebPush: "Este navegador no puede recibir notificaciones. En iPhone y iPad, añade primero el Hub a la pantalla de inicio.",
    noPushServer: "Este servidor aún no envía notificaciones.",
    pushBlocked: "Las notificaciones están bloqueadas para el Hub. Permítelas en los ajustes del navegador.",
    pushOn: "Las notificaciones están activadas en este dispositivo.",
    wrong: "Algo ha fallado. Inténtalo de nuevo.",
    deviceLimit: "No hay sitio para otro dispositivo. Retira primero uno que ya no uses.",
    undoWindow: "Este dispositivo es nuevo. En sus primeras 24 horas solo puede cambiarse a sí mismo. Usa un dispositivo más antiguo o pregunta al propietario.",
    wrongAddress: "El Hub no puede iniciar tu sesión en esta dirección. Abre el Hub en la dirección que recibiste al configurar tu homelab.",
    noNewDevices: "Este servidor aún no admite dispositivos nuevos. Quien administra el homelab debe terminar antes la configuración.",
    tooMany: "Hay demasiados intentos ahora mismo. Espera un momento e inténtalo de nuevo.",
    gone: "Esto ya no existe o su plazo ha terminado. Actualiza el Hub.",
    alreadyAnswered: "Ya se respondió en uno de tus dispositivos. Esa respuesta es la que vale.",
    tryLater: "Tu homelab no puede responder ahora mismo. Inténtalo de nuevo en un momento.",
  },
  ar: {
    restart: "البدء من جديد",
    denied: "تعذّر تأكيد الطلب. تحقّق من الجهاز الآخر أو اسأل المالك.",
    checkLater: "لم يتم التأكيد بعد. تحقّق مجددًا أو اسأل المالك.",
    open: "فتح الخدمة",
    openHelp: "استخدم العنوان في تطبيقك. افتح الخدمة لاختبار تسجيل الدخول.",
    lan: "Hub عبر الشبكة المنزلية (LAN)",
    remote: "Hub عبر الاتصال عن بُعد",
    unknownRoute: "مسار Hub غير معروف",
    checkConnection: "تحقق من المسار",
    checking: "جارٍ التحقق…",
    configured: "تم إعداد المسار. لم يتم التحقق من توفر الخدمة أو تسجيل الدخول.",
    unverified: "لا يوجد مسار مؤكد على هذا الاتصال.",
    recheckAccess: "تعذر تأكيد الوصول. حدّث Hub أو أعد المحاولة.",
    refreshAccess: "تعذر تأكيد الوصول إلى التطبيق. حدّث Hub.",
    offline: "أنت غير متصل. أعد الاتصال وحاول مجددًا.",
    check: "تحقق مجددًا",
    ownDevice: "افتح Hub على جهاز آخر متصل وأكّد الطلب ضمن «التنبيهات».",
    askOwner: "يؤكد المالك جهازك الأول: في Hub الخاص به، ضمن «التنبيهات»، يضغط «تأكيد».",
    tellOwner: "أبلغ المالك",
    tellOwnerText: "من فضلك أكّد جهازي «{name}»: افتح Hub، وانتقل إلى «التنبيهات» واضغط «تأكيد».",
    unknown: "تحقق من «التنبيهات» على جهاز آخر أو اسأل المالك.",
    deadline: "أكّد قبل",
    expired: "انتهت صلاحية الطلب. سجّل الدخول لبدء طلب جديد.",
    unavailable: "تعذّر التحقق. افحص الاتصال بالمنزل وحاول مجددًا.",
    connected: "تم توصيل الجهاز.",
    homeAppsTitle: "تطبيقاتك",
    appHomeOnly: "في المنزل فقط",
    appActivate: "وصّل هذا الجهاز مرة واحدة في المنزل",
    appNames: { photos: "الصور", files: "الملفات", vault: "الخزنة", media: "الوسائط", "media-audiobooks": "الكتب الصوتية", "media-music": "الموسيقى", "smart-home": "المنزل الذكي", documents: "المستندات", mail: "البريد" },
    connecting: "جارٍ توصيل هذا الجهاز…",
    atHome: "وصّله داخل شبكة منزلك: اتصل بشبكة Wi-Fi في المنزل واضغط الزر. بعد ذلك يُفتح كل شيء من أي مكان.",
    atHomeButton: "الاتصال في المنزل",
    fromAway: "من الخارج:",
    notAtHome: "لم يصل هذا الجهاز إلى شبكة منزلك. اتصل بشبكة Wi-Fi في المنزل واضغط الزر مرة أخرى.",
    reachTitle: "طرق الوصول إلى خدماتك",
    homeDns: "لفتح التطبيقات في المتصفح دون إنترنت، اضبط خادم DNS للشبكة المنزلية (DHCP) في جهاز التوجيه على {ip}. ثم أعد الاتصال بشبكة Wi-Fi.",
    reachHome: "شبكة المنزل",
    reachAway: "الإنترنت",
    reachLast: "آخر طلب",
    reachNone: "لا طلبات منذ",
    reachPeople: "الأشخاص والمجموعات",
    reachOff: "متوقف",
    reachVpnOn: "شبكة VPN مفعّلة. تتصل أجهزتها كما لو كانت في المنزل.",
    reachVpnOff: "شبكة VPN متوقفة.",
    reachVpnUnknown: "تعذّرت قراءة حالة شبكة VPN.",
    lastUsed: "آخر استخدام",
    passHelp: "للتطبيقات التي تدعم ترويسة مخصصة فقط. اختر الخدمة واحتفظ بتسجيل الدخول المعتاد.",
    phoneApp: "تطبيق الهاتف",
    phoneAppHelp: "أدخل هذا كعنوان الخادم في تطبيق {app}. يعمل في المنزل وخارجه. إنه لك وحدك ويظهر مرة واحدة فقط.",
    phoneAppStart: "يبدأ العنوان في العمل خلال {seconds} ثانية.",
    copyAddress: "نسخ العنوان",
    copied: "تم النسخ.",
    adminLoginShow: "إظهار دخول المدير",
    adminLogin: "دخول المدير",
    adminLoginHelp: "أدخل هذا في صفحة إدارة التطبيق. احتفظ به لنفسك: فهو يفتح إعدادات التطبيق وحساباته.",
    passwordShow: "إظهار كلمة المرور",
    appKeyShow: "إظهار المفتاح",
    loginAccount: "اسم المستخدم",
    loginPassword: "كلمة المرور",
    loginKey: "المفتاح",
    passwordHelp: "أعطى الإعداد حسابك كلمة المرور هذه. إذا غيّرتها في التطبيق، فكلمتك هي الصالحة.",
    passwordPasskeyHelp: "تسجّل الدخول بمفتاح المرور. كلمة المرور هذه للبرامج والأجهزة التي لا يمكنها استخدام مفتاح المرور. إذا غيّرتها في التطبيق، فكلمتك هي الصالحة.",
    appKeyHelp: "تستخدم البرامج والأجهزة الأخرى هذا المفتاح للوصول إلى التطبيق. أنت لا تسجّل الدخول به.",
    loginGone: "يختفي بعد خمس دقائق أو عند مغادرة هذه الصفحة.",
    firstAccount: "إنشاء حسابك",
    firstAccountHelp: "ثبّت إضافة هذا التطبيق في هذا المتصفح على جهاز كمبيوتر. افتح التطبيق مرة واحدة وسجّل الدخول إذا طُلب منك ذلك. ثم افتح رابطك الذي يُستخدم مرة واحدة. يجعلك التطبيق مديرًا ويعرض لك حزمة استرداد: احفظها جيدًا، فلا أحد يستطيع استبدالها. يبقى الرابط هنا خمس دقائق أو حتى تغادر هذه الصفحة. بعد ذلك احصل على رابط جديد هنا.",
    firstAccountOpen: "افتح رابطك",
    accountExists: "لهذا التطبيق حسابه الأول بالفعل. افتح التطبيق وسجّل الدخول به.",
    adminLoginCopy: "نسخ",
    phoneApps: "تطبيقات الهاتف والكمبيوتر",
    quickConnect: "اختر Quick Connect في التطبيق وأدخل رمزه هنا",
    phoneHostHelp: "أدخل هذا كعنوان الخادم في تطبيق {app}. يعمل في المنزل وخارجه. سجّل الدخول هناك خلال 15 دقيقة. يحتاج كل شخص وكل هاتف إلى عنوان خاص به.",
    phoneHostCode: "أدخل هنا الرمز الذي يعرضه التطبيق",
    phoneHostOpen: "تسجيل الدخول من جديد",
    connectHint: "يتصل هذا الجهاز بمفتاح مرور homelab، لأن هذا المفتاح يحمي الإدارة والخزنة والاستعادة.",
    connectHintFirst: "يتصل هذا الجهاز الأول فورًا بمفتاح مرور homelab، لأن هذا المفتاح يحمي الإدارة والخزنة والاستعادة. ويُؤكَّد كل جهاز آخر من جهاز متصل.",
    connectFirst: "وصّل هذا الجهاز بمفتاح مرورك لفتح",
    lostDevices: "إذا لم يعد لديك جهاز آخر، يوصل مفتاح مرورك هذا الجهاز ابتداءً من",
    withPasskey: "الاتصال بمفتاح مروري",
    ended: "لم يعد homelab يقبل هذا الجهاز. أُنهي هناك أو لم يُستخدم منذ مدة طويلة. تحقّق مجددًا، أو ابدأ من جديد ووصّله بمفتاح مرورك.",
    again: "تعذّر استخدام تسجيل الدخول هذا. اتصل مرة أخرى بمفتاح مرورك.",
    nameTaken: "هذا الاسم مستخدم بالفعل. اختر اسمًا آخر للجهاز واتصل مجددًا.",
    kombifyTitle: "أو سجّل الدخول عبر kombify",
    kombifyHint: "يفتح خدمة المستخدم هذه لمدة تصل إلى ساعة واحدة بحساب kombify. الإدارة وVault والأسرار والاستعادة وتطبيقات Pocket ID الأصلية تتطلب دائمًا مفتاح مرور homelab.",
    kombifyButton: "تسجيل الدخول عبر kombify",
    kombifyRedirecting: "جارٍ فتح تسجيل الدخول في kombify…",
    kombifyExpired: "انتهت صلاحية تسجيل الدخول عبر kombify أو تعذّرت مطابقته. حاول مجددًا أو استخدم مفتاح مرور homelab.",
    kombifyUnavailable: "تسجيل الدخول عبر kombify غير متاح لهذه الخدمة. استخدم مفتاح مرور homelab.",
    approvals: "موافقات المالك",
    approve: "موافقة",
    approved: "تمت الموافقة. يتابع خادمك الآن.",
    approvedAgent: "تم التأكيد. يُعدّ خادمك الآن الاتصال بمساعدك. يعرض Homelab ما إذا نجح ذلك.",
    notNow: "ليس الآن",
    declinedAgent: "لن يتغير شيء الآن، ولن يعود السؤال من تلقاء نفسه. يمكنك طلبه مجددًا في Homelab، في إعدادات هذا الخادم ضمن «مساعدك».",
    declined: "لم يتغير شيء. انتهى الطلب.",
    signInCancelled: "ألغيت تسجيل الدخول. لم يتغير شيء.",
    approveFrom: "اتصل هذا الجهاز بمفتاح المرور وحده. يمكنه الموافقة ابتداءً من",
    servedAway: "تفتح تطبيقات homelab الخاص بك الآن خارج المنزل أيضًا، بتسجيل الدخول نفسه وعلى الأجهزة المسجّلة في المنزل. أما التطبيقات ذات تسجيل الدخول التي أضفتها بنفسك فستفتح خارج المنزل مع تحديثها التالي.",
    servedAwaySeen: "حسنًا",
    newRecoveryCode: "استبدال رمز الاسترداد. سيتوقف رمزك الحالي عن العمل.",
    newRecoveryKey: "استبدال مفتاح الاسترداد ورمزه. سيتوقف رمزك الحالي عن العمل، وستحتاج النسخ الجديدة إلى المفتاح الجديد.",
    approvalFor: { replaces: "سيحل محل الخادم {1} الذي ينتمي حاليًا إلى Homelab.", sameServer: "أثبت أنه الخادم نفسه.", otherServer: "انتبه: لم يثبت أنه الخادم نفسه. تابع فقط إذا كنت تضيف هذا الخادم من جديد بنفسك.", phonesStay: "تستمر تطبيقات الهاتف الخاصة به في العمل.", phonesEnd: "يجب إعداد تطبيقات الهاتف الخاصة به من جديد.", joinAs: "السماح للخادم {1} بالانضمام إلى Homelab باسم {2}. رمز الطلب: {3}", join: "السماح للخادم {1} بالانضمام إلى Homelab. رمز الطلب: {2}", key: "استبدال مفتاح الخادم {1}. رمز الطلب: {2}", apps: "منح الخادم {1} تسجيل دخول خاصًا به. رمز الطلب: {2}", client: "تسجيل عميل الدخول للخادم {1}. المعرّف: {2}", kombifyOn: "السماح بتسجيل الدخول إلى التطبيقات بحساب kombify عبر {1}. المفتاح: {2}", kombifyOff: "إيقاف تسجيل الدخول إلى هذا Homelab بحسابات kombify. يبقى وصول الوكلاء.", agentsLinked: "يمكن لمساعدك التصرف نيابةً عنك على هذا الخادم واستخدام تطبيقاته باسمك، بما فيها التطبيقات التي تضيفها لاحقًا. ويمكنه في التطبيقات: {1}. عدد الأشخاص المرتبطين الذين يصلون إلى هذا الخادم بحساباتهم الخاصة: {2}. الرمز: {3}", agents: "يمكن لمساعدك التصرف نيابةً عنك على هذا الخادم واستخدام تطبيقاته باسمك، بما فيها التطبيقات التي تضيفها لاحقًا. ويمكنه في التطبيقات: {1}. الرمز: {3}", may: { "photos-overview": "رؤية ألبومات صورك وأعدادها", "files-change": "قراءة الملفات في مساحة التخزين وتغييرها", "documents-read": "قراءة مستنداتك", "media-read": "رؤية أفلامك وموسيقاك", "code-read": "قراءة مشاريعك البرمجية", "hosting-read": "رؤية التطبيقات التي تشغّلها بنفسك" }, every: "جميع الأعضاء", only: "فقط {1}", at: "على", for: "لـ", ends: "ينتهي لـ" },
    installHint: "على iPhone وiPad أضف Hub إلى الشاشة الرئيسية (مشاركة، ثم إضافة إلى الشاشة الرئيسية) كي يحتفظ بمفتاح هذا الجهاز ويستطيع عرض الإشعارات.",
    connectTitle: "توصيل هذا الجهاز",
    setupBefore: "هل تضيف هاتفًا أو حاسوبًا محمولًا؟ الأسماء على نطاقك الخاص أو kombify.me تفتح Hub هذا مباشرة. وصّل كل جهاز هنا للوصول إلى تطبيقاتك الخاصة. أما الأسماء التي تعمل في المنزل فقط، ",
    setupLink: "فافتح أولًا إعداد الأجهزة الأخرى",
    setupAfter: ". يعرض عنوان المنزل والخطوتين اللتين يحتاج إليهما كل جهاز.",
    deviceName: "اسم الجهاز",
    thisDevice: "هذا الجهاز:",
    refresh: "تحديث",
    renew: "تجديد الآن",
    renewed: "تم التجديد.",
    push: "تشغيل الإشعارات",
    devices: "الأجهزة",
    notices: "التنبيهات",
    appsTitle: "التطبيقات خارج المنزل",
    service: "الخدمة",
    appName: "اسم التطبيق",
    createPass: "إنشاء تصريح للتطبيق",
    passHeader: "أضف هذه الترويسة في التطبيق (تظهر مرة واحدة)",
    passCreated: "تم إنشاء تصريح التطبيق. أدخله في التطبيق الآن؛ فهو يظهر مرة واحدة فقط.",
    self: "هذا الجهاز",
    revoked: "تمت إزالته",
    waiting: "في الانتظار",
    until: "حتى",
    revoke: "إزالة",
    undo: "تراجع",
    confirm: "تأكيد",
    noticePending: "في الانتظار:",
    noticePasskey: "تم توصيله بمفتاح مرور المالك:",
    noticeHome: "تم توصيله في المنزل:",
    opening: "جارٍ فتح",
    notReady: "Hub غير جاهز على هذا الخادم بعد.",
    requestFailed: "فشل الطلب:",
    notConnected: "هذا الجهاز غير متصل بعد.",
    signInMismatch: "تعذّرت مطابقة تسجيل الدخول مع هذا الجهاز. حاول مجددًا.",
    passkeyConfirmed: "تم تأكيد مفتاح مرورك؛ يبقى هذا الجهاز متصلًا.",
    otherConfirmed: "تم تأكيد الجهاز الآخر.",
    unknownStep: "خطوة تسجيل الدخول هذه غير معروفة. حاول مجددًا.",
    connectedOthers: "تم توصيل هذا الجهاز. أُبلغت أجهزتك الأخرى والمالك، ويمكنهم التراجع عن ذلك خلال 24 ساعة.",
    notYourService: "لا يؤدي هذا الرابط إلى أي خدمة في homelab الخاص بك.",
    noWebPush: "لا يستطيع هذا المتصفح تلقي الإشعارات. على iPhone وiPad أضف Hub إلى الشاشة الرئيسية أولًا.",
    noPushServer: "لا يرسل هذا الخادم إشعارات بعد.",
    pushBlocked: "الإشعارات محظورة لـ Hub. اسمح بها في إعدادات المتصفح.",
    pushOn: "الإشعارات مفعّلة على هذا الجهاز.",
    wrong: "حدث خطأ ما. حاول مجددًا.",
    deviceLimit: "لا يوجد مكان لجهاز آخر. أزل أولًا جهازًا لم تعد تستخدمه.",
    undoWindow: "هذا الجهاز جديد. خلال أول 24 ساعة لا يمكنه تغيير سوى نفسه. استخدم جهازًا أقدم أو اسأل المالك.",
    wrongAddress: "لا يمكن لـ Hub تسجيل دخولك من هذا العنوان. افتح Hub من العنوان الذي حصلت عليه عند إعداد homelab.",
    noNewDevices: "لا يقبل هذا الخادم أجهزة جديدة بعد. على من يدير homelab إكمال الإعداد أولًا.",
    tooMany: "المحاولات كثيرة الآن. انتظر قليلًا ثم حاول مجددًا.",
    gone: "لم يعد هذا موجودًا أو انتهت مدته. حدّث Hub.",
    alreadyAnswered: "تمت الإجابة عن هذا بالفعل على أحد أجهزتك. تلك الإجابة هي المعتمدة.",
    tryLater: "لا يستطيع homelab الرد الآن. حاول مجددًا بعد قليل.",
  },
  hi: {
    restart: "फिर से शुरू करें",
    denied: "अनुरोध की पुष्टि नहीं हुई। दूसरे डिवाइस पर स्थिति जाँचें या मालिक से पूछें।",
    checkLater: "अभी पुष्टि नहीं हुई। फिर जाँचें या मालिक से पूछें।",
    open: "सेवा खोलें",
    openHelp: "अपने ऐप में इस पते का इस्तेमाल करें। साइन इन जाँचने के लिए सेवा खोलें।",
    lan: "होम नेटवर्क (LAN) से Hub",
    remote: "रिमोट कनेक्शन से Hub",
    unknownRoute: "Hub का नेटवर्क पता नहीं है",
    checkConnection: "रास्ता जाँचें",
    checking: "जाँच जारी है…",
    configured: "रास्ता सेट है। सेवा की उपलब्धता और साइन इन की जाँच नहीं हुई है।",
    unverified: "इस कनेक्शन पर रास्ते की पुष्टि नहीं हुई।",
    recheckAccess: "ऐप की पहुँच की पुष्टि नहीं हुई। Hub रीफ़्रेश करें या फिर कोशिश करें।",
    refreshAccess: "ऐप की पहुँच की पुष्टि नहीं हुई। Hub रीफ़्रेश करें।",
    offline: "ऑफ़लाइन हैं। दोबारा कनेक्ट करके फिर कोशिश करें।",
    check: "फिर जाँचें",
    ownDevice: "दूसरे जुड़े डिवाइस पर Hub खोलें और “सूचनाएँ” में अनुरोध की पुष्टि करें।",
    askOwner: "आपके पहले डिवाइस की पुष्टि मालिक करता है: अपने Hub में “सूचनाएँ” के नीचे “पुष्टि करें” पर टैप करके।",
    tellOwner: "मालिक को बताएँ",
    tellOwnerText: "कृपया मेरे डिवाइस “{name}” की पुष्टि करें: Hub खोलें, “सूचनाएँ” में जाएँ और “पुष्टि करें” पर टैप करें।",
    unknown: "दूसरे डिवाइस पर “सूचनाएँ” देखें या मालिक से पूछें।",
    deadline: "इस समय तक पुष्टि करें",
    expired: "अनुरोध की समय सीमा समाप्त हो गई। नए अनुरोध के लिए फिर से साइन इन करें।",
    unavailable: "जाँच नहीं हो सकी। घर से कनेक्शन जाँचकर फिर कोशिश करें।",
    connected: "डिवाइस जुड़ गया।",
    homeAppsTitle: "आपके ऐप्स",
    appHomeOnly: "सिर्फ़ घर पर",
    appActivate: "इस डिवाइस को एक बार घर पर जोड़ें",
    appNames: { photos: "फ़ोटो", files: "फ़ाइलें", vault: "वॉल्ट", media: "मीडिया", "media-audiobooks": "ऑडियोबुक", "media-music": "संगीत", "smart-home": "स्मार्ट होम", documents: "दस्तावेज़", mail: "मेल" },
    connecting: "यह डिवाइस जोड़ा जा रहा है…",
    atHome: "इसे अपने घर के नेटवर्क में जोड़ें: घर के Wi-Fi से जुड़ें और बटन दबाएँ। इसके बाद सब कुछ कहीं से भी खुलता है।",
    atHomeButton: "घर पर जोड़ें",
    fromAway: "बाहर से:",
    notAtHome: "यह डिवाइस आपके घर के नेटवर्क तक नहीं पहुँचा। घर के Wi-Fi से जुड़ें और बटन फिर दबाएँ।",
    reachTitle: "आपकी सेवाओं तक के रास्ते",
    homeDns: "इंटरनेट के बिना ब्राउज़र में ऐप खोलने के लिए राउटर में अपने होम नेटवर्क (DHCP) का DNS सर्वर {ip} पर सेट करें। फिर वाई-फ़ाई से दोबारा जुड़ें।",
    reachHome: "घर का नेटवर्क",
    reachAway: "इंटरनेट",
    reachLast: "पिछला अनुरोध",
    reachNone: "तब से कोई अनुरोध नहीं:",
    reachPeople: "लोग और समूह",
    reachOff: "बंद",
    reachVpnOn: "VPN चालू है। इसके डिवाइस घर की तरह ही जुड़ते हैं।",
    reachVpnOff: "VPN बंद है।",
    reachVpnUnknown: "VPN चालू है या नहीं, यह पढ़ा नहीं जा सका।",
    lastUsed: "अंतिम बार इस्तेमाल",
    passHelp: "सिर्फ़ कस्टम हेडर वाले ऐप के लिए। सही सेवा चुनें और अपना सामान्य लॉगिन बनाए रखें।",
    phoneApp: "फ़ोन ऐप",
    phoneAppHelp: "{app} ऐप में सर्वर के पते की जगह यह डालें। यह घर पर और बाहर दोनों जगह काम करता है। यह सिर्फ़ आपका है और सिर्फ़ एक बार दिखता है।",
    phoneAppStart: "पता {seconds} सेकंड के अंदर काम करने लगेगा।",
    copyAddress: "पता कॉपी करें",
    copied: "कॉपी हो गया।",
    adminLoginShow: "एडमिन लॉगिन दिखाएँ",
    adminLogin: "एडमिन लॉगिन",
    adminLoginHelp: "इसे ऐप के एडमिन पेज पर डालें। इसे अपने तक रखें: इससे ऐप की सेटिंग और खाते खुलते हैं।",
    passwordShow: "पासवर्ड दिखाएँ",
    appKeyShow: "कुंजी दिखाएँ",
    loginAccount: "उपयोगकर्ता नाम",
    loginPassword: "पासवर्ड",
    loginKey: "कुंजी",
    passwordHelp: "सेटअप ने आपके खाते को यह पासवर्ड दिया है। अगर आपने इसे ऐप में बदला है, तो आपका पासवर्ड मान्य है।",
    passwordPasskeyHelp: "आप अपनी पासकी से साइन इन करते हैं। यह पासवर्ड उन प्रोग्रामों और डिवाइसों के लिए है जो पासकी इस्तेमाल नहीं कर सकते। अगर आपने इसे ऐप में बदला है, तो आपका पासवर्ड मान्य है।",
    appKeyHelp: "दूसरे प्रोग्राम और डिवाइस इस कुंजी से ऐप तक पहुँचते हैं। आप खुद इससे साइन इन नहीं करते।",
    loginGone: "यह पाँच मिनट बाद या यह पेज छोड़ने पर गायब हो जाता है।",
    firstAccount: "अपना खाता बनाएँ",
    firstAccountHelp: "कंप्यूटर पर इस ब्राउज़र में इस ऐप का एक्सटेंशन इंस्टॉल करें। ऐप को एक बार खोलें और पूछे जाने पर साइन इन करें। फिर अपना एक बार चलने वाला लिंक खोलें। ऐप आपको एडमिन बनाता है और एक रिकवरी किट दिखाता है: इसे संभालकर रखें, कोई इसे दोबारा नहीं दे सकता। लिंक यहाँ पाँच मिनट तक या आपके यह पेज छोड़ने तक रहता है। उसके बाद यहाँ से नया लें।",
    firstAccountOpen: "अपना लिंक खोलें",
    accountExists: "इस ऐप का पहला खाता पहले से है। ऐप खोलें और उसी से साइन इन करें।",
    adminLoginCopy: "कॉपी करें",
    phoneApps: "फ़ोन और कंप्यूटर के ऐप",
    quickConnect: "ऐप में Quick Connect चुनें और उसका कोड यहाँ डालें",
    phoneHostHelp: "{app} ऐप में सर्वर के पते की जगह यह डालें। यह घर पर और बाहर दोनों जगह काम करता है। 15 मिनट के भीतर वहाँ साइन इन करें। हर व्यक्ति और हर फ़ोन को अपना पता चाहिए।",
    phoneHostCode: "ऐप में दिख रहा कोड यहाँ डालें",
    phoneHostOpen: "फिर से साइन इन करें",
    connectHint: "यह डिवाइस आपके होमलैब की पासकी से जुड़ता है, क्योंकि यही पासकी प्रशासन, वॉल्ट और रिकवरी की रक्षा करती है।",
    connectHintFirst: "यह पहला डिवाइस आपके होमलैब की पासकी से तुरंत जुड़ता है, क्योंकि यही पासकी प्रशासन, वॉल्ट और रिकवरी की रक्षा करती है। हर अगले डिवाइस की पुष्टि किसी जुड़े डिवाइस पर होती है।",
    connectFirst: "इसे खोलने के लिए इस डिवाइस को अपनी पासकी से जोड़ें:",
    lostDevices: "अगर आपके पास कोई दूसरा डिवाइस नहीं बचा है, तो आपकी पासकी इस डिवाइस को इस समय से जोड़ेगी:",
    withPasskey: "मेरी पासकी से जोड़ें",
    ended: "आपका होमलैब अब इस डिवाइस को स्वीकार नहीं करता। इसे वहाँ हटाया गया है या इसका लंबे समय से इस्तेमाल नहीं हुआ। फिर जाँचें, या फिर से शुरू करके इसे अपनी पासकी से जोड़ें।",
    again: "यह साइन इन इस्तेमाल नहीं हो सका। अपनी पासकी से एक बार फिर जोड़ें।",
    nameTaken: "यह नाम पहले से इस्तेमाल में है। डिवाइस का दूसरा नाम चुनें और फिर से जोड़ें।",
    kombifyTitle: "या kombify से साइन इन करें",
    kombifyHint: "आपके kombify अकाउंट से इस उपयोगकर्ता सेवा को अधिकतम 1 घंटे के लिए खोलता है। एडमिनिस्ट्रेशन, Vault, सीक्रेट्स, रिकवरी और नेटिव Pocket ID ऐप्स के लिए हमेशा होमलैब की पासकी चाहिए।",
    kombifyButton: "kombify से साइन इन करें",
    kombifyRedirecting: "kombify साइन-इन खुल रहा है…",
    kombifyExpired: "kombify साइन-इन की समय सीमा समाप्त हो गई या मिलान नहीं हो सका। फिर कोशिश करें या होमलैब की पासकी इस्तेमाल करें।",
    kombifyUnavailable: "इस सेवा के लिए kombify साइन-इन उपलब्ध नहीं है। होमलैब की पासकी इस्तेमाल करें।",
    approvals: "मालिक की मंज़ूरी",
    approve: "मंज़ूर करें",
    approved: "मंज़ूर हो गया। आपका सर्वर अब आगे बढ़ रहा है।",
    approvedAgent: "पुष्टि हो गई। आपका सर्वर अब आपके असिस्टेंट से कनेक्शन बना रहा है। यह हुआ या नहीं, Homelab दिखाता है।",
    notNow: "अभी नहीं",
    declinedAgent: "फ़िलहाल कुछ नहीं बदलेगा और यह सवाल अपने आप दोबारा नहीं आएगा। इसे Homelab में इस सर्वर की सेटिंग में “आपका असिस्टेंट” के नीचे दोबारा पूछ सकते हैं।",
    declined: "कुछ नहीं बदला गया। अनुरोध समाप्त हो गया।",
    signInCancelled: "आपने साइन इन रद्द कर दिया। कुछ नहीं बदला गया।",
    approveFrom: "यह डिवाइस केवल पासकी से जुड़ा है। यह इस समय से मंज़ूरी दे सकता है:",
    servedAway: "आपके homelab के ऐप अब घर के बाहर भी खुलते हैं, उसी साइन-इन के साथ, घर पर पंजीकृत डिवाइसों पर। साइन-इन वाले जो ऐप आपने खुद जोड़े हैं, वे अपने अगले अपडेट के साथ बाहर भी खुलेंगे।",
    servedAwaySeen: "समझ गया",
    newRecoveryCode: "रिकवरी कोड बदलें। आपका मौजूदा कोड काम करना बंद कर देगा।",
    newRecoveryKey: "रिकवरी कुंजी और कोड बदलें। आपका मौजूदा कोड काम करना बंद कर देगा और नए बैकअप के लिए नई कुंजी चाहिए होगी।",
    approvalFor: { replaces: "यह सर्वर {1} की जगह लेगा, जो अभी आपके Homelab का हिस्सा है।", sameServer: "इसने दिखाया है कि यह वही सर्वर है।", otherServer: "ध्यान दें: इसने यह नहीं दिखाया कि यह वही सर्वर है। तभी आगे बढ़ें जब आप खुद इस सर्वर को फिर से जोड़ रहे हों।", phonesStay: "इसके फ़ोन ऐप काम करते रहेंगे।", phonesEnd: "इसके फ़ोन ऐप फिर से सेट अप करने होंगे।", joinAs: "सर्वर {1} को {2} के रूप में अपने Homelab में जोड़ें। अनुरोध कोड: {3}", join: "सर्वर {1} को अपने Homelab में जोड़ें। अनुरोध कोड: {2}", key: "सर्वर {1} की कुंजी बदलें। अनुरोध कोड: {2}", apps: "सर्वर {1} को अपना साइन-इन दें। अनुरोध कोड: {2}", client: "सर्वर {1} का साइन-इन पंजीकृत करें। पहचान: {2}", kombifyOn: "{1} पर kombify खाते से ऐप्स में साइन-इन की अनुमति दें। कुंजी: {2}", kombifyOff: "इस Homelab में kombify खातों से साइन-इन बंद करें। एजेंटों की पहुँच बनी रहती है।", agentsLinked: "आपका सहायक इस सर्वर पर आपकी ओर से काम कर सकता है और इसके ऐप आपके नाम से इस्तेमाल कर सकता है, बाद में जोड़े गए ऐप भी। ऐप में वह यह कर सकता है: {1}। {2} जुड़े लोग अपने खुद के खाते से इस सर्वर तक पहुँचते हैं। कोड: {3}", agents: "आपका सहायक इस सर्वर पर आपकी ओर से काम कर सकता है और इसके ऐप आपके नाम से इस्तेमाल कर सकता है, बाद में जोड़े गए ऐप भी। ऐप में वह यह कर सकता है: {1}। कोड: {3}", may: { "photos-overview": "आपकी फ़ोटो के एल्बम और संख्याएँ देखना", "files-change": "आपके क्लाउड स्टोरेज की फ़ाइलें पढ़ना और बदलना", "documents-read": "आपके दस्तावेज़ पढ़ना", "media-read": "आपकी फ़िल्में और संगीत देखना", "code-read": "आपके कोड प्रोजेक्ट पढ़ना", "hosting-read": "आपके खुद चलाए ऐप देखना" }, every: "सभी सदस्य", only: "केवल {1}", at: "पता", for: "ऐप्स", ends: "समाप्त" },
    installHint: "iPhone और iPad पर Hub को होम स्क्रीन पर जोड़ें (शेयर, फिर होम स्क्रीन में जोड़ें), ताकि वह इस डिवाइस की कुंजी रख सके और नोटिफ़िकेशन दिखा सके।",
    connectTitle: "इस डिवाइस को जोड़ें",
    setupBefore: "फ़ोन या लैपटॉप जोड़ रहे हैं? आपके अपने डोमेन या kombify.me के नाम यह Hub सीधे खोलते हैं। अपने निजी ऐप तक पहुँचने के लिए हर डिवाइस को यहाँ जोड़ें। जो नाम सिर्फ़ घर पर चलते हैं, उनके लिए ",
    setupLink: "पहले दूसरे डिवाइस का सेटअप खोलें",
    setupAfter: "। वहाँ घर का पता और वे दो चरण दिखते हैं जिनकी हर डिवाइस को ज़रूरत है।",
    deviceName: "डिवाइस का नाम",
    thisDevice: "यह डिवाइस:",
    refresh: "रीफ़्रेश करें",
    renew: "अभी नवीनीकृत करें",
    renewed: "नवीनीकृत हो गया।",
    push: "नोटिफ़िकेशन चालू करें",
    devices: "डिवाइस",
    notices: "सूचनाएँ",
    appsTitle: "घर से बाहर के ऐप",
    service: "सेवा",
    appName: "ऐप का नाम",
    createPass: "ऐप पास बनाएँ",
    passHeader: "यह हेडर ऐप में डालें (सिर्फ़ एक बार दिखेगा)",
    passCreated: "ऐप पास बन गया। इसे अभी ऐप में डालें; यह सिर्फ़ एक बार दिखता है।",
    self: "यह डिवाइस",
    revoked: "हटाया गया",
    waiting: "इंतज़ार में",
    until: "इस तारीख तक:",
    revoke: "हटाएँ",
    undo: "वापस लें",
    confirm: "पुष्टि करें",
    noticePending: "इंतज़ार में:",
    noticePasskey: "मालिक की पासकी से जुड़ा:",
    noticeHome: "घर पर जुड़ा:",
    opening: "खुल रहा है:",
    notReady: "इस सर्वर पर Hub अभी तैयार नहीं है।",
    requestFailed: "अनुरोध विफल हुआ:",
    notConnected: "यह डिवाइस अभी जुड़ा नहीं है।",
    signInMismatch: "साइन इन इस डिवाइस से मेल नहीं खाया। फिर कोशिश करें।",
    passkeyConfirmed: "आपकी पासकी की पुष्टि हो गई; यह डिवाइस जुड़ा रहेगा।",
    otherConfirmed: "दूसरे डिवाइस की पुष्टि हो गई।",
    unknownStep: "साइन इन का यह चरण पहचाना नहीं गया। फिर कोशिश करें।",
    connectedOthers: "यह डिवाइस जुड़ गया। आपके दूसरे डिवाइस और मालिक को बता दिया गया है और वे 24 घंटे के अंदर इसे वापस ले सकते हैं।",
    notYourService: "यह लिंक आपके होमलैब की किसी सेवा पर नहीं ले जाता।",
    noWebPush: "यह ब्राउज़र नोटिफ़िकेशन नहीं पा सकता। iPhone और iPad पर पहले Hub को होम स्क्रीन पर जोड़ें।",
    noPushServer: "यह सर्वर अभी नोटिफ़िकेशन नहीं भेजता।",
    pushBlocked: "Hub के लिए नोटिफ़िकेशन बंद किए गए हैं। ब्राउज़र की सेटिंग में इन्हें अनुमति दें।",
    pushOn: "इस डिवाइस पर नोटिफ़िकेशन चालू हैं।",
    wrong: "कुछ गड़बड़ हो गई। फिर कोशिश करें।",
    deviceLimit: "एक और डिवाइस के लिए जगह नहीं है। पहले वह डिवाइस हटाएँ जिसे आप अब इस्तेमाल नहीं करते।",
    undoWindow: "यह डिवाइस नया है। पहले 24 घंटे में यह सिर्फ़ खुद को बदल सकता है। पुराना डिवाइस इस्तेमाल करें या मालिक से पूछें।",
    wrongAddress: "इस पते पर Hub आपको साइन इन नहीं करा सकता। Hub को उस पते पर खोलें जो आपको होमलैब सेट अप करते समय मिला था।",
    noNewDevices: "यह सर्वर अभी नए डिवाइस नहीं जोड़ता। होमलैब चलाने वाले को पहले सेटअप पूरा करना होगा।",
    tooMany: "अभी बहुत ज़्यादा कोशिशें हो रही हैं। थोड़ा रुककर फिर कोशिश करें।",
    gone: "यह अब मौजूद नहीं है या इसका समय खत्म हो गया है। Hub रीफ़्रेश करें।",
    alreadyAnswered: "इसका जवाब आपके किसी डिवाइस पर पहले ही दिया जा चुका है। वही जवाब मान्य है।",
    tryLater: "आपका होमलैब अभी जवाब नहीं दे सकता। थोड़ी देर में फिर कोशिश करें।",
  },
  zh: {
    restart: "重新开始",
    denied: "无法确认申请。请在另一台设备上检查状态或联系所有者。",
    checkLater: "尚未确认。请重新检查或联系所有者。",
    open: "打开服务",
    openHelp: "在应用中使用此地址。打开服务以测试登录。",
    lan: "Hub 通过家庭局域网连接",
    remote: "Hub 通过远程线路连接",
    unknownRoute: "Hub 连接线路未知",
    checkConnection: "检查线路",
    checking: "正在检查…",
    configured: "线路已配置。尚未验证服务可用性和登录。",
    unverified: "当前连接下没有已确认的线路。",
    recheckAccess: "无法确认应用访问权限。请刷新 Hub 或重试。",
    refreshAccess: "无法确认应用访问权限。请刷新 Hub。",
    offline: "已离线。请重新连接并重试。",
    check: "重新检查",
    ownDevice: "在另一台已连接设备上打开 Hub，在“提醒”中确认申请。",
    askOwner: "你的第一台设备由所有者确认：在自己的 Hub 中打开“提醒”，点“确认”。",
    tellOwner: "通知所有者",
    tellOwnerText: "请确认我的设备“{name}”：打开 Hub，进入“提醒”，点“确认”。",
    unknown: "请在另一台设备上查看“提醒”或联系所有者。",
    deadline: "确认截止时间",
    expired: "申请已过期。请重新登录以发起新申请。",
    unavailable: "无法检查申请。请检查与家庭网络的连接，然后重试。",
    connected: "设备已连接。",
    homeAppsTitle: "你的应用",
    appHomeOnly: "仅限在家",
    appActivate: "请在家中连接一次此设备",
    appNames: { photos: "照片", files: "文件", vault: "保险库", media: "媒体", "media-audiobooks": "有声书", "media-music": "音乐", "smart-home": "智能家居", documents: "文档", mail: "邮件" },
    connecting: "正在连接此设备…",
    atHome: "在家庭网络中连接：在家连上 Wi-Fi，然后点按按钮。之后从任何地方都能打开所有内容。",
    atHomeButton: "在家连接",
    fromAway: "在外面：",
    notAtHome: "此设备没有连到你的家庭网络。请在家连上 Wi-Fi，然后再点按按钮。",
    reachTitle: "访问服务的途径",
    homeDns: "如需在断网时用浏览器打开应用，请在路由器中将家庭网络（DHCP）的 DNS 服务器设为 {ip}，然后重新连接 Wi-Fi。",
    reachHome: "家庭网络",
    reachAway: "互联网",
    reachLast: "上次请求",
    reachNone: "自此无请求：",
    reachPeople: "成员和群组",
    reachOff: "关闭",
    reachVpnOn: "VPN 已开启。其设备的连接方式与在家相同。",
    reachVpnOff: "VPN 已关闭。",
    reachVpnUnknown: "无法读取 VPN 是否开启。",
    lastUsed: "上次使用",
    passHelp: "仅适用于支持自定义请求头的应用。请选择相应服务，并保留原来的应用登录方式。",
    phoneApp: "手机应用",
    phoneAppHelp: "在 {app} 应用中将此填写为服务器地址。在家和外出都可使用。它只属于你，且仅显示一次。",
    phoneAppStart: "地址将在 {seconds} 秒内开始可用。",
    copyAddress: "复制地址",
    copied: "已复制。",
    adminLoginShow: "显示管理员登录信息",
    adminLogin: "管理员登录信息",
    adminLoginHelp: "在应用的管理页面输入此内容。请勿告诉他人：它可以打开应用的设置和账户。",
    passwordShow: "显示密码",
    appKeyShow: "显示密钥",
    loginAccount: "用户名",
    loginPassword: "密码",
    loginKey: "密钥",
    passwordHelp: "安装时为你的账户设置了此密码。如果你在应用中更改过，以你的密码为准。",
    passwordPasskeyHelp: "你使用通行密钥登录。此密码供无法使用通行密钥的程序和设备使用。如果你在应用中更改过，以你的密码为准。",
    appKeyHelp: "其他程序和设备使用此密钥访问该应用。你自己不用它登录。",
    loginGone: "五分钟后或离开此页面时，它会消失。",
    firstAccount: "创建你的账户",
    firstAccountHelp: "请在电脑上为此浏览器安装该应用的扩展程序。先打开一次该应用，如有提示请登录。然后打开你的一次性链接。应用会将你设为管理员，并显示一份恢复套件：请妥善保管，任何人都无法替你补发。链接会在这里保留五分钟，或直到你离开此页面。之后可在此处获取新的链接。",
    firstAccountOpen: "打开你的链接",
    accountExists: "此应用已有第一个账户。请打开应用并用它登录。",
    adminLoginCopy: "复制",
    phoneApps: "手机和电脑上的应用",
    quickConnect: "在应用中选择 Quick Connect，并在此输入其代码",
    phoneHostHelp: "在 {app} 应用中将此填写为服务器地址。在家和外出都可使用。请在 15 分钟内在应用中登录。每个人、每部手机都需要自己的地址。",
    phoneHostCode: "在此输入应用显示的代码",
    phoneHostOpen: "重新登录",
    connectHint: "此设备使用你的 homelab 通行密钥连接，因为该密钥保护管理、保险库和恢复。",
    connectHintFirst: "此第一台设备会立即使用你的 homelab 通行密钥连接，因为该密钥保护管理、保险库和恢复。之后的每台设备都在已连接的设备上确认。",
    connectFirst: "请用通行密钥连接此设备以打开",
    lostDevices: "如果你已没有其他设备，从以下时间起可用通行密钥连接此设备：",
    withPasskey: "用我的通行密钥连接",
    ended: "你的 homelab 不再接受此设备。它已在那里被移除，或很久没有使用。请重新检查，或重新开始并用通行密钥连接它。",
    again: "此次登录无法使用。请再次用通行密钥连接。",
    nameTaken: "此名称已被使用。请选择其他设备名称并重新连接。",
    kombifyTitle: "或使用 kombify 登录",
    kombifyHint: "使用你的 kombify 账号打开此用户服务（最长 1 小时）。管理功能、Vault、密钥、恢复以及原生 Pocket ID 应用始终需要 homelab 通行密钥。",
    kombifyButton: "使用 kombify 登录",
    kombifyRedirecting: "正在打开 kombify 登录…",
    kombifyExpired: "kombify 登录已过期或无法匹配。请重试或使用 homelab 通行密钥。",
    kombifyUnavailable: "此服务不支持使用 kombify 登录。请使用 homelab 通行密钥。",
    approvals: "所有者批准",
    approve: "批准",
    approved: "已批准。你的服务器现在继续执行。",
    approvedAgent: "已确认。你的服务器正在建立与助手的连接。Homelab 会显示是否成功。",
    notNow: "暂时不要",
    declinedAgent: "目前不会有任何变化，这个问题也不会自动再次出现。你可以在 Homelab 中这台服务器的设置里，在“你的助手”下重新发起。",
    declined: "没有任何更改。请求已结束。",
    signInCancelled: "你取消了登录。没有任何更改。",
    approveFrom: "此设备仅通过通行密钥连接。从以下时间起可以批准：",
    servedAway: "您的 homelab 中的应用现在在外面也能打开，登录方式不变，适用于在家中注册的设备。您自己添加的需要登录的应用会在下次更新后同样可以在外打开。",
    servedAwaySeen: "知道了",
    newRecoveryCode: "更换恢复代码。当前代码将失效。",
    newRecoveryKey: "更换恢复密钥和恢复代码。当前代码将失效，新的恢复备份需要使用新密钥。",
    approvalFor: { replaces: "它将取代目前属于你的 Homelab 的服务器 {1}。", sameServer: "它已证明自己是同一台服务器。", otherServer: "请注意：它没有证明自己是同一台服务器。只有当你正在亲自重新加入这台服务器时才继续。", phonesStay: "其手机应用可继续使用。", phonesEnd: "其手机应用需要重新设置。", joinAs: "允许服务器 {1} 以 {2} 加入你的 Homelab。请求代码：{3}", join: "允许服务器 {1} 加入你的 Homelab。请求代码：{2}", key: "更换服务器 {1} 的密钥。请求代码：{2}", apps: "为服务器 {1} 设置独立登录。请求代码：{2}", client: "注册服务器 {1} 的登录。标识：{2}", kombifyOn: "允许通过 {1} 使用 kombify 账户登录应用。密钥：{2}", kombifyOff: "关闭使用 kombify 账户登录此 Homelab。代理的访问权限保留。", agentsLinked: "你的助手可以在此服务器上代你操作，并以你的身份使用其中的应用，包括你以后添加的应用。在应用中它可以：{1}。{2} 位已关联人员通过自己的账户访问此服务器。代码：{3}", agents: "你的助手可以在此服务器上代你操作，并以你的身份使用其中的应用，包括你以后添加的应用。在应用中它可以：{1}。代码：{3}", may: { "photos-overview": "查看你照片的相册和数量", "files-change": "读取和更改你云存储中的文件", "documents-read": "读取你的文档", "media-read": "查看你的影片和音乐", "code-read": "读取你的代码项目", "hosting-read": "查看你自行运行的应用" }, every: "所有成员", only: "仅 {1}", at: "地址", for: "应用", ends: "结束" },
    installHint: "在 iPhone 和 iPad 上，请将 Hub 添加到主屏幕（共享，然后选择“添加到主屏幕”），这样它能保留此设备的密钥并显示通知。",
    connectTitle: "连接此设备",
    setupBefore: "要添加手机或笔记本电脑？使用你自己的域名或 kombify.me 的名称可直接打开此 Hub。请在这里连接每台设备，以访问你的私人应用。如果名称只在家中有效，",
    setupLink: "请先打开其他设备的设置页面",
    setupAfter: "。页面会显示家中的地址以及每台设备需要的两个步骤。",
    deviceName: "设备名称",
    thisDevice: "此设备：",
    refresh: "刷新",
    renew: "立即续期",
    renewed: "已续期。",
    push: "开启通知",
    devices: "设备",
    notices: "提醒",
    appsTitle: "外出时使用的应用",
    service: "服务",
    appName: "应用名称",
    createPass: "创建应用通行证",
    passHeader: "将此请求头添加到应用中（仅显示一次）",
    passCreated: "应用通行证已创建。请立即在应用中输入，它只显示一次。",
    self: "此设备",
    revoked: "已移除",
    waiting: "等待中",
    until: "有效期至",
    revoke: "移除",
    undo: "撤销",
    confirm: "确认",
    noticePending: "等待中：",
    noticePasskey: "已用所有者的通行密钥连接：",
    noticeHome: "已在家中连接：",
    opening: "正在打开",
    notReady: "此服务器上的 Hub 尚未就绪。",
    requestFailed: "请求失败：",
    notConnected: "此设备尚未连接。",
    signInMismatch: "登录与此设备不匹配。请重试。",
    passkeyConfirmed: "你的通行密钥已确认，此设备保持连接。",
    otherConfirmed: "另一台设备已确认。",
    unknownStep: "无法识别此登录步骤。请重试。",
    connectedOthers: "此设备已连接。你的其他设备和所有者已收到消息，可在 24 小时内撤销。",
    notYourService: "此链接不指向你的 homelab 中的任何服务。",
    noWebPush: "此浏览器无法接收通知。在 iPhone 和 iPad 上，请先将 Hub 添加到主屏幕。",
    noPushServer: "此服务器尚不发送通知。",
    pushBlocked: "Hub 的通知已被阻止。请在浏览器设置中允许。",
    pushOn: "此设备已开启通知。",
    wrong: "出了点问题。请重试。",
    deviceLimit: "没有空位可添加设备。请先移除不再使用的设备。",
    undoWindow: "此设备是新设备。在最初 24 小时内，它只能更改自身。请使用较早的设备或联系所有者。",
    wrongAddress: "无法在此地址登录 Hub。请使用设置 homelab 时获得的地址打开 Hub。",
    noNewDevices: "此服务器尚不接受新设备。homelab 的管理者需要先完成设置。",
    tooMany: "当前尝试次数过多。请稍等片刻后重试。",
    gone: "此项已不存在或已超过期限。请刷新 Hub。",
    alreadyAnswered: "你已在自己的某台设备上作出回答，以那次回答为准。",
    tryLater: "你的 homelab 目前无法响应。请稍后重试。",
  },
};
const language = navigator.language.split('-')[0].toLowerCase();
const copy = messages[language] || messages.en;
// Built here, not in the page: while the worker changes versions, this script
// can meet an older cached page.
const reachSection = document.createElement('div');
reachSection.id = 'reach';
reachSection.hidden = true;
reachSection.innerHTML = '<h3 id="reach-title"></h3><ul id="reach-list"></ul><p id="reach-vpn"></p><p id="reach-dns"></p>';
$('#open-services').after(reachSection);
document.documentElement.lang = messages[language] ? language : 'en';
if (language === 'ar') document.documentElement.dir = 'rtl';
const homeApps = document.createElement('section');
homeApps.id = 'home-apps';
homeApps.className = 'card';
homeApps.hidden = true;
homeApps.innerHTML = '<h2></h2><ul></ul>';
$('#connected').before(homeApps);
homeApps.lang = document.documentElement.lang;
homeApps.querySelector('h2').textContent = copy.homeAppsTitle;
// The page's own words carry their English text; every language replaces it here.
for (const element of document.querySelectorAll('[data-text]')) element.textContent = copy[element.dataset.text];
$('#restart').textContent = copy.restart;
$('#reach-title').textContent = copy.reachTitle;
$('#check-approval').textContent = copy.check;
$('#pass-help').textContent = copy.passHelp;
$('#connect-hint').textContent = copy.connectHint;
$('#kombify-signin-title').textContent = copy.kombifyTitle;
$('#kombify-signin-hint').textContent = copy.kombifyHint;
$('#kombify-signin-button').textContent = copy.kombifyButton;
// The server's own command names the action in English. The Hub says it in the
// person's language and keeps every name and code; a text it does not know shows as it is.
const approvalTexts = new Map([
  ['Replace the recovery code', copy.newRecoveryCode],
  ['Replace the recovery key and recovery code', copy.newRecoveryKey],
]);
const approvalForms = [
  ['joinAs', /^Join (\S+(?: at \S+)?) as (.+) \(request ([^()]+)\)$/],
  ['join', /^Join (\S+) \(request ([^()]+)\)$/],
  ['key', /^Replace the key of (\S+) \(request ([^()]+)\)$/],
  ['client', /^Sign-in client for (\S+ at \S+) \(carrier ([^()]+)\)$/],
  ['kombifyOn', /^Allow signing in to user-tier services with kombify accounts at (\S+) \(key ([^()]+)\)$/],
  ['kombifyOff', /^Disable signing in to this homelab with kombify accounts \(keeps the agent link active\)$/],
];
function approvalText(request) {
  const summary = request.summary;
  const words = copy.approvalFor;
  const known = request.stepUp?.class === 'custody-change' && approvalTexts.get(summary);
  if (known) return known;
  // Names and codes keep their own direction inside a right-to-left sentence.
  const fill = (text, values) => text.replace(/\{(\d)\}/g, (_, n) => '\u2068' + values[n - 1] + '\u2069');
  const apps = /^Own sign-in on (\S+)(?: at (.+?))?(?: for (.+?))?(?:; ends (.+))? \(request ([^()]+)\)$/.exec(summary);
  if (apps) {
    const [, server, hosts, list, ended, code] = apps;
    return [fill(words.apps, [server, code]),
      hosts && words.at + ': \u2068' + hosts + '\u2069',
      list && words.for + ': ' + list.replaceAll('[every member]', '(' + words.every + ')').replace(/\[only ([^\]]+)\]/g, (_, who) => '(' + fill(words.only, [who]) + ')'),
      ended && words.ends + ': \u2068' + ended + '\u2069'].filter(Boolean).join(' · ');
  }
  // What the assistant may do in the apps is named one by one. A text with an
  // ability this page does not know shows as it is.
  const agents = /^Let your assistant act for you on this server and use its apps as you, now and later: ([a-z, -]+)\. Also (\d+) linked people through their own accounts \(key (\S+), version (\d+)\)$/.exec(summary);
  if (agents) {
    const [, allows, linked, key, version] = agents;
    const may = allows.split(', ').map(name => words.may[name]);
    if (may.every(Boolean)) {
      return (linked === '0' ? words.agents : words.agentsLinked).replace(/\{(\d)\}/g, (_, n) =>
        [new Intl.ListFormat(document.documentElement.lang).format(may), linked, '\u2068' + key + '-' + version + '\u2069'][n - 1]);
    }
  }
  // Which joined server the approval replaces stands on its own, before the code.
  const replaces = /; replaces (\S+)(?: at (\S+))?(?: as (.+?))?, (the same server|not shown to be the same server)(?:; phone apps (go on|must be set up again))?(?= \(request [^()]+\)$)/.exec(summary);
  if (replaces) {
    const [text, server, address, hosts, same, phones] = replaces;
    return [approvalText({ summary: summary.replace(text, '') }),
      fill(words.replaces, [[server, address, hosts].filter(Boolean).join(' · ')]),
      same === 'the same server' ? words.sameServer : words.otherServer,
      phones && (phones === 'go on' ? words.phonesStay : words.phonesEnd)].filter(Boolean).join(' ');
  }
  for (const [name, form] of approvalForms) {
    const match = form.exec(summary);
    if (match) return fill(words[name], match.slice(1).map(value => value.replace(' at ', ' · ')));
  }
  return summary;
}
$('#approvals-section h3').textContent = copy.approvals;
let approvalTimer;
// The message carries the Hub's address and the device's name, no credential.
async function tellOwner(name) {
  const url = new URL('./', location.href).href;
  const text = copy.tellOwnerText.replace('{name}', () => name || '');
  if (navigator.share) {
    // Closing the share sheet rejects; that is not a failure.
    await navigator.share({ text, url }).catch(() => {});
    return;
  }
  await navigator.clipboard.writeText(text + ' ' + url);
  $('#tell-owner').textContent = copy.copied;
}

let approvalDelay = 5000;
async function checkApproval() {
  clearTimeout(approvalTimer);
  const check = $('#check-approval');
  if (check.disabled) return;
  check.disabled = true;
  try {
    await render();
  } finally {
    check.disabled = false;
  }
}
// Never discard an active credential or a newer request from another tab.
// Only retire a refused pending enrollment. Its key may have been revoked.
async function retirePending(pending) {
  const db = await openStore();
  try {
    return await new Promise((resolve, reject) => {
      const tx = db.transaction('state', 'readwrite');
      const store = tx.objectStore('state');
      let retired = false;
      const active = store.get('credential');
      const current = store.get('pending');
      current.onsuccess = () => {
        if (active.result || !current.result || current.result.deviceId !== pending.deviceId ||
            current.result.until !== pending.until) return;
        for (const key of ['pending', 'deviceKey', 'name']) store.delete(key);
        retired = true;
      };
      tx.oncomplete = () => resolve(retired);
      tx.onabort = () => reject(tx.error);
    });
  } finally {
    db.close();
  }
}
async function waitForApproval(pending, reason) {
  const denied = reason === 'renewal_denied';
  const unavailable = !denied && reason !== 'enrollment_pending';
  const expiry = Date.parse(pending.until);
  const expired = !Number.isFinite(expiry) || expiry <= homeNow();
  // A missed confirmation may already have succeeded. On transport errors
  // keep the signed recheck available even after the local deadline.
  const restart = $('#restart');
  restart.hidden = !denied;
  restart.onclick = denied ? async () => {
    restart.disabled = true;
    try {
      await retirePending(pending);
      status('');
      await render();
    } catch (error) {
      fail(error);
    } finally {
      restart.disabled = false;
    }
  } : null;
  if (expired && denied) {
    if (!await retirePending(pending)) return render();
    $('#connect').hidden = false;
    $('#waiting').hidden = true;
    status(copy.expired);
    return;
  }
  $('#waiting').hidden = false;
  $('#pending-name').textContent = pending.name || pending.deviceId?.slice(0, 8) || '';
  $('#approval-guidance').textContent = pending.confirmer === 'own-enrolled-device'
    ? copy.ownDevice : pending.confirmer === 'owner' ? copy.askOwner : copy.unknown;
  // Only the Owner can let a first device in: one tap tells them.
  const tell = $('#tell-owner');
  tell.textContent = copy.tellOwner;
  tell.hidden = !(pending.confirmer === 'owner' && !denied && !expired);
  tell.onclick = () => tellOwner(pending.name).catch(fail);
  const atHome = Boolean(config.homePresenceUrl) && !expired && !denied;
  showAtHome(atHome);
  // Without a device that can confirm, connecting at home is the way in.
  if (pending.confirmer === 'none') $('#approval-guidance').textContent = atHome ? '' : copy.atHome;
  else if (atHome) $('#approval-guidance').textContent = copy.fromAway + ' ' + $('#approval-guidance').textContent;
  // An Owner without any device left finishes with the passkey after the wait.
  const passkeyFrom = Date.parse(pending.passkeyFrom);
  if (!denied && !expired && Number.isFinite(passkeyFrom)) {
    const open = passkeyFrom <= homeNow();
    $('#approval-guidance').textContent += ' ' + copy.lostDevices + ' ' + new Date(passkeyFrom).toLocaleString();
    restart.hidden = !open;
    restart.textContent = open ? copy.withPasskey : copy.restart;
    restart.onclick = open ? () => enroll(pending.name).catch(fail) : null;
  } else if (!denied && expired && config.firstDevice) {
    // The answer that named the end of the wait was lost. Asking again is safe:
    // the server still decides whether the wait is over.
    restart.hidden = false;
    restart.textContent = copy.withPasskey;
    restart.onclick = () => enroll(pending.name).catch(fail);
  } else {
    restart.textContent = copy.restart;
  }
  $('#approval-deadline').textContent = Number.isFinite(expiry)
    ? copy.deadline + ' ' + new Date(expiry).toLocaleString() : '';
  status(denied ? copy.denied : unavailable ? copy.unavailable : expired ? copy.checkLater : '');
  if (!expired && !denied && !document.hidden) {
    approvalTimer = setTimeout(() => checkApproval().catch(fail), Math.min(approvalDelay, expiry - homeNow()));
    approvalDelay = Math.min(60000, approvalDelay * 2);
  }
}
// Read the Gate's current route configuration only through the authenticated
// Authority. The Hub never probes a service origin or sends it a device proof.
let serviceView = new AbortController();
function clearServices() {
  serviceView.abort();
  serviceView = new AbortController();
  $('#open-list').replaceChildren();
  $('#open-services').hidden = true;
  $('#approvals').replaceChildren();
  $('#approvals-section').hidden = true;
  showReach();
  showApps();
}

function serviceOrigin(host) {
  return typeof host === 'string' && host.length <= 253 &&
    /^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(host) ? 'https://' + host : null;
}
function serviceDestination(entry) {
  const origin = serviceOrigin(entry?.host);
  return origin && Date.parse(entry.expiresAt) > homeNow() ? origin + '/' : null;
}

// The apps of this home that the Gate admits this person to, one address each.
// Each app still asks for its own sign-in.
const appIcons = {
  photos: 'M4 5h16v14H4zM4 16l5-5 4 4 3-3 4 4M15.5 9h.01',
  files: 'M3 6h6l2 2h10v11H3z',
  vault: 'M12 3l8 3v6c0 5-3.5 7.8-8 9-4.5-1.2-8-4-8-9V6zM12 10v4',
  media: 'M4 5h16v14H4zM10 9l5 3-5 3z',
  'smart-home': 'M4 11l8-7 8 7v9h-5v-6H9v6H4z',
  documents: 'M6 3h8l4 4v14H6zM9 12h6M9 16h6',
  mail: 'M3 6h18v12H3zM3 7l9 6 9-6',
};
function appName(service) {
  // An own application carries the name its Owner chose behind this prefix.
  const plain = service.replace(/^own-/, '').replaceAll('-', ' ');
  return copy.appNames[service] || plain.charAt(0).toUpperCase() + plain.slice(1);
}
function appIcon(service) {
  const icon = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  icon.setAttribute('viewBox', '0 0 24 24');
  icon.setAttribute('aria-hidden', 'true');
  const path = document.createElementNS(icon.namespaceURI, 'path');
  path.setAttribute('d', appIcons[service] || 'M5 5h5v5H5zM14 5h5v5h-5zM5 14h5v5H5zM14 14h5v5h-5z');
  icon.append(path);
  return icon;
}
// The vault asks for an e-mail address first. Its web vault goes straight to the
// home's sign-in when the address carries an identifier, and Vaultwarden, which
// has one sign-in only, uses this one for it.
const servicePages = { vault: '#/sso?identifier=00000000-01DC-01DC-01DC-000000000000' };
function showApps(apps) {
  const entries = (Array.isArray(apps) ? apps : [])
    .filter(app => typeof app.service === 'string' && typeof app.path === 'string' && app.path.startsWith('/') && serviceOrigin(app.host))
    .map(app => ({ ...app, title: app.name, name: appName(app.service) }))
    .sort((a, b) => a.name.localeCompare(b.name, homeApps.lang));
  homeApps.hidden = entries.length === 0;
  homeApps.querySelector('ul').replaceChildren(...entries.map(app => {
    const row = document.createElement('li');
    // An app the Gate refuses on this way in stays visible and says why.
    const tile = document.createElement(app.open === true ? 'a' : 'div');
    if (app.open === true) {
      tile.href = serviceOrigin(app.host) + app.path + (Object.hasOwn(servicePages, app.service) ? servicePages[app.service] : '');
      tile.rel = 'noreferrer';
    }
    const name = document.createElement('strong');
    name.textContent = app.name;
    tile.append(appIcon(app.service), name);
    // A person looks for the application, not only for its area.
    if (typeof app.title === 'string' && app.title && app.title !== app.name) {
      const title = document.createElement('span');
      title.append(own(app.title));
      tile.append(title);
    }
    // What another server of the home reports always shows where it is, so it
    // cannot pass for an application of the home server.
    if (app.joined === true) {
      const address = document.createElement('span');
      address.dir = 'ltr';
      address.textContent = app.host;
      tile.append(address);
    }
    if (app.open !== true) {
      const note = document.createElement('span');
      note.textContent = app.activateAtHome === true ? copy.appActivate : copy.appHomeOnly;
      tile.append(note);
    }
    row.append(tile);
    if (app.activateAtHome === true && config?.homePresenceUrl) {
      const activate = document.createElement('button');
      activate.type = 'button';
      activate.textContent = copy.atHomeButton;
      activate.setAttribute('aria-label', copy.atHomeButton + ' · ' + app.name);
      activate.addEventListener('click', () => connectAtHome().catch(fail));
      row.append(activate);
    }
    if (typeof app.phoneApp === 'string') {
      const phone = document.createElement('button');
      phone.type = 'button';
      phone.textContent = copy.phoneApp;
      phone.setAttribute('aria-label', copy.phoneApp + ' · ' + app.name + (app.joined === true ? ' · ' + app.host : ''));
      phone.addEventListener('click', () => requestPhoneApp({ host: app.host, service: app.service, phoneApp: app.phoneApp, phoneHost: app.phoneHost === true }).catch(fail));
      row.append(phone);
    }
    for (const login of Array.isArray(app.logins) ? app.logins : []) {
      if (![login.service, login.workload, login.slot].every(value => typeof value === 'string')) continue;
      const show = document.createElement('button');
      show.type = 'button';
      show.textContent = appLoginLabel(login);
      show.setAttribute('aria-label', show.textContent + ' · ' + app.name);
      show.addEventListener('click', () => {
        // A new device is refused, so nobody uses the passkey for nothing.
        if (app.loginsWait === true) return status(copy.undoWindow);
        const { service, workload, slot, use, passkey } = login;
        return requestAppLogin({ service, workload, slot, use, passkey: passkey === true, name: app.title || app.name }).catch(fail);
      });
      row.append(show);
    }
    return row;
  }));
}

// Only the Owner's answer carries the ways to each service. A request counts
// when the Gate let it through that way; an open way without one says so.
// Without an answer nothing of an earlier one stays on the page.
function showReach(reach) {
  // The Hub is not a way to itself, and a home without a LAN has only one way.
  const services = (Array.isArray(reach?.services) ? reach.services : []).filter(service => service.host !== location.hostname);
  const cloudHome = config?.firstDevice === true;
  $('#reach').hidden = services.length === 0;
  const time = value => new Date(value).toLocaleString(undefined, { dateStyle: 'short', timeStyle: 'short' });
  $('#reach-dns').textContent = services.length && !cloudHome && config?.homeDns
    ? copy.homeDns.replace('{ip}', '\u2066' + config.homeDns + '\u2069') : '';
  $('#reach-vpn').textContent = !services.length || cloudHome ? '' :
    { on: copy.reachVpnOn, off: copy.reachVpnOff }[reach.vpn] || copy.reachVpnUnknown;
  $('#reach-list').replaceChildren(...services.map(service => {
    const row = document.createElement('li');
    const address = document.createElement('strong');
    // The identity provider's administration has a name; an address says little there.
    const people = service.path === '/settings/admin/users';
    address.dir = people ? 'auto' : 'ltr';
    address.textContent = people ? copy.reachPeople : service.host + (service.path === '/' ? '' : service.path);
    const target = 'https://' + service.host + service.path;
    if ((service.home?.allowed || service.away?.allowed) && new URL(target).hostname === service.host && servedHost(service.host)) {
      const link = document.createElement('a');
      link.href = target + (Object.hasOwn(servicePages, service.service) ? servicePages[service.service] : '');
      link.rel = 'noreferrer';
      link.append(...address.childNodes);
      address.append(link);
    }
    row.append(address, ...(cloudHome ? [[copy.reachAway, service.away]] : [[copy.reachHome, service.home], [copy.reachAway, service.away]]).map(([place, way]) => {
      const line = document.createElement('span');
      line.dataset.way = !way?.allowed ? 'off' : way.lastAt ? 'seen' : 'open';
      if (!way?.allowed) line.textContent = place + ' · ' + copy.reachOff;
      else {
        const at = document.createElement('time');
        at.textContent = time(way.lastAt || reach.since);
        line.append(place + ' · ' + (way.lastAt ? copy.reachLast : copy.reachNone) + ' ', at);
      }
      return line;
    }));
    return row;
  }));
}

async function renderServices(device, signal, hasApps) {
  if (signal.aborted) return;
  const section = $('#open-services');
  const list = $('#open-list');
  const help = $('#open-help');
  help.setAttribute('role', 'status');
  let active;
  let expiration;
  function reset(message, retry) {
    active?.abort();
    active = null;
    clearTimeout(expiration);
    list.replaceChildren();
    showReach();
    showApps();
    section.hidden = !hasApps;
    help.textContent = message;
    if (retry) {
      const row = document.createElement('li');
      row.append(button(copy.check, () => refresh()));
      list.append(row);
    }
  }
  signal.addEventListener('abort', () => { active?.abort(); clearTimeout(expiration); }, { once: true });
  window.addEventListener('offline', () => {
    // Losing the uplink need not disconnect the LAN. Recheck with the Authority.
    if (!active && (!section.hidden || !reachSection.hidden || !homeApps.hidden)) {
      reset(copy.checking, false);
      void refresh();
    }
  }, { signal });

  function button(label, action) {
    const control = document.createElement('button');
    control.type = 'button';
    control.textContent = label;
    control.addEventListener('click', action);
    return control;
  }

  function show(snapshot, selected, launch) {
    const listener = snapshot.hubListener;
    const known = listener === 'lan' || listener === 'remote';
    const route = listener === 'lan' ? copy.lan : listener === 'remote' ? copy.remote : copy.unknownRoute;
    const entries = snapshot.services.filter(serviceDestination);
    const chosen = entries.find(entry => entry.host === selected);
    if (selected && !chosen) return reset(copy.recheckAccess, true);
    section.hidden = entries.length === 0;
    help.textContent = route + ' · ' + copy.openHelp;
    list.replaceChildren(...entries.map(entry => {
      const row = document.createElement('li');
      const address = document.createElement('strong');
      address.dir = 'ltr';
      address.textContent = serviceDestination(entry);
      const actions = document.createElement('div');
      actions.className = 'actions';
      const check = button(copy.checkConnection, () => refresh(entry.host));
      check.dataset.testid = 'service-check';
      const open = button(copy.open, () => refresh(entry.host, true));
      open.dataset.testid = 'service-open';
      check.setAttribute('aria-label', copy.checkConnection + ' · ' + entry.host);
      open.setAttribute('aria-label', copy.open + ' · ' + entry.host);
      open.disabled = !known || entry.configured !== true;
      actions.append(check, open);
      const result = document.createElement('span');
      result.setAttribute('role', 'status');
      if (open.disabled) result.textContent = copy.unverified;
      else if (selected === entry.host) result.textContent = copy.configured;
      row.append(address, actions, result);
      return row;
    }));
    clearTimeout(expiration);
    if (entries.length) {
      const until = Math.min(...entries.map(entry => Date.parse(entry.expiresAt)));
      const expire = () => {
        const remaining = until - homeNow();
        if (remaining <= 0) return reset(copy.recheckAccess, true);
        expiration = setTimeout(expire, Math.min(remaining, 2147483647));
      };
      expire();
    }
    const destination = serviceDestination(chosen);
    if (launch && known && chosen?.configured === true && destination) {
      const link = document.createElement('a');
      link.href = destination;
      link.referrerPolicy = 'no-referrer';
      link.rel = 'noreferrer';
      link.click();
    }
  }

  // Every click obtains one fresh snapshot covering all rows, even if a
  // different grant now supplies the same host. A failed read allows retry.
  async function refresh(selected, launch = false) {
    if (active || signal.aborted) return;
    const request = active = new AbortController();
    const timeout = setTimeout(() => {
      if (request === active) reset(copy.recheckAccess, true);
    }, 8000);
    for (const control of list.querySelectorAll('button')) control.disabled = true;
    if (selected) help.textContent = copy.checking;
    try {
      const snapshot = await deviceRequest('GET', paths.services, undefined, request.signal, device);
      if (signal.aborted || request.signal.aborted) return;
      if (!Array.isArray(snapshot.services)) throw new Error();
      showReach(snapshot.reach);
      showApps(snapshot.apps);
      show(snapshot, selected, launch);
    } catch (error) {
      if (!signal.aborted && !request.signal.aborted) {
        const denied = error.status === 401 || error.status === 403;
        reset(denied ? copy.refreshAccess : copy.recheckAccess, !denied);
      }
    } finally {
      clearTimeout(timeout);
      if (active === request) active = null;
    }
  }
  await refresh();
}

// The Authority refuses the key this browser holds: the device was ended there.
// Only the person decides to start over; a refusal can also be temporary.
async function showEnded() {
  $('#connected').hidden = true;
  $('#connect').hidden = true;
  $('#waiting').hidden = false;
  $('#pending-name').textContent = (await stored('name')) || '';
  $('#approval-guidance').textContent = copy.ended;
  showAtHome(false);
  $('#approval-deadline').textContent = '';
  const restart = $('#restart');
  restart.hidden = false;
  restart.textContent = copy.restart;
  restart.onclick = async () => {
    for (const key of ['credential', 'pending', 'deviceKey', 'name']) await stored(key, null);
    status('');
    await render().catch(fail);
  };
}
async function ownDevices() {
  try {
    return await deviceRequest('GET', paths.devices);
  } catch (error) {
    if (error.status !== 401 || error.reason === 'renewal_denied') throw error;
    await renew();
    return deviceRequest('GET', paths.devices);
  }
}

async function render() {
  clearTimeout(approvalTimer);
  if (config?.firstDevice) {
    $('#connect-hint').textContent = copy.connectHintFirst;
  }
  // Only names that work at home alone need the two steps on a device.
  $('#connect-setup').hidden = config?.clientSetup !== true || config.firstDevice === true;
  clearServices();
  const view = serviceView.signal;
  let credential = await stored('credential');
  const pending = await stored('pending');
  if (!credential && pending) {
    $('#connect').hidden = true;
    $('#connected').hidden = true;
    // Only the Authority can make a pending key usable. A denial is not
    // a confirmation, and transport failures do not imply expiration.
    $('#restart').hidden = true;
    try {
      credential = await renew();
    } catch (error) {
      return waitForApproval(pending, error.reason);
    }
    status(copy.connected);
    if (await openWaitingService()) return;
  }
  $('#waiting').hidden = true;
  $('#connect').hidden = Boolean(credential);
  $('#kombify-signin').hidden = Boolean(credential) || !pendingKombifyLaunch || config?.kombifySignInEnabled !== true;
  $('#connected').hidden = !credential;
  if (!credential) return;
  $('#device-name').textContent = (await stored('name')) || credential.device.name;
  let devices;
  try {
    ({ devices } = await ownDevices());
  } catch (error) {
    if (error.reason !== 'renewal_denied') throw error;
    return showEnded();
  }
  const self = credential.device.id;
  $('#devices').replaceChildren(...(devices ?? []).map((device) => item(
    [own(device.name), (device.id === self ? ' (' + copy.self + ')' : '') + (device.revoked ? ' - ' + copy.revoked : device.approval.mode === 'pending' ? ' - ' + copy.waiting : '') +
      (Date.parse(device.lastUsedAt) > 0 ? ' · ' + copy.lastUsed + ' ' + new Date(device.lastUsedAt).toLocaleString() : '')],
    // Removed without the passkey, a device may still recover: the passkey ends that too.
    device.revoked && device.revokedBy !== 'other-device' ? [] : [[copy.revoke, async () => { await revokeDevice(device.id); if (device.id === self) { for (const key of ['credential', 'deviceKey', 'name']) await stored(key, null); } }]],
  )));
  const { notices, servedAwaySince } = await deviceRequest('GET', paths.notices);
  // Told once on each device: the button keeps it from coming back here.
  const news = servedAwaySince && (await stored('servedAwaySeen')) !== servedAwaySince
    ? [item([copy.servedAway], [[copy.servedAwaySeen, () => stored('servedAwaySeen', servedAwaySince)]])] : [];
  for (const entry of news) { entry.dir = 'auto'; entry.lang = messages[language] ? language : 'en'; }
  $('#notices').replaceChildren(...news, ...(notices ?? []).filter((n) => n.state === 'open' && !(n.kind === 'enrolled-by-passkey' && n.deviceId === self)).map((notice) => item(
    [({ 'enrollment-pending': copy.noticePending, 'enrolled-by-passkey': copy.noticePasskey }[notice.kind] || copy.noticeHome) + ' ', own(notice.deviceName)],
    [[copy.undo, () => undoNotice(notice.id, notice.deviceId)]]
      .concat(notice.kind === 'enrollment-pending' && notice.deviceId !== self ? [[copy.confirm, () => confirmNotice(notice)]] : []),
  )));
  const passList = await deviceRequest('GET', paths.appPasses);
  const passes = passList.passes ?? [];
  const hosts = passList.hosts ?? [];
  $('#app-pass').hidden = !hosts.length;
  $('#apps-section').hidden = hosts.length === 0 && passes.length === 0;
  $('#app-host').replaceChildren(...hosts.map((host) => { const option = document.createElement('option'); option.value = host; option.textContent = host; return option; }));
  $('#app-passes').replaceChildren(...passes.map((pass) => item(
    [own(pass.name), ' - ', own(pass.host), ' - ' + (pass.revokedAt ? copy.revoked : copy.until + ' ' + day(pass.expiresAt))],
    pass.revokedAt ? [] : [[copy.revoke, () => deviceRequest('POST', paths.appPasses + '/' + encodeURIComponent(pass.id) + '/revoke', {})]],
  )));
  const oidcList = await deviceRequest('GET', paths.appOidcSessions);
  const oidcSessions = oidcList.sessions ?? [];
  const appHosts = (await deviceRequest('GET', paths.appHosts)).hosts ?? [];
  $('#app-oidc-section').hidden = oidcSessions.length + appHosts.length === 0;
  const deviceNames = new Map((devices ?? []).map(device => [device.id, device.name]));
  $('#app-oidc-sessions').replaceChildren(...oidcSessions.map((session) => item(
    [own(appName(session.name)), ' - ', ...((oidcList.joined ?? []).includes(session.id) ? [own(session.host), ' - '] : []),
      own(deviceNames.get(session.device) || session.host), ' - ' + (session.revokedAt ? copy.revoked : copy.until + ' ' + day(session.expiresAt))],
    session.revokedAt ? [] : [[copy.revoke, () => deviceRequest('POST', paths.appOidcSessions + '/' + encodeURIComponent(session.id) + '/revoke', {})]],
  )), ...appHosts.map((entry) => item(
    [own(appName(entry.name)), ' - ', own(deviceNames.get(entry.device) || entry.host), ' - ' + (entry.revokedAt ? copy.revoked : copy.until + ' ' + day(entry.expiresAt))],
    entry.revokedAt ? [] : [
      // The passkey gives this device its own address again, so only the
      // device an address belongs to opens its sign-in.
      ...(entry.device === credential.device?.id && Date.parse(entry.expiresAt) > Date.now()
        ? [[copy.phoneHostOpen, () => requestPhoneApp({ host: entry.serviceHost, service: entry.name, phoneApp: 'Home Assistant', phoneHost: true })]] : []),
      [copy.revoke, () => deviceRequest('POST', paths.appHosts + '/' + encodeURIComponent(entry.id) + '/revoke', {})],
    ],
  )));
  // A slow route read must not delay the Owner's approval queue.
  void renderServices(credential.device, view, passes.length + oidcSessions.length > 0)
    .catch(error => { if (!view.aborted) fail(error); });
  await showApprovals(view);
}

// A question of the server shows by itself while the Owner looks at the page,
// and goes when its time is over. view owns the two timers and the one request.
const approvalsEvery = 15000;
async function showApprovals(view) {
  let answer, drawn, expiry, next, looking = false;
  const read = () => deviceRequest('GET', paths.approvals, undefined, view);
  // Draws only what changed, so a button somebody is about to use stays in
  // place. It never waits for a request.
  const draw = () => {
    clearTimeout(expiry);
    if (view.aborted) return;
    const requests = (answer.requests ?? []).filter((request) => !(Date.parse(request.expiresAt) <= homeNow()));
    const from = answer.approvableFrom;
    const now = JSON.stringify([requests.map((request) => request.id), from ?? null]);
    if (now !== drawn) {
      drawn = now;
      $('#approvals-section').hidden = !requests.length;
      $('#approvals').replaceChildren(...requests.map((request) => item(
        [approvalText(request) + (from ? ' ' + copy.approveFrom + ' ' + new Date(from).toLocaleString() : '')],
        from ? [] : [[copy.approve, () => approve(request)], [copy.notNow, () => decline(request)]],
      )));
    }
    const ends = requests.map((request) => Date.parse(request.expiresAt) - homeNow()).filter(Number.isFinite);
    if (ends.length) expiry = setTimeout(draw, Math.min(...ends));
  };
  const look = async () => {
    clearTimeout(next);
    if (view.aborted || document.hidden || looking) return;
    looking = true;
    try {
      // A look nobody asked for never renews the credential: that could lead to a sign-in.
      const credential = await stored('credential');
      if (credential && Date.parse(credential.expiresAt) - homeNow() >= renewBefore) answer = await read();
    } catch { /* What is still valid stays; the next look answers. */ }
    looking = false;
    draw();
    if (!view.aborted) next = setTimeout(look, approvalsEvery);
  };
  view.addEventListener('abort', () => { clearTimeout(expiry); clearTimeout(next); });
  try {
    answer = await read();
  } catch (error) {
    if (view.aborted) return;
    throw error;
  }
  draw();
  if (view.aborted || !answer.owner) return;
  document.addEventListener('visibilitychange', () => { draw(); void look(); }, { signal: view });
  next = setTimeout(look, approvalsEvery);
}

// The handlers are attached before anything is awaited, so an early tap is
// never a plain form submission; each waits for the configuration.
let configPending;
function ensureConfig() {
  configPending ??= loadConfig().catch(error => {
    configPending = undefined;
    throw error;
  });
  return configPending;
}
window.addEventListener('pageshow', event => {
  if (event.persisted) {
    clearServices();
    ensureConfig().then(render).catch(fail);
  }
});
window.addEventListener('online', () => {
  if (!config) {
    status('');
    start().catch(fail);
  }
});
$('#check-approval').addEventListener('click', () => checkApproval().catch(fail));
document.addEventListener('visibilitychange', () => {
  if (document.hidden) clearTimeout(approvalTimer);
  else if (!$('#waiting').hidden) checkApproval().catch(fail);
});
// Names are unique per person. The suffix keeps a second computer, or this one
// after its browser data was cleared, from taking a name that is in use.
if (!$('#name').value) $('#name').value = (/Android|iPhone|iPad/i.test(navigator.userAgent) ? 'my-phone-' : 'my-computer-') + random().toLowerCase().replace(/[^a-z0-9]/g, '').slice(0, 3);
$('#enroll').addEventListener('submit', (event) => { event.preventDefault(); ensureConfig().then(() => enroll($('#name').value)).catch(fail); });
$('#kombify-signin-button').addEventListener('click', () => ensureConfig().then(() => startKombifySignIn()).catch(fail));
$('#renew').addEventListener('click', () => ensureConfig().then(() => renew()).then(render).then(() => status(copy.renewed)).catch(fail));
$('#push').addEventListener('click', () => ensureConfig().then(enablePush).catch(fail));
$('#refresh').addEventListener('click', () => ensureConfig().then(render).catch(fail));
$('#app-pass').addEventListener('submit', (event) => { event.preventDefault(); ensureConfig().then(() => createAppPass($('#app-host').value, $('#app-name').value)).then(render).catch(fail); });

async function start() {
  if ('serviceWorker' in navigator) navigator.serviceWorker.register('/device/sw.js', { scope: '/device/' }).catch(() => {});
  const ios = /iPhone|iPad|iPod/.test(navigator.userAgent);
  $('#install-hint').hidden = !(ios && !navigator.standalone);
  await ensureConfig();
  if (location.pathname === '/device/callback') await finishSignIn();
  if (location.pathname === '/device/kombify/callback') return finishKombifySignIn();
  if (location.hash.startsWith('#home=')) return finishAtHome(location.hash.slice('#home='.length));
  if (location.hash === '#connect') return connectNow();
  if (location.pathname === '/device/launch') {
    const params = new URLSearchParams(location.search);
    return launchInto(params.get('target') || '', params.get('state') || '', location.hash, params.get('passkey') === '1');
  }
  await render();
}
start().catch(async error => {
  // A failed sign-in or launch leaves the person in front of the next step.
  if (config) await render().catch(() => {});
  fail(error);
});
