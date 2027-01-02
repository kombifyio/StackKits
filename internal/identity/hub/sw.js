'use strict';
// Hub service worker: makes the Hub installable, keeps its shell and shows the
// Authority notices by Web Push. Only shell assets enter this cache.
// The worker never handles identity endpoints.
const SHELL = 'stackkit-hub-shell-v16';
const ASSETS = ['/device/', '/device/app.js', '/device/recovery.js', '/device/app.css', '/device/manifest.webmanifest', '/device/icon-192.png', '/device/icon-512.png'];

self.addEventListener('install', (event) => {
  event.waitUntil(caches.open(SHELL).then((cache) => cache.addAll(ASSETS)).then(() => self.skipWaiting()));
});
self.addEventListener('activate', (event) => {
  event.waitUntil(caches.keys().then((keys) => Promise.all(keys.filter((key) => key !== SHELL).map((key) => caches.delete(key)))).then(() => self.clients.claim()));
});
function refresh(path) {
  return fetch(path, { cache: 'no-store' }).then((response) => {
    if (response.ok && response.type === 'basic') return caches.open(SHELL).then((cache) => cache.put(path, response));
    return undefined;
  }).catch(() => undefined);
}
self.addEventListener('fetch', (event) => {
  const url = new URL(event.request.url);
  if (event.request.method !== 'GET' || url.origin !== self.location.origin || !url.pathname.startsWith('/device/')) return;
  // Setup is fetched fresh and must never become the cached sign-in shell.
  if (url.pathname === '/device/setup' || url.pathname.startsWith('/device/setup/')) return;
  // Every navigation inside the scope (the callback included) is the shell.
  const path = event.request.mode === 'navigate' ? '/device/' : url.pathname;
  if (!ASSETS.includes(path)) return;
  event.respondWith(caches.match(path).then((cached) => {
    const update = refresh(path);
    if (cached) { event.waitUntil(update); return cached; }
    return update.then(() => caches.match(path)).then((fresh) => fresh || fetch(event.request));
  }));
});

