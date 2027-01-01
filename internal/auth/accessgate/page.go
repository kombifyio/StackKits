package accessgate

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"html/template"
	"net/http"
	"net/url"

	"github.com/kombifyio/stackkits/internal/personlanguage"
)

// A person whose browser the gate refuses gets a page with the next step and
// the way to the Hub (platform-7rni.10.69). The status and the reason code are
// those of the JSON answer, which programs keep. The page names no account,
// device, route or cause beyond that reason.

// HubLocator is an optional seam of the launcher: the page of the Homelab Hub
// a refused browser is led to.
type HubLocator interface {
	HubURL() (string, error)
}

// hubURL returns the Hub page of this homelab, if it has one.
func (g *Gate) hubURL() (string, bool) {
	locator, ok := g.launcher.(HubLocator)
	if !ok {
		return "", false
	}
	location, err := locator.HubURL()
	return location, err == nil && validLaunchURL(location)
}

// hubFrontDoor is where a browser navigation to the bare Hub host goes: the
// Hub itself (/device/), when this listener serves it. A person types or keeps
// the bare host name without its path and expects their home's apps directly,
// not the bare fallback page.
func (g *Gate) hubFrontDoor(listener, rawHost, rawURI string) (string, bool) {
	location, ok := g.hubURL()
	if !ok {
		return "", false
	}
	hub, err := url.Parse(location)
	host, hostOK := canonicalHost(rawHost)
	path, pathOK := canonicalPath(rawURI)
	if err != nil || !hostOK || !pathOK || path != "/" || host != hub.Host || hub.Path == "/" {
		return "", false
	}
	route, found := g.table.Lookup(hub.Host, hub.Path)
	if !found || route.Privilege != PrivilegeSignIn || listener == ListenerRemote && route.Exposure == ExposureLocalOnly {
		return "", false
	}
	return location, true
}

type denialPageText struct{ Title, Text string }

// denialPageKind is the next step a person has after a refusal.
func denialPageKind(reason Reason) string {
	switch reason {
	case ReasonRouteLocalOnly, ReasonAnonymousRouteClosed:
		return "home"
	case ReasonGroupDenied, ReasonAuthMethodRefused:
		return "access"
	case ReasonHomeActivation:
		return "activate"
	case ReasonDeviceWaits:
		return "waiting"
	case ReasonGroupMembershipUnverified, ReasonAnonymousRateLimited, ReasonDeviceVerifierUnavailable, ReasonAppRateLimited, ReasonAppTokenUnchecked:
		return "wait"
	case ReasonRemoteProofRequired, ReasonDeviceProofRequired, ReasonDeviceProofUnverified, ReasonBrowserSessionsUnavailable,
		ReasonBrowserSessionUnverified, ReasonBrowserSessionCrossSite, ReasonPasskeyRequired, ReasonLaunchMalformed, ReasonLaunchStateMismatch, ReasonLaunchRefused,
		ReasonPrincipalInvalid, ReasonPrincipalExpired, ReasonAppPassRefused, ReasonAppOIDCSessionRefused:
		return "connect"
	case ReasonAppSignInClosed:
		return "sign-in"
	default:
		return "nothing"
	}
}

// The languages of the products, the button first. English is the fallback.
var denialPageButton = map[string]string{
	"en": "Open the Hub", "de": "Hub öffnen", "fr": "Ouvrir le Hub", "es": "Abrir el Hub", "ar": "فتح Hub", "hi": "Hub खोलें", "zh": "打开 Hub",
}

