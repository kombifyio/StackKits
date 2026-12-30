package passkeyguard

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"html/template"
	"net/http"
	"strings"

	"github.com/kombifyio/stackkits/internal/personlanguage"
	"github.com/kombifyio/stackkits/internal/pocketid"
)

// The welcome page is how a household member gets their first passkey
// (platform-5zt06v.2): three steps with one button each, instead of PocketID's
// account page where they would have to find "add passkey" themselves. It runs
// on the PocketID origin and uses PocketID's own requests, so the guard decides
// about the passkey exactly as it does everywhere else.
//
// The one-time code travels in the fragment of the address: no browser sends
// that to a server, so it reaches no access log. The page removes it from the
// address as soon as it is spent.

// WithHub names the page a person goes to after saving the passkey.
func (g *Guard) WithHub(hub func() (string, error)) *Guard {
	g.hub = hub
	return g
}

func (g *Guard) welcome(w http.ResponseWriter, r *http.Request) {
	language := personlanguage.FromAccept(r.Header.Get("Accept-Language"))
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce) // Never fails (crypto/rand).
	data := welcomeData{
		Language: language, Direction: "ltr", Text: welcomeTexts[language],
		Nonce: base64.RawURLEncoding.EncodeToString(nonce), Hub: "/",
	}
	switch language {
	case "ar":
		data.Direction = "rtl"
	case "zh":
		data.Language = "zh-Hans"
	}
	if g.hub != nil {
		if hub, err := g.hub(); err == nil {
			data.Hub = hub
		}
	}
	var page bytes.Buffer
	if err := welcomeTemplate.Execute(&page, data); err != nil {
		refuse(w, http.StatusInternalServerError, "internal_error", "The page could not be written")
		return
	}
	header := w.Header()
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Cache-Control", "no-store")
	header.Set("Vary", "Accept-Language")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("Content-Security-Policy", "default-src 'none'; style-src 'nonce-"+data.Nonce+"'; script-src 'nonce-"+data.Nonce+
		"'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	_, _ = w.Write(page.Bytes())
}

type welcomeData struct {
	Language, Direction, Nonce, Hub string
	Text                            welcomeText
}

// Step is the progress line of step n.
func (d welcomeData) Step(n string) string { return strings.Replace(d.Text.Step, "{n}", n, 1) }

// Connect is the Hub, asked to connect this browser at once: the person came to
// set up this device, so the Hub starts the passkey sign-in without a form.
func (d welcomeData) Connect() string { return d.Hub + "#connect" }

// Account is PocketID's own account page, the way left when ours fails.
func (d welcomeData) Account() string { return pocketid.AccountPath }

type welcomeText struct {
	Title, Step                                string
	OneTitle, OneText, OneButton               string
	TwoTitle, TwoText, TwoButton               string
	Waiting, Cancelled, Retry                  string
	ThreeTitle, ThreeText, Connect, Apps       string
	AlreadyTitle, AlreadyText                  string
	UsedTitle, UsedText, UsedApps              string
	UnsupportedTitle, UnsupportedText          string
	Copy, Copied                               string
	OfflineTitle, OfflineText                  string
	WaitTitle, WaitText                        string
	FailTitle, FailText, FailAccount, NoScript string
}