// Each kind has a title and a text in the person's language.
const TEXTS = {
  en: {
    'enrolled-at-home': ["New device at home", "{name} was connected at home. Open the Hub to undo it within 24 hours."],
    'enrolled-by-passkey': ["New device connected", "{name} was connected with the Owner passkey. Open the Hub to undo it within 24 hours."],
    'enrollment-pending': ["Confirm a new device", "{name} asks to join your account. Open the Hub to confirm or decline it."],
    'recovery-public-certificate-renewal-failing': ["Public certificate not renewed", "The public certificate of your homelab expires within 14 days and its renewal keeps failing. Check the DNS token, then run stackkit reach public-certificate issue."],
    'recovery-vault-admin-login-shown': ["Vault admin login shown", "The admin login of your vault was shown in the Hub. If that was not you, open the Hub and revoke devices you do not know."],
    'recovery-app-login-shown': ["App login shown", "The password or key of an app was shown in the Hub. If that was not you, open the Hub and revoke devices you do not know."],
    'recovery-app-first-account': ["App account being created", "The link to an app’s first administrator account was shown in the Hub. If that was not you, open the Hub and revoke devices you do not know."],
    device: "A device", homelab: "Your homelab", recovery: "An Owner recovery event happened. Open the Hub for details.", details: "Open the Hub for details.",
  },
  de: {
    'enrolled-at-home': ["Neues Gerät zuhause", "{name} wurde zuhause verbunden. Im Hub kannst du das 24 Stunden lang rückgängig machen."],
    'enrolled-by-passkey': ["Neues Gerät verbunden", "{name} wurde mit dem Owner-Passkey verbunden. Im Hub kannst du das 24 Stunden lang rückgängig machen."],
    'enrollment-pending': ["Neues Gerät bestätigen", "{name} möchte zu deinem Konto gehören. Öffne den Hub, um es zu bestätigen oder abzulehnen."],
    'recovery-public-certificate-renewal-failing': ["Öffentliches Zertifikat nicht erneuert", "Das öffentliche Zertifikat deines Homelabs läuft in weniger als 14 Tagen ab und lässt sich nicht erneuern. Prüfe das DNS-Token und führe dann stackkit reach public-certificate issue aus."],
    'recovery-vault-admin-login-shown': ["Admin-Zugang des Tresors gezeigt", "Der Admin-Zugang deines Tresors wurde im Hub gezeigt. Warst du das nicht, öffne den Hub und entferne Geräte, die du nicht kennst."],
    'recovery-app-login-shown': ["Zugang einer App gezeigt", "Das Passwort oder der Schlüssel einer App wurde im Hub gezeigt. Warst du das nicht, öffne den Hub und entferne Geräte, die du nicht kennst."],
    'recovery-app-first-account': ["App-Konto wird angelegt", "Der Link zum ersten Administrator-Konto einer App wurde im Hub gezeigt. Warst du das nicht, öffne den Hub und entferne Geräte, die du nicht kennst."],
    device: "Ein Gerät", homelab: "Dein Homelab", recovery: "Bei der Wiederherstellung des Owner-Zugangs ist etwas passiert. Öffne den Hub für Einzelheiten.", details: "Öffne den Hub für Einzelheiten.",
  },
  fr: {
    'enrolled-at-home': ["Nouvel appareil à la maison", "{name} a été connecté à la maison. Ouvrez le Hub pour annuler pendant 24 heures."],
    'enrolled-by-passkey': ["Nouvel appareil connecté", "{name} a été connecté avec la clé d’accès du propriétaire. Ouvrez le Hub pour annuler pendant 24 heures."],
    'enrollment-pending': ["Confirmer un nouvel appareil", "{name} demande à rejoindre votre compte. Ouvrez le Hub pour accepter ou refuser."],
    'recovery-public-certificate-renewal-failing': ["Certificat public non renouvelé", "Le certificat public de votre homelab expire dans moins de 14 jours et son renouvellement échoue. Vérifiez le jeton DNS, puis exécutez stackkit reach public-certificate issue."],
    'recovery-vault-admin-login-shown': ["Accès admin du coffre affiché", "L’accès admin de votre coffre a été affiché dans le Hub. Si ce n’était pas vous, ouvrez le Hub et retirez les appareils inconnus."],
    'recovery-app-login-shown': ["Accès à une application affiché", "Le mot de passe ou la clé d’une application a été affiché dans le Hub. Si ce n’était pas vous, ouvrez le Hub et retirez les appareils inconnus."],
    'recovery-app-first-account': ["Création d’un compte d’application", "Le lien vers le premier compte administrateur d’une application a été affiché dans le Hub. Si ce n’était pas vous, ouvrez le Hub et retirez les appareils inconnus."],
    device: "Un appareil", homelab: "Votre homelab", recovery: "Un événement concerne la récupération du compte propriétaire. Ouvrez le Hub pour en savoir plus.", details: "Ouvrez le Hub pour en savoir plus.",
  },
  es: {
    'enrolled-at-home': ["Nuevo dispositivo en casa", "{name} se conectó en casa. Abre el Hub para deshacerlo durante 24 horas."],
    'enrolled-by-passkey': ["Nuevo dispositivo conectado", "{name} se conectó con la clave de acceso del propietario. Abre el Hub para deshacerlo durante 24 horas."],
    'enrollment-pending': ["Confirma un nuevo dispositivo", "{name} pide unirse a tu cuenta. Abre el Hub para confirmarlo o rechazarlo."],
    'recovery-public-certificate-renewal-failing': ["Certificado público sin renovar", "El certificado público de tu homelab caduca en menos de 14 días y su renovación falla. Revisa el token de DNS y ejecuta stackkit reach public-certificate issue."],
    'recovery-vault-admin-login-shown': ["Acceso de administrador de la bóveda mostrado", "El acceso de administrador de tu bóveda se mostró en el Hub. Si no fuiste tú, abre el Hub y quita los dispositivos que no conozcas."],
    'recovery-app-login-shown': ["Acceso de una aplicación mostrado", "La contraseña o la clave de una aplicación se mostró en el Hub. Si no fuiste tú, abre el Hub y quita los dispositivos que no conozcas."],
    'recovery-app-first-account': ["Creación de una cuenta de aplicación", "El enlace a la primera cuenta de administrador de una aplicación se mostró en el Hub. Si no fuiste tú, abre el Hub y quita los dispositivos que no conozcas."],
    device: "Un dispositivo", homelab: "Tu homelab", recovery: "Hay una novedad en la recuperación del propietario. Abre el Hub para ver los detalles.", details: "Abre el Hub para ver los detalles.",
  },
  ar: {
    'enrolled-at-home': ["جهاز جديد في المنزل", "تم توصيل {name} في المنزل. افتح Hub للتراجع عن ذلك خلال 24 ساعة."],
    'enrolled-by-passkey': ["تم توصيل جهاز جديد", "تم توصيل {name} بمفتاح مرور المالك. افتح Hub للتراجع عن ذلك خلال 24 ساعة."],
    'enrollment-pending': ["أكّد جهازًا جديدًا", "يطلب {name} الانضمام إلى حسابك. افتح Hub لتأكيده أو رفضه."],
    'recovery-public-certificate-renewal-failing': ["لم تُجدَّد الشهادة العامة", "تنتهي الشهادة العامة لـ homelab خلال 14 يومًا ويفشل تجديدها. تحقق من رمز DNS ثم شغّل stackkit reach public-certificate issue."],
    'recovery-vault-admin-login-shown': ["تم إظهار دخول مدير الخزنة", "تم إظهار دخول مدير الخزنة في Hub. إذا لم تكن أنت، فافتح Hub وأزل الأجهزة التي لا تعرفها."],
    'recovery-app-login-shown': ["تم إظهار دخول تطبيق", "تم إظهار كلمة مرور أو مفتاح أحد التطبيقات في Hub. إذا لم تكن أنت، فافتح Hub وأزل الأجهزة التي لا تعرفها."],
    'recovery-app-first-account': ["يجري إنشاء حساب في تطبيق", "تم إظهار رابط أول حساب مدير لأحد التطبيقات في Hub. إذا لم تكن أنت، فافتح Hub وأزل الأجهزة التي لا تعرفها."],
    device: "جهاز", homelab: "homelab الخاص بك", recovery: "حدث أمر يتعلق باسترداد حساب المالك. افتح Hub لمعرفة التفاصيل.", details: "افتح Hub لمعرفة التفاصيل.",
  },
  hi: {
    'enrolled-at-home': ["घर पर नया डिवाइस", "{name} घर पर जोड़ा गया। 24 घंटे के अंदर इसे वापस लेने के लिए Hub खोलें।"],
    'enrolled-by-passkey': ["नया डिवाइस जुड़ा", "{name} मालिक की पासकी से जोड़ा गया। 24 घंटे के अंदर इसे वापस लेने के लिए Hub खोलें।"],
    'enrollment-pending': ["नए डिवाइस की पुष्टि करें", "{name} आपके खाते से जुड़ना चाहता है। पुष्टि या मना करने के लिए Hub खोलें।"],
    'recovery-public-certificate-renewal-failing': ["सार्वजनिक सर्टिफ़िकेट का नवीनीकरण नहीं हुआ", "आपके होमलैब का सार्वजनिक सर्टिफ़िकेट 14 दिन के अंदर खत्म हो जाएगा और उसका नवीनीकरण नहीं हो पा रहा। DNS टोकन जाँचें, फिर stackkit reach public-certificate issue चलाएँ।"],
    'recovery-vault-admin-login-shown': ["वॉल्ट का एडमिन लॉगिन दिखाया गया", "आपके वॉल्ट का एडमिन लॉगिन Hub में दिखाया गया। अगर यह आपने नहीं किया, तो Hub खोलें और अनजान डिवाइस हटाएँ।"],
    'recovery-app-login-shown': ["ऐप का लॉगिन दिखाया गया", "किसी ऐप का पासवर्ड या कुंजी Hub में दिखाई गई। अगर यह आपने नहीं किया, तो Hub खोलें और अनजान डिवाइस हटाएँ।"],
    'recovery-app-first-account': ["ऐप का खाता बन रहा है", "किसी ऐप के पहले एडमिन खाते का लिंक Hub में दिखाया गया। अगर यह आप नहीं थे, तो Hub खोलें और अनजान डिवाइस हटाएँ।"],
    device: "एक डिवाइस", homelab: "आपका होमलैब", recovery: "मालिक के खाते की रिकवरी में कुछ हुआ है। जानकारी के लिए Hub खोलें।", details: "जानकारी के लिए Hub खोलें।",
  },
  zh: {
    'enrolled-at-home': ["家中有新设备", "{name} 已在家中连接。可在 24 小时内打开 Hub 撤销。"],
    'enrolled-by-passkey': ["已连接新设备", "{name} 已用所有者的通行密钥连接。可在 24 小时内打开 Hub 撤销。"],
    'enrollment-pending': ["确认新设备", "{name} 请求加入你的账户。请打开 Hub 确认或拒绝。"],
    'recovery-public-certificate-renewal-failing': ["公共证书未续期", "你的 homelab 的公共证书将在 14 天内到期，且续期一直失败。请检查 DNS 令牌，然后运行 stackkit reach public-certificate issue。"],
    'recovery-vault-admin-login-shown': ["已显示保险库管理员登录信息", "你的保险库管理员登录信息已在 Hub 中显示。如果不是你本人操作，请打开 Hub 并移除不认识的设备。"],
    'recovery-app-login-shown': ["已显示应用登录信息", "某个应用的密码或密钥已在 Hub 中显示。如果不是你本人操作，请打开 Hub 并移除不认识的设备。"],
    'recovery-app-first-account': ["正在创建应用账户", "某个应用的首个管理员账户链接已在 Hub 中显示。如果不是你本人操作，请打开 Hub 并移除不认识的设备。"],
    device: "一台设备", homelab: "你的 homelab", recovery: "所有者恢复有新动态。请打开 Hub 查看详情。", details: "请打开 Hub 查看详情。",
  },
};
const TEXT = TEXTS[navigator.language.split('-')[0].toLowerCase()] || TEXTS.en;
self.addEventListener('push', (event) => {
  let notice = {};
  try { notice = event.data ? event.data.json() : {}; } catch { notice = {}; }
  const known = Array.isArray(TEXT[notice.kind]) ? TEXT[notice.kind] : [TEXT.homelab, notice.kind && notice.kind.startsWith('recovery-') ? TEXT.recovery : TEXT.details];
  const [title, body] = known.map((text) => text.replace('{name}', () => notice.deviceName || TEXT.device));
  event.waitUntil(self.registration.showNotification(title, { body, tag: notice.noticeId || 'hub', icon: '/device/icon-192.png', data: { url: '/device/' } }));
});
self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  event.waitUntil(self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then((windows) => {
    const open = windows.find((client) => new URL(client.url).pathname.startsWith('/device/'));
    return open ? open.focus() : self.clients.openWindow('/device/');
  }));
});
