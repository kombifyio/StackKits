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
  if (!response.ok) throw new Error('The Hub is not ready on this server yet.');
  const served = Date.parse(response.headers.get('Date'));
  if (served) clockSkew = Math.abs(served - Date.now()) > 5000 ? served - Date.now() : 0;
  config = await response.json();
}
async function answer(response) {
  let body = {};
  try { body = await response.json(); } catch { /* empty */ }
  if (!response.ok) {
    const error = new Error(body.user_guidance || body.reason_code || ('Request failed: ' + response.status));
    error.reason = body.reason_code;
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
async function currentCredential() {
  const credential = await stored('credential');
  if (!credential) throw new Error('This device is not connected yet.');
  if (Date.parse(credential.expiresAt) - homeNow() < 5 * 60 * 1000) return renew();
  return credential;
}

// renew asks for a new one-hour credential with a DPoP proof; after 24 hours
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
  if (!flow || params.get('state') !== flow.state || !params.get('code') || Date.now() - flow.at > 10 * 60 * 1000) {
    throw new Error('The sign-in could not be matched to this device. Try again.');
  }
  const { idToken } = await answer(await fetch('/api/v1/identity/hub/token', {
    method: 'POST', cache: 'no-store', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ code: params.get('code'), verifier: flow.verifier }),
  }));
  if (flow.action === 'enroll') return submitEnrollment(flow, idToken);
  if (flow.action === 'renew') {
    await renew(idToken, flow.jti);
    if (flow.then && flow.then.launch) return launchInto(flow.then.launch.target, flow.then.launch.state);
    if (flow.then && flow.then.appPass) return createAppPass(flow.then.appPass.host, flow.then.appPass.name);
    if (flow.then && flow.then.appOidc) return startAppOidcSession(flow.then.appOidc.host, flow.then.appOidc.name);
    return status('Your passkey is confirmed; this device stays connected.');
  }
  if (flow.action === 'prepare-recovery') return ownerRecovery.prepared(flow, idToken);
  if (flow.action === 'approve') {
    await deviceRequest('POST', paths.approvals + '/' + encodeURIComponent(flow.id), { stepUp: idToken });
    return status(copy.approved);
  }
  if (flow.action === 'confirm') {
    await deviceRequest('POST', '/api/v1/identity/home/enrollments/' + encodeURIComponent(flow.deviceId) + '/confirm', { challenge: flow.challenge, stepUp: idToken });
    return status('The other device is confirmed.');
  }
  if (flow.action === 'app-oidc') {
    const { secret, header } = await deviceRequest('POST', paths.appOidcSessions, { host: flow.host, name: flow.name, idToken, jti: flow.jti });
    $('#app-oidc-secret').value = header + ': ' + secret;
    $('#app-oidc-created').hidden = false;
    return status('Device-bound app OIDC session created. Enter it in the client now; it is shown only once.');
  }
  throw new Error('Unknown sign-in step.');
}