var denialPageTexts = map[string]map[string]denialPageText{
	"connect": {
		"en": {"Connect this browser first", "This browser is not connected to your homelab, or its session has ended. The Hub connects it with your passkey."},
		"de": {"Verbinde zuerst diesen Browser", "Dieser Browser ist nicht mit deinem Homelab verbunden oder seine Sitzung ist beendet. Der Hub verbindet ihn mit deinem Passkey."},
		"fr": {"Connectez d’abord ce navigateur", "Ce navigateur n’est pas connecté à votre homelab, ou sa session est terminée. Le Hub le connecte avec votre clé d’accès."},
		"es": {"Conecta primero este navegador", "Este navegador no está conectado a tu homelab o su sesión ha terminado. El Hub lo conecta con tu clave de acceso."},
		"ar": {"وصّل هذا المتصفح أولًا", "هذا المتصفح غير متصل بمختبرك المنزلي أو انتهت جلسته. يوصله Hub باستخدام مفتاح المرور."},
		"hi": {"पहले इस ब्राउज़र को जोड़ें", "यह ब्राउज़र आपके होमलैब से जुड़ा नहीं है या इसका सत्र समाप्त हो गया है। Hub इसे आपकी पासकी से जोड़ता है।"},
		"zh": {"请先连接此浏览器", "此浏览器尚未连接到你的 homelab，或其会话已结束。Hub 会用你的通行密钥连接它。"},
	},
	"home": {
		"en": {"Not open over the internet", "Your homelab is set to open this page only on the home network or over its VPN. The Hub shows what you can open from here."},
		"de": {"Nicht über das Internet geöffnet", "Dein Homelab ist so eingestellt, dass sich diese Seite nur im Heimnetz oder über sein VPN öffnet. Der Hub zeigt, was du von hier öffnen kannst."},
		"fr": {"Pas ouvert sur Internet", "Votre homelab est réglé pour ouvrir cette page seulement sur le réseau domestique ou par son VPN. Le Hub montre ce que vous pouvez ouvrir d’ici."},
		"es": {"No está abierta en internet", "Tu homelab está configurado para abrir esta página solo en la red de casa o por su VPN. El Hub muestra lo que puedes abrir desde aquí."},
		"ar": {"غير متاحة عبر الإنترنت", "مختبرك المنزلي مضبوط على فتح هذه الصفحة في الشبكة المنزلية أو عبر VPN الخاصة به فقط. يعرض Hub ما يمكنك فتحه من هنا."},
		"hi": {"इंटरनेट पर खुला नहीं है", "आपका होमलैब इस पेज को केवल घर के नेटवर्क पर या अपने VPN से खोलने के लिए सेट है। Hub दिखाता है कि आप यहाँ से क्या खोल सकते हैं।"},
		"zh": {"未对互联网开放", "你的 homelab 设置为只在家庭网络中或通过其 VPN 打开此页面。Hub 会显示你可以从这里打开什么。"},
	},
	"access": {
		"en": {"No access with this account", "Ask the Owner of this homelab for access. The Hub shows what you can open."},
		"de": {"Kein Zugriff mit diesem Konto", "Bitte den Owner dieses Homelabs um Zugriff. Der Hub zeigt, was du öffnen kannst."},
		"fr": {"Pas d’accès avec ce compte", "Demandez l’accès au propriétaire de ce homelab. Le Hub montre ce que vous pouvez ouvrir."},
		"es": {"Sin acceso con esta cuenta", "Pide acceso al propietario de este homelab. El Hub muestra lo que puedes abrir."},
		"ar": {"لا وصول بهذا الحساب", "اطلب الوصول من مالك هذا المختبر المنزلي. يعرض Hub ما يمكنك فتحه."},
		"hi": {"इस खाते से पहुँच नहीं है", "इस होमलैब के मालिक से पहुँच माँगें। Hub दिखाता है कि आप क्या खोल सकते हैं।"},
		"zh": {"此账号没有访问权限", "请向此 homelab 的所有者申请访问权限。Hub 会显示你可以打开什么。"},
	},
	"activate": {
		"en": {"Connect this device at home once", "Join the Wi-Fi there, open the Hub and tap “Connect at home”. After that this app opens from everywhere."},
		"de": {"Verbinde dieses Gerät einmal zuhause", "Geh dort ins WLAN, öffne den Hub und tippe auf „Zuhause verbinden“. Danach öffnet sich diese App von überall."},
		"fr": {"Connectez cet appareil une fois à la maison", "Rejoignez le Wi-Fi sur place, ouvrez le Hub et touchez « Connecter à la maison ». Ensuite, cette application s’ouvre de partout."},
		"es": {"Conecta este dispositivo una vez en casa", "Únete al wifi de allí, abre el Hub y toca «Conectar en casa». Después esta aplicación se abre desde cualquier lugar."},
		"ar": {"وصّل هذا الجهاز مرة واحدة في المنزل", "اتصل بشبكة Wi-Fi هناك وافتح Hub واضغط «الاتصال في المنزل». بعد ذلك يُفتح هذا التطبيق من أي مكان."},
		"hi": {"इस डिवाइस को एक बार घर पर जोड़ें", "वहाँ के Wi-Fi से जुड़ें, Hub खोलें और “घर पर जोड़ें” दबाएँ। इसके बाद यह ऐप कहीं से भी खुलता है।"},
		"zh": {"请在家中连接一次此设备", "连上那里的 Wi-Fi，打开 Hub 并点按“在家连接”。之后此应用从任何地方都能打开。"},
	},
	"waiting": {
		"en": {"This device has to wait 24 hours", "It joined your homelab with a passkey alone. Until then, manage people and passwords on a device you had before."},
		"de": {"Dieses Gerät muss 24 Stunden warten", "Es kam allein mit einem Passkey in dein Homelab. Verwalte Personen und Passwörter bis dahin auf einem Gerät, das du schon vorher hattest."},
		"fr": {"Cet appareil doit attendre 24 heures", "Il a rejoint votre homelab avec une clé d’accès seule. D’ici là, gérez les personnes et les mots de passe sur un appareil que vous aviez déjà."},
		"es": {"Este dispositivo debe esperar 24 horas", "Entró en tu homelab solo con una clave de acceso. Hasta entonces, gestiona las personas y las contraseñas en un dispositivo que ya tenías."},
		"ar": {"على هذا الجهاز الانتظار 24 ساعة", "انضم إلى مختبرك المنزلي بمفتاح مرور فقط. حتى ذلك الحين، أدر الأشخاص وكلمات المرور من جهاز كان لديك من قبل."},
		"hi": {"इस डिवाइस को 24 घंटे इंतज़ार करना होगा", "यह केवल एक पासकी से आपके होमलैब में जुड़ा। तब तक लोगों और पासवर्ड को अपने किसी पहले से जुड़े डिवाइस पर प्रबंधित करें।"},
		"zh": {"此设备需要等待 24 小时", "它仅凭通行密钥加入了你的 homelab。在此之前，请在你原有的设备上管理成员和密码。"},
	},
	"wait": {
		"en": {"One moment", "Your access is being checked. This page loads again by itself."},
		"de": {"Einen Moment", "Dein Zugriff wird geprüft. Diese Seite lädt von selbst neu."},
		"fr": {"Un instant", "Votre accès est en cours de vérification. Cette page se recharge toute seule."},
		"es": {"Un momento", "Se está comprobando tu acceso. Esta página se vuelve a cargar sola."},
		"ar": {"لحظة واحدة", "يجري التحقق من وصولك. تُعاد هذه الصفحة تلقائيًا."},
		"hi": {"एक क्षण", "आपकी पहुँच जाँची जा रही है। यह पेज अपने आप फिर से लोड होगा।"},
		"zh": {"请稍候", "正在检查你的访问权限。此页面会自动重新加载。"},
	},
	"sign-in": {
		"en": {"Signing in is closed", "Choose Phone app in the Hub and confirm with your passkey. Then you have 15 minutes to sign in here."},
		"de": {"Die Anmeldung ist geschlossen", "Wähle im Hub „Handy-App“ und bestätige mit deinem Passkey. Danach kannst du dich hier 15 Minuten lang anmelden."},
		"fr": {"Impossible de vous connecter pour le moment", "Choisissez « Application mobile » dans le Hub et confirmez avec votre clé d’accès. Vous avez ensuite 15 minutes pour vous connecter ici."},
		"es": {"El inicio de sesión está cerrado", "Elige «App del móvil» en el Hub y confirma con tu clave de acceso. Después tienes 15 minutos para iniciar sesión aquí."},
		"ar": {"تسجيل الدخول مغلق", "اختر «تطبيق الهاتف» في Hub وأكّد بمفتاح المرور. بعدها لديك 15 دقيقة لتسجيل الدخول هنا."},
		"hi": {"साइन-इन बंद है", "Hub में “फ़ोन ऐप” चुनें और अपनी पासकी से पुष्टि करें। फिर यहाँ साइन इन करने के लिए आपके पास 15 मिनट हैं।"},
		"zh": {"登录已关闭", "请在 Hub 中选择“手机应用”并用通行密钥确认。之后你有 15 分钟在此登录。"},
	},
	"nothing": {
		"en": {"Nothing opens at this address", "The Hub shows the apps of your homelab that you can open."},
		"de": {"Unter dieser Adresse öffnet sich nichts", "Der Hub zeigt die Apps deines Homelabs, die du öffnen kannst."},
		"fr": {"Rien ne s’ouvre à cette adresse", "Le Hub montre les applications de votre homelab que vous pouvez ouvrir."},
		"es": {"No se abre nada en esta dirección", "El Hub muestra las aplicaciones de tu homelab que puedes abrir."},
		"ar": {"لا شيء يفتح على هذا العنوان", "يعرض Hub تطبيقات مختبرك المنزلي التي يمكنك فتحها."},
		"hi": {"इस पते पर कुछ नहीं खुलता", "Hub आपके होमलैब के वे ऐप दिखाता है जिन्हें आप खोल सकते हैं।"},
		"zh": {"此地址没有可打开的内容", "Hub 会显示你的 homelab 中可以打开的应用。"},
	},
}

