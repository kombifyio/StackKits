package installer

import (
	"fmt"
	"os"
	"strings"
)

// SupportedLanguages lists all 7 installer localization languages matching
// install.sh (en, de, es, fr, hi, ar, zh-Hans).
var SupportedLanguages = []string{"en", "de", "es", "fr", "hi", "ar", "zh-Hans"}

// ResolveLanguage resolves the operator's preferred installer locale from
// explicit flag, KOMBIFY_LANG, LC_ALL, LC_MESSAGES, or LANG (default "en").
func ResolveLanguage(explicit string) string {
	candidates := []string{
		explicit,
		os.Getenv("KOMBIFY_LANG"),
		os.Getenv("LC_ALL"),
		os.Getenv("LC_MESSAGES"),
		os.Getenv("LANG"),
	}
	for _, raw := range candidates {
		norm := normalizeLang(raw)
		if norm != "" {
			return norm
		}
	}
	return "en"
}

func normalizeLang(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "C") || strings.EqualFold(raw, "POSIX") {
		return ""
	}
	// Strip encoding / modifier (e.g. de_DE.UTF-8 -> de_DE).
	if cut := strings.IndexAny(raw, ".@"); cut >= 0 {
		raw = raw[:cut]
	}
	lower := strings.ToLower(strings.ReplaceAll(raw, "_", "-"))
	switch {
	case lower == "en" || strings.HasPrefix(lower, "en-"):
		return "en"
	case lower == "de" || strings.HasPrefix(lower, "de-"):
		return "de"
	case lower == "es" || strings.HasPrefix(lower, "es-"):
		return "es"
	case lower == "fr" || strings.HasPrefix(lower, "fr-"):
		return "fr"
	case lower == "hi" || strings.HasPrefix(lower, "hi-"):
		return "hi"
	case lower == "ar" || strings.HasPrefix(lower, "ar-"):
		return "ar"
	case lower == "zh" || lower == "zh-cn" || lower == "zh-sg" || strings.HasPrefix(lower, "zh-hans"):
		return "zh-Hans"
	default:
		return ""
	}
}