// ---- enrollment ----------------------------------------------------------
async function enroll(name) {
  approvalDelay = 5000;
  const jti = random();
  const nonce = await sha256('stackkit-device-enrollment/v1\0' + await thumbprint(await deviceKey()) + '\0' + jti);
  await signIn({ action: 'enroll', name, jti }, nonce);
}
// At home the Hub reaches the Authority's LAN enrollment listener directly;
// only that listener decides home. Anywhere else (or when the listener
// refuses), the same sign-in is submitted away and waits for a confirmation.
async function submitEnrollment(flow, idToken) {
  const body = JSON.stringify({ name: flow.name, custody: 'software', person: idToken });
  const post = async (url) => fetch(url, { method: 'POST', cache: 'no-store', headers: { 'Content-Type': 'application/json', DPoP: await proof('POST', url, flow.jti) }, body });
  let response;
  if (config.homeEnrollmentUrl) {
    try { response = await post(config.homeEnrollmentUrl); } catch { response = undefined; }
    if (response && (response.status === 403 || response.status === 503)) {
      const reason = (await response.clone().json().catch(() => ({}))).reason_code;
      if (reason === 'not_at_home' || reason === 'enrollment_listener_required' || reason === 'enrollment_unavailable') response = undefined;
    }
  }
  if (!response) response = await post(config.awayEnrollmentUrl);
  let outcome;
  try {
    outcome = await answer(response);
  } catch (error) {
    if (error.reason === 'device_key_revoked') await stored('deviceKey', null);
    // The answer to an earlier submission of this key was lost on its way.
    if (error.reason !== 'device_conflict' || !await reclaimEnrollment(flow.name)) throw error;
    return openWaitingService();
  }
  await stored('name', flow.name);
  if (outcome.credential) {
    await stored('credential', outcome.credential);
    await stored('pending', null);
    if (await openWaitingService()) return;
    status(config.firstDevice ? copy.connected : 'This device is connected. Your other devices and the Owner were told and can undo it within 24 hours.');
  } else {
    await stored('pending', {
      deviceId: outcome.device.id, name: flow.name, until: outcome.device.approval.pendingUntil,
      confirmer: outcome.notice?.confirmer, passkeyFrom: outcome.device.approval.passkeyFrom,
    });
  }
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
async function openWaitingService() {
  const waiting = await stored('service');
  await stored('service', null);
  if (!waiting || Date.now() - waiting.at > 60 * 60 * 1000 || !servedHost(new URL(waiting.target).hostname)) return false;
  status('Opening ' + new URL(waiting.target).hostname + ' ...');
  location.replace(waiting.target);
  return true;
}

// ---- browser launch (homelab identity target §6.3) ------------------------
// The Access Gate sent this browser here for one URL of the homelab. The Hub
// signs a 60 second launch proof with the device key for exactly that host;
// the Gate exchanges it for a session of this browser on that host.
async function launchInto(target, state) {
  const url = new URL(target);
  if (url.protocol !== 'https:' || url.port !== '' || !servedHost(url.hostname)) {
    throw new Error('This link does not lead to a service of your homelab.');
  }
  const canKombify = config.kombifySignInEnabled === true &&
    Array.isArray(config.kombifyLaunchHosts) &&
    config.kombifyLaunchHosts.includes(url.hostname);
  pendingKombifyLaunch = canKombify ? { host: url.hostname, target, state } : null;
  if (!await stored('credential')) {
    await stored('service', { target, at: Date.now() });
    await render();
    if (!$('#connect').hidden) status(copy.connectFirst + ' ' + url.hostname);
    return;
  }
  afterVerification = { launch: { target, state } };
  const credential = await currentCredential();
  const launchURL = 'https://' + url.host + '/.well-known/stackkit/launch';
  const pair = await deviceKey();
  const proof = await signJWT(pair, { typ: 'stackkit-launch+jwt', alg: 'ES256', jwk: await publicJWK(pair) },
    { jti: random(), htm: 'GET', htu: launchURL, iat: Math.floor(homeNow() / 1000), ath: await sha256(credential.credential), state, target });
  status('Opening ' + url.hostname + ' ...');
  location.replace(launchURL + '?' + new URLSearchParams({ state, target, credential: credential.credential, proof }).toString());
}

// ---- kombify-account sign-in (D-2026-12-16-08, user-tier forward-auth) ----
async function startKombifySignIn() {
  if (!pendingKombifyLaunch || config.kombifySignInEnabled !== true) {
    throw new Error(copy.kombifyUnavailable);
  }
  const { host, target, state } = pendingKombifyLaunch;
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
  status('Opening ' + launch.hostname + ' ...');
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
    return status('App pass created. Enter it in the app now; it is shown only once.');
  } catch (error) {
    if (error.reason !== 'user_verification_required') throw error;
    afterVerification = { appPass: { host, name } };
    await verifyUser();
    return undefined;
  }
}

// ---- device-bound app OIDC sessions ---------------------------------------
// Native apps that authenticate through Pocket ID OIDC (such as Bitwarden
// against Vaultwarden) bind a per-device credential with a fresh passkey
// sign-in whose nonce names this device, the target host and a single-use jti.
async function startAppOidcSession(host, name) {
  afterVerification = { appOidc: { host, name } };
  try {
    await currentCredential();
  } finally {
    if (afterVerification && afterVerification.appOidc) afterVerification = null;
  }
  const jti = random();
  const nonce = await sha256('stackkit-app-oidc-session/v1\0' + await thumbprint(await deviceKey()) + '\0' + host + '\0' + jti);
  await signIn({ action: 'app-oidc', host, name, jti }, nonce);
}