// framePageTexts are the pages of a kombify frame and of the window that
// confirms it (frame.go).
var framePageButtons = map[string]map[string]string{
	"frame":   {"en": "Sign in", "de": "Anmelden", "fr": "Se connecter", "es": "Iniciar sesión", "ar": "تسجيل الدخول", "hi": "साइन इन करें", "zh": "登录"},
	"confirm": {"en": "Show it in kombify", "de": "In kombify anzeigen", "fr": "Afficher dans kombify", "es": "Mostrar en kombify", "ar": "عرضه في kombify", "hi": "kombify में दिखाएँ", "zh": "在 kombify 中显示"},
}

var framePageTexts = map[string]map[string]denialPageText{
	"frame": {
		"en": {"Sign in to your homelab", "A window opens where you sign in. After that the app shows here."},
		"de": {"Melde dich bei deinem Homelab an", "Es öffnet sich ein Fenster zum Anmelden. Danach erscheint die App hier."},
		"fr": {"Connectez-vous à votre homelab", "Une fenêtre s’ouvre pour vous connecter. L’application s’affiche ensuite ici."},
		"es": {"Inicia sesión en tu homelab", "Se abre una ventana para iniciar sesión. Después la app aparece aquí."},
		"ar": {"سجّل الدخول إلى مختبرك المنزلي", "تُفتح نافذة لتسجيل الدخول. بعد ذلك يظهر التطبيق هنا."},
		"hi": {"अपने होमलैब में साइन इन करें", "साइन इन के लिए एक विंडो खुलती है। उसके बाद ऐप यहाँ दिखता है।"},
		"zh": {"登录你的 homelab", "将打开一个窗口供你登录。之后应用会显示在这里。"},
	},
	"confirm": {
		"en": {"Show this app in kombify?", "The kombify page you came from shows it for a few hours with your access."},
		"de": {"Diese App in kombify anzeigen?", "Die kombify-Seite, von der du kommst, zeigt sie für einige Stunden mit deinem Zugriff."},
		"fr": {"Afficher cette application dans kombify ?", "La page kombify d’où vous venez l’affiche pendant quelques heures avec votre accès."},
		"es": {"¿Mostrar esta app en kombify?", "La página de kombify de la que vienes la muestra durante unas horas con tu acceso."},
		"ar": {"عرض هذا التطبيق في kombify؟", "تعرضه صفحة kombify التي جئت منها لبضع ساعات بصلاحياتك."},
		"hi": {"इस ऐप को kombify में दिखाएँ?", "जिस kombify पेज से आप आए हैं वह इसे आपकी पहुँच के साथ कुछ घंटों तक दिखाता है।"},
		"zh": {"在 kombify 中显示此应用？", "你来自的 kombify 页面将以你的访问权限显示它数小时。"},
	},
	"done": {
		"en": {"Done", "Go back to kombify. You can close this window."},
		"de": {"Erledigt", "Geh zurück zu kombify. Du kannst dieses Fenster schließen."},
		"fr": {"C’est fait", "Revenez à kombify. Vous pouvez fermer cette fenêtre."},
		"es": {"Listo", "Vuelve a kombify. Puedes cerrar esta ventana."},
		"ar": {"تم", "ارجع إلى kombify. يمكنك إغلاق هذه النافذة."},
		"hi": {"हो गया", "kombify पर वापस जाएँ। आप यह विंडो बंद कर सकते हैं।"},
		"zh": {"完成", "返回 kombify。你可以关闭此窗口。"},
	},
	"device": {
		"en": {Title: "Homelab sign-in needed", Text: "Showing the app here needs this device's Homelab passkey. Connect this device in your Homelab, then try again."},
		"de": {Title: "Homelab-Anmeldung nötig", Text: "Damit die App hier erscheint, braucht dieses Gerät deinen Homelab-Passkey. Verbinde das Gerät in deinem Homelab und versuche es erneut."},
		"fr": {Title: "Connexion au Homelab requise", Text: "Pour afficher l’application ici, cet appareil a besoin de votre clé d’accès Homelab. Connectez l’appareil à votre Homelab puis réessayez."},
		"es": {Title: "Hace falta iniciar sesión en tu homelab", Text: "Para mostrar la app aquí, este dispositivo necesita tu clave de acceso del homelab. Conéctalo en tu homelab e inténtalo de nuevo."},
		"ar": {Title: "يلزم تسجيل الدخول إلى Homelab", Text: "لعرض التطبيق هنا يحتاج هذا الجهاز إلى مفتاح مرور Homelab. اربط الجهاز من Homelab ثم أعد المحاولة."},
		"hi": {Title: "Homelab साइन-इन ज़रूरी है", Text: "ऐप को यहाँ दिखाने के लिए इस डिवाइस पर आपका Homelab पासकी चाहिए। अपने Homelab में डिवाइस जोड़ें और फिर कोशिश करें।"},
		"zh": {Title: "需要登录 Homelab", Text: "要在此处显示应用，此设备需要你的 Homelab 通行密钥。请在 Homelab 中连接此设备后重试。"},
	},
	"expired": {
		"en": {"Start again from kombify", "This request is no longer open. Press Sign in in kombify once more."},
		"de": {"Starte noch einmal in kombify", "Diese Anfrage ist nicht mehr offen. Drücke in kombify noch einmal auf Anmelden."},
		"fr": {"Recommencez depuis kombify", "Cette demande n’est plus ouverte. Appuyez de nouveau sur Se connecter dans kombify."},
		"es": {"Vuelve a empezar desde kombify", "Esta solicitud ya no está abierta. Pulsa otra vez Iniciar sesión en kombify."},
		"ar": {"ابدأ من جديد من kombify", "لم يعد هذا الطلب مفتوحًا. اضغط تسجيل الدخول في kombify مرة أخرى."},
		"hi": {"kombify से फिर शुरू करें", "यह अनुरोध अब खुला नहीं है। kombify में साइन इन करें फिर से दबाएँ।"},
		"zh": {"请从 kombify 重新开始", "此请求已失效。请在 kombify 中再次点击登录。"},
	},
}