var welcomeTexts = map[string]welcomeText{
	"en": {
		Title: "Sign-in at home", Step: "Step {n} of 3",
		OneTitle: "This is your phone", OneText: "You were invited to sign in at home. Use the phone you carry with you. The link works only once.", OneButton: "Yes, continue",
		TwoTitle: "Save your passkey", TwoText: "Your phone will ask for your face, fingerprint or device code. That becomes your key for signing in at home. There is no password to remember.", TwoButton: "Save passkey",
		Waiting: "Waiting for your phone…", Cancelled: "Nothing was saved. Try again when you are ready.", Retry: "Try again",
		ThreeTitle: "Connect this phone", ThreeText: "Your passkey is saved. Confirm it once more and this phone belongs to your home. Then your apps open.", Connect: "Connect this phone", Apps: "Open your apps",
		AlreadyTitle: "You already have a passkey", AlreadyText: "Your sign-in is ready. Open your apps and sign in with your face, fingerprint or device code.",
		UsedTitle: "This link no longer works", UsedText: "A link works once and only for a while. Ask the person who invited you for a new link.", UsedApps: "Already saved your passkey? Open your apps",
		UnsupportedTitle: "This browser cannot save a passkey", UnsupportedText: "Open this link in your phone’s own browser, for example Safari or Chrome. Your link has not been used.",
		Copy: "Copy link", Copied: "Link copied",
		OfflineTitle: "Your home cannot be reached", OfflineText: "Check that your phone is connected, for example to the Wi-Fi at home. Then try again.",
		WaitTitle: "Please wait a moment", WaitText: "Too many tries. Wait a minute, then try again.",
		FailTitle: "The passkey could not be saved", FailText: "Try again. If it still does not work, add the passkey on your account page.", FailAccount: "Open your account page",
		NoScript: "This page needs JavaScript. Turn it on in your browser, then open the link again.",
	},
	"de": {
		Title: "Anmeldung zu Hause", Step: "Schritt {n} von 3",
		OneTitle: "Das ist dein Handy", OneText: "Du wurdest zur Anmeldung zu Hause eingeladen. Mach das auf dem Handy, das du bei dir hast. Der Link funktioniert nur einmal.", OneButton: "Ja, weiter",
		TwoTitle: "Passkey speichern", TwoText: "Dein Handy fragt nach Gesicht, Fingerabdruck oder Gerätecode. Das ist ab jetzt dein Schlüssel für die Anmeldung zu Hause. Du musst dir kein Passwort merken.", TwoButton: "Passkey speichern",
		Waiting: "Warte auf dein Handy …", Cancelled: "Nichts wurde gespeichert. Versuch es noch einmal, wenn du bereit bist.", Retry: "Noch einmal versuchen",
		ThreeTitle: "Verbinde dieses Handy", ThreeText: "Dein Passkey ist gespeichert. Bestätige ihn noch einmal, dann gehört dieses Handy zu deinem Zuhause. Danach öffnen sich deine Apps.", Connect: "Handy verbinden", Apps: "Apps öffnen",
		AlreadyTitle: "Du hast schon einen Passkey", AlreadyText: "Deine Anmeldung ist fertig. Öffne deine Apps und melde dich mit Gesicht, Fingerabdruck oder Gerätecode an.",
		UsedTitle: "Dieser Link funktioniert nicht mehr", UsedText: "Ein Link funktioniert nur einmal und nur für kurze Zeit. Bitte die Person, die dich eingeladen hat, um einen neuen Link.", UsedApps: "Passkey schon gespeichert? Apps öffnen",
		UnsupportedTitle: "Dieser Browser kann keinen Passkey speichern", UnsupportedText: "Öffne den Link im eigenen Browser deines Handys, zum Beispiel Safari oder Chrome. Dein Link wurde noch nicht verbraucht.",
		Copy: "Link kopieren", Copied: "Link kopiert",
		OfflineTitle: "Dein Zuhause ist nicht erreichbar", OfflineText: "Prüfe, ob dein Handy verbunden ist, zum Beispiel mit dem WLAN zu Hause. Versuch es dann noch einmal.",
		WaitTitle: "Einen Moment bitte", WaitText: "Zu viele Versuche. Warte eine Minute und versuch es dann noch einmal.",
		FailTitle: "Der Passkey wurde nicht gespeichert", FailText: "Versuch es noch einmal. Klappt es nicht, füge den Passkey auf deiner Kontoseite hinzu.", FailAccount: "Kontoseite öffnen",
		NoScript: "Diese Seite braucht JavaScript. Schalte es im Browser ein und öffne den Link noch einmal.",
	},
	"fr": {
		Title: "Connexion à la maison", Step: "Étape {n} sur 3",
		OneTitle: "C’est votre téléphone", OneText: "Vous avez été invité à vous connecter à la maison. Faites-le sur le téléphone que vous gardez avec vous. Le lien ne fonctionne qu’une fois.", OneButton: "Oui, continuer",
		TwoTitle: "Enregistrez votre clé d’accès", TwoText: "Votre téléphone va demander votre visage, votre empreinte ou le code de l’appareil. Ce sera votre clé pour vous connecter à la maison. Aucun mot de passe à retenir.", TwoButton: "Enregistrer la clé d’accès",
		Waiting: "En attente de votre téléphone…", Cancelled: "Rien n’a été enregistré. Réessayez quand vous êtes prêt.", Retry: "Réessayer",
		ThreeTitle: "Connectez ce téléphone", ThreeText: "Votre clé d’accès est enregistrée. Confirmez-la encore une fois et ce téléphone fera partie de votre maison. Vos applications s’ouvrent ensuite.", Connect: "Connecter ce téléphone", Apps: "Ouvrir mes applications",
		AlreadyTitle: "Vous avez déjà une clé d’accès", AlreadyText: "Votre connexion est prête. Ouvrez vos applications et connectez-vous avec votre visage, votre empreinte ou le code de l’appareil.",
		UsedTitle: "Ce lien ne fonctionne plus", UsedText: "Un lien ne fonctionne qu’une fois et pendant un temps limité. Demandez un nouveau lien à la personne qui vous a invité.", UsedApps: "Clé d’accès déjà enregistrée ? Ouvrez vos applications",
		UnsupportedTitle: "Ce navigateur ne peut pas enregistrer de clé d’accès", UnsupportedText: "Ouvrez ce lien dans le navigateur de votre téléphone, par exemple Safari ou Chrome. Votre lien n’a pas encore été utilisé.",
		Copy: "Copier le lien", Copied: "Lien copié",
		OfflineTitle: "Votre maison est injoignable", OfflineText: "Vérifiez que votre téléphone est connecté, par exemple au Wi-Fi de la maison. Puis réessayez.",
		WaitTitle: "Un instant", WaitText: "Trop d’essais. Attendez une minute, puis réessayez.",
		FailTitle: "La clé d’accès n’a pas été enregistrée", FailText: "Réessayez. Si cela ne marche toujours pas, ajoutez la clé d’accès sur la page de votre compte.", FailAccount: "Ouvrir la page du compte",
		NoScript: "Cette page a besoin de JavaScript. Activez-le dans le navigateur, puis ouvrez à nouveau le lien.",
	},
	"es": {
		Title: "Inicio de sesión en casa", Step: "Paso {n} de 3",
		OneTitle: "Este es tu móvil", OneText: "Te han invitado a iniciar sesión en casa. Hazlo en el móvil que llevas contigo. El enlace solo funciona una vez.", OneButton: "Sí, continuar",
		TwoTitle: "Guarda tu clave de acceso", TwoText: "Tu móvil te pedirá tu cara, tu huella o el código del dispositivo. Esa será tu llave para entrar en casa. No hay contraseña que recordar.", TwoButton: "Guardar clave de acceso",
		Waiting: "Esperando a tu móvil…", Cancelled: "No se ha guardado nada. Inténtalo de nuevo cuando quieras.", Retry: "Intentar de nuevo",
		ThreeTitle: "Conecta este móvil", ThreeText: "Tu clave de acceso está guardada. Confírmala una vez más y este móvil formará parte de tu casa. Después se abren tus aplicaciones.", Connect: "Conectar este móvil", Apps: "Abrir mis aplicaciones",
		AlreadyTitle: "Ya tienes una clave de acceso", AlreadyText: "Tu inicio de sesión está listo. Abre tus aplicaciones e inicia sesión con tu cara, tu huella o el código del dispositivo.",
		UsedTitle: "Este enlace ya no funciona", UsedText: "Un enlace solo funciona una vez y durante un tiempo. Pide un enlace nuevo a la persona que te invitó.", UsedApps: "¿Ya guardaste tu clave? Abre tus aplicaciones",
		UnsupportedTitle: "Este navegador no puede guardar una clave de acceso", UnsupportedText: "Abre este enlace en el navegador de tu móvil, por ejemplo Safari o Chrome. Tu enlace aún no se ha usado.",
		Copy: "Copiar enlace", Copied: "Enlace copiado",
		OfflineTitle: "No se puede llegar a tu casa", OfflineText: "Comprueba que tu móvil está conectado, por ejemplo a la wifi de casa. Luego inténtalo de nuevo.",
		WaitTitle: "Espera un momento", WaitText: "Demasiados intentos. Espera un minuto e inténtalo de nuevo.",
		FailTitle: "No se guardó la clave de acceso", FailText: "Inténtalo de nuevo. Si sigue sin funcionar, añade la clave en la página de tu cuenta.", FailAccount: "Abrir la página de la cuenta",
		NoScript: "Esta página necesita JavaScript. Actívalo en el navegador y vuelve a abrir el enlace.",
	},
	"ar": {
		Title: "تسجيل الدخول في المنزل", Step: "الخطوة {n} من 3",
		OneTitle: "هذا هاتفك", OneText: "تمت دعوتك لتسجيل الدخول في المنزل. نفّذ ذلك على الهاتف الذي تحمله معك، فالرابط يعمل مرة واحدة فقط.", OneButton: "نعم، تابع",
		TwoTitle: "احفظ مفتاح المرور", TwoText: "سيطلب هاتفك وجهك أو بصمتك أو رمز الجهاز. سيصبح هذا مفتاحك لتسجيل الدخول في المنزل، ولا توجد كلمة مرور لتتذكرها.", TwoButton: "حفظ مفتاح المرور",
		Waiting: "بانتظار هاتفك…", Cancelled: "لم يُحفظ أي شيء. حاول مرة أخرى عندما تكون جاهزًا.", Retry: "حاول مرة أخرى",
		ThreeTitle: "اربط هذا الهاتف", ThreeText: "تم حفظ مفتاح المرور. أكّده مرة أخرى ليصبح هذا الهاتف جزءًا من منزلك، ثم تُفتح تطبيقاتك.", Connect: "ربط هذا الهاتف", Apps: "فتح تطبيقاتي",
		AlreadyTitle: "لديك مفتاح مرور بالفعل", AlreadyText: "تسجيل الدخول جاهز. افتح تطبيقاتك وسجّل الدخول بوجهك أو بصمتك أو رمز الجهاز.",
		UsedTitle: "لم يعد هذا الرابط يعمل", UsedText: "يعمل الرابط مرة واحدة ولمدة محدودة. اطلب رابطًا جديدًا من الشخص الذي دعاك.", UsedApps: "حفظت مفتاح المرور من قبل؟ افتح تطبيقاتك",
		UnsupportedTitle: "لا يستطيع هذا المتصفح حفظ مفتاح مرور", UnsupportedText: "افتح هذا الرابط في متصفح هاتفك، مثل Safari أو Chrome. لم يُستخدم رابطك بعد.",
		Copy: "نسخ الرابط", Copied: "تم نسخ الرابط",
		OfflineTitle: "تعذّر الوصول إلى منزلك", OfflineText: "تأكد من أن هاتفك متصل، مثلًا بشبكة Wi-Fi في المنزل، ثم حاول مرة أخرى.",
		WaitTitle: "انتظر لحظة", WaitText: "محاولات كثيرة. انتظر دقيقة ثم حاول مرة أخرى.",
		FailTitle: "لم يُحفظ مفتاح المرور", FailText: "حاول مرة أخرى. وإذا استمرت المشكلة فأضف مفتاح المرور من صفحة حسابك.", FailAccount: "فتح صفحة الحساب",
		NoScript: "تحتاج هذه الصفحة إلى JavaScript. فعّله في المتصفح ثم افتح الرابط مرة أخرى.",
	},
	"hi": {
		Title: "घर पर साइन-इन", Step: "चरण {n} / 3",
		OneTitle: "यह आपका फ़ोन है", OneText: "आपको घर पर साइन-इन करने के लिए बुलाया गया है। इसे उसी फ़ोन पर करें जो आपके पास रहता है। यह लिंक केवल एक बार काम करता है।", OneButton: "हाँ, आगे बढ़ें",
		TwoTitle: "अपनी पासकी सेव करें", TwoText: "आपका फ़ोन आपका चेहरा, फ़िंगरप्रिंट या डिवाइस कोड माँगेगा। वही घर पर साइन-इन करने की आपकी चाबी बनेगी। कोई पासवर्ड याद नहीं रखना।", TwoButton: "पासकी सेव करें",
		Waiting: "आपके फ़ोन का इंतज़ार…", Cancelled: "कुछ भी सेव नहीं हुआ। जब तैयार हों तो फिर कोशिश करें।", Retry: "फिर कोशिश करें",
		ThreeTitle: "यह फ़ोन कनेक्ट करें", ThreeText: "आपकी पासकी सेव हो गई है। इसकी एक बार और पुष्टि करें, फिर यह फ़ोन आपके घर से जुड़ जाएगा। इसके बाद आपके ऐप खुलेंगे।", Connect: "यह फ़ोन कनेक्ट करें", Apps: "मेरे ऐप खोलें",
		AlreadyTitle: "आपके पास पहले से पासकी है", AlreadyText: "आपका साइन-इन तैयार है। अपने ऐप खोलें और चेहरे, फ़िंगरप्रिंट या डिवाइस कोड से साइन-इन करें।",
		UsedTitle: "यह लिंक अब काम नहीं करता", UsedText: "लिंक केवल एक बार और सीमित समय के लिए काम करता है। जिसने आपको बुलाया है उनसे नया लिंक माँगें।", UsedApps: "पासकी पहले ही सेव कर ली? अपने ऐप खोलें",
		UnsupportedTitle: "यह ब्राउज़र पासकी सेव नहीं कर सकता", UnsupportedText: "इस लिंक को अपने फ़ोन के ब्राउज़र में खोलें, जैसे Safari या Chrome। आपका लिंक अभी इस्तेमाल नहीं हुआ है।",
		Copy: "लिंक कॉपी करें", Copied: "लिंक कॉपी हो गया",
		OfflineTitle: "आपके घर तक पहुँच नहीं हो पा रही", OfflineText: "देखें कि आपका फ़ोन जुड़ा है, जैसे घर के वाई-फ़ाई से। फिर दोबारा कोशिश करें।",
		WaitTitle: "ज़रा रुकें", WaitText: "बहुत बार कोशिश हुई। एक मिनट रुकें, फिर दोबारा कोशिश करें।",
		FailTitle: "पासकी सेव नहीं हुई", FailText: "फिर कोशिश करें। अगर फिर भी न हो तो अपने खाते के पेज पर पासकी जोड़ें।", FailAccount: "खाता पेज खोलें",
		NoScript: "इस पेज को JavaScript चाहिए। ब्राउज़र में इसे चालू करें और लिंक फिर खोलें।",
	},
	"zh": {
		Title: "在家登录", Step: "第 {n} 步，共 3 步",
		OneTitle: "这是你的手机", OneText: "有人邀请你在家中登录。请在你随身携带的手机上操作，链接只能使用一次。", OneButton: "是的，继续",
		TwoTitle: "保存通行密钥", TwoText: "手机会要求验证面容、指纹或设备密码。以后它就是你在家登录的钥匙，无需记任何密码。", TwoButton: "保存通行密钥",
		Waiting: "正在等待你的手机…", Cancelled: "尚未保存任何内容。准备好后请重试。", Retry: "重试",
		ThreeTitle: "连接这部手机", ThreeText: "通行密钥已保存。再确认一次，这部手机就属于你的家了，随后会打开你的应用。", Connect: "连接这部手机", Apps: "打开我的应用",
		AlreadyTitle: "你已经有通行密钥", AlreadyText: "登录已就绪。打开你的应用，用面容、指纹或设备密码登录。",
		UsedTitle: "此链接已失效", UsedText: "链接只能使用一次，且有时间限制。请向邀请你的人索要新链接。", UsedApps: "已经保存过通行密钥？打开你的应用",
		UnsupportedTitle: "此浏览器无法保存通行密钥", UnsupportedText: "请在手机自带的浏览器（例如 Safari 或 Chrome）中打开此链接。链接尚未使用。",
		Copy: "复制链接", Copied: "链接已复制",
		OfflineTitle: "无法连接到你的家", OfflineText: "请确认手机已联网，例如已连接家里的 Wi-Fi，然后重试。",
		WaitTitle: "请稍等", WaitText: "尝试次数过多。请等一分钟后重试。",
		FailTitle: "通行密钥未保存", FailText: "请重试。如果仍不行，请在账户页面添加通行密钥。", FailAccount: "打开账户页面",
		NoScript: "此页面需要 JavaScript。请在浏览器中开启后重新打开链接。",
	},
}