// ---- notices and push ----------------------------------------------------
async function confirmNotice(notice) {
  const challenge = random();
  const nonce = await sha256('stackkit.homelab-step-up/v1\0' + notice.stepUp.class + '\0' + notice.stepUp.digest + '\0' + challenge);
  await signIn({ action: 'confirm', deviceId: notice.deviceId, challenge }, nonce);
}
// An Owner approval: a console action that changes identity custody waits
// for the Owner's passkey step-up bound to exactly its action digest.
async function approve(request) {
  const nonce = await sha256('stackkit.homelab-step-up/v1\0' + request.stepUp.class + '\0' + request.stepUp.digest + '\0' + request.challenge);
  await signIn({ action: 'approve', id: request.id }, nonce);
}
async function enablePush() {
  if (!('serviceWorker' in navigator) || !('PushManager' in window)) throw new Error('This browser has no Web Push. On iPhone and iPad, add the Hub to the Home Screen first.');
  if (!config.vapidPublicKey) throw new Error('This server does not send notifications yet.');
  const registration = await navigator.serviceWorker.ready;
  if ((await Notification.requestPermission()) !== 'granted') throw new Error('Notifications are blocked for the Hub.');
  const subscription = await registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: fromB64u(config.vapidPublicKey) });
  const json = subscription.toJSON();
  await deviceRequest('POST', paths.push, { endpoint: json.endpoint, keys: { p256dh: json.keys.p256dh, auth: json.keys.auth } });
  status('Notifications are on for this device.');
}