// sessionEndedText is what Pocket ID's page tells a person whose session ended
// while it was open. A page load leads through the Hub and back.
var sessionEndedText = map[string]string{
	"en": "Your session has ended. Reload this page to go on.",
	"de": "Deine Sitzung ist beendet. Lade diese Seite neu, um weiterzumachen.",
	"fr": "Votre session est terminée. Rechargez cette page pour continuer.",
	"es": "Tu sesión ha terminado. Vuelve a cargar esta página para continuar.",
	"ar": "انتهت جلستك. أعد تحميل هذه الصفحة للمتابعة.",
	"hi": "आपका सत्र समाप्त हो गया है। आगे बढ़ने के लिए यह पेज फिर से लोड करें।",
	"zh": "你的会话已结束。请重新加载此页面以继续。",
}

// administrationText is the refusal of an administration request in the
// person's language.
func administrationText(reason Reason, acceptLanguage string) string {
	kind, language := denialPageKind(reason), personlanguage.FromAccept(acceptLanguage)
	if kind == "connect" {
		return sessionEndedText[language]
	}
	return denialPageTexts[kind][language].Text
}

const denialPageStyle = `:root{color-scheme:light dark;--ink:#172e30;--paper:#eff3f2;--card:#fff;--line:#c9d6d3;--accent:#1f6f66}
@media(prefers-color-scheme:dark){:root{--ink:#e6efed;--paper:#0f1d1e;--card:#172a2b;--line:#2c4446;--accent:#5fc2b5}}
*{box-sizing:border-box}body{margin:0;min-height:100vh;display:grid;place-items:center;padding:1rem;font:16px/1.5 system-ui,-apple-system,"Segoe UI",sans-serif;color:var(--ink);background:var(--paper)}
main{width:100%;max-width:26rem;background:var(--card);border:1px solid var(--line);border-radius:14px;padding:1.5rem}
h1{margin:0 0 .5rem;font-size:1.35rem;line-height:1.25}p{margin:0 0 1.25rem}
a{display:inline-block;padding:.65rem 1.1rem;border-radius:9px;background:var(--accent);color:var(--paper);text-decoration:none}
button{padding:.65rem 1.1rem;border:0;border-radius:9px;background:var(--accent);color:var(--paper);font:inherit;cursor:pointer}
small{display:block;margin-top:1.25rem;opacity:.65}`

