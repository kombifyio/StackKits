'use strict';
// A separate Owner action. Do not renew a lost passkey first or persist the
// recovery code or the one-time Pocket ID destination in browser storage.
const ownerRecovery = (() => {
  const translations = {
    en: {
      title: "Owner recovery",
      guide: "Use a device you already connected. Have your offline recovery code ready. For a household account, ask the Owner to reset your passkey.",
      pin: "Enable recovery with my passkey",
      prepared: "This device can request recovery. Keep your backup and code offline. After a request, wait 24 hours and return here with the same code within the next 72 hours.",
      code: "Recovery code",
      request: "Request recovery",
      finish: "Set up a new passkey",
      cancel: "Cancel recovery",
      confirm: "Cancel the current recovery for the Owner?",
      cancelled: "Recovery cancelled.",
      cancelUsed: "This device already cancelled a recovery once. If this one is not yours, remove the other device under your devices, or replace the recovery code at the server.",
      none: "No pending recovery.",
      missing: "Connect this device at home first. If you lost all passkeys, use a previously prepared Owner device or the local console.",
      denied: "Check your recovery code and device. Avoid repeated attempts. Use the local console if needed.",
      range: "Return to this device between {start} and {end}.",
      format: "Check the 24 characters of your offline code.",
      check: "Check device",
      pending: "A recovery is pending. Use the original device to finish.",
      wait: "The request is not ready yet.",
      notice: "Check this device before entering your code.",
      enable: "This device needs approval with the Owner passkey. Only do this on your own trusted device.",
      offline: "Check your connection. If you already finished, check Pocket ID before trying again.",
      again: "The recovery is finished. If the passkey page did not open, enter the same code and finish again by {end}.",
    },
    de: {
      title: "Owner-Zugang wiederherstellen",
      guide: "Nutze ein bereits verbundenes Gerät und halte deinen offline aufbewahrten Wiederherstellungscode bereit. Haushaltsmitglieder bitten den Owner, ihren Passkey zurückzusetzen.",
      pin: "Mit meinem Passkey für die Wiederherstellung freigeben",
      prepared: "Dieses Gerät kann eine Wiederherstellung anfordern. Bewahre Sicherung und Code offline auf. Warte nach der Anfrage 24 Stunden und kehre dann innerhalb von 72 Stunden mit demselben Code zurück.",
      code: "Wiederherstellungscode",
      request: "Wiederherstellung anfordern",
      finish: "Neuen Passkey einrichten",
      cancel: "Wiederherstellung abbrechen",
      confirm: "Aktuelle Wiederherstellung des Owner-Zugangs abbrechen?",
      cancelled: "Wiederherstellung abgebrochen.",
      cancelUsed: "Dieses Gerät hat schon einmal eine Wiederherstellung abgebrochen. Ist diese nicht von dir, entferne das andere Gerät bei deinen Geräten oder ersetze den Wiederherstellungscode am Server.",
      none: "Keine offene Wiederherstellung.",
      missing: "Verbinde dieses Gerät zuerst zu Hause. Wenn alle Passkeys fehlen, nutze ein vorbereitetes Owner-Gerät oder die lokale Konsole.",
      denied: "Prüfe Code und Gerät. Vermeide wiederholte Versuche. Nutze bei Bedarf die lokale Konsole.",
      range: "Kehre zwischen {start} und {end} an dieses Gerät zurück.",
      format: "Prüfe die 24 Zeichen deines Offline-Codes.",
      check: "Gerät prüfen",
      pending: "Eine Wiederherstellung läuft. Schließe sie am ursprünglichen Gerät ab.",
      wait: "Die Wartezeit läuft noch.",
      notice: "Prüfe dieses Gerät, bevor du den Code eingibst.",
      enable: "Dieses Gerät muss mit dem Owner-Passkey bestätigt werden. Gib nur ein eigenes, vertrauenswürdiges Gerät frei.",
      offline: "Prüfe die Verbindung. Falls du schon fertig warst, prüfe zuerst Pocket ID.",
      again: "Die Wiederherstellung ist abgeschlossen. Falls sich die Passkey-Seite nicht geöffnet hat, gib denselben Code ein und schließe bis {end} noch einmal ab.",
    },
    fr: {
      title: "Récupération du compte propriétaire",
      guide: "Utilisez un appareil déjà connecté et votre code de récupération hors ligne. Les membres du foyer doivent demander une réinitialisation au propriétaire.",
      pin: "Activer avec ma clé d’accès",
      prepared: "Cet appareil peut demander une récupération. Gardez sauvegarde et code hors ligne. Après la demande, attendez 24 heures puis revenez dans les 72 heures avec le même code.",
      code: "Code de récupération",
      request: "Demander la récupération",
      finish: "Créer une nouvelle clé d’accès",
      cancel: "Annuler la récupération",
      confirm: "Annuler la récupération du propriétaire en cours ?",
      cancelled: "Récupération annulée.",
      cancelUsed: "Cet appareil a déjà annulé une récupération. Si celle-ci ne vient pas de vous, retirez l’autre appareil de vos appareils ou remplacez le code de récupération sur le serveur.",
      none: "Aucune récupération en cours.",
      missing: "Connectez cet appareil chez vous. Si toutes les clés sont perdues, utilisez un appareil du propriétaire déjà préparé ou la console locale.",
      denied: "Vérifiez le code et l’appareil. Évitez les essais répétés. Utilisez la console locale si nécessaire.",
      range: "Revenez sur cet appareil entre {start} et {end}.",
      format: "Vérifiez les 24 caractères du code hors ligne.",
      check: "Vérifier cet appareil",
      pending: "Récupération en cours. Terminez sur l’appareil d’origine.",
      wait: "Le délai n’est pas encore écoulé.",
      notice: "Vérifiez cet appareil avant de saisir le code.",
      enable: "Confirmez avec la clé d’accès du propriétaire sur votre propre appareil de confiance.",
      offline: "Vérifiez la connexion. Si vous avez terminé, consultez d’abord Pocket ID.",
      again: "La récupération est terminée. Si la page de la clé d’accès ne s’est pas ouverte, saisissez le même code et terminez à nouveau avant {end}.",
    },
    es: {
      title: "Recuperación del propietario",
      guide: "Usa un dispositivo ya conectado y tu código de recuperación guardado sin conexión. Los miembros del hogar deben pedir al propietario que restablezca su llave de acceso.",
      pin: "Activar con mi llave de acceso",
      prepared: "Este dispositivo puede solicitar la recuperación. Guarda el código y la copia sin conexión. Tras solicitarla, espera 24 horas y vuelve en las siguientes 72 horas con el mismo código.",
      code: "Código de recuperación",
      request: "Solicitar recuperación",
      finish: "Crear una llave de acceso nueva",
      cancel: "Cancelar recuperación",
      confirm: "¿Cancelar la recuperación del propietario en curso?",
      cancelled: "Recuperación cancelada.",
      cancelUsed: "Este dispositivo ya canceló una recuperación. Si esta no es tuya, quita el otro dispositivo de tus dispositivos o cambia el código de recuperación en el servidor.",
      none: "No hay ninguna recuperación en curso.",
      missing: "Conecta este dispositivo en casa. Si perdiste todas las llaves, usa un dispositivo preparado del propietario o la consola local.",
      denied: "Comprueba el código y el dispositivo. Evita repetir intentos. Usa la consola local si hace falta.",
      range: "Vuelve a este dispositivo entre {start} y {end}.",
      format: "Comprueba los 24 caracteres del código sin conexión.",
      check: "Comprobar dispositivo",
      pending: "Hay una recuperación en curso. Termina en el dispositivo original.",
      wait: "El plazo de espera no ha terminado.",
      notice: "Comprueba este dispositivo antes de introducir el código.",
      enable: "Confirma con la llave de acceso del propietario solo en un dispositivo propio de confianza.",
      offline: "Comprueba la conexión. Si ya terminaste, revisa primero Pocket ID.",
      again: "La recuperación ha terminado. Si no se abrió la página de la clave de acceso, introduce el mismo código y finaliza otra vez antes de {end}.",
    },
    zh: {
      title: "恢复所有者账户",
      guide: "请使用已连接的设备并准备好离线保存的恢复码。家庭成员请联系所有者重置通行密钥。",
      pin: "使用我的通行密钥启用恢复",
      prepared: "此设备可以请求恢复。请离线保存备份和恢复码。申请后需等待 24 小时，然后在 72 小时内携同一恢复码返回。",
      code: "恢复码",
      request: "请求恢复",
      finish: "设置新通行密钥",
      cancel: "取消恢复",
      confirm: "要取消当前所有者恢复申请吗？",
      cancelled: "已取消恢复。",
      cancelUsed: "此设备已取消过一次恢复。如果这次恢复不是你发起的，请在你的设备中移除另一台设备，或在服务器上更换恢复码。",
      none: "没有待处理的恢复。",
      missing: "请先在家中连接此设备。若已丢失所有通行密钥，请使用已准备好的所有者设备或本地控制台。",
      denied: "请检查恢复码和设备，避免反复尝试。必要时使用本地控制台。",
      range: "请在 {start} 至 {end} 之间返回此设备。",
      format: "请检查离线恢复码的 24 个字符。",
      check: "检查设备",
      pending: "正在恢复。请在原设备上完成。",
      wait: "仍需等待。",
      notice: "输入恢复码前请检查此设备。",
      enable: "请仅在自己信任的设备上使用所有者的通行密钥确认。",
      offline: "请检查网络连接。若已完成，请先查看 Pocket ID。",
      again: "恢复已完成。如果通行密钥页面没有打开，请在 {end} 之前输入同一代码并再次完成。",
    },
    ar: {
      title: "استرداد حساب المالك",
      guide: "استخدم جهازًا سبق توصيله ورمز الاسترداد المحفوظ دون اتصال. يطلب أفراد الأسرة من المالك إعادة ضبط مفتاح المرور.",
      pin: "التفعيل بمفتاح مروري",
      prepared: "يمكن لهذا الجهاز طلب الاسترداد. احفظ النسخة الاحتياطية والرمز دون اتصال. بعد الطلب انتظر 24 ساعة ثم عد خلال 72 ساعة بالرمز نفسه.",
      code: "رمز الاسترداد",
      request: "طلب الاسترداد",
      finish: "إعداد مفتاح مرور جديد",
      cancel: "إلغاء الاسترداد",
      confirm: "هل تريد إلغاء طلب استرداد المالك الحالي؟",
      cancelled: "تم إلغاء الاسترداد.",
      cancelUsed: "ألغى هذا الجهاز استردادًا من قبل. إذا لم يكن هذا الاسترداد منك، فأزل الجهاز الآخر من أجهزتك أو استبدل رمز الاسترداد على الخادم.",
      none: "لا يوجد طلب استرداد قيد الانتظار.",
      missing: "قم بتوصيل هذا الجهاز في المنزل أولًا. إذا فقدت جميع مفاتيح المرور فاستخدم جهاز مالك مُعدًّا مسبقًا أو وحدة التحكم المحلية.",
      denied: "تحقق من الرمز والجهاز وتجنب تكرار المحاولة. استخدم وحدة التحكم المحلية عند الحاجة.",
      range: "عد إلى هذا الجهاز بين {start} و{end}.",
      format: "تحقق من الأحرف الـ 24 لرمز الاسترداد.",
      check: "تحقق من الجهاز",
      pending: "يوجد طلب استرداد قيد الانتظار. أكمله على الجهاز الأصلي.",
      wait: "لم تنته فترة الانتظار بعد.",
      notice: "تحقق من الجهاز قبل إدخال الرمز.",
      enable: "أكد بمفتاح مرور المالك على جهازك الموثوق به فقط.",
      offline: "تحقق من الاتصال. إذا أكملت العملية فراجع Pocket ID أولًا.",
      again: "اكتملت الاستعادة. إذا لم تُفتح صفحة مفتاح المرور، فأدخل الرمز نفسه وأكمل مرة أخرى قبل {end}.",
    },
    hi: {
      title: "मालिक का खाता वापस पाएँ",
      guide: "पहले से जुड़े डिवाइस और ऑफ़लाइन रखे रिकवरी कोड का उपयोग करें। परिवार के सदस्य पासकी रीसेट करने के लिए मालिक से कहें।",
      pin: "मेरी पासकी से रिकवरी चालू करें",
      prepared: "इस डिवाइस से रिकवरी का अनुरोध कर सकते हैं। बैकअप और कोड ऑफ़लाइन रखें। अनुरोध के बाद 24 घंटे रुकें और फिर 72 घंटे के अंदर उसी कोड के साथ वापस आएँ।",
      code: "रिकवरी कोड",
      request: "रिकवरी का अनुरोध करें",
      finish: "नई पासकी बनाएँ",
      cancel: "रिकवरी रद्द करें",
      confirm: "मालिक की चालू रिकवरी रद्द करें?",
      cancelled: "रिकवरी रद्द हो गई।",
      cancelUsed: "यह डिवाइस पहले ही एक रिकवरी रद्द कर चुका है। अगर यह रिकवरी आपकी नहीं है, तो अपने डिवाइसों से दूसरा डिवाइस हटाएँ या सर्वर पर रिकवरी कोड बदलें।",
      none: "कोई रिकवरी लंबित नहीं है।",
      missing: "पहले डिवाइस को घर पर जोड़ें। सभी पासकी खोने पर पहले से तैयार मालिक का डिवाइस या स्थानीय कंसोल इस्तेमाल करें।",
      denied: "कोड और डिवाइस जाँचें। बार-बार कोशिश न करें। ज़रूरत पड़ने पर स्थानीय कंसोल का उपयोग करें।",
      range: "{start} और {end} के बीच इस डिवाइस पर वापस आएँ।",
      format: "अपने ऑफ़लाइन कोड के 24 अक्षर जाँचें।",
      check: "डिवाइस जाँचें",
      pending: "रिकवरी लंबित है। मूल डिवाइस पर पूरी करें।",
      wait: "प्रतीक्षा का समय अभी बाकी है।",
      notice: "कोड दर्ज करने से पहले डिवाइस की जाँच करें।",
      enable: "मालिक की पासकी से केवल अपने भरोसेमंद डिवाइस पर पुष्टि करें।",
      offline: "कनेक्शन जाँचें। अगर काम पूरा हो गया है तो पहले Pocket ID जाँचें।",
      again: "पुनर्प्राप्ति पूरी हो गई है। अगर पासकी पेज नहीं खुला, तो {end} से पहले वही कोड डालें और फिर से पूरा करें।",
    },
  };
  const locale = (navigator.language || 'en').split('-')[0].toLowerCase();
  const t = translations[locale] || translations.en;
  const panel = document.querySelector('#owner-recovery');
  if (!panel) return;
  const get = id => panel.querySelector('#recovery-' + id);
  panel.lang = translations[locale] ? locale : 'en';
  if (locale === 'ar') panel.dir = 'rtl';
  for (const scope of [panel, get('form').content]) {
    for (const element of scope.querySelectorAll('[data-recovery]')) {
      element.textContent = t[element.dataset.recovery];
    }
  }
  let input;
  const result = get('result');
  let busy = false;
  let pendingAction;
  function clear() {
    if (input) input.value = '';
    input = null;
    get('actions').replaceChildren();
    get('pin').hidden = get('cancel').hidden = true;
    result.textContent = t.notice;
  }
  // All recovery operations require the original device key, including a
  // deliberate opt-in made while the Owner can still use their passkey.
  async function currentKey() {
    const key = await stored('deviceKey');
    if (!key) throw new Error('device');
    return key;
  }
  async function call(action, body, jti) {
    await ensureConfig();
    const key = await currentKey();
    if (location.protocol !== 'https:' || config.hubOrigin !== location.origin) throw new Error('origin');
    const issuer = new URL(config.issuer);
    if (issuer.protocol !== 'https:' || issuer.username || issuer.password || issuer.pathname !== '/' ||
        issuer.search || issuer.hash) throw new Error('origin');
    const path = '/api/v1/identity/recovery/' + action;
    const method = action === 'device-notices' ? 'GET' : 'POST';
    const headers = { DPoP: await signJWT(key, { typ: 'dpop+jwt', alg: 'ES256', jwk: await publicJWK(key) },
      { htm: method, htu: location.origin + path, iat: Math.floor(Date.now() / 1000), jti: jti || random() }) };
    if (body) headers['Content-Type'] = 'application/json';
    const response = await fetch(path, {
      method, headers, body: body && JSON.stringify(body), mode: 'same-origin',
      cache: 'no-store', credentials: 'omit', redirect: 'error', referrerPolicy: 'no-referrer',
      signal: AbortSignal.timeout(15000),
    });
    const data = await answer(response);
    const serverTime = Date.parse(response.headers.get('Date'));
    return { ...data, serverTime, now: Number.isFinite(serverTime) ? serverTime : Date.now() };
  }
  // The registration link comes sealed to a key pair of this one request, so
  // whatever carries the answer cannot read it (internal/identity/recovery_sealed.go).
  // The device proof names the public half.
  async function finishWithCode(code) {
    const pair = await crypto.subtle.generateKey({ name: 'ECDH', namedCurve: 'P-256' }, false, ['deriveBits']);
    const own = new Uint8Array(await crypto.subtle.exportKey('raw', pair.publicKey));
    const linkKey = b64u(own);
    const sealed = await call('complete', {code, linkKey}, await sha256('stackkit-recovery-link/v1\0' + linkKey));
    const schema = 'stackkit.recovery-link-envelope/v1';
    if (sealed.schema !== schema) throw new Error('link');
    const sender = fromB64u(sealed.ephemeralKey);
    const shared = await crypto.subtle.deriveBits({ name: 'ECDH',
      public: await crypto.subtle.importKey('raw', sender, { name: 'ECDH', namedCurve: 'P-256' }, false, []) }, pair.privateKey, 256);
    const salt = new Uint8Array([...sender, ...own]);
    const key = await crypto.subtle.deriveKey({ name: 'HKDF', hash: 'SHA-256', salt, info: enc.encode(schema) },
      await crypto.subtle.importKey('raw', shared, 'HKDF', false, ['deriveKey']), { name: 'AES-GCM', length: 256 }, false, ['decrypt']);
    const plain = await crypto.subtle.decrypt({ name: 'AES-GCM', iv: fromB64u(sealed.nonce), additionalData: enc.encode(schema + '\n') },
      key, fromB64u(sealed.ciphertext));
    return { ...JSON.parse(new TextDecoder().decode(plain)), serverTime: sealed.serverTime };
  }
  async function run(work) {
    if (busy) return;
    busy = true;
    for (const button of panel.querySelectorAll('button')) button.disabled = true;
    try {
      await work();
    } catch (error) {
      // Neither server error text nor the submitted payload belongs in UI or logs.
      if (error.message === 'device') result.textContent = t.missing;
      else if (error.reason === 'recovery_not_yet_eligible') result.textContent = t.wait;
      else if (error.reason === 'recovery_pending') result.textContent = t.pending;
      else if (error.reason === 'recovery_cancel_used') result.textContent = t.cancelUsed;
      else if (error.status === 429) result.textContent = t.denied;
      else if (error.reason === 'recovery_denied') {
        clear();
        result.textContent = t.missing;
      }
      else result.textContent = t.offline;
    } finally {
      if (input) input.value = '';
      for (const button of panel.querySelectorAll('button')) button.disabled = false;
      busy = false;
      pendingAction?.();
      pendingAction = null;
    }
  }
  function showDate(value) {
    const date = new Date(value);
    if (!Number.isFinite(date.getTime())) throw new Error('date');
    return '\u2068' + date.toLocaleString(navigator.language || panel.lang) + '\u2069';
  }
  function showWindow(first, last) {
    if (!input || !panel.open) return;
    result.textContent = last ? t.range.replace('{start}', showDate(first)).replace('{end}', showDate(last)) : t.pending;
    get('request').hidden = true;
    get('cancel').hidden = false;
  }
  async function inspect() {
    clear();
    try {
      const { notices, now } = await call('device-notices');
      if (notices != null && !Array.isArray(notices)) throw new Error('notice');
      if (!panel.open) return;
      get('actions').replaceChildren(get('form').content.cloneNode(true));
      input = get('input');
      get('request').onclick = () => withCode('request');
      get('finish').onclick = () => withCode('complete');
      get('finish').hidden = true;
      result.textContent = t.prepared;
      // Notices are newest first. Only the Authority determines eligibility.
      const last = (notices || []).find(n =>
        ['recovery-requested', 'recovery-completed', 'recovery-cancelled', 'recovery-redeemed-at-console',
          'recovery-code-rotated', 'recovery-rotated', 'recovery-restored'].includes(n?.kind));
      if (last?.kind === 'recovery-requested' && last.eligibleAt) {
        if (!last.expiresAt || Date.parse(last.expiresAt) > now) {
          showWindow(last.eligibleAt, last.expiresAt);
          get('finish').hidden = Date.parse(last.eligibleAt) > now;
          // Earlier notices have no expiry. Let the Authority decide on retry.
          if (!last.expiresAt) get('request').hidden = false;
          if (last.origin !== 'device:' + await thumbprint(await currentKey())) {
            result.textContent = t.pending;
            if (last.expiresAt) {
              get('actions').replaceChildren();
              input = null;
            } else {
              get('finish').hidden = true;
            }
          }
        }
      }
      // The answer with the passkey page may be lost: this device can ask for it again while the first link lives.
      const links = (notices || []).filter(n => n?.kind === 'recovery-completed' && n.requestId === last?.requestId);
      const end = Date.parse(links.at(-1)?.createdAt) + 20 * 60000;
      if (last?.kind === 'recovery-completed' && links.length < 3 && end > now &&
          last.origin === 'device:' + await thumbprint(await currentKey())) {
        get('request').hidden = true;
        get('finish').hidden = false;
        result.textContent = t.again.replace('{end}', showDate(end));
      }
    } catch (error) {
      if (error.reason !== 'recovery_denied') throw error;
      get('pin').hidden = false;
      result.textContent = t.enable;
    }
  }
  async function authorize() {
    await ensureConfig();
    const key = await currentKey();
    const jti = random();
    const nonce = await sha256('stackkit-device-user-verification/v1\0' + await thumbprint(key) + '\0' + jti);
    await signIn({action: 'prepare-recovery', jti}, nonce);
  }
  async function prepared(flow, idToken) {
    // A check started while the sign-in callback was returning must not discard the opt-in.
    if (busy) await new Promise(resolve => { pendingAction = resolve; });
    panel.open = true;
    await run(async () => {
      if (!flow?.jti || !idToken) throw new Error('device');
      const reply = await call('owner-device', {idToken}, flow.jti);
      if (reply.pinned !== true || reply.device !== await thumbprint(await currentKey())) throw new Error('device');
      await inspect();
    });
  }
  function withCode(action) {
    if (busy || !input?.reportValidity()) return;
    const code = input.value.trim();
    // Match normalizeRecoveryCode: 24 base32 characters, allowing 0, 1 and 8 as aliases.
    if (!/^[a-zA-Z0-8]{24}$/.test(code.replace(/[- \t]/g, ''))) {
      result.textContent = t.format;
      input.focus();
      return;
    }
    input.value = '';
    return run(async () => {
      let reply;
      try {
        reply = action === 'complete' ? await finishWithCode(code) : await call(action, {code});
      } catch (error) {
        if (error.reason !== 'recovery_denied') throw error;
        result.textContent = t.denied;
        return;
      }
      if (action === 'request') {
        if (input) get('finish').hidden = Date.parse(reply.eligibleAt) > reply.now;
        showWindow(reply.eligibleAt, reply.expiresAt);
        return;
      }
      const url = new URL(reply.passkeyRegistrationUrl);
      if (url.protocol !== 'https:' || url.origin !== new URL(config.issuer).origin || url.username || url.password ||
          url.hash || !/^\/lc\/[^/\\\x00-\x20]+$/.test(decodeURIComponent(url.pathname)) ||
          Array.from(url.searchParams).length !== 1 || url.searchParams.get('redirect') !== '/settings/account' ||
          !Number.isFinite(Date.parse(reply.expiresAt)) || Date.parse(reply.expiresAt) <= reply.serverTime) throw new Error('link');
      clear();
      location.replace(url.href);
    });
  }
  get('check').onclick = () => run(inspect);
  get('pin').onclick = () => run(authorize);
  get('cancel').onclick = () => {
    if (!confirm(t.confirm)) return;
    run(async () => {
      const {cancelled} = await call('cancel');
      clear();
      result.textContent = cancelled === true ? t.cancelled : t.none;
    });
  };
  panel.addEventListener('toggle', () => { if (!panel.open) clear(); });
  window.addEventListener('pagehide', clear);
  document.addEventListener('visibilitychange', () => { if (document.hidden && input) input.value = ''; });
  panel.hidden = false;
  return {prepared};
})();