// ---- view ----------------------------------------------------------------
function status(message) { $('#status').textContent = message; }
function fail(error) {
  const text = { enrollment_denied: copy.again, sign_in_failed: copy.again, device_key_revoked: copy.again, device_conflict: copy.nameTaken }[error?.reason];
  status(text || error?.message || 'Something went wrong.');
}
function item(text, actions) {
  const li = document.createElement('li');
  const label = document.createElement('span');
  label.textContent = text;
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
    askOwner: "Ask the Owner to confirm your first device in the Hub.",
    unknown: "Check Notices on another device or ask the Owner.",
    deadline: "Confirm by",
    expired: "The request expired. Sign in again to start a new one.",
    unavailable: "Could not check the request. Check the connection to your home and try again.",
    connected: "Device connected.",
    reachTitle: "Ways to your services",
    reachHome: "At home",
    reachAway: "Away",
    reachLast: "last request",
    reachNone: "no request since",
    reachOff: "off",
    reachVpnOn: "The VPN is on. Its devices connect as if at home.",
    reachVpnOff: "The VPN is off.",
    reachVpnUnknown: "Could not read whether the VPN is on.",
    lastUsed: "Last used",
    passHelp: "Only for apps that can send a custom header. Choose the matching service and keep your usual app login.",
    oidcHelp: "Choose this option for supported Pocket ID apps with custom headers. Sign in with your passkey and copy the header into the app. Renew access before it expires.",
    connectHint: "Your homelab keeps its own passkey because it protects administration, the vault, and recovery. At home this device connects at once; away, confirm on another connected device or ask the Owner.",
    connectHintFirst: "Your homelab keeps its own passkey because it protects administration, the vault, and recovery. The Owner's first device connects at once with it. Every further device is confirmed on a connected one.",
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
    approved: "Approved. The command on your server continues now.",
    approveFrom: "This device connected with the passkey alone. It can approve from",
    newRecoveryCode: "Replace the recovery code. Your current code stops working.",
    newRecoveryKey: "Replace the recovery key and code. Your current code stops working, and new recovery sets need the new key.",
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
    ownDevice: "Öffne den Hub auf einem deiner anderen verbundenen Geräte und bestätige die Anfrage unter „Notices“.",
    askOwner: "Bitte den Owner, dein erstes Gerät im Hub zu bestätigen.",
    unknown: "Prüfe „Notices“ auf einem anderen Gerät oder frage den Owner.",
    deadline: "Bestätigen bis",
    expired: "Die Anfrage ist abgelaufen. Melde dich für eine neue Anfrage erneut an.",
    unavailable: "Die Anfrage konnte nicht geprüft werden. Prüfe die Verbindung nach Hause und versuche es erneut.",
    connected: "Gerät verbunden.",
    reachTitle: "Wege zu deinen Diensten",
    reachHome: "Zuhause",
    reachAway: "Unterwegs",
    reachLast: "letzte Anfrage",
    reachNone: "keine Anfrage seit",
    reachOff: "aus",
    reachVpnOn: "Das VPN ist an. Seine Geräte verbinden sich wie zuhause.",
    reachVpnOff: "Das VPN ist aus.",
    reachVpnUnknown: "Ob das VPN an ist, ließ sich nicht lesen.",
    lastUsed: "Zuletzt genutzt",
    passHelp: "Nur für Apps mit eigenen HTTP-Headern. Wähle den passenden Dienst. Deine übliche App-Anmeldung bleibt erforderlich, falls der Dienst sie verlangt.",
    oidcHelp: "Für unterstützte Pocket-ID-Apps mit eigenen HTTP-Headern. Melde dich per Passkey an und kopiere den Header in die App. Erneuere den Zugang vor Ablauf.",
    connectHint: "Dein Homelab behält einen eigenen Passkey, weil er Verwaltung, Tresor und Wiederherstellung schützt. Zuhause verbindet sich dieses Gerät sofort; unterwegs bestätigst du es auf einem anderen verbundenen Gerät oder fragst den Owner.",
    connectHintFirst: "Dein Homelab behält einen eigenen Passkey, weil er Verwaltung, Tresor und Wiederherstellung schützt. Das erste Gerät des Owners verbindet sich damit sofort. Jedes weitere bestätigst du auf einem verbundenen Gerät.",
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
    approved: "Freigegeben. Der Befehl auf deinem Server läuft jetzt weiter.",
    approveFrom: "Dieses Gerät hat sich nur mit dem Passkey verbunden. Es kann freigeben ab",
    newRecoveryCode: "Wiederherstellungscode ersetzen. Dein bisheriger Code gilt dann nicht mehr.",
    newRecoveryKey: "Wiederherstellungsschlüssel und -code ersetzen. Dein bisheriger Code gilt dann nicht mehr, neue Sicherungen brauchen den neuen Schlüssel.",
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
    ownDevice: "Ouvrez le Hub sur un autre appareil connecté et confirmez la demande sous « Notices ».",
    askOwner: "Demandez au propriétaire de confirmer votre premier appareil dans le Hub.",
    unknown: "Consultez « Notices » sur un autre appareil ou contactez le propriétaire.",
    deadline: "Confirmer avant le",
    expired: "La demande a expiré. Reconnectez-vous pour en créer une autre.",
    unavailable: "Vérification impossible. Vérifiez la connexion au domicile et réessayez.",
    connected: "Appareil connecté.",
    reachTitle: "Accès à vos services",
    reachHome: "À la maison",
    reachAway: "À l’extérieur",
    reachLast: "dernière requête",
    reachNone: "aucune requête depuis le",
    reachOff: "désactivé",
    reachVpnOn: "Le VPN est activé. Ses appareils se connectent comme à la maison.",
    reachVpnOff: "Le VPN est désactivé.",
    reachVpnUnknown: "Impossible de lire si le VPN est activé.",
    lastUsed: "Dernière utilisation",
    passHelp: "Pour les applications acceptant un en-tête personnalisé. Sélectionnez le service et conservez votre connexion habituelle.",
    oidcHelp: "Pour les applications Pocket ID compatibles avec les en-têtes personnalisés. Utilisez votre clé d’accès et copiez l’en-tête dans l’application. Renouvelez l’accès avant son expiration.",
    connectHint: "Votre homelab garde sa propre clé d’accès, parce qu’elle protège l’administration, le coffre et la récupération. À la maison, cet appareil se connecte aussitôt ; à distance, confirmez sur un autre appareil connecté ou demandez au propriétaire.",
    connectHintFirst: "Votre homelab garde sa propre clé d’accès, parce qu’elle protège l’administration, le coffre et la récupération. Le premier appareil du propriétaire se connecte aussitôt avec elle. Chaque autre appareil est confirmé sur un appareil connecté.",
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
    approved: "Approuvé. La commande continue sur votre serveur.",
    approveFrom: "Cet appareil s’est connecté avec la seule clé d’accès. Il peut approuver à partir du",
    newRecoveryCode: "Remplacer le code de récupération. Le code actuel ne fonctionnera plus.",
    newRecoveryKey: "Remplacer la clé et le code de récupération. Le code actuel ne fonctionnera plus et les nouvelles sauvegardes exigeront la nouvelle clé.",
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
    ownDevice: "Abre el Hub en otro dispositivo conectado y confirma la solicitud en «Notices».",
    askOwner: "Pide al propietario que confirme tu primer dispositivo en el Hub.",
    unknown: "Revisa «Notices» en otro dispositivo o pregunta al propietario.",
    deadline: "Confirmar antes de",
    expired: "La solicitud ha caducado. Inicia sesión para crear otra.",
    unavailable: "No se pudo comprobar. Revisa la conexión con tu hogar y vuelve a intentarlo.",
    connected: "Dispositivo conectado.",
    reachTitle: "Accesos a tus servicios",
    reachHome: "En casa",
    reachAway: "Fuera de casa",
    reachLast: "última solicitud",
    reachNone: "sin solicitudes desde",
    reachOff: "desactivado",
    reachVpnOn: "La VPN está activada. Sus dispositivos se conectan como en casa.",
    reachVpnOff: "La VPN está desactivada.",
    reachVpnUnknown: "No se pudo leer si la VPN está activada.",
    lastUsed: "Último uso",
    passHelp: "Solo para aplicaciones que permiten encabezados personalizados. Elige el servicio y conserva tu inicio de sesión habitual.",
    oidcHelp: "Para aplicaciones de Pocket ID compatibles con encabezados personalizados. Usa tu clave de acceso y copia el encabezado en la aplicación. Renueva el acceso antes de que caduque.",
    connectHint: "Tu homelab conserva su propia clave de acceso porque protege la administración, la bóveda y la recuperación. En casa este dispositivo se conecta al momento; fuera, confírmalo en otro dispositivo conectado o pídeselo al propietario.",
    connectHintFirst: "Tu homelab conserva su propia clave de acceso porque protege la administración, la bóveda y la recuperación. El primer dispositivo del propietario se conecta al momento con ella. Cada dispositivo más se confirma en uno conectado.",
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
    approved: "Aprobado. El comando continúa en tu servidor.",
    approveFrom: "Este dispositivo se conectó solo con la clave de acceso. Puede aprobar a partir del",
    newRecoveryCode: "Sustituir el código de recuperación. El código actual dejará de funcionar.",
    newRecoveryKey: "Sustituir la clave y el código de recuperación. El código actual dejará de funcionar y las copias nuevas necesitarán la clave nueva.",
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
    ownDevice: "افتح Hub على جهاز آخر متصل وأكّد الطلب ضمن «Notices».",
    askOwner: "اطلب من المالك تأكيد جهازك الأول في Hub.",
    unknown: "تحقق من «Notices» على جهاز آخر أو اسأل المالك.",
    deadline: "أكّد قبل",
    expired: "انتهت صلاحية الطلب. سجّل الدخول لبدء طلب جديد.",
    unavailable: "تعذّر التحقق. افحص الاتصال بالمنزل وحاول مجددًا.",
    connected: "تم توصيل الجهاز.",
    reachTitle: "طرق الوصول إلى خدماتك",
    reachHome: "في المنزل",
    reachAway: "خارج المنزل",
    reachLast: "آخر طلب",
    reachNone: "لا طلبات منذ",
    reachOff: "متوقف",
    reachVpnOn: "شبكة VPN مفعّلة. تتصل أجهزتها كما لو كانت في المنزل.",
    reachVpnOff: "شبكة VPN متوقفة.",
    reachVpnUnknown: "تعذّرت قراءة حالة شبكة VPN.",
    lastUsed: "آخر استخدام",
    passHelp: "للتطبيقات التي تدعم ترويسة مخصصة فقط. اختر الخدمة واحتفظ بتسجيل الدخول المعتاد.",
    oidcHelp: "لتطبيقات Pocket ID المتوافقة مع الترويسات المخصصة. استخدم مفتاح المرور وانسخ الترويسة إلى التطبيق. جدّد الوصول قبل انتهاء صلاحيته.",
    connectHint: "يحتفظ homelab بمفتاح مرور خاص به لأنه يحمي الإدارة والخزنة والاستعادة. في المنزل يتصل هذا الجهاز فورًا؛ وخارج المنزل أكّده من جهاز آخر متصل أو اطلب ذلك من المالك.",
    connectHintFirst: "يحتفظ homelab بمفتاح مرور خاص به لأنه يحمي الإدارة والخزنة والاستعادة. يتصل به أول جهاز للمالك فورًا، ويُؤكَّد كل جهاز آخر من جهاز متصل.",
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
    approved: "تمت الموافقة. يتابع الأمر الآن على خادمك.",
    approveFrom: "اتصل هذا الجهاز بمفتاح المرور وحده. يمكنه الموافقة ابتداءً من",
    newRecoveryCode: "استبدال رمز الاسترداد. سيتوقف رمزك الحالي عن العمل.",
    newRecoveryKey: "استبدال مفتاح الاسترداد ورمزه. سيتوقف رمزك الحالي عن العمل، وستحتاج النسخ الجديدة إلى المفتاح الجديد.",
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
    ownDevice: "दूसरे जुड़े डिवाइस पर Hub खोलें और “Notices” में अनुरोध की पुष्टि करें।",
    askOwner: "मालिक से Hub में आपके पहले डिवाइस की पुष्टि करने को कहें।",
    unknown: "दूसरे डिवाइस पर “Notices” देखें या मालिक से पूछें।",
    deadline: "इस समय तक पुष्टि करें",
    expired: "अनुरोध की समय सीमा समाप्त हो गई। नए अनुरोध के लिए फिर से साइन इन करें।",
    unavailable: "जाँच नहीं हो सकी। घर से कनेक्शन जाँचकर फिर कोशिश करें।",
    connected: "डिवाइस जुड़ गया।",
    reachTitle: "आपकी सेवाओं तक के रास्ते",
    reachHome: "घर पर",
    reachAway: "घर से बाहर",
    reachLast: "पिछला अनुरोध",
    reachNone: "तब से कोई अनुरोध नहीं:",
    reachOff: "बंद",
    reachVpnOn: "VPN चालू है। इसके डिवाइस घर की तरह ही जुड़ते हैं।",
    reachVpnOff: "VPN बंद है।",
    reachVpnUnknown: "VPN चालू है या नहीं, यह पढ़ा नहीं जा सका।",
    lastUsed: "अंतिम बार इस्तेमाल",
    passHelp: "सिर्फ़ कस्टम हेडर वाले ऐप के लिए। सही सेवा चुनें और अपना सामान्य लॉगिन बनाए रखें।",
    oidcHelp: "कस्टम हेडर वाले समर्थित Pocket ID ऐप के लिए। पासकी से साइन इन करें और हेडर ऐप में कॉपी करें। समय सीमा से पहले पहुँच फिर से चालू करें।",
    connectHint: "आपका होमलब अपनी पासकी रखता है, क्योंकि यही प्रशासन, वॉल्ट और रिकवरी की रक्षा करती है। घर पर यह डिवाइस तुरंत जुड़ जाता है; बाहर होने पर दूसरे जुड़े डिवाइस से पुष्टि करें या मालिक से पूछें।",
    connectHintFirst: "आपका होमलैब अपनी पासकी रखता है, क्योंकि यही प्रशासन, वॉल्ट और रिकवरी की रक्षा करती है। मालिक का पहला डिवाइस इससे तुरंत जुड़ जाता है। हर अगले डिवाइस की पुष्टि किसी जुड़े डिवाइस पर होती है।",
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
    approved: "मंज़ूर हो गया। आपके सर्वर पर कमांड अब आगे बढ़ रही है।",
    approveFrom: "यह डिवाइस केवल पासकी से जुड़ा है। यह इस समय से मंज़ूरी दे सकता है:",
    newRecoveryCode: "रिकवरी कोड बदलें। आपका मौजूदा कोड काम करना बंद कर देगा।",
    newRecoveryKey: "रिकवरी कुंजी और कोड बदलें। आपका मौजूदा कोड काम करना बंद कर देगा और नए बैकअप के लिए नई कुंजी चाहिए होगी।",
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
    ownDevice: "在另一台已连接设备上打开 Hub，在“Notices”中确认申请。",
    askOwner: "请所有者在 Hub 中确认你的第一台设备。",
    unknown: "请在另一台设备上查看“Notices”或联系所有者。",
    deadline: "确认截止时间",
    expired: "申请已过期。请重新登录以发起新申请。",
    unavailable: "无法检查申请。请检查与家庭网络的连接，然后重试。",
    connected: "设备已连接。",
    reachTitle: "访问服务的途径",
    reachHome: "在家",
    reachAway: "外出",
    reachLast: "上次请求",
    reachNone: "自此无请求：",
    reachOff: "关闭",
    reachVpnOn: "VPN 已开启。其设备的连接方式与在家相同。",
    reachVpnOff: "VPN 已关闭。",
    reachVpnUnknown: "无法读取 VPN 是否开启。",
    lastUsed: "上次使用",
    passHelp: "仅适用于支持自定义请求头的应用。请选择相应服务，并保留原来的应用登录方式。",
    oidcHelp: "适用于支持自定义请求头的 Pocket ID 应用。使用通行密钥登录并将请求头复制到应用中。请在到期前续期。",
    connectHint: "你的 homelab 保留自己的通行密钥，因为它保护管理、保险库和恢复。在家中此设备会立即连接；外出时请在另一台已连接设备上确认，或联系所有者。",
    connectHintFirst: "你的 homelab 保留自己的通行密钥，因为它保护管理、保险库和恢复。所有者的第一台设备用它即可立即连接。之后的每台设备都在已连接的设备上确认。",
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
    approved: "已批准。服务器上的命令现在继续执行。",
    approveFrom: "此设备仅通过通行密钥连接。从以下时间起可以批准：",
    newRecoveryCode: "更换恢复代码。当前代码将失效。",
    newRecoveryKey: "更换恢复密钥和恢复代码。当前代码将失效，新的恢复备份需要使用新密钥。",
  },
};
const language = navigator.language.split('-')[0].toLowerCase();
const copy = messages[language] || messages.en;
// Built here, not in the page: while the worker changes versions, this script
// can meet an older cached page.
const reachSection = document.createElement('div');
reachSection.id = 'reach';
reachSection.hidden = true;
reachSection.innerHTML = '<h3 id="reach-title"></h3><ul id="reach-list"></ul><p id="reach-vpn"></p>';
$('#open-services').after(reachSection);
if (language === 'ar') $('#waiting').dir = $('#open-services').dir = $('#reach').dir = $('#connect').dir = $('#kombify-signin').dir = $('#approvals-section').dir = 'rtl';
$('#restart').textContent = copy.restart;
$('#reach-title').textContent = copy.reachTitle;
$('#reach').lang = messages[language] ? language : 'en';
$('#check-approval').textContent = copy.check;
$('#pass-help').textContent = copy.passHelp;
$('#oidc-help').textContent = copy.oidcHelp;
$('#connect-hint').textContent = copy.connectHint;
$('#kombify-signin-title').textContent = copy.kombifyTitle;
$('#kombify-signin-hint').textContent = copy.kombifyHint;
$('#kombify-signin-button').textContent = copy.kombifyButton;
// The server's own command names the action; any other text shows as it is.
const approvalTexts = new Map([
  ['Replace the recovery code', copy.newRecoveryCode],
  ['Replace the recovery key and recovery code', copy.newRecoveryKey],
]);
const approvalText = request => (request.stepUp?.class === 'custody-change' && approvalTexts.get(request.summary)) || request.summary;
$('#approvals-section h3').textContent = copy.approvals;
$('#approvals-section').lang = messages[language] ? language : 'en';
let approvalTimer;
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
  showReach();
}