var (
	denialPageStyleHash = func() string {
		digest := sha256.Sum256([]byte(denialPageStyle))
		return base64.StdEncoding.EncodeToString(digest[:])
	}()
	denialPageTemplate = template.Must(template.New("denial").Parse(`<!doctype html>
<html lang="{{.Language}}"{{if eq .Language "ar"}} dir="rtl"{{end}}>
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex">
{{if .Reload}}<meta http-equiv="refresh" content="{{.Reload}}">
{{end}}<title>{{.Title}}</title>
<style>{{.Style}}</style>
</head>
<body>
<main>
<h1>{{.Title}}</h1>
<p>{{.Text}}</p>
{{if .Hub}}<a href="{{.Hub}}"{{if .Target}} target="{{.Target}}"{{end}}>{{.Button}}</a>
{{end}}{{if .Confirm}}<form method="post" action="{{.Confirm}}"><button type="submit">{{.Button}}</button></form>
{{end}}{{if .Reason}}<small dir="ltr">{{.Reason}}</small>{{end}}
</main>
{{if .Script}}<script>{{.Script}}</script>
{{end}}</body>
</html>
`))
)

// writeDenialPage answers a refused navigation and reports whether it did.
// With reopen the page loads its own address again at once.
func (g *Gate) writeDenialPage(w http.ResponseWriter, header http.Header, status int, reason Reason, reopen bool) bool {
	kind, language := denialPageKind(reason), personlanguage.FromAccept(header.Get("Accept-Language"))
	if reopen {
		kind = "wait"
	}
	text := denialPageTexts[kind][language]
	hub, _ := g.hubURL()
	reload := ""
	switch {
	case reopen:
		reload = "0"
	case kind == "wait" && status == http.StatusTooManyRequests:
		reload = "30"
	case kind == "wait":
		reload = "4"
	}
	return writePersonPage(w, status, denialPage{
		Language: language, Title: text.Title, Text: text.Text, Hub: hub, Button: denialPageButton[language], Reason: string(reason), Reload: reload,
	})
}