var messages = map[string]map[string]string{
	"en": {
		"title":        "StackKits Go Installer",
		"sudo_prompt":  "Root privileges are required for host prerequisites; invoking interactive sudo.",
		"plan_ready":   "Install plan verified (zero local docker build; single OpenTofu Stage-1 Core engine).",
		"next_apply":   "Run `stackkit apply` inside your workspace to converge the stack.",
		"invalid_kit":  "Unsupported kit %q; choose basement-kit, cloud-kit, or modern-homelab.",
		"retired_base": "Kit name `base-kit` is retired; use `basement-kit`.",

		"me_verify_click":                      "Open the verification link sent to %s and confirm to activate your remote address; setup continues automatically once verified.",
		"me_two_ways_forward":                  "Next steps (choose one):\n  1. Resolve the reported kombify Me issue and re-run interactively, or supply your own domain.\n  2. Choose local-only mode explicitly (LAN only, lab.home, no remote access).",
		"me_two_ways_forward_pending":          "Next steps (choose one):\n  1. Open the verification link in your inbox, confirm, and re-run to resume, or supply your own domain.\n  2. Choose local-only mode explicitly (LAN only, lab.home, no remote access).",
		"me_invalid_signature":                 "kombify Me rejected this homelab's proof-of-possession signature; re-run to send a fresh signed challenge.",
		"me_invalid_nonce":                     "kombify Me rejected the enrollment challenge nonce; re-run to request a fresh challenge.",
		"me_nonce_expired":                     "The enrollment challenge expired before submission; re-run to request a fresh challenge.",
		"me_nonce_replayed":                    "The enrollment challenge was already used; re-run to request a fresh single-use challenge.",
		"me_enrollment_cap_reached":            "This kombify Me account reached its homelab enrollment limit; retire an unused homelab from that server or request a mail-confirmed retirement for a lost homelab using your email address and its homelab name at kombify Me, or supply your own domain.",
		"me_enrollment_key_already_registered": "This homelab's Ed25519 key is already enrolled at kombify Me; re-run interactively to resume or start a fresh enrollment, or supply your own domain.",
		"me_enrollment_key_revoked":            "This homelab's kombify Me enrollment key was revoked and cleared locally; re-run interactively to enroll a fresh key, or supply your own domain.",
		"me_enrollment_base_bound":             "This kombify Me enrollment key is already bound to a homelab address; reuse its assigned address, or supply your own domain.",
		"me_base_address_taken":                "The requested homelab name is already taken at kombify Me; choose another homelab name or supply your own domain.",
		"me_identity_unavailable":              "kombify Me refused enrollment because this registration identity is unavailable.",
		"me_quota_exceeded":                    "kombify Me refused address allocation because this account reached its homelab address limit (%s).",
		"me_rate_limited":                      "kombify Me rate-limited enrollment attempts; wait before trying again.",
		"me_account_suspended":                 "kombify Me refused enrollment because this account is suspended; contact kombify support, supply your own domain, or choose local-only.",
		"me_identity_denied":                   "kombify Me denied enrollment for this identity.",
		"me_verification_unavailable":          "kombify Me email verification is temporarily unavailable; try again shortly.",
		"me_verification_pending":              "This homelab's kombify Me enrollment is still waiting for email confirmation; open the verification link in your inbox, confirm, and re-run to resume.",
		"me_verification_expired":              "The pending email verification link expired before activation and was cleared locally; re-run interactively to start a fresh enrollment, or supply your own domain.",
		"me_verification_timeout":              "Email verification did not complete before timeout; open the verification link in your inbox, confirm, and re-run to resume.",
		"me_verification_interrupted":          "Email verification was interrupted before completing; re-run to resume with the saved enrollment.",
		"me_non_interactive_required":          "Remote access is the default, and this non-interactive run has no verified kombify Me registration in custody.",
		"me_unreachable":                       "Could not reach kombify Me.",
		"me_refused":                           "kombify Me refused enrollment.",
		"me_not_active":                        "Your kombify Me enrollment is not active.",
		"me_allocation_failed":                 "kombify Me could not allocate your homelab address.",
		"me_confirm_base_failed":               "kombify Me could not confirm your homelab address.",
		"me_verify_saved_failed":               "kombify Me did not verify the saved registration.",
		"me_check_status_failed":               "Could not reach kombify Me to check verification status.",
		"me_verify_saved_unreachable":          "Could not reach kombify Me to verify the saved registration.",
		"init_conflict_local_only_zone":        "--local-only / STACKKIT_LOCAL_ONLY conflicts with --address-zone=%s.",
		"init_conflict_local_only_domain":      "--local-only / STACKKIT_LOCAL_ONLY conflicts with --domain=%s.",
		"init_cloud_kit_no_local_only":         "cloud-kit requires a public address zone (%q or %q); %q is only valid for local-only kits such as basement-kit.",
		"init_reserved_domain":                 "%s cannot be the sign-in origin: a reserved name never carries a publicly trusted certificate. Use a %s name or your own domain, or choose local-only explicitly with --local-only.",
		"init_sign_in_origin_invalid":          "%s is not a valid sign-in origin host (expected a DNS host such as id.example.com).",
		"init_sign_in_origin_reserved":         "%s cannot be the sign-in origin: a reserved name never carries a publicly trusted certificate.",
		"init_sign_in_origin_unsupported":      "Sign-in origin %q is not supported for homelab %q in this release; only the derived sign-in origin %q is served.",
	},
	"de": {
		"title":        "StackKits Go-Installer",
		"sudo_prompt":  "Für Host-Voraussetzungen werden Root-Rechte benötigt; starte interaktives sudo.",
		"plan_ready":   "Installationsplan geprüft (kein lokaler docker build; OpenTofu Stage-1 Core-Engine).",
		"next_apply":   "Führe `stackkit apply` im Workspace aus, um den Stack zu starten.",
		"invalid_kit":  "Unbekanntes Kit %q; wähle basement-kit, cloud-kit oder modern-homelab.",
		"retired_base": "Der Kit-Name `base-kit` ist veraltet; nutze `basement-kit`.",

		"me_verify_click":                      "Den Bestätigungslink öffnen, der an %s gesendet wurde, und bestätigen, um die Fernzugriffs-Adresse zu aktivieren; das Setup läuft danach automatisch weiter.",
		"me_two_ways_forward":                  "Nächste Schritte (eine Option wählen):\n  1. Das gemeldete kombify-Me-Problem beheben und interaktiv erneut starten, oder eine eigene Domain angeben.\n  2. Den Nur-lokal-Modus ausdrücklich wählen (nur LAN, lab.home, kein Fernzugriff).",
		"me_two_ways_forward_pending":          "Nächste Schritte (eine Option wählen):\n  1. Den Bestätigungslink im Postfach öffnen, bestätigen und zum Fortsetzen erneut starten, oder eine eigene Domain angeben.\n  2. Den Nur-lokal-Modus ausdrücklich wählen (nur LAN, lab.home, kein Fernzugriff).",
		"me_invalid_signature":                 "kombify Me hat die Besitz-Signatur dieses Homelabs abgelehnt; erneut starten, damit eine neue signierte Challenge gesendet wird.",
		"me_invalid_nonce":                     "kombify Me hat die Challenge-Nonce abgelehnt; erneut starten, um eine frische Challenge anzufordern.",
		"me_nonce_expired":                     "Die Challenge ist vor dem Absenden abgelaufen; erneut starten, um eine frische Challenge anzufordern.",
		"me_nonce_replayed":                    "Die Challenge wurde bereits verwendet; erneut starten, um eine neue einmalige Challenge anzufordern.",
		"me_enrollment_cap_reached":            "Dieses kombify-Me-Konto hat sein Limit an Homelab-Registrierungen erreicht; ein ungenutztes Homelab dort abmelden oder für ein verlorenes Homelab bei kombify Me mit E-Mail-Adresse und Homelab-Name eine per E-Mail bestätigte Stilllegung anfordern, oder eine eigene Domain angeben.",
		"me_enrollment_key_already_registered": "Der Ed25519-Schlüssel dieses Homelabs ist bereits bei kombify Me registriert; interaktiv erneut starten, um fortzusetzen oder neu zu registrieren, oder eine eigene Domain angeben.",
		"me_enrollment_key_revoked":            "Der kombify-Me-Schlüssel dieses Homelabs wurde widerrufen und lokal entfernt; interaktiv erneut starten, um einen neuen Schlüssel zu registrieren, oder eine eigene Domain angeben.",
		"me_enrollment_base_bound":             "Dieser kombify-Me-Schlüssel ist bereits an eine Homelab-Adresse gebunden; bestehende Adresse nutzen oder eine eigene Domain angeben.",
		"me_base_address_taken":                "Der gewünschte Homelab-Name ist bei kombify Me bereits vergeben; einen anderen Homelab-Namen wählen oder eine eigene Domain angeben.",
		"me_identity_unavailable":              "kombify Me hat die Registrierung abgelehnt, da diese Registrierungskennung nicht verfügbar ist.",
		"me_quota_exceeded":                    "kombify Me hat die Adressvergabe abgelehnt, da das Limit an Homelab-Adressen für dieses Konto erreicht ist (%s).",
		"me_rate_limited":                      "kombify Me hat Registrierungsversuche vorübergehend begrenzt; vor dem nächsten Versuch kurz warten.",
		"me_account_suspended":                 "kombify Me hat die Registrierung abgelehnt, da dieses Konto gesperrt ist; den kombify-Support kontaktieren, eine eigene Domain nutzen oder Nur-lokal wählen.",
		"me_identity_denied":                   "kombify Me hat die Registrierung für diese Identität verweigert.",
		"me_verification_unavailable":          "Die E-Mail-Bestätigung von kombify Me ist vorübergehend nicht erreichbar; kurz warten und erneut versuchen.",
		"me_verification_pending":              "Die kombify-Me-Registrierung dieses Homelabs wartet noch auf die E-Mail-Bestätigung; Bestätigungslink im Postfach öffnen, bestätigen und zum Fortsetzen erneut starten.",
		"me_verification_expired":              "Der ausstehende Bestätigungslink ist vor der Aktivierung abgelaufen und wurde lokal entfernt; interaktiv erneut starten für eine neue Registrierung, oder eine eigene Domain angeben.",
		"me_verification_timeout":              "Die E-Mail-Bestätigung wurde vor Ablauf der Wartezeit nicht abgeschlossen; Bestätigungslink im Postfach öffnen, bestätigen und zum Fortsetzen erneut starten.",
		"me_verification_interrupted":          "Die E-Mail-Bestätigung wurde vor Abschluss unterbrochen; zum Fortsetzen mit der gespeicherten Registrierung erneut starten.",
		"me_non_interactive_required":          "Fernzugriff ist der Standard, und dieser nicht-interaktive Lauf hat keine bestätigte kombify-Me-Registrierung in Verwahrung.",
		"me_unreachable":                       "kombify Me konnte nicht erreicht werden.",
		"me_refused":                           "kombify Me hat die Registrierung abgelehnt.",
		"me_not_active":                        "Die kombify-Me-Registrierung ist nicht aktiv.",
		"me_allocation_failed":                 "kombify Me konnte keine Homelab-Adresse vergeben.",
		"me_confirm_base_failed":               "kombify Me konnte die Homelab-Adresse nicht bestätigen.",
		"me_verify_saved_failed":               "kombify Me konnte die gespeicherte Registrierung nicht bestätigen.",
		"me_check_status_failed":               "kombify Me konnte zur Prüfung des Bestätigungsstatus nicht erreicht werden.",
		"me_verify_saved_unreachable":          "kombify Me konnte zur Prüfung der gespeicherten Registrierung nicht erreicht werden.",
		"init_conflict_local_only_zone":        "--local-only / STACKKIT_LOCAL_ONLY widerspricht --address-zone=%s.",
		"init_conflict_local_only_domain":      "--local-only / STACKKIT_LOCAL_ONLY widerspricht --domain=%s.",
		"init_cloud_kit_no_local_only":         "cloud-kit benötigt eine öffentliche Adresszone (%q oder %q); %q gilt nur für lokal nutzbare Kits wie basement-kit.",
		"init_reserved_domain":                 "%s kann kein Anmelde-Ursprung sein: Ein reservierter Name trägt nie ein öffentlich vertrauenswürdiges Zertifikat. Einen %s-Namen oder eine eigene Domain nutzen, oder ausdrücklich --local-only wählen.",
		"init_sign_in_origin_invalid":          "%s ist kein gültiger Anmelde-Ursprung (erwartet wird ein DNS-Host wie id.example.com).",
		"init_sign_in_origin_reserved":         "%s kann kein Anmelde-Ursprung sein: Ein reservierter Name trägt nie ein öffentlich vertrauenswürdiges Zertifikat.",
		"init_sign_in_origin_unsupported":      "Der Anmelde-Ursprung %q wird für das Homelab %q in dieser Version nicht unterstützt; bedient wird nur der abgeleitete Anmelde-Ursprung %q.",
	},
	"es": {
		"title":        "Instalador Go de StackKits",
		"sudo_prompt":  "Se requieren privilegios root para preparar el host; ejecutando sudo interactivo.",
		"plan_ready":   "Plan de instalación verificado (sin docker build local; motor OpenTofu Stage-1).",
		"next_apply":   "Ejecuta `stackkit apply` en tu espacio de trabajo para iniciar el stack.",
		"invalid_kit":  "Kit no compatible %q; elige basement-kit, cloud-kit o modern-homelab.",
		"retired_base": "El nombre `base-kit` fue retirado; usa `basement-kit`.",

		"me_verify_click":                      "Abre el enlace de verificación enviado a %s y confirma para activar tu dirección remota; la instalación continuará automáticamente una vez verificada.",
		"me_two_ways_forward":                  "Siguientes pasos (elige una opción):\n  1. Resuelve el problema indicado con kombify Me y vuelve a ejecutar de forma interactiva, o indica tu propio dominio.\n  2. Elige el modo solo local de forma explícita (solo LAN, lab.home, sin acceso remoto).",
		"me_two_ways_forward_pending":          "Siguientes pasos (elige una opción):\n  1. Abre el enlace de verificación en tu correo, confirma y vuelve a ejecutar para reanudar, o indica tu propio dominio.\n  2. Elige el modo solo local de forma explícita (solo LAN, lab.home, sin acceso remoto).",
		"me_invalid_signature":                 "kombify Me rechazó la firma de prueba de posesión de este homelab; vuelve a intentarlo para enviar un nuevo desafío firmado.",
		"me_invalid_nonce":                     "kombify Me rechazó el nonce del desafío; vuelve a intentarlo para solicitar un desafío nuevo.",
		"me_nonce_expired":                     "El desafío de inscripción expiró antes de enviarse; vuelve a intentarlo para solicitar uno nuevo.",
		"me_nonce_replayed":                    "El desafío de inscripción ya fue utilizado; vuelve a intentarlo para solicitar uno nuevo de un solo uso.",
		"me_enrollment_cap_reached":            "Esta cuenta de kombify Me alcanzó el límite de inscripciones de homelab; retira un homelab sin uso desde ese servidor o solicita una baja confirmada por correo para un homelab perdido usando tu correo y su nombre en kombify Me, o indica tu propio dominio.",
		"me_enrollment_key_already_registered": "La clave Ed25519 de este homelab ya está inscrita en kombify Me; vuelve a ejecutar de forma interactiva para reanudar o iniciar una inscripción nueva, o indica tu propio dominio.",
		"me_enrollment_key_revoked":            "La clave de inscripción de este homelab en kombify Me fue revocada y eliminada localmente; vuelve a ejecutar de forma interactiva para inscribir una clave nueva, o indica tu propio dominio.",
		"me_enrollment_base_bound":             "Esta clave de inscripción de kombify Me ya está vinculada a una dirección de homelab; reutiliza esa dirección o indica tu propio dominio.",
		"me_base_address_taken":                "El nombre de homelab solicitado ya está ocupado en kombify Me; elige otro nombre de homelab o indica tu propio dominio.",
		"me_identity_unavailable":              "kombify Me rechazó el registro porque esta identidad de registro no está disponible.",
		"me_quota_exceeded":                    "kombify Me rechazó la asignación de dirección porque esta cuenta alcanzó su límite de direcciones de homelab (%s).",
		"me_rate_limited":                      "kombify Me limitó temporalmente los intentos de inscripción; espera antes de reintentar.",
		"me_account_suspended":                 "kombify Me rechazó la inscripción porque esta cuenta está suspendida; contacta con soporte de kombify, usa tu propio dominio o elige solo local.",
		"me_identity_denied":                   "kombify Me denegó la inscripción para esta identidad.",
		"me_verification_unavailable":          "La verificación por correo de kombify Me no está disponible temporalmente; inténtalo de nuevo en unos momentos.",
		"me_verification_pending":              "La inscripción de este homelab en kombify Me sigue esperando la confirmación por correo; abre el enlace en tu correo, confirma y vuelve a ejecutar para reanudar.",
		"me_verification_expired":              "El enlace de verificación pendiente expiró antes de activarse y se eliminó localmente; vuelve a ejecutar de forma interactiva para iniciar una inscripción nueva, o indica tu propio dominio.",
		"me_verification_timeout":              "La verificación por correo no se completó antes de agotar el tiempo de espera; abre el enlace en tu correo, confirma y vuelve a ejecutar para reanudar.",
		"me_verification_interrupted":          "La verificación por correo se interrumpió antes de completarse; vuelve a ejecutar para reanudar con la inscripción guardada.",
		"me_non_interactive_required":          "El acceso remoto es el valor predeterminado y esta ejecución no interactiva no tiene un registro verificado de kombify Me en custodia.",
		"me_unreachable":                       "No se pudo conectar con kombify Me.",
		"me_refused":                           "kombify Me rechazó la inscripción.",
		"me_not_active":                        "Tu inscripción de kombify Me no está activa.",
		"me_allocation_failed":                 "kombify Me no pudo asignar la dirección de tu homelab.",
		"me_confirm_base_failed":               "kombify Me no pudo confirmar la dirección de tu homelab.",
		"me_verify_saved_failed":               "kombify Me no verificó el registro guardado.",
		"me_check_status_failed":               "No se pudo conectar con kombify Me para comprobar el estado de verificación.",
		"me_verify_saved_unreachable":          "No se pudo conectar con kombify Me para verificar el registro guardado.",
		"init_conflict_local_only_zone":        "--local-only / STACKKIT_LOCAL_ONLY entra en conflicto con --address-zone=%s.",
		"init_conflict_local_only_domain":      "--local-only / STACKKIT_LOCAL_ONLY entra en conflicto con --domain=%s.",
		"init_cloud_kit_no_local_only":         "cloud-kit requiere una zona de direcciones pública (%q o %q); %q solo es válido para kits locales como basement-kit.",
		"init_reserved_domain":                 "%s no puede ser el origen de inicio de sesión: un nombre reservado nunca lleva un certificado de confianza pública. Usa un nombre %s o tu propio dominio, o elige solo local con --local-only.",
		"init_sign_in_origin_invalid":          "%s no es un host de origen de inicio de sesión válido (se espera un host DNS como id.example.com).",
		"init_sign_in_origin_reserved":         "%s no puede ser el origen de inicio de sesión: un nombre reservado nunca lleva un certificado de confianza pública.",
		"init_sign_in_origin_unsupported":      "El origen de inicio de sesión %q no es compatible con el homelab %q en esta versión; solo se sirve el origen derivado %q.",
	},
	"fr": {
		"title":        "Installateur Go StackKits",
		"sudo_prompt":  "Des privilèges root sont requis pour préparer l'hôte ; lancement de sudo interactif.",
		"plan_ready":   "Plan d'installation vérifié (aucun docker build local ; moteur OpenTofu Stage-1).",
		"next_apply":   "Exécutez `stackkit apply` dans votre espace de travail pour démarrer la pile.",
		"invalid_kit":  "Kit non pris en charge %q ; choisissez basement-kit, cloud-kit ou modern-homelab.",
		"retired_base": "Le nom `base-kit` est retiré ; utilisez `basement-kit`.",

		"me_verify_click":                      "Ouvrez le lien de vérification envoyé à %s et confirmez pour activer votre adresse distante ; l’installation reprendra automatiquement après vérification.",
		"me_two_ways_forward":                  "Étapes suivantes (choisissez une option) :\n  1. Résolvez le problème kombify Me signalé et relancez en mode interactif, ou indiquez votre propre domaine.\n  2. Choisissez explicitement le mode local uniquement (LAN seulement, lab.home, sans accès à distance).",
		"me_two_ways_forward_pending":          "Étapes suivantes (choisissez une option) :\n  1. Ouvrez le lien de vérification reçu par e-mail, confirmez et relancez pour reprendre, ou indiquez votre propre domaine.\n  2. Choisissez explicitement le mode local uniquement (LAN seulement, lab.home, sans accès à distance).",
		"me_invalid_signature":                 "kombify Me a rejeté la signature de preuve de possession de ce homelab ; relancez l’inscription pour envoyer un nouveau défi signé.",
		"me_invalid_nonce":                     "kombify Me a rejeté le nonce du défi d’inscription ; relancez pour obtenir un nouveau défi.",
		"me_nonce_expired":                     "Le défi d’inscription a expiré avant l’envoi ; relancez pour obtenir un nouveau défi.",
		"me_nonce_replayed":                    "Le défi d’inscription a déjà été utilisé ; relancez pour obtenir un nouveau défi à usage unique.",
		"me_enrollment_cap_reached":            "Ce compte kombify Me a atteint sa limite d’inscriptions homelab ; retirez un homelab inutilisé depuis ce serveur ou demandez le retrait confirmé par e-mail d’un homelab perdu avec votre adresse e-mail et son nom sur kombify Me, ou indiquez votre propre domaine.",
		"me_enrollment_key_already_registered": "La clé Ed25519 de ce homelab est déjà enregistrée sur kombify Me ; relancez en mode interactif pour reprendre ou démarrer une nouvelle inscription, ou indiquez votre propre domaine.",
		"me_enrollment_key_revoked":            "La clé d’inscription kombify Me de ce homelab a été révoquée et effacée localement ; relancez en mode interactif pour enregistrer une nouvelle clé, ou indiquez votre propre domaine.",
		"me_enrollment_base_bound":             "Cette clé d’inscription kombify Me est déjà liée à une adresse homelab ; réutilisez cette adresse ou indiquez votre propre domaine.",
		"me_base_address_taken":                "Le nom de homelab demandé est déjà utilisé sur kombify Me ; choisissez un autre nom de homelab ou indiquez votre propre domaine.",
		"me_identity_unavailable":              "kombify Me a refusé l’inscription car cette identité d’inscription n’est pas disponible.",
		"me_quota_exceeded":                    "kombify Me a refusé l’attribution d’adresse car ce compte a atteint sa limite d’adresses homelab (%s).",
		"me_rate_limited":                      "kombify Me a temporairement limité les tentatives d’inscription ; patientez avant de réessayer.",
		"me_account_suspended":                 "kombify Me a refusé l’inscription car ce compte est suspendu ; contactez le support kombify, utilisez votre propre domaine ou choisissez le mode local uniquement.",
		"me_identity_denied":                   "kombify Me a refusé l’inscription pour cette identité.",
		"me_verification_unavailable":          "La vérification par e-mail de kombify Me est temporairement indisponible ; réessayez dans un instant.",
		"me_verification_pending":              "L’inscription kombify Me de ce homelab attend toujours la confirmation par e-mail ; ouvrez le lien reçu par e-mail, confirmez puis relancez pour reprendre.",
		"me_verification_expired":              "Le lien de vérification en attente a expiré avant l’activation et a été effacé localement ; relancez en mode interactif pour démarrer une nouvelle inscription, ou indiquez votre propre domaine.",
		"me_verification_timeout":              "La vérification par e-mail ne s’est pas terminée avant le délai imparti ; ouvrez le lien reçu par e-mail, confirmez puis relancez pour reprendre.",
		"me_verification_interrupted":          "La vérification par e-mail a été interrompue avant la fin ; relancez pour reprendre avec l’inscription enregistrée.",
		"me_non_interactive_required":          "L’accès à distance est actif par défaut et cette exécution non interactive ne dispose d’aucune inscription kombify Me vérifiée en garde locale.",
		"me_unreachable":                       "Impossible de joindre kombify Me.",
		"me_refused":                           "kombify Me a refusé l’inscription.",
		"me_not_active":                        "Votre inscription kombify Me n’est pas active.",
		"me_allocation_failed":                 "kombify Me n’a pas pu attribuer l’adresse de votre homelab.",
		"me_confirm_base_failed":               "kombify Me n’a pas pu confirmer l’adresse de votre homelab.",
		"me_verify_saved_failed":               "kombify Me n’a pas vérifié l’inscription enregistrée.",
		"me_check_status_failed":               "Impossible de joindre kombify Me pour vérifier l’état de validation.",
		"me_verify_saved_unreachable":          "Impossible de joindre kombify Me pour vérifier l’inscription enregistrée.",
		"init_conflict_local_only_zone":        "--local-only / STACKKIT_LOCAL_ONLY est incompatible avec --address-zone=%s.",
		"init_conflict_local_only_domain":      "--local-only / STACKKIT_LOCAL_ONLY est incompatible avec --domain=%s.",
		"init_cloud_kit_no_local_only":         "cloud-kit nécessite une zone d’adresses publique (%q ou %q) ; %q n’est valable que pour les kits locaux tels que basement-kit.",
		"init_reserved_domain":                 "%s ne peut pas servir d’origine de connexion : un nom réservé ne peut jamais porter de certificat reconnu publiquement. Utilisez un nom %s ou votre propre domaine, ou choisissez explicitement --local-only.",
		"init_sign_in_origin_invalid":          "%s n’est pas un hôte d’origine de connexion valide (hôte DNS attendu tel que id.example.com).",
		"init_sign_in_origin_reserved":         "%s ne peut pas servir d’origine de connexion : un nom réservé ne peut jamais porter de certificat reconnu publiquement.",
		"init_sign_in_origin_unsupported":      "L’origine de connexion %q n’est pas prise en charge pour le homelab %q dans cette version ; seule l’origine dérivée %q est servie.",
	},
	"hi": {
		"title":        "StackKits Go इंस्टॉलर",
		"sudo_prompt":  "होस्ट तैयारी के लिए root अधिकार आवश्यक हैं; इंटरैक्टिव sudo चलाया जा रहा है।",
		"plan_ready":   "इंस्टॉल योजना सत्यापित (कोई स्थानीय docker build नहीं; OpenTofu Stage-1 इंजन)।",
		"next_apply":   "स्टैक शुरू करने के लिए अपने वर्कस्पेस में `stackkit apply` चलाएँ।",
		"invalid_kit":  "असमर्थित किट %q; basement-kit, cloud-kit या modern-homelab चुनें।",
		"retired_base": "`base-kit` नाम हटाया जा चुका है; `basement-kit` उपयोग करें।",

		"me_verify_click":                      "अपना रिमोट पता सक्रिय करने के लिए %s पर भेजे गए सत्यापन लिंक को खोलें और पुष्टि करें; सत्यापन होते ही सेटअप अपने आप आगे बढ़ जाएगा।",
		"me_two_ways_forward":                  "अगले कदम (कोई एक चुनें):\n  1. बताई गई kombify Me समस्या हल करके इंटरैक्टिव रूप से फिर से चलाएँ, या अपना डोमेन दें।\n  2. स्पष्ट रूप से केवल-स्थानीय मोड चुनें (केवल LAN, lab.home, कोई रिमोट पहुँच नहीं)।",
		"me_two_ways_forward_pending":          "अगले कदम (कोई एक चुनें):\n  1. अपने इनबॉक्स में सत्यापन लिंक खोलें, पुष्टि करें और फिर से चलाएँ, या अपना डोमेन दें।\n  2. स्पष्ट रूप से केवल-स्थानीय मोड चुनें (केवल LAN, lab.home, कोई रिमोट पहुँच नहीं)।",
		"me_invalid_signature":                 "kombify Me ने इस होमलैब के प्रूफ़-ऑफ़-पज़ेशन हस्ताक्षर को अस्वीकार किया; नई हस्ताक्षरित चुनौती भेजने के लिए पुनः प्रयास करें।",
		"me_invalid_nonce":                     "kombify Me ने नामांकन चुनौती नॉन्स को अस्वीकार किया; नई चुनौती प्राप्त करने के लिए पुनः प्रयास करें।",
		"me_nonce_expired":                     "नामांकन चुनौती सबमिट होने से पहले समाप्त हो गई; नई चुनौती प्राप्त करने के लिए पुनः प्रयास करें।",
		"me_nonce_replayed":                    "नामांकन चुनौती पहले ही उपयोग की जा चुकी है; नई एकल-उपयोग चुनौती के लिए पुनः प्रयास करें।",
		"me_enrollment_cap_reached":            "इस kombify Me खाते ने होमलैब नामांकन सीमा पूरी कर ली है; किसी अप्रयुक्त होमलैब को उस सर्वर से हटाएँ या खोए हुए होमलैब के लिए अपने ईमेल और होमलैब नाम से kombify Me पर ईमेल-पुष्ट सेवानिवृत्ति का अनुरोध करें, या अपना डोमेन दें।",
		"me_enrollment_key_already_registered": "इस होमलैब की Ed25519 कुंजी पहले से kombify Me में पंजीकृत है; जारी रखने या नया नामांकन शुरू करने के लिए इंटरैक्टिव रूप से पुनः चलाएँ, या अपना डोमेन दें।",
		"me_enrollment_key_revoked":            "इस होमलैब की kombify Me नामांकन कुंजी रद्द कर दी गई और स्थानीय रूप से हटा दी गई; नई कुंजी से नामांकन के लिए इंटरैक्टिव रूप से पुनः चलाएँ, या अपना डोमेन दें।",
		"me_enrollment_base_bound":             "यह kombify Me नामांकन कुंजी पहले से एक होमलैब पते से जुड़ी है; वही पता उपयोग करें या अपना डोमेन दें।",
		"me_base_address_taken":                "माँगा गया होमलैब नाम kombify Me में पहले से लिया जा चुका है; कोई अन्य होमलैब नाम चुनें या अपना डोमेन दें।",
		"me_identity_unavailable":              "kombify Me ने पंजीकरण अस्वीकार किया क्योंकि यह पंजीकरण पहचान उपलब्ध नहीं है।",
		"me_quota_exceeded":                    "kombify Me ने पता आवंटन अस्वीकार किया क्योंकि यह खाता अपनी होमलैब पता सीमा तक पहुँच गया है (%s)।",
		"me_rate_limited":                      "kombify Me ने नामांकन प्रयासों को अस्थायी रूप से सीमित किया है; थोड़ी देर बाद फिर प्रयास करें।",
		"me_account_suspended":                 "kombify Me ने नामांकन अस्वीकार किया क्योंकि यह खाता निलंबित है; kombify सहायता से संपर्क करें, अपना डोमेन दें या केवल-स्थानीय चुनें।",
		"me_identity_denied":                   "kombify Me ने इस पहचान के लिए नामांकन अस्वीकार किया।",
		"me_verification_unavailable":          "kombify Me ईमेल सत्यापन अस्थायी रूप से अनुपलब्ध है; कुछ देर बाद पुनः प्रयास करें।",
		"me_verification_pending":              "इस होमलैब का kombify Me नामांकन अभी भी ईमेल पुष्टि की प्रतीक्षा में है; अपने इनबॉक्स में लिंक खोलें, पुष्टि करें और फिर से चलाएँ।",
		"me_verification_expired":              "लंबित ईमेल सत्यापन लिंक सक्रिय होने से पहले समाप्त हो गया और स्थानीय रूप से हटा दिया गया; नया नामांकन शुरू करने के लिए इंटरैक्टिव रूप से फिर से चलाएँ, या अपना डोमेन दें।",
		"me_verification_timeout":              "समय सीमा समाप्त होने से पहले ईमेल सत्यापन पूरा नहीं हुआ; अपने इनबॉक्स में लिंक खोलें, पुष्टि करें और फिर से चलाएँ।",
		"me_verification_interrupted":          "पूरा होने से पहले ईमेल सत्यापन बाधित हो गया; सहेजे गए नामांकन से आगे बढ़ने के लिए फिर से चलाएँ।",
		"me_non_interactive_required":          "रिमोट पहुँच डिफ़ॉल्ट है और इस गैर-इंटरैक्टिव रन के पास स्थानीय कस्टडी में कोई सत्यापित kombify Me पंजीकरण नहीं है।",
		"me_unreachable":                       "kombify Me तक पहुँचा नहीं जा सका।",
		"me_refused":                           "kombify Me ने नामांकन अस्वीकार किया।",
		"me_not_active":                        "आपका kombify Me नामांकन सक्रिय नहीं है।",
		"me_allocation_failed":                 "kombify Me आपका होमलैब पता आवंटित नहीं कर सका।",
		"me_confirm_base_failed":               "kombify Me आपके होमलैब पते की पुष्टि नहीं कर सका।",
		"me_verify_saved_failed":               "kombify Me ने सहेजे गए पंजीकरण को सत्यापित नहीं किया।",
		"me_check_status_failed":               "सत्यापन स्थिति जाँचने के लिए kombify Me तक पहुँचा नहीं जा सका।",
		"me_verify_saved_unreachable":          "सहेजे गए पंजीकरण को सत्यापित करने के लिए kombify Me तक पहुँचा नहीं जा सका।",
		"init_conflict_local_only_zone":        "--local-only / STACKKIT_LOCAL_ONLY, --address-zone=%s के साथ टकराता है।",
		"init_conflict_local_only_domain":      "--local-only / STACKKIT_LOCAL_ONLY, --domain=%s के साथ टकराता है।",
		"init_cloud_kit_no_local_only":         "cloud-kit के लिए सार्वजनिक पता ज़ोन (%q या %q) आवश्यक है; %q केवल basement-kit जैसे स्थानीय किट के लिए मान्य है।",
		"init_reserved_domain":                 "%s साइन-इन मूल नहीं हो सकता: आरक्षित नाम कभी सार्वजनिक रूप से विश्वसनीय प्रमाणपत्र नहीं रख सकता। %s नाम या अपना डोमेन उपयोग करें, या स्पष्ट रूप से --local-only चुनें।",
		"init_sign_in_origin_invalid":          "%s मान्य साइन-इन मूल होस्ट नहीं है (id.example.com जैसा DNS होस्ट अपेक्षित है)।",
		"init_sign_in_origin_reserved":         "%s साइन-इन मूल नहीं हो सकता: आरक्षित नाम कभी सार्वजनिक रूप से विश्वसनीय प्रमाणपत्र नहीं रख सकता।",
		"init_sign_in_origin_unsupported":      "इस संस्करण में होमलैब %q के लिए साइन-इन मूल %q समर्थित नहीं है; केवल व्युत्पन्न साइन-इन मूल %q ही सेवा में है।",
	},
	"ar": {
		"title":        "مثبّت StackKits بلغة Go",
		"sudo_prompt":  "صلاحيات root مطلوبة لإعداد المضيف؛ جارٍ تشغيل sudo التفاعلي.",
		"plan_ready":   "تم التحقق من خطة التثبيت (دون بناء docker محلي؛ محرك OpenTofu Stage-1).",
		"next_apply":   "شغّل `stackkit apply` داخل مساحة العمل لتطبيق الحزمة.",
		"invalid_kit":  "الحزمة %q غير مدعومة؛ اختر basement-kit أو cloud-kit أو modern-homelab.",
		"retired_base": "تم إيقاف اسم `base-kit`؛ استخدم `basement-kit`.",

		"me_verify_click":                      "افتح رابط التحقق المُرسَل إلى %s وأكّد التفعيل لتشغيل عنوان الوصول عن بُعد؛ سيتابع الإعداد تلقائيًا فور التحقق.",
		"me_two_ways_forward":                  "الخطوات التالية (اختر خيارًا واحدًا):\n  1. عالج مشكلة kombify Me المذكورة وأعد التشغيل بشكل تفاعلي، أو حدّد نطاقك الخاص.\n  2. اختر الوضع المحلي فقط صراحةً (الشبكة المحلية فقط، lab.home، دون وصول عن بُعد).",
		"me_two_ways_forward_pending":          "الخطوات التالية (اختر خيارًا واحدًا):\n  1. افتح رابط التحقق في بريدك وأكّد ثم أعد التشغيل للاستئناف، أو حدّد نطاقك الخاص.\n  2. اختر الوضع المحلي فقط صراحةً (الشبكة المحلية فقط، lab.home، دون وصول عن بُعد).",
		"me_invalid_signature":                 "رفض kombify Me توقيع إثبات الملكية لهذا الـ homelab؛ أعد المحاولة لإرسال تحدٍّ موقَّع جديد.",
		"me_invalid_nonce":                     "رفض kombify Me قيمة التحدي (nonce)؛ أعد المحاولة لطلب تحدٍّ جديد.",
		"me_nonce_expired":                     "انتهت صلاحية تحدي التسجيل قبل إرساله؛ أعد المحاولة لطلب تحدٍّ جديد.",
		"me_nonce_replayed":                    "تم استخدام تحدي التسجيل هذا بالفعل؛ أعد المحاولة لطلب تحدٍّ جديد لمرة واحدة.",
		"me_enrollment_cap_reached":            "بلغ حساب kombify Me هذا الحد الأقصى لتسجيلات الـ homelab؛ أزِل تسجيل homelab غير مستخدم من خادمه أو اطلب إيقافًا مؤكدًا بالبريد لـ homelab مفقود باستخدام بريدك الإلكتروني واسمه في kombify Me، أو حدّد نطاقك الخاص.",
		"me_enrollment_key_already_registered": "مفتاح Ed25519 لهذا الـ homelab مسجّل بالفعل في kombify Me؛ أعد التشغيل بشكل تفاعلي للاستئناف أو لبدء تسجيل جديد، أو حدّد نطاقك الخاص.",
		"me_enrollment_key_revoked":            "تم إبطال مفتاح تسجيل kombify Me لهذا الـ homelab وحُذف محليًا؛ أعد التشغيل بشكل تفاعلي لتسجيل مفتاح جديد، أو حدّد نطاقك الخاص.",
		"me_enrollment_base_bound":             "مفتاح تسجيل kombify Me هذا مرتبط بالفعل بعنوان homelab؛ استخدم ذلك العنوان أو حدّد نطاقك الخاص.",
		"me_base_address_taken":                "اسم الـ homelab المطلوب مستخدم بالفعل في kombify Me؛ اختر اسم homelab آخر أو حدّد نطاقك الخاص.",
		"me_identity_unavailable":              "رفض kombify Me التسجيل لأن هوية التسجيل هذه غير متاحة.",
		"me_quota_exceeded":                    "رفض kombify Me تخصيص العنوان لأن هذا الحساب بلغ الحد الأقصى لعناوين الـ homelab (%s).",
		"me_rate_limited":                      "قيّد kombify Me محاولات التسجيل مؤقتًا؛ انتظر قليلًا قبل المحاولة مجددًا.",
		"me_account_suspended":                 "رفض kombify Me التسجيل لأن هذا الحساب معلّق؛ تواصل مع دعم kombify أو استخدم نطاقك الخاص أو اختر الوضع المحلي فقط.",
		"me_identity_denied":                   "رفض kombify Me التسجيل لهذه الهوية.",
		"me_verification_unavailable":          "التحقق عبر البريد في kombify Me غير متاح مؤقتًا؛ أعد المحاولة بعد قليل.",
		"me_verification_pending":              "لا يزال تسجيل هذا الـ homelab في kombify Me بانتظار تأكيد البريد؛ افتح رابط التحقق في بريدك وأكّد ثم أعد التشغيل للاستئناف.",
		"me_verification_expired":              "انتهت صلاحية رابط التحقق المعلّق قبل التفعيل وحُذف محليًا؛ أعد التشغيل بشكل تفاعلي لبدء تسجيل جديد، أو حدّد نطاقك الخاص.",
		"me_verification_timeout":              "لم يكتمل التحقق عبر البريد قبل انتهاء المهلة؛ افتح رابط التحقق في بريدك وأكّد ثم أعد التشغيل للاستئناف.",
		"me_verification_interrupted":          "توقّف التحقق عبر البريد قبل اكتماله؛ أعد التشغيل للاستئناف بالتسجيل المحفوظ.",
		"me_non_interactive_required":          "الوصول عن بُعد هو الوضع الافتراضي، ولا يملك هذا التشغيل غير التفاعلي تسجيل kombify Me موثّقًا في الحفظ المحلي.",
		"me_unreachable":                       "تعذّر الوصول إلى kombify Me.",
		"me_refused":                           "رفض kombify Me التسجيل.",
		"me_not_active":                        "تسجيل kombify Me غير نشط.",
		"me_allocation_failed":                 "تعذّر على kombify Me تخصيص عنوان الـ homelab.",
		"me_confirm_base_failed":               "تعذّر على kombify Me تأكيد عنوان الـ homelab.",
		"me_verify_saved_failed":               "لم يتحقّق kombify Me من التسجيل المحفوظ.",
		"me_check_status_failed":               "تعذّر الوصول إلى kombify Me للتحقق من حالة التوثيق.",
		"me_verify_saved_unreachable":          "تعذّر الوصول إلى kombify Me للتحقق من التسجيل المحفوظ.",
		"init_conflict_local_only_zone":        "يتعارض --local-only / STACKKIT_LOCAL_ONLY مع --address-zone=%s.",
		"init_conflict_local_only_domain":      "يتعارض --local-only / STACKKIT_LOCAL_ONLY مع --domain=%s.",
		"init_cloud_kit_no_local_only":         "يتطلّب cloud-kit منطقة عناوين عامة (%q أو %q)؛ القيمة %q صالحة فقط للحزم المحلية مثل basement-kit.",
		"init_reserved_domain":                 "لا يمكن أن يكون %s أصل تسجيل الدخول: الاسم المحجوز لا يحمل شهادة موثوقة عامّة أبدًا. استخدم اسم %s أو نطاقك الخاص، أو اختر الوضع المحلي فقط عبر --local-only.",
		"init_sign_in_origin_invalid":          "%s ليس مضيف أصل تسجيل دخول صالحًا (يُتوقّع مضيف DNS مثل id.example.com).",
		"init_sign_in_origin_reserved":         "لا يمكن أن يكون %s أصل تسجيل الدخول: الاسم المحجوز لا يحمل شهادة موثوقة عامّة أبدًا.",
		"init_sign_in_origin_unsupported":      "أصل تسجيل الدخول %q غير مدعوم للـ homelab %q في هذا الإصدار؛ يُقدَّم الأصل المشتق %q فقط.",
	},
	"zh-Hans": {
		"title":        "StackKits Go 安装程序",
		"sudo_prompt":  "准备主机环境需要 root 权限；正在调用交互式 sudo。",
		"plan_ready":   "安装计划已验证（无本地 docker build；统一 OpenTofu Stage-1 核心引擎）。",
		"next_apply":   "请在工作目录中运行 `stackkit apply` 以部署堆栈。",
		"invalid_kit":  "不支持的套件 %q；请选择 basement-kit、cloud-kit 或 modern-homelab。",
		"retired_base": "`base-kit` 名称已弃用；请使用 `basement-kit`。",

		"me_verify_click":                      "请打开发送到 %s 的验证链接并确认以激活远程访问地址；验证完成后安装将自动继续。",
		"me_two_ways_forward":                  "下一步（任选其一）：\n  1. 解决上述 kombify Me 问题后以交互方式重新运行，或提供自有域名。\n  2. 显式选择仅本地模式（仅限局域网，lab.home，不启用远程访问）。",
		"me_two_ways_forward_pending":          "下一步（任选其一）：\n  1. 打开收件箱中的验证链接并确认，然后重新运行以继续，或提供自有域名。\n  2. 显式选择仅本地模式（仅限局域网，lab.home，不启用远程访问）。",
		"me_invalid_signature":                 "kombify Me 拒绝了此 Homelab 的密钥所有权签名；请重试以发送新的签名挑战。",
		"me_invalid_nonce":                     "kombify Me 拒绝了注册挑战随机数（nonce）；请重试以获取新挑战。",
		"me_nonce_expired":                     "注册挑战在提交前已过期；请重试以获取新挑战。",
		"me_nonce_replayed":                    "该注册挑战已被使用；请重试以获取新的一次性挑战。",
		"me_enrollment_cap_reached":            "此 kombify Me 账户已达到 Homelab 注册数量上限；请在不再使用的服务器上移除其注册，或使用您的邮箱和该 Homelab 名称向 kombify Me 申请邮件确认注销丢失的 Homelab，或提供自有域名。",
		"me_enrollment_key_already_registered": "此 Homelab 的 Ed25519 密钥已在 kombify Me 注册；请以交互方式重新运行以恢复或重新注册，或提供自有域名。",
		"me_enrollment_key_revoked":            "此 Homelab 的 kombify Me 注册密钥已被吊销并在本地清除；请以交互方式重新运行以注册新密钥，或提供自有域名。",
		"me_enrollment_base_bound":             "此 kombify Me 注册密钥已绑定到一个 Homelab 地址；请继续使用该地址或提供自有域名。",
		"me_base_address_taken":                "请求的 Homelab 名称在 kombify Me 上已被占用；请更换其他 Homelab 名称或提供自有域名。",
		"me_identity_unavailable":              "kombify Me 拒绝注册，因为此注册身份不可用。",
		"me_quota_exceeded":                    "kombify Me 拒绝分配地址，因为该账户已达到 Homelab 地址数量上限（%s）。",
		"me_rate_limited":                      "kombify Me 已暂时限制注册尝试；请稍后再试。",
		"me_account_suspended":                 "kombify Me 拒绝注册，因为该账户已被停用；请联系 kombify 支持、提供自有域名或选择仅本地模式。",
		"me_identity_denied":                   "kombify Me 拒绝了此身份的注册请求。",
		"me_verification_unavailable":          "kombify Me 邮件验证服务暂时不可用；请稍后重试。",
		"me_verification_pending":              "此 Homelab 的 kombify Me 注册仍在等待邮件确认；请打开收件箱中的验证链接并确认，然后重新运行以继续。",
		"me_verification_expired":              "待验证邮件链接在激活前已过期并在本地清除；请以交互方式重新运行以发起新注册，或提供自有域名。",
		"me_verification_timeout":              "在超时前未完成邮件验证；请打开收件箱中的验证链接并确认，然后重新运行以继续。",
		"me_verification_interrupted":          "邮件验证在完成前被中断；请重新运行以使用已保存的注册继续。",
		"me_non_interactive_required":          "远程访问为默认模式，但此非交互运行本地托管中未保存已验证的 kombify Me 注册。",
		"me_unreachable":                       "无法连接到 kombify Me。",
		"me_refused":                           "kombify Me 拒绝了注册请求。",
		"me_not_active":                        "您的 kombify Me 注册未处于激活状态。",
		"me_allocation_failed":                 "kombify Me 无法分配您的 Homelab 地址。",
		"me_confirm_base_failed":               "kombify Me 无法确认您的 Homelab 地址。",
		"me_verify_saved_failed":               "kombify Me 未验证已保存的注册。",
		"me_check_status_failed":               "无法连接到 kombify Me 以检查验证状态。",
		"me_verify_saved_unreachable":          "无法连接到 kombify Me 以验证已保存的注册。",
		"init_conflict_local_only_zone":        "--local-only / STACKKIT_LOCAL_ONLY 与 --address-zone=%s 冲突。",
		"init_conflict_local_only_domain":      "--local-only / STACKKIT_LOCAL_ONLY 与 --domain=%s 冲突。",
		"init_cloud_kit_no_local_only":         "cloud-kit 需要公网地址区（%q 或 %q）；%q 仅适用于 basement-kit 等本地套件。",
		"init_reserved_domain":                 "%s 不能作为登录源：保留名称永远无法携带受公网信任的证书。请使用 %s 名称或自有域名，或显式使用 --local-only 选择仅本地模式。",
		"init_sign_in_origin_invalid":          "%s 不是有效的登录源主机（需要类似 id.example.com 的 DNS 主机名）。",
		"init_sign_in_origin_reserved":         "%s 不能作为登录源：保留名称永远无法携带受公网信任的证书。",
		"init_sign_in_origin_unsupported":      "此版本不支持为 Homelab %q 指定登录源 %q；仅提供派生登录源 %q。",
	},
}

// Msg formats a localized installer notice across the 7 supported languages.
func Msg(lang, key string, args ...any) string {
	table, ok := messages[lang]
	if !ok {
		table = messages["en"]
	}
	tmpl, ok := table[key]
	if !ok {
		tmpl = messages["en"][key]
	}
	if len(args) > 0 {
		return fmt.Sprintf(tmpl, args...)
	}
	return tmpl
}