function serviceDestination(entry) {
  const host = entry?.host;
  if (typeof host !== 'string' || host.length > 253 ||
      !/^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(host) ||
      !(Date.parse(entry.expiresAt) > homeNow())) return null;
  return 'https://' + host + '/';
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
  $('#reach-vpn').textContent = !services.length || cloudHome ? '' :
    { on: copy.reachVpnOn, off: copy.reachVpnOff }[reach.vpn] || copy.reachVpnUnknown;
  $('#reach-list').replaceChildren(...services.map(service => {
    const row = document.createElement('li');
    const address = document.createElement('strong');
    address.dir = 'ltr';
    address.textContent = service.host + (service.path === '/' ? '' : service.path);
    const target = 'https://' + service.host + service.path;
    if ((service.home?.allowed || service.away?.allowed) && new URL(target).hostname === service.host && servedHost(service.host)) {
      const link = document.createElement('a');
      link.href = target;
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
    if (!section.hidden || !reachSection.hidden || active) reset(copy.offline, true);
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
    if (!navigator.onLine) return reset(copy.offline, true);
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
    $('#connect-setup')?.setAttribute('hidden', '');
  }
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
    device.name + (device.id === self ? ' (this device)' : '') + (device.revoked ? ' - revoked' : device.approval.mode === 'pending' ? ' - waiting' : '') +
      (Date.parse(device.lastUsedAt) > 0 ? ' · ' + copy.lastUsed + ' ' + new Date(device.lastUsedAt).toLocaleString() : ''),
    device.revoked ? [] : [['Revoke', async () => { await deviceRequest('POST', paths.devices + '/' + encodeURIComponent(device.id) + '/revoke', {}); if (device.id === self) { for (const key of ['credential', 'deviceKey', 'name']) await stored(key, null); } }]],
  )));
  const { notices } = await deviceRequest('GET', paths.notices);
  $('#notices').replaceChildren(...(notices ?? []).filter((n) => n.state === 'open' && !(n.kind === 'enrolled-by-passkey' && n.deviceId === self)).map((notice) => item(
    ({ 'enrollment-pending': 'Waiting: ', 'enrolled-by-passkey': 'Connected with the Owner passkey: ' }[notice.kind] || 'Enrolled at home: ') + notice.deviceName,
    [['Undo', () => deviceRequest('POST', paths.notices + '/' + encodeURIComponent(notice.id) + '/undo', {})]]
      .concat(notice.kind === 'enrollment-pending' && notice.deviceId !== self ? [['Confirm', () => confirmNotice(notice)]] : []),
  )));
  const passList = await deviceRequest('GET', paths.appPasses);
  const passes = passList.passes ?? [];
  const hosts = passList.hosts ?? [];
  $('#app-pass').hidden = !hosts.length;
  $('#apps-section').hidden = hosts.length === 0 && passes.length === 0;
  $('#app-host').replaceChildren(...hosts.map((host) => { const option = document.createElement('option'); option.value = host; option.textContent = host; return option; }));
  $('#app-passes').replaceChildren(...passes.map((pass) => item(
    pass.name + ' - ' + pass.host + (pass.revokedAt ? ' - revoked' : ' - until ' + pass.expiresAt.slice(0, 10)),
    pass.revokedAt ? [] : [['Revoke', () => deviceRequest('POST', paths.appPasses + '/' + encodeURIComponent(pass.id) + '/revoke', {})]],
  )));
  const oidcList = await deviceRequest('GET', paths.appOidcSessions);
  const oidcSessions = oidcList.sessions ?? [];
  const oidcHosts = oidcList.hosts ?? [];
  $('#app-oidc').hidden = !oidcHosts.length;
  $('#app-oidc-section').hidden = oidcHosts.length === 0 && oidcSessions.length === 0;
  $('#app-oidc-host').replaceChildren(...oidcHosts.map((host) => { const option = document.createElement('option'); option.value = host; option.textContent = host; return option; }));
  $('#app-oidc-sessions').replaceChildren(...oidcSessions.map((session) => item(
    session.name + ' - ' + session.host + (session.revokedAt ? ' - revoked' : ' - until ' + session.expiresAt.slice(0, 10)),
    session.revokedAt ? [] : [['Revoke', () => deviceRequest('POST', paths.appOidcSessions + '/' + encodeURIComponent(session.id) + '/revoke', {})]],
  )));
  // A slow route read must not delay the Owner's approval queue.
  void renderServices(credential.device, view, passes.length + oidcSessions.length > 0)
    .catch(error => { if (!view.aborted) fail(error); });
  // A home with a LAN answers Owner approvals only there; away the list is empty.
  const { requests, approvableFrom } = await deviceRequest('GET', paths.approvals).catch((error) => {
    if (error.reason === 'lan_only') return { requests: [] };
    throw error;
  });
  $('#approvals-section').hidden = !requests?.length;
  $('#approvals').replaceChildren(...(requests ?? []).map((request) => item(
    approvalText(request) + (approvableFrom ? ' ' + copy.approveFrom + ' ' + new Date(approvableFrom).toLocaleString() : ''),
    approvableFrom ? [] : [[copy.approve, () => approve(request)]],
  )));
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
$('#renew').addEventListener('click', () => ensureConfig().then(() => renew()).then(render).then(() => status('Renewed.')).catch(fail));
$('#push').addEventListener('click', () => ensureConfig().then(enablePush).catch(fail));
$('#refresh').addEventListener('click', () => ensureConfig().then(render).catch(fail));
$('#app-pass').addEventListener('submit', (event) => { event.preventDefault(); ensureConfig().then(() => createAppPass($('#app-host').value, $('#app-name').value)).then(render).catch(fail); });
$('#app-oidc').addEventListener('submit', (event) => { event.preventDefault(); ensureConfig().then(() => startAppOidcSession($('#app-oidc-host').value, $('#app-oidc-name').value)).catch(fail); });

async function start() {
  if ('serviceWorker' in navigator) navigator.serviceWorker.register('/device/sw.js', { scope: '/device/' }).catch(() => {});
  const ios = /iPhone|iPad|iPod/.test(navigator.userAgent);
  $('#install-hint').hidden = !(ios && !navigator.standalone);
  await ensureConfig();
  if (location.pathname === '/device/callback') await finishSignIn();
  if (location.pathname === '/device/kombify/callback') return finishKombifySignIn();
  if (location.pathname === '/device/launch') {
    const params = new URLSearchParams(location.search);
    return launchInto(params.get('target') || '', params.get('state') || '');
  }
  await render();
}
start().catch(async error => {
  if (!navigator.onLine) return status(copy.offline);
  // A failed sign-in or launch leaves the person in front of the next step.
  if (config) await render().catch(() => {});
  fail(error);
});