type denialPage struct {
	Language, Title, Text, Hub, Button, Reason, Reload string
	Style                                              template.CSS
	Script                                             template.JS
	// Target opens the link in a window of its own; Confirm posts the button to
	// this address; Framed lets a kombify page show the page in a frame.
	Target, Confirm string
	Framed          bool
}

// writePersonPage renders one page of the gate. Its policy admits the page's
// own style, its own script and nothing else.
func writePersonPage(w http.ResponseWriter, status int, content denialPage) bool {
	content.Style = template.CSS(denialPageStyle) //nolint:gosec // A constant of this package.
	policy := "default-src 'none'; style-src 'sha256-" + denialPageStyleHash + "'; "
	if content.Script != "" {
		digest := sha256.Sum256([]byte(content.Script))
		policy += "script-src 'sha256-" + base64.StdEncoding.EncodeToString(digest[:]) + "'; connect-src 'self'; "
	}
	var page bytes.Buffer
	if err := denialPageTemplate.Execute(&page, content); err != nil {
		return false
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	ancestors, action := "frame-ancestors 'none'", "'none'"
	if content.Framed {
		ancestors = framesAllowed
	}
	if content.Confirm != "" {
		action = "'self'"
	}
	w.Header().Set("Content-Security-Policy", policy+"base-uri 'none'; "+ancestors+"; form-action "+action)
	w.WriteHeader(status)
	_, _ = w.Write(page.Bytes())
	return true
}