// The page: one hidden section per state, and a script that shows one. It holds
// no text of its own and loads nothing.
var welcomeTemplate = template.Must(template.New("welcome").Parse(`<!doctype html>
<html lang="{{.Language}}" dir="{{.Direction}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex">
<meta name="color-scheme" content="light dark">
<title>{{.Text.Title}}</title>
<style nonce="{{.Nonce}}">
:root{color-scheme:light dark;--ink:#172e30;--muted:#566b6d;--paper:#eff3f2;--card:#fff;--line:#c9d6d3;--accent:#1f6f66;--on:#fff}
@media(prefers-color-scheme:dark){:root{--ink:#e6efed;--muted:#9fb4b1;--paper:#0f1d1e;--card:#172a2b;--line:#2c4446;--accent:#5fc2b5;--on:#0f1d1e}}
*{box-sizing:border-box}
[hidden]{display:none!important}
body{margin:0;min-height:100vh;display:grid;place-items:center;padding:1rem;font:1rem/1.55 system-ui,-apple-system,"Segoe UI",sans-serif;color:var(--ink);background:var(--paper)}
main{width:100%;max-width:26rem;background:var(--card);border:1px solid var(--line);border-radius:16px;padding:1.75rem 1.5rem;text-align:center;overflow-wrap:anywhere}
.home{margin:0 0 1.25rem;font-size:.85rem;font-weight:600;color:var(--muted)}
.step{margin:0 0 1rem;font-size:.85rem;color:var(--muted)}
.dots{display:flex;gap:.4rem;justify-content:center;margin-bottom:.4rem}
.dots i{width:2rem;height:.3rem;border-radius:.2rem;background:var(--line)}
.dots i.on{background:var(--accent)}
svg{display:block;width:7rem;height:7rem;margin:0 auto 1rem;fill:none;stroke:var(--accent);stroke-width:3.5;stroke-linecap:round;stroke-linejoin:round}
h1{margin:0 0 .6rem;font-size:1.45rem;line-height:1.3;text-wrap:balance}
h1:focus{outline:none}
p{margin:0 0 1.25rem}
.note{padding:.7rem .9rem;border:1px solid var(--line);border-radius:10px}
.button{display:flex;align-items:center;justify-content:center;width:100%;min-height:3.25rem;padding:.7rem 1rem;border:0;border-radius:12px;background:var(--accent);color:var(--on);font:inherit;font-weight:600;text-decoration:none;cursor:pointer}
.button:disabled{opacity:.65;cursor:progress}
.button:focus-visible,.link:focus-visible{outline:3px solid var(--accent);outline-offset:3px}
.link{display:inline-block;margin-top:1rem;min-height:2.75rem;padding:.5rem;color:var(--accent)}
input{width:100%;margin-bottom:1rem;padding:.6rem;font:inherit;font-size:.85rem;border:1px solid var(--line);border-radius:8px;background:var(--paper);color:var(--ink);direction:ltr}
</style>
</head>
<body>
<main id="page">
<div class="home">{{.Text.Title}}</div>
<noscript><p>{{.Text.NoScript}}</p></noscript>

<section data-state="one" hidden>
<div class="step"><div class="dots" aria-hidden="true"><i class="on"></i><i></i><i></i></div>{{.Step "1"}}</div>
{{template "phone"}}
<h1 tabindex="-1">{{.Text.OneTitle}}</h1>
<p>{{.Text.OneText}}</p>
<button type="button" class="button" data-act="exchange">{{.Text.OneButton}}</button>
</section>

<section data-state="two" hidden>
<div class="step"><div class="dots" aria-hidden="true"><i class="on"></i><i class="on"></i><i></i></div>{{.Step "2"}}</div>
{{template "passkey"}}
<h1 tabindex="-1">{{.Text.TwoTitle}}</h1>
<p>{{.Text.TwoText}}</p>
<p class="note" data-cancelled role="status" hidden>{{.Text.Cancelled}}</p>
<button type="button" class="button" data-act="save" data-waiting="{{.Text.Waiting}}" data-retry="{{.Text.Retry}}">{{.Text.TwoButton}}</button>
</section>

<section data-state="three" hidden>
<div class="step"><div class="dots" aria-hidden="true"><i class="on"></i><i class="on"></i><i class="on"></i></div>{{.Step "3"}}</div>
{{template "apps"}}
<h1 tabindex="-1">{{.Text.ThreeTitle}}</h1>
<p>{{.Text.ThreeText}}</p>
<a class="button" href="{{.Connect}}">{{.Text.Connect}}</a>
</section>

<section data-state="already" hidden>
{{template "apps"}}
<h1 tabindex="-1">{{.Text.AlreadyTitle}}</h1>
<p>{{.Text.AlreadyText}}</p>
<a class="button" href="{{.Connect}}">{{.Text.Apps}}</a>
</section>

<section data-state="used" hidden>
{{template "broken"}}
<h1 tabindex="-1">{{.Text.UsedTitle}}</h1>
<p>{{.Text.UsedText}}</p>
<a class="link" href="{{.Hub}}">{{.Text.UsedApps}}</a>
</section>

<section data-state="unsupported" hidden>
{{template "browser"}}
<h1 tabindex="-1">{{.Text.UnsupportedTitle}}</h1>
<p>{{.Text.UnsupportedText}}</p>
<input type="text" readonly data-address aria-label="{{.Text.Copy}}" hidden>
<button type="button" class="button" data-act="copy" data-done="{{.Text.Copied}}">{{.Text.Copy}}</button>
</section>

<section data-state="offline" hidden>
{{template "offline"}}
<h1 tabindex="-1">{{.Text.OfflineTitle}}</h1>
<p>{{.Text.OfflineText}}</p>
<button type="button" class="button" data-act="again">{{.Text.Retry}}</button>
</section>

<section data-state="wait" hidden>
{{template "clock"}}
<h1 tabindex="-1">{{.Text.WaitTitle}}</h1>
<p>{{.Text.WaitText}}</p>
<button type="button" class="button" data-act="again">{{.Text.Retry}}</button>
</section>

<section data-state="fail" hidden>
{{template "warning"}}
<h1 tabindex="-1">{{.Text.FailTitle}}</h1>
<p>{{.Text.FailText}}</p>
<button type="button" class="button" data-act="again">{{.Text.Retry}}</button>
<a class="link" href="{{.Account}}">{{.Text.FailAccount}}</a>
</section>
</main>
<script nonce="{{.Nonce}}">
(function () {
  "use strict";
  var page = document.getElementById("page");
  var fragment = location.hash.slice(1);
  var token = /^[A-Za-z0-9_-]{4,128}$/.test(fragment) ? fragment : "";
  var again = null;
  var working = false;

  function find(name) { return page.querySelector('section[data-state="' + name + '"]'); }

  function show(name) {
    page.querySelectorAll("section").forEach(function (section) { section.hidden = section.dataset.state !== name; });
    find(name).querySelector("h1").focus({ preventScroll: true });
  }

  function spent() {
    token = "";
    history.replaceState(null, "", location.pathname);
  }

  async function ask(path, body) {
    var stop = new AbortController();
    var timer = setTimeout(function () { stop.abort(); }, 20000);
    try {
      var request = { credentials: "same-origin", cache: "no-store", signal: stop.signal, headers: { Accept: "application/json" } };
      if (body !== undefined) {
        request.method = "POST";
        request.headers["Content-Type"] = "application/json";
        request.body = JSON.stringify(body);
      }
      var response = await fetch(path, request);
      var data = null;
      try { data = await response.json(); } catch (ignored) { data = null; }
      return { status: response.status, ok: response.ok, data: data };
    } catch (ignored) {
      return { status: 0, ok: false, data: null };
    } finally {
      clearTimeout(timer);
    }
  }

  // unanswered shows the state of an answer that says nothing about the link.
  function unanswered(reply, retry) {
    if (reply.status === 0 || reply.status >= 500) { again = retry; show("offline"); return true; }
    if (reply.status === 429) { again = retry; show("wait"); return true; }
    return false;
  }

  async function passkeys() {
    var reply = await ask("/api/webauthn/credentials");
    return reply.ok && Array.isArray(reply.data) ? reply.data.length : -1;
  }

  // resume continues where a reload or a spent link left this browser.
  async function resume() {
    var me = await ask("/api/users/me");
    if (unanswered(me, resume)) return;
    if (!me.ok) { show("used"); return; }
    show(await passkeys() > 0 ? "already" : "two");
  }

  async function exchange() {
    var reply = await ask("/api/one-time-access-token", { token: token });
    if (unanswered(reply, exchange)) return;
    spent();
    if (reply.ok) { show("two"); return; }
    var me = await ask("/api/users/me");
    show(me.ok && await passkeys() === 0 ? "two" : "used");
  }

  function bytes(text) {
    var raw = atob(text.replace(/-/g, "+").replace(/_/g, "/"));
    var out = new Uint8Array(raw.length);
    for (var i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i);
    return out;
  }

  function text(buffer) {
    var out = "";
    new Uint8Array(buffer).forEach(function (value) { out += String.fromCharCode(value); });
    return btoa(out).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  }

  function creationOptions(json) {
    if (PublicKeyCredential.parseCreationOptionsFromJSON) return PublicKeyCredential.parseCreationOptionsFromJSON(json);
    var options = Object.assign({}, json);
    options.challenge = bytes(json.challenge);
    options.user = Object.assign({}, json.user, { id: bytes(json.user.id) });
    options.excludeCredentials = (json.excludeCredentials || []).map(function (entry) {
      return Object.assign({}, entry, { id: bytes(entry.id) });
    });
    delete options.extensions;
    return options;
  }

  function answer(credential) {
    var json;
    if (credential.toJSON) {
      json = credential.toJSON();
    } else {
      var response = credential.response;
      json = {
        id: credential.id, rawId: text(credential.rawId), type: credential.type,
        authenticatorAttachment: credential.authenticatorAttachment || undefined,
        clientExtensionResults: credential.getClientExtensionResults(),
        response: {
          clientDataJSON: text(response.clientDataJSON), attestationObject: text(response.attestationObject),
          transports: response.getTransports ? response.getTransports() : []
        }
      };
    }
    // A key the authenticator derived for the page stays in the page.
    if (json.clientExtensionResults && json.clientExtensionResults.prf) delete json.clientExtensionResults.prf.results;
    return json;
  }

  async function save() {
    var button = find("two").querySelector("button");
    var note = find("two").querySelector("[data-cancelled]");
    var label = button.textContent;
    show("two");
    note.hidden = true;
    button.disabled = true;
    button.textContent = button.dataset.waiting;
    try {
      var start = await ask("/api/webauthn/register/start");
      if (unanswered(start, save)) return;
      if (start.status === 401 || start.status === 403) { show("used"); return; }
      again = save;
      if (!start.ok || !start.data) { show("fail"); return; }
      var credential;
      try {
        credential = await navigator.credentials.create({ publicKey: creationOptions(start.data) });
      } catch (error) {
        if (error && error.name === "InvalidStateError") { show("already"); return; }
        if (error && (error.name === "NotAllowedError" || error.name === "AbortError")) {
          note.hidden = false;
          label = button.dataset.retry;
          return;
        }
        show("fail");
        return;
      }
      if (!credential) { show("fail"); return; }
      var finish = await ask("/api/webauthn/register/finish", answer(credential));
      if (unanswered(finish, save)) return;
      if (finish.status === 401 || finish.status === 403) { show("used"); return; }
      show(finish.ok ? "three" : "fail");
    } finally {
      button.disabled = false;
      button.textContent = label;
    }
  }

  async function copy(button) {
    var label = button.textContent;
    try {
      await navigator.clipboard.writeText(location.href);
      button.textContent = button.dataset.done;
      setTimeout(function () { button.textContent = label; }, 4000);
    } catch (ignored) {
      var field = find("unsupported").querySelector("[data-address]");
      field.value = location.href;
      field.hidden = false;
      field.select();
    }
  }

  page.addEventListener("click", async function (event) {
    var button = event.target.closest("button[data-act]");
    if (!button || working) return;
    if (button.dataset.act === "copy") { copy(button); return; }
    var step = button.dataset.act === "exchange" ? exchange : button.dataset.act === "save" ? save : again;
    if (!step) return;
    working = true;
    if (button.dataset.act === "exchange") button.disabled = true;
    try {
      await step();
    } finally {
      working = false;
      if (button.dataset.act === "exchange") button.disabled = false;
    }
  });

  if (!window.PublicKeyCredential || !navigator.credentials || !navigator.credentials.create) show("unsupported");
  else if (token) show("one");
  else resume();
})();
</script>
</body>
</html>
{{define "phone"}}<svg viewBox="0 0 96 96" aria-hidden="true"><rect x="26" y="8" width="44" height="80" rx="9"/><path d="M42 17h12M42 78h12"/><circle cx="48" cy="40" r="8"/><path d="M36 64c2-8 6-12 12-12s10 4 12 12"/></svg>{{end}}
{{define "passkey"}}<svg viewBox="0 0 96 96" aria-hidden="true"><path d="M20 40c2-18 14-28 28-28s26 10 28 28"/><path d="M30 68c-4-8-4-18-3-26 2-11 11-18 21-18s19 7 21 18"/><path d="M40 82c-5-9-6-20-5-34 1-7 6-12 13-12s12 5 13 12c1 8 0 14-2 18"/><path d="M48 48c1 16-2 26 4 36"/></svg>{{end}}
{{define "apps"}}<svg viewBox="0 0 96 96" aria-hidden="true"><rect x="14" y="14" width="30" height="30" rx="8"/><rect x="52" y="14" width="30" height="30" rx="8"/><rect x="14" y="52" width="30" height="30" rx="8"/><path d="M55 68l9 9 17-19"/></svg>{{end}}
{{define "broken"}}<svg viewBox="0 0 96 96" aria-hidden="true"><path d="M40 56l-8 8a11 11 0 0 1-16-16l12-12a11 11 0 0 1 14-1"/><path d="M56 40l8-8a11 11 0 0 1 16 16L68 60a11 11 0 0 1-14 1"/><path d="M36 20l3 10M20 36l10 3M60 76l-3-10M76 60l-10-3"/></svg>{{end}}
{{define "browser"}}<svg viewBox="0 0 96 96" aria-hidden="true"><rect x="10" y="18" width="76" height="60" rx="8"/><path d="M10 33h76M20 26h1M29 26h1M38 47l20 20M58 47L38 67"/></svg>{{end}}
{{define "offline"}}<svg viewBox="0 0 96 96" aria-hidden="true"><path d="M16 40c18-17 46-17 64 0M28 54c11-10 29-10 40 0M40 67c5-4 11-4 16 0M48 80h.5M18 16l60 66"/></svg>{{end}}
{{define "clock"}}<svg viewBox="0 0 96 96" aria-hidden="true"><circle cx="48" cy="48" r="34"/><path d="M48 28v20l13 9"/></svg>{{end}}
{{define "warning"}}<svg viewBox="0 0 96 96" aria-hidden="true"><path d="M48 14l36 66H12z"/><path d="M48 38v18M48 68h.5"/></svg>{{end}}
`))
