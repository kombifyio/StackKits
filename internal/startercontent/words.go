package startercontent

// words are the names a person reads, in the languages of the products. A file
// name uses no character that a file system or a file store refuses.
type words struct {
	Album, AlbumNote                                string
	Lake, Dog, Picnic, Bikes                        string
	Folder, FolderNote                              string
	Logo, WallpaperComputer, WallpaperPhone, Letter string
	// The placeholders of the letter.
	Sender, Recipient, Date, Subject, Greeting, Text, Closing, Name string
}

func wordsFor(language string) words {
	if found, known := allWords[language]; known {
		return found
	}
	return allWords["en"]
}

var allWords = map[string]words{
	"en": {
		Album: "Examples", AlbumNote: "AI-generated example photos and the pictures of your homelab. Delete whatever you do not need.",
		Lake: "Lake", Dog: "Dog", Picnic: "Picnic", Bikes: "Bike ride",
		Folder: "Logo and templates", FolderNote: "The logo, wallpapers and letter template of your homelab.",
		Logo: "Logo", WallpaperComputer: "Wallpaper computer", WallpaperPhone: "Wallpaper phone", Letter: "Letter template",
		Sender: "Your name, street, postcode and town", Recipient: "Recipient\nStreet\nPostcode and town", Date: "Date", Subject: "Subject",
		Greeting: "Dear …,", Text: "Write your letter here.", Closing: "Kind regards", Name: "Your name",
	},
	"de": {
		Album: "Beispiele", AlbumNote: "KI-erzeugte Beispielfotos und die Bilder deines Homelabs. Lösche, was du nicht brauchst.",
		Lake: "See", Dog: "Hund", Picnic: "Picknick", Bikes: "Radtour",
		Folder: "Logo und Vorlagen", FolderNote: "Logo, Hintergrundbilder und Briefvorlage deines Homelabs.",
		Logo: "Logo", WallpaperComputer: "Hintergrund Computer", WallpaperPhone: "Hintergrund Handy", Letter: "Briefvorlage",
		Sender: "Dein Name, Straße, PLZ und Ort", Recipient: "Empfänger\nStraße\nPLZ und Ort", Date: "Datum", Subject: "Betreff",
		Greeting: "Guten Tag …,", Text: "Hier steht dein Text.", Closing: "Mit freundlichen Grüßen", Name: "Dein Name",
	},
	"fr": {
		Album: "Exemples", AlbumNote: "Photos d'exemple générées par IA et images de votre homelab. Supprimez ce dont vous n'avez pas besoin.",
		Lake: "Lac", Dog: "Chien", Picnic: "Pique-nique", Bikes: "Balade à vélo",
		Folder: "Logo et modèles", FolderNote: "Le logo, les fonds d'écran et le modèle de lettre de votre homelab.",
		Logo: "Logo", WallpaperComputer: "Fond d'écran ordinateur", WallpaperPhone: "Fond d'écran téléphone", Letter: "Modèle de lettre",
		Sender: "Votre nom, rue, code postal et ville", Recipient: "Destinataire\nRue\nCode postal et ville", Date: "Date", Subject: "Objet",
		Greeting: "Bonjour …,", Text: "Écrivez votre lettre ici.", Closing: "Cordialement", Name: "Votre nom",
	},
	"es": {
		Album: "Ejemplos", AlbumNote: "Fotos de ejemplo generadas por IA e imágenes de tu homelab. Borra lo que no necesites.",
		Lake: "Lago", Dog: "Perro", Picnic: "Pícnic", Bikes: "Paseo en bici",
		Folder: "Logo y plantillas", FolderNote: "El logo, los fondos de pantalla y la plantilla de carta de tu homelab.",
		Logo: "Logo", WallpaperComputer: "Fondo ordenador", WallpaperPhone: "Fondo móvil", Letter: "Plantilla de carta",
		Sender: "Tu nombre, calle, código postal y ciudad", Recipient: "Destinatario\nCalle\nCódigo postal y ciudad", Date: "Fecha", Subject: "Asunto",
		Greeting: "Hola …:", Text: "Escribe aquí tu carta.", Closing: "Un cordial saludo", Name: "Tu nombre",
	},
	"ar": {
		Album: "أمثلة", AlbumNote: "صور تجريبية مولّدة بالذكاء الاصطناعي وصور خادمك المنزلي. احذف ما لا تحتاج إليه.",
		Lake: "بحيرة", Dog: "كلب", Picnic: "نزهة", Bikes: "جولة بالدراجة",
		Folder: "الشعار والقوالب", FolderNote: "شعار خادمك المنزلي وخلفياته وقالب الرسالة.",
		Logo: "الشعار", WallpaperComputer: "خلفية الحاسوب", WallpaperPhone: "خلفية الهاتف", Letter: "قالب رسالة",
		Sender: "اسمك، الشارع، الرمز البريدي والمدينة", Recipient: "المستلم\nالشارع\nالرمز البريدي والمدينة", Date: "التاريخ", Subject: "الموضوع",
		Greeting: "تحية طيبة …،", Text: "اكتب رسالتك هنا.", Closing: "مع أطيب التحيات", Name: "اسمك",
	},
	"hi": {
		Album: "उदाहरण", AlbumNote: "AI से बनी नमूना तस्वीरें और आपके होमलैब की तस्वीरें। जो नहीं चाहिए उसे हटा दें।",
		Lake: "झील", Dog: "कुत्ता", Picnic: "पिकनिक", Bikes: "साइकिल की सैर",
		Folder: "लोगो और टेम्पलेट", FolderNote: "आपके होमलैब का लोगो, वॉलपेपर और पत्र का टेम्पलेट।",
		Logo: "लोगो", WallpaperComputer: "वॉलपेपर कंप्यूटर", WallpaperPhone: "वॉलपेपर फ़ोन", Letter: "पत्र का टेम्पलेट",
		Sender: "आपका नाम, सड़क, पिन कोड और शहर", Recipient: "प्राप्तकर्ता\nसड़क\nपिन कोड और शहर", Date: "दिनांक", Subject: "विषय",
		Greeting: "नमस्ते …,", Text: "अपना पत्र यहाँ लिखें।", Closing: "सादर", Name: "आपका नाम",
	},
	"zh": {
		Album: "示例", AlbumNote: "AI 生成的示例照片和您的家庭服务器图片。不需要的可以删除。",
		Lake: "湖", Dog: "狗", Picnic: "野餐", Bikes: "骑行",
		Folder: "标志和模板", FolderNote: "您的家庭服务器的标志、壁纸和信件模板。",
		Logo: "标志", WallpaperComputer: "电脑壁纸", WallpaperPhone: "手机壁纸", Letter: "信件模板",
		Sender: "您的姓名、街道、邮编和城市", Recipient: "收件人\n街道\n邮编和城市", Date: "日期", Subject: "主题",
		Greeting: "您好 …，", Text: "在此书写您的信件。", Closing: "此致敬礼", Name: "您的姓名",
	},
}
