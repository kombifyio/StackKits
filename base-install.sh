#!/bin/sh
# =============================================================================
# StackKits Basement Installer — full basement-kit deployment in one command.
# =============================================================================
# Usage: curl -sSL https://base.stackkit.cc | sh
#
# This installer carries you through the COMPLETE installation to a running
# homelab. It is a guidance layer over the stackkit CLI: every decision maps
# to a CLI parameter, and the same result is achievable with plain CLI verbs
# (see "CLI path" in the final summary or docs/INSTALLATION_PROCESSES.md).
#
# Modes (STACKKIT_INSTALL_MODE=auto|guided|expert; default auto):
#   auto    Quick Install: owner email and use cases, then defaults to a
#           running homelab. Files/Photos/Vault start checked in the picker.
#   guided  Same defaults; kept for existing automation.
#   expert  Same defaults; kept for existing automation.
# The installer asks only for the owner email and the use cases; every other
# decision is taken from its default, printed as one line, and overridden by
# the environment variable named below. Without a terminal it asks nothing and
# takes the same defaults; a terminal is required only where it asks.
#
# Steps:
#   1. Install stackkit CLI + basement-kit definitions  (via install.stackkit.cc)
#   2. Initialize basement-kit                          (native v2 init)
#   3. Prepare the container runtime (Docker install + group activation)
#   4. Build the local stackkit-server image            (registry fallback)
#   5. Generate + deploy the full homelab stack         (host preflight, apply)
#
# Environment variables (all optional; each pre-seeds one decision):
#   KOMBIFY_LANG           en | de | es | fr | hi | ar | zh-Hans for the
#                          installer questions and notices (fallback: LC_ALL,
#                          LC_MESSAGES, LANG; default en)
#   STACKKIT_INSTALL_MODE  auto | guided | expert
#   HOMELAB_DIR            Workspace (default: $HOME/my-homelab)
#   DOMAIN                 Own domain (default: automatic <base>.kombify.me
#                          remote access via kombify Me)
#   STACKKIT_LOCAL_ONLY=1  Explicit local-only mode (*.lab.home, LAN only, no
#                          remote access or outbound registration; same as --local-only)
#   STACKKIT_SIGN_IN_ORIGIN
#                          Sign-in origin host (this release serves only the
#                          derived id.<domain> host and refuses differing values)
#   STACKKIT_EDGE_TLS_TIMEOUT
#                          Positive integer seconds to wait for verified HTTPS
#                          from the homelab after enabling remote reach (default: 240)
#   STACKKIT_NAME          Deployment contract ID (default: workspace name)
#   STACKKIT_ADMIN_EMAIL   Required owner email for logins (KOMBIFY_USER_EMAIL fallback)
#   STACKKIT_OWNER_USERNAME   Login username (default: derived from the email)
#   STACKKIT_USE_CASES     Comma-separated optional workloads; skip the picker.
#                          files,photos,vault are the L3 defaults; none = core only
#   STACKKIT_PLACEMENT     home (default) | cloud (explicit Preview opt-in)
#   STACKKIT_SKIP_APPLY=1  Stop after generate; keep the deployment intent
#   STACKKIT_SERVER_IMAGE  Optional stackkit-server image override
#   STACKKIT_INSTALL_URL   Release installer (default: https://install.stackkit.cc)
#   CLOUDFLARE_API_TOKEN / CLOUDFLARE_EMAIL
#                          DNS credentials for custom public domains
#
# Requirements: Linux or macOS, root/sudo access
# =============================================================================
set -eu

# BEGIN STACKKIT_BOOTSTRAP_SOURCE
# stdin has no script directory; never load a helper from the caller's cwd.
case "$0" in
  */base-install.sh|base-install.sh)
    _INSTALL_SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd -P)
    # shellcheck source=install-host-bootstrap.sh
    . "$_INSTALL_SCRIPT_DIR/install-host-bootstrap.sh"
    ;;
  *) printf 'Use the complete entrypoint: curl -fsSL https://base.stackkit.cc | sh\n' >&2; exit 2 ;;
esac
# END STACKKIT_BOOTSTRAP_SOURCE

printf '\033[38;5;208m'
cat <<'BANNER'

     _             _    _    _ _
 ___| |_ __ _  ___| | _| | _(_) |_
/ __| __/ _` |/ __| |/ / |/ / | __|
\__ \ || (_| | (__|   <|   <| | |_
|___/\__\__,_|\___|_|\_\_|\_\_|\__|

BANNER
printf '\033[0m'
# Nested stackkit init/apply must not reprint this greeting. Progress lines
# are the operator signal that later steps are still working.
export STACKKIT_NO_BANNER=1

# Resolved on demand from the installed stackkit CLI (which embeds the single
# CUE source foundation/architecture_v2.cue). Never duplicated as a shell literal.
STACKKIT_MANAGED_DOMAIN=""

# Parse installer options before any step uses `set --`.
CLI_LOCAL_ONLY=0
for _arg in "$@"; do
  case "$_arg" in
    --local-only)
      CLI_LOCAL_ONLY=1
      ;;
    -*)
      printf "Error: unknown option '%s'. Usage: base-install.sh [--local-only]\n" "$_arg" >&2
      exit 2
      ;;
    *)
      printf "Error: unexpected argument '%s'. Usage: base-install.sh [--local-only]\n" "$_arg" >&2
      exit 2
      ;;
  esac
done

# --- Helpers ------------------------------------------------------------------

info()  { printf '\033[1;34m==> %s\033[0m\n' "$*"; }
ok()    { printf '\033[1;32m==> %s\033[0m\n' "$*"; }
warn()  { printf '\033[1;33m==> %s\033[0m\n' "$*"; }
err()   { printf '\033[1;31m==> %s\033[0m\n' "$*" >&2; }
die()   { err "$*"; exit 1; }
can_prompt() { [ -t 1 ] && [ -r /dev/tty ] && [ -w /dev/tty ]; }

# Installer questions and their notices follow the person's language:
# KOMBIFY_LANG, then LC_ALL, LC_MESSAGES, LANG, else English. The value is
# case-insensitive and its language part ends at "_", ".", "-" or "@".
installer_msg_lang() {
  _locale=$(printf '%s' "${1:-}" | tr '[:upper:]' '[:lower:]')
  case "$_locale" in
    zh|zh_cn*|zh_sg*|zh-hans*|zh_hans*) printf 'zh-Hans'; return 0 ;;
    zh_tw*|zh_hk*|zh_mo*|zh-hant*) printf 'en'; return 0 ;;
  esac
  _lang=${_locale%%[_.@-]*}
  case "$_lang" in
    en|de|es|fr|hi|ar) printf '%s' "$_lang" ;;
    *) printf 'en' ;;
  esac
}
KOMBIFY_MSG_LANG=$(installer_msg_lang "${KOMBIFY_LANG:-${LC_ALL:-${LC_MESSAGES:-${LANG:-}}}}")

# t KEY [VALUE] prints one localized installer message.
t() {
  _t_value="${2:-}"
  case "$KOMBIFY_MSG_LANG:$1" in
    de:email_intro) printf 'Die Homelab-Anmeldung braucht vor der Installation eine E-Mail-Adresse.' ;;
    es:email_intro) printf 'Los accesos del homelab necesitan tu correo electrónico antes de la instalación.' ;;
    fr:email_intro) printf 'Les connexions au homelab ont besoin de votre adresse e-mail avant l’installation.' ;;
    hi:email_intro) printf 'इंस्टॉल से पहले होमलैब लॉगिन के लिए आपका ईमेल पता चाहिए।' ;;
    ar:email_intro) printf 'تحتاج عمليات تسجيل الدخول إلى الـ homelab إلى بريدك الإلكتروني قبل التثبيت.' ;;
    zh-Hans:email_intro) printf '安装前需要您的电子邮件地址来创建 Homelab 登录。' ;;
    *:email_intro) printf 'Homelab logins need your email before install.' ;;
    de:email_prompt) printf 'E-Mail-Adresse: ' ;;
    es:email_prompt) printf 'Correo electrónico: ' ;;
    fr:email_prompt) printf 'Adresse e-mail : ' ;;
    hi:email_prompt) printf 'ईमेल पता: ' ;;
    ar:email_prompt) printf 'البريد الإلكتروني: ' ;;
    zh-Hans:email_prompt) printf '电子邮件地址：' ;;
    *:email_prompt) printf 'Email address: ' ;;
    de:email_invalid) printf 'Bitte eine gültige E-Mail-Adresse eingeben, damit Anmeldungen des Eigentümers angelegt werden können.' ;;
    es:email_invalid) printf 'Introduce un correo electrónico válido para poder crear los accesos de propietario.' ;;
    fr:email_invalid) printf 'Saisissez une adresse e-mail valide pour créer les connexions du propriétaire.' ;;
    hi:email_invalid) printf 'मालिक लॉगिन बनाने के लिए मान्य ईमेल पता दर्ज करें।' ;;
    ar:email_invalid) printf 'أدخل بريدًا إلكترونيًا صالحًا لإنشاء عمليات دخول المالك.' ;;
    zh-Hans:email_invalid) printf '请输入有效的电子邮件地址，以便创建所有者登录。' ;;
    *:email_invalid) printf 'Enter a valid email address so owner logins can be created.' ;;
    de:email_required) printf 'Die Homelab-Installation braucht die E-Mail-Adresse des Eigentümers. STACKKIT_ADMIN_EMAIL setzen oder den Installer in einem Terminal starten.' ;;
    es:email_required) printf 'La instalación del homelab necesita un correo de propietario. Define STACKKIT_ADMIN_EMAIL o ejecuta el instalador desde un terminal.' ;;
    fr:email_required) printf 'L’installation du homelab a besoin d’une adresse e-mail de propriétaire. Définissez STACKKIT_ADMIN_EMAIL ou lancez l’installateur depuis un terminal.' ;;
    hi:email_required) printf 'होमलैब इंस्टॉल के लिए मालिक का ईमेल चाहिए। STACKKIT_ADMIN_EMAIL सेट करें या इंस्टॉलर को टर्मिनल से चलाएँ।' ;;
    ar:email_required) printf 'يحتاج تثبيت الـ homelab إلى بريد المالك. اضبط STACKKIT_ADMIN_EMAIL أو شغّل المثبّت من طرفية.' ;;
    zh-Hans:email_required) printf 'Homelab 安装需要所有者电子邮件。请设置 STACKKIT_ADMIN_EMAIL，或在终端中运行安装程序。' ;;
    *:email_required) printf 'Homelab install needs an owner email. Set STACKKIT_ADMIN_EMAIL or run this installer from a terminal.' ;;
    de:email_env_invalid) printf 'STACKKIT_ADMIN_EMAIL muss eine gültige E-Mail-Adresse sein.' ;;
    es:email_env_invalid) printf 'STACKKIT_ADMIN_EMAIL debe ser un correo electrónico válido.' ;;
    fr:email_env_invalid) printf 'STACKKIT_ADMIN_EMAIL doit être une adresse e-mail valide.' ;;
    hi:email_env_invalid) printf 'STACKKIT_ADMIN_EMAIL एक मान्य ईमेल पता होना चाहिए।' ;;
    ar:email_env_invalid) printf 'يجب أن يكون STACKKIT_ADMIN_EMAIL بريدًا إلكترونيًا صالحًا.' ;;
    zh-Hans:email_env_invalid) printf 'STACKKIT_ADMIN_EMAIL 必须是有效的电子邮件地址。' ;;
    *:email_env_invalid) printf 'STACKKIT_ADMIN_EMAIL must be a valid email address.' ;;
    de:username_notice) printf 'Login-Benutzername: %s (mit STACKKIT_OWNER_USERNAME änderbar)' "$_t_value" ;;
    es:username_notice) printf 'Nombre de usuario: %s (cambia con STACKKIT_OWNER_USERNAME)' "$_t_value" ;;
    fr:username_notice) printf 'Nom d’utilisateur : %s (modifiable avec STACKKIT_OWNER_USERNAME)' "$_t_value" ;;
    hi:username_notice) printf 'लॉगिन उपयोगकर्ता नाम: %s (STACKKIT_OWNER_USERNAME से बदलें)' "$_t_value" ;;
    ar:username_notice) printf 'اسم مستخدم الدخول: %s (يمكن تغييره عبر STACKKIT_OWNER_USERNAME)' "$_t_value" ;;
    zh-Hans:username_notice) printf '登录用户名：%s（可通过 STACKKIT_OWNER_USERNAME 修改）' "$_t_value" ;;
    *:username_notice) printf 'Login username: %s (set STACKKIT_OWNER_USERNAME to change)' "$_t_value" ;;
    de:workspace_label) printf 'Arbeitsverzeichnis' ;;
    es:workspace_label) printf 'Directorio de trabajo' ;;
    fr:workspace_label) printf 'Répertoire de travail' ;;
    hi:workspace_label) printf 'कार्यस्थान' ;;
    ar:workspace_label) printf 'مساحة العمل' ;;
    zh-Hans:workspace_label) printf '工作目录' ;;
    *:workspace_label) printf 'Workspace' ;;
    de:stack_name_label) printf 'Stack-Name' ;;
    es:stack_name_label) printf 'Nombre del stack' ;;
    fr:stack_name_label) printf 'Nom du stack' ;;
    hi:stack_name_label) printf 'स्टैक नाम' ;;
    ar:stack_name_label) printf 'اسم الـ stack' ;;
    zh-Hans:stack_name_label) printf 'Stack 名称' ;;
    *:stack_name_label) printf 'Stack name' ;;
    de:mode_label) printf 'Installationsmodus' ;;
    es:mode_label) printf 'Modo de instalación' ;;
    fr:mode_label) printf 'Mode d’installation' ;;
    hi:mode_label) printf 'इंस्टॉल मोड' ;;
    ar:mode_label) printf 'وضع التثبيت' ;;
    zh-Hans:mode_label) printf '安装模式' ;;
    *:mode_label) printf 'Install mode' ;;
    de:use_cases_notice) printf 'Anwendungsfälle wählen (Pfeiltasten bewegen, Leertaste schaltet um, Enter bestätigt)' ;;
    es:use_cases_notice) printf 'Selecciona casos de uso (flechas para mover, espacio para marcar, Enter para confirmar)' ;;
    fr:use_cases_notice) printf 'Choisissez des cas d’usage (flèches pour naviguer, espace pour cocher, Entrée pour confirmer)' ;;
    hi:use_cases_notice) printf 'उपयोग केस चुनें (तीर घुमाते हैं, स्पेस चुनता है, Enter पुष्टि करता है)' ;;
    ar:use_cases_notice) printf 'اختر حالات الاستخدام (الأسهم للتنقل، المسافة للتبديل، Enter للتأكيد)' ;;
    zh-Hans:use_cases_notice) printf '选择用例（方向键移动，空格切换，Enter 确认）' ;;
    *:use_cases_notice) printf 'Select use cases (arrows move, space toggles, Enter confirms)' ;;
    de:use_cases_required) printf 'Vor der Installation muss ein Anwendungsfall gewählt werden. Zuerst die stackkit-CLI installieren oder STACKKIT_USE_CASES setzen.' ;;
    es:use_cases_required) printf 'Hay que seleccionar casos de uso antes de instalar. Instala primero la CLI de stackkit o define STACKKIT_USE_CASES.' ;;
    fr:use_cases_required) printf 'La sélection des cas d’usage est requise avant l’installation. Installez d’abord la CLI stackkit ou définissez STACKKIT_USE_CASES.' ;;
    hi:use_cases_required) printf 'इंस्टॉल से पहले उपयोग केस चुनना ज़रूरी है। पहले stackkit CLI इंस्टॉल करें या STACKKIT_USE_CASES सेट करें।' ;;
    ar:use_cases_required) printf 'اختيار حالات الاستخدام مطلوب قبل التثبيت. ثبّت stackkit CLI أولًا أو اضبط STACKKIT_USE_CASES.' ;;
    zh-Hans:use_cases_required) printf '安装前必须选择用例。请先安装 stackkit CLI，或设置 STACKKIT_USE_CASES。' ;;
    *:use_cases_required) printf 'Use-case selection is required before install. Install the stackkit CLI first, or set STACKKIT_USE_CASES.' ;;
    de:domain_public_notice) printf 'Keine eigene Domain angegeben; %s wird für den öffentlichen Zugang verwendet.' "$_t_value" ;;
    es:domain_public_notice) printf 'No se indicó un dominio propio; se usa %s para el acceso público.' "$_t_value" ;;
    fr:domain_public_notice) printf 'Aucun domaine personnalisé fourni ; %s est utilisé pour l’accès public.' "$_t_value" ;;
    hi:domain_public_notice) printf 'कोई कस्टम डोमेन नहीं दिया गया; सार्वजनिक पहुँच के लिए %s उपयोग हो रहा है।' "$_t_value" ;;
    ar:domain_public_notice) printf 'لم يُحدَّد نطاق مخصص؛ يُستخدم %s للوصول العام.' "$_t_value" ;;
    zh-Hans:domain_public_notice) printf '未提供自定义域名；公开访问使用 %s。' "$_t_value" ;;
    *:domain_public_notice) printf 'No custom domain given; using %s for public access.' "$_t_value" ;;
    de:cli_too_old_managed) printf 'Automatischer Fernzugriff benötigt die StackKits-CLI v0.66.4 oder neuer. Die CLI aktualisieren und erneut starten, eine eigene Domain angeben oder ausdrücklich Nur-lokal wählen.' ;;
    es:cli_too_old_managed) printf 'El acceso remoto automático requiere StackKits CLI v0.66.4 o posterior. Actualiza la CLI y vuelve a ejecutar, indica tu propio dominio o elige el modo solo local.' ;;
    fr:cli_too_old_managed) printf 'L’accès à distance automatique nécessite StackKits CLI v0.66.4 ou plus récent. Mettez à jour la CLI et relancez, indiquez votre propre domaine ou choisissez le mode local uniquement.' ;;
    hi:cli_too_old_managed) printf 'स्वचालित रिमोट पहुँच के लिए StackKits CLI v0.66.4 या नया संस्करण आवश्यक है। CLI अपडेट करके फिर चलाएँ, अपना डोमेन दें, या केवल-स्थानीय मोड चुनें।' ;;
    ar:cli_too_old_managed) printf 'يتطلّب الوصول عن بُعد التلقائي StackKits CLI v0.66.4 أو أحدث. حدّث CLI وأعد التشغيل، أو حدّد نطاقك الخاص، أو اختر الوضع المحلي فقط.' ;;
    zh-Hans:cli_too_old_managed) printf '自动远程访问需要 StackKits CLI v0.66.4 或更新版本。请更新 CLI 后重新运行、提供自有域名，或显式选择仅本地模式。' ;;
    *:cli_too_old_managed) printf 'Automatic remote access requires StackKits CLI v0.66.4 or newer. Update the CLI and re-run, supply your own domain, or choose local-only mode explicitly.' ;;
    de:resume_conflict_unparsed) printf 'Die gespeicherte Domain des bestehenden Arbeitsverzeichnisses konnte nicht gelesen werden; --local-only oder eine abweichende Domain werden abgelehnt. Ohne Überschreibung erneut starten oder ein neues Arbeitsverzeichnis wählen.' ;;
    es:resume_conflict_unparsed) printf 'No se pudo leer el dominio guardado del espacio de trabajo existente; se rechaza --local-only o un dominio distinto. Vuelve a ejecutar sin cambiarlo o elige otro directorio.' ;;
    fr:resume_conflict_unparsed) printf 'Impossible de lire le domaine enregistré dans l’espace de travail existant ; --local-only ou un changement de domaine est refusé. Relancez sans le modifier ou choisissez un autre répertoire.' ;;
    hi:resume_conflict_unparsed) printf 'मौजूदा कार्यस्थान का सहेजा गया डोमेन पढ़ा नहीं जा सका; --local-only या डोमेन बदलना अस्वीकार किया गया। बिना बदले फिर चलाएँ या नया कार्यस्थान चुनें।' ;;
    ar:resume_conflict_unparsed) printf 'تعذّرت قراءة النطاق المحفوظ في مساحة العمل الحالية؛ يُرفض --local-only أو تغيير النطاق. أعد التشغيل دون تعديله أو اختر مساحة عمل جديدة.' ;;
    zh-Hans:resume_conflict_unparsed) printf '无法读取现有工作目录中保存的域名；拒绝使用 --local-only 或覆盖域名。请不带覆盖参数重新运行，或选择新的工作目录。' ;;
    *:resume_conflict_unparsed) printf 'Could not read the saved domain of the existing workspace; refusing --local-only or a domain override. Re-run without overriding it, or choose a new workspace.' ;;
    de:local_only_public_server) printf 'Der Nur-lokal-Modus (--local-only / *.lab.home) ist auf einem erkannten öffentlichen Server nicht verfügbar, da er ein privates Heimnetz ohne öffentlichen Zugang voraussetzt. Eine eigene Domain angeben oder Cloud Kit verwenden.' ;;
    es:local_only_public_server) printf 'El modo solo local (--local-only / *.lab.home) no está disponible en un servidor público detectado porque requiere una red doméstica privada sin acceso público. Indica tu propio dominio o usa Cloud Kit.' ;;
    fr:local_only_public_server) printf 'Le mode local uniquement (--local-only / *.lab.home) n’est pas disponible sur un serveur public détecté car il nécessite un réseau domestique privé sans entrée publique. Indiquez votre propre domaine ou utilisez Cloud Kit.' ;;
    hi:local_only_public_server) printf 'पहचाने गए सार्वजनिक सर्वर पर केवल-स्थानीय मोड (--local-only / *.lab.home) उपलब्ध नहीं है क्योंकि इसके लिए निजी घरेलू LAN की आवश्यकता होती है। अपना डोमेन दें या Cloud Kit उपयोग करें।' ;;
    ar:local_only_public_server) printf 'الوضع المحلي فقط (--local-only / *.lab.home) غير متاح على خادم عام تم اكتشافه لأنه يتطلّب شبكة منزلية خاصة دون دخول عام. حدّد نطاقك الخاص أو استخدم Cloud Kit.' ;;
    zh-Hans:local_only_public_server) printf '在检测到的公网服务器上无法使用仅本地模式（--local-only / *.lab.home），因为该模式仅适用于无公网入口的私有家庭局域网。请提供自有域名或改用 Cloud Kit。' ;;
    *:local_only_public_server) printf 'Local-only mode (--local-only / *.lab.home) is not available on a detected public server because it requires a private home LAN with no public ingress. Supply your own domain or use Cloud Kit.' ;;
    de:local_only_cloud_kit) printf '--local-only / STACKKIT_LOCAL_ONLY=1 gilt nur für Basement Kit, nicht für Cloud Kit.' ;;
    es:local_only_cloud_kit) printf '--local-only / STACKKIT_LOCAL_ONLY=1 solo se aplica a Basement Kit, no a Cloud Kit.' ;;
    fr:local_only_cloud_kit) printf '--local-only / STACKKIT_LOCAL_ONLY=1 s’applique uniquement à Basement Kit, pas à Cloud Kit.' ;;
    hi:local_only_cloud_kit) printf '--local-only / STACKKIT_LOCAL_ONLY=1 केवल Basement Kit पर लागू होता है, Cloud Kit पर नहीं।' ;;
    ar:local_only_cloud_kit) printf 'ينطبق --local-only / STACKKIT_LOCAL_ONLY=1 على Basement Kit فقط وليس على Cloud Kit.' ;;
    zh-Hans:local_only_cloud_kit) printf '--local-only / STACKKIT_LOCAL_ONLY=1 仅适用于 Basement Kit，不适用于 Cloud Kit。' ;;
    *:local_only_cloud_kit) printf '--local-only / STACKKIT_LOCAL_ONLY=1 applies only to Basement Kit, not Cloud Kit.' ;;
    de:local_only_domain_conflict) printf '--local-only / STACKKIT_LOCAL_ONLY=1 kann nicht mit DOMAIN=%s kombiniert werden.' "$_t_value" ;;
    es:local_only_domain_conflict) printf '--local-only / STACKKIT_LOCAL_ONLY=1 no se puede combinar con DOMAIN=%s.' "$_t_value" ;;
    fr:local_only_domain_conflict) printf '--local-only / STACKKIT_LOCAL_ONLY=1 ne peut pas être combiné avec DOMAIN=%s.' "$_t_value" ;;
    hi:local_only_domain_conflict) printf '--local-only / STACKKIT_LOCAL_ONLY=1 को DOMAIN=%s के साथ नहीं जोड़ा जा सकता।' "$_t_value" ;;
    ar:local_only_domain_conflict) printf 'لا يمكن الجمع بين --local-only / STACKKIT_LOCAL_ONLY=1 و DOMAIN=%s.' "$_t_value" ;;
    zh-Hans:local_only_domain_conflict) printf '--local-only / STACKKIT_LOCAL_ONLY=1 不能与 DOMAIN=%s 同时使用。' "$_t_value" ;;
    *:local_only_domain_conflict) printf '--local-only / STACKKIT_LOCAL_ONLY=1 cannot be combined with DOMAIN=%s.' "$_t_value" ;;
    de:invalid_managed_domain) printf 'Die CLI hat keine gültige verwaltete Installationsdomain (%s) zurückgegeben.' "$_t_value" ;;
    es:invalid_managed_domain) printf 'La CLI no devolvió un dominio de instalación gestionado válido (%s).' "$_t_value" ;;
    fr:invalid_managed_domain) printf 'La CLI n’a pas renvoyé de domaine d’installation géré valide (%s).' "$_t_value" ;;
    hi:invalid_managed_domain) printf 'CLI ने मान्य प्रबंधित इंस्टॉलेशन डोमेन (%s) नहीं लौटाया।' "$_t_value" ;;
    ar:invalid_managed_domain) printf 'لم تُرجع CLI نطاق تثبيت مُدار صالح (%s).' "$_t_value" ;;
    zh-Hans:invalid_managed_domain) printf 'CLI 未返回有效的托管安装域名（%s）。' "$_t_value" ;;
    *:invalid_managed_domain) printf 'The CLI did not return a valid managed installation domain (%s).' "$_t_value" ;;
    de:summary_running) printf 'Dein Homelab läuft!' ;;
    es:summary_running) printf '¡Tu homelab está en marcha!' ;;
    fr:summary_running) printf 'Votre homelab est en ligne !' ;;
    hi:summary_running) printf 'आपका होमलैब चल रहा है!' ;;
    ar:summary_running) printf 'الـ homelab يعمل الآن!' ;;
    zh-Hans:summary_running) printf '您的 Homelab 已运行！' ;;
    *:summary_running) printf 'Your homelab is running!' ;;
    de:summary_address) printf 'Homelab-Adresse' ;;
    es:summary_address) printf 'Dirección del homelab' ;;
    fr:summary_address) printf 'Adresse du homelab' ;;
    hi:summary_address) printf 'होमलैब पता' ;;
    ar:summary_address) printf 'عنوان الـ homelab' ;;
    zh-Hans:summary_address) printf 'Homelab 地址' ;;
    *:summary_address) printf 'Homelab address' ;;
    de:summary_core_services) printf 'Basisdienste' ;;
    es:summary_core_services) printf 'Servicios principales' ;;
    fr:summary_core_services) printf 'Services principaux' ;;
    hi:summary_core_services) printf 'मुख्य सेवाएँ' ;;
    ar:summary_core_services) printf 'الخدمات الأساسية' ;;
    zh-Hans:summary_core_services) printf '核心服务' ;;
    *:summary_core_services) printf 'Core services' ;;
    de:summary_apps) printf 'Deine Apps' ;;
    es:summary_apps) printf 'Tus aplicaciones' ;;
    fr:summary_apps) printf 'Vos applications' ;;
    hi:summary_apps) printf 'आपके ऐप्स' ;;
    ar:summary_apps) printf 'تطبيقاتك' ;;
    zh-Hans:summary_apps) printf '您的应用' ;;
    *:summary_apps) printf 'Your apps' ;;
    de:summary_files_login) printf 'Dateien hat eine eigene Anmeldung: deine E-Mail-Adresse und das Passwort in %s' "$_t_value" ;;
    es:summary_files_login) printf 'Archivos tiene su propio inicio de sesión: tu correo y la contraseña en %s' "$_t_value" ;;
    fr:summary_files_login) printf 'Fichiers a sa propre connexion : votre e-mail et le mot de passe dans %s' "$_t_value" ;;
    hi:summary_files_login) printf 'फ़ाइलें ऐप का अपना साइन-इन है: आपका ईमेल और %s में दिया पासवर्ड' "$_t_value" ;;
    ar:summary_files_login) printf 'لتطبيق الملفات تسجيل دخول خاص به: بريدك وكلمة المرور في %s' "$_t_value" ;;
    zh-Hans:summary_files_login) printf '文件应用使用单独的登录：您的邮箱和 %s 中的密码' "$_t_value" ;;
    *:summary_files_login) printf 'Files has its own sign-in: your email and the password in %s' "$_t_value" ;;
    de:summary_base_hub) printf 'Basis-Hub' ;;
    es:summary_base_hub) printf 'Hub principal' ;;
    fr:summary_base_hub) printf 'Hub principal' ;;
    hi:summary_base_hub) printf 'बेस हब' ;;
    ar:summary_base_hub) printf 'المركز الأساسي' ;;
    zh-Hans:summary_base_hub) printf '基础中心' ;;
    *:summary_base_hub) printf 'Base hub' ;;
    de:summary_auth) printf 'Anmelde-Gate' ;;
    es:summary_auth) printf 'Autenticación' ;;
    fr:summary_auth) printf 'Authentification' ;;
    hi:summary_auth) printf 'प्रमाणीकरण' ;;
    ar:summary_auth) printf 'المصادقة' ;;
    zh-Hans:summary_auth) printf '身份验证' ;;
    *:summary_auth) printf 'Authentication' ;;
    de:summary_sign_in_origin) printf 'Anmelde-Ursprung' ;;
    es:summary_sign_in_origin) printf 'Origen de inicio de sesión' ;;
    fr:summary_sign_in_origin) printf 'Origine de connexion' ;;
    hi:summary_sign_in_origin) printf 'साइन-इन मूल' ;;
    ar:summary_sign_in_origin) printf 'أصل تسجيل الدخول' ;;
    zh-Hans:summary_sign_in_origin) printf '登录源' ;;
    *:summary_sign_in_origin) printf 'Sign-in origin' ;;
    de:summary_passkey_login) printf 'Erstanmeldung des Eigentümers: Passkey (kein geteiltes Admin-Passwort)' ;;
    es:summary_passkey_login) printf 'Inicio de sesión de propietario: passkey (sin contraseña compartida)' ;;
    fr:summary_passkey_login) printf 'Connexion propriétaire initiale : passkey (sans mot de passe partagé)' ;;
    hi:summary_passkey_login) printf 'प्रारंभिक मालिक लॉगिन: पासकी (कोई साझा एडमिन पासवर्ड नहीं)' ;;
    ar:summary_passkey_login) printf 'تسجيل دخول المالك الأولي: مفتاح مرور (دون كلمة مرور مشتركة)' ;;
    zh-Hans:summary_passkey_login) printf '初始所有者登录：通行密钥（无共享管理员密码）' ;;
    *:summary_passkey_login) printf 'Initial admin login: passkey (no shared admin password)' ;;
    de:summary_owner_email) printf 'E-Mail des Eigentümers' ;;
    es:summary_owner_email) printf 'Correo del propietario' ;;
    fr:summary_owner_email) printf 'E-mail du propriétaire' ;;
    hi:summary_owner_email) printf 'मालिक का ईमेल' ;;
    ar:summary_owner_email) printf 'بريد المالك' ;;
    zh-Hans:summary_owner_email) printf '所有者邮箱' ;;
    *:summary_owner_email) printf 'Owner email' ;;
    de:summary_owner_username) printf 'Anmeldename' ;;
    es:summary_owner_username) printf 'Nombre de usuario' ;;
    fr:summary_owner_username) printf 'Nom d’utilisateur' ;;
    hi:summary_owner_username) printf 'लॉगिन उपयोगकर्ता नाम' ;;
    ar:summary_owner_username) printf 'اسم مستخدم الدخول' ;;
    zh-Hans:summary_owner_username) printf '登录用户名' ;;
    *:summary_owner_username) printf 'Login username' ;;
    de:summary_next_steps) printf 'Nächste Schritte' ;;
    es:summary_next_steps) printf 'Siguientes pasos' ;;
    fr:summary_next_steps) printf 'Étapes suivantes' ;;
    hi:summary_next_steps) printf 'अगले कदम' ;;
    ar:summary_next_steps) printf 'الخطوات التالية' ;;
    zh-Hans:summary_next_steps) printf '下一步' ;;
    *:summary_next_steps) printf 'Next steps' ;;
    de:summary_owner_link) printf 'Diesen Einmal-Link öffnen, um den Owner-Passkey anzulegen:' ;;
    es:summary_owner_link) printf 'Abre este enlace de un solo uso para crear tu passkey de propietario:' ;;
    fr:summary_owner_link) printf 'Ouvrez ce lien à usage unique pour créer votre passkey propriétaire :' ;;
    hi:summary_owner_link) printf 'अपनी मालिक पासकी बनाने के लिए यह एक-बार का लिंक खोलें:' ;;
    ar:summary_owner_link) printf 'افتح هذا الرابط لمرة واحدة لإنشاء مفتاح مرور المالك:' ;;
    zh-Hans:summary_owner_link) printf '打开此一次性链接以创建所有者通行密钥：' ;;
    *:summary_owner_link) printf 'Open this one-time link to create your Owner passkey:' ;;
    de:summary_owner_signin) printf 'Mit dem Owner-Passkey unter %s anmelden' "$_t_value" ;;
    es:summary_owner_signin) printf 'Inicia sesión con tu passkey de propietario en %s' "$_t_value" ;;
    fr:summary_owner_signin) printf 'Connectez-vous avec votre passkey propriétaire sur %s' "$_t_value" ;;
    hi:summary_owner_signin) printf '%s पर अपनी मालिक पासकी से साइन इन करें' "$_t_value" ;;
    ar:summary_owner_signin) printf 'سجّل الدخول بمفتاح مرور المالك على %s' "$_t_value" ;;
    zh-Hans:summary_owner_signin) printf '使用所有者通行密钥在 %s 登录' "$_t_value" ;;
    *:summary_owner_signin) printf 'Sign in with your Owner passkey at %s' "$_t_value" ;;
    de:summary_owner_open) printf '%s öffnen, um die Owner-Anmeldung abzuschließen' "$_t_value" ;;
    es:summary_owner_open) printf 'Abre %s para completar el inicio de sesión de propietario' "$_t_value" ;;
    fr:summary_owner_open) printf 'Ouvrez %s pour terminer la connexion propriétaire' "$_t_value" ;;
    hi:summary_owner_open) printf 'मालिक साइन-इन पूरा करने के लिए %s खोलें' "$_t_value" ;;
    ar:summary_owner_open) printf 'افتح %s لإكمال تسجيل دخول المالك' "$_t_value" ;;
    zh-Hans:summary_owner_open) printf '打开 %s 完成所有者登录' "$_t_value" ;;
    *:summary_owner_open) printf 'Open %s to complete Owner sign-in' "$_t_value" ;;
    de:summary_enroll_device) printf '%s/device/ öffnen, um das Gerät anzumelden und das Homelab zu Hause und unterwegs zu erreichen' "$_t_value" ;;
    es:summary_enroll_device) printf 'Abre %s/device/ para inscribir tu dispositivo y acceder a tu homelab en casa o fuera' "$_t_value" ;;
    fr:summary_enroll_device) printf 'Ouvrez %s/device/ pour inscrire votre appareil et accéder à votre homelab chez vous ou en déplacement' "$_t_value" ;;
    hi:summary_enroll_device) printf 'अपना डिवाइस नामांकित करने और घर या बाहर से होमलैब तक पहुँचने के लिए %s/device/ खोलें' "$_t_value" ;;
    ar:summary_enroll_device) printf 'افتح %s/device/ لتسجيل جهازك والوصول إلى الـ homelab في المنزل أو أثناء التنقل' "$_t_value" ;;
    zh-Hans:summary_enroll_device) printf '打开 %s/device/ 注册您的设备，在家或外出时都能访问 Homelab' "$_t_value" ;;
    *:summary_enroll_device) printf 'Open %s/device/ to enroll your device and reach your homelab from home or on the go' "$_t_value" ;;
    de:summary_public_live) printf 'Öffentliches DNS und HTTPS sind aktiv (keine eigene DNS- oder CA-Einrichtung nötig); Gerät unter %s/device/ anmelden, um private Apps aus der Ferne zu erreichen.' "$_t_value" ;;
    es:summary_public_live) printf 'El DNS público y HTTPS están activos (sin configurar DNS ni CA propios); inscribe tu dispositivo en %s/device/ para acceder a tus aplicaciones privadas de forma remota.' "$_t_value" ;;
    fr:summary_public_live) printf 'Le DNS public et HTTPS sont actifs (aucune configuration DNS ni CA requise) ; inscrivez votre appareil sur %s/device/ pour accéder à vos applications privées à distance.' "$_t_value" ;;
    hi:summary_public_live) printf 'सार्वजनिक DNS और HTTPS सक्रिय हैं (किसी कस्टम DNS या CA सेटअप की आवश्यकता नहीं); निजी ऐप्स तक दूरस्थ पहुँच के लिए %s/device/ पर अपना डिवाइस नामांकित करें।' "$_t_value" ;;
    ar:summary_public_live) printf 'DNS العام و HTTPS نشطان (دون الحاجة لإعداد DNS أو CA مخصص)؛ سجّل جهازك على %s/device/ للوصول إلى التطبيقات الخاصة عن بُعد.' "$_t_value" ;;
    zh-Hans:summary_public_live) printf '公网 DNS 和 HTTPS 已就绪（无需自定义 DNS 或 CA 信任配置）；请在 %s/device/ 注册设备以远程访问私有应用。' "$_t_value" ;;
    *:summary_public_live) printf 'Public DNS and HTTPS are live (no custom DNS or CA trust setup needed); enroll your device at %s/device/ to access private apps remotely.' "$_t_value" ;;
    de:summary_access_json) printf 'Maschinenlesbare Zugangsübersicht' ;;
    es:summary_access_json) printf 'Resumen de acceso legible por máquina' ;;
    fr:summary_access_json) printf 'Résumé d’accès lisible par machine' ;;
    hi:summary_access_json) printf 'मशीन-पठनीय एक्सेस सारांश' ;;
    ar:summary_access_json) printf 'ملخص الوصول القابل للقراءة آليًا' ;;
    zh-Hans:summary_access_json) printf '机器可读的访问摘要' ;;
    *:summary_access_json) printf 'Machine-readable access summary' ;;
    de:summary_project_dir) printf 'Projektverzeichnis' ;;
    es:summary_project_dir) printf 'Directorio del proyecto' ;;
    fr:summary_project_dir) printf 'Répertoire du projet' ;;
    hi:summary_project_dir) printf 'प्रोजेक्ट निर्देशिका' ;;
    ar:summary_project_dir) printf 'دليل المشروع' ;;
    zh-Hans:summary_project_dir) printf '项目目录' ;;
    *:summary_project_dir) printf 'Project directory' ;;
    de:summary_guide) printf 'Anleitung' ;;
    es:summary_guide) printf 'Guía' ;;
    fr:summary_guide) printf 'Guide' ;;
    hi:summary_guide) printf 'मार्गदर्शिका' ;;
    ar:summary_guide) printf 'الدليل' ;;
    zh-Hans:summary_guide) printf '指南' ;;
    *:summary_guide) printf 'Guide' ;;
    de:domain_reserved_notice) printf 'Fernzugriffs-Adresse reserviert; Setup wird fortgesetzt.' ;;
    es:domain_reserved_notice) printf 'Dirección remota reservada; continuando la instalación.' ;;
    fr:domain_reserved_notice) printf 'Adresse distante réservée ; poursuite de l’installation.' ;;
    hi:domain_reserved_notice) printf 'रिमोट पता आरक्षित हो गया; सेटअप आगे बढ़ रहा है।' ;;
    ar:domain_reserved_notice) printf 'تم حجز عنوان الوصول عن بُعد؛ جارٍ متابعة الإعداد.' ;;
    zh-Hans:domain_reserved_notice) printf '远程访问地址已预留；正在继续安装。' ;;
    *:domain_reserved_notice) printf 'Remote address reserved; continuing setup.' ;;
    de:resume_conflict_local_only) printf 'Das bestehende Remote-Arbeitsverzeichnis (%s) kann nicht mit --local-only / STACKKIT_LOCAL_ONLY=1 fortgesetzt werden. Ohne --local-only erneut starten oder ein anderes Arbeitsverzeichnis wählen.' "$_t_value" ;;
    es:resume_conflict_local_only) printf 'No se puede reanudar un espacio de trabajo remoto (%s) con --local-only / STACKKIT_LOCAL_ONLY=1. Vuelve a ejecutar sin --local-only o elige otro directorio.' "$_t_value" ;;
    fr:resume_conflict_local_only) printf 'Impossible de reprendre un espace de travail distant (%s) avec --local-only / STACKKIT_LOCAL_ONLY=1. Relancez sans --local-only ou choisissez un autre répertoire.' "$_t_value" ;;
    hi:resume_conflict_local_only) printf 'मौजूदा रिमोट कार्यस्थान (%s) को --local-only / STACKKIT_LOCAL_ONLY=1 के साथ जारी नहीं किया जा सकता। बिना --local-only के फिर चलाएँ या दूसरा कार्यस्थान चुनें।' "$_t_value" ;;
    ar:resume_conflict_local_only) printf 'لا يمكن استئناف مساحة عمل الوصول عن بُعد (%s) مع --local-only / STACKKIT_LOCAL_ONLY=1. أعد التشغيل دون --local-only أو اختر مساحة عمل أخرى.' "$_t_value" ;;
    zh-Hans:resume_conflict_local_only) printf '无法使用 --local-only / STACKKIT_LOCAL_ONLY=1 恢复现有的远程工作目录（%s）。请去掉 --local-only 重新运行，或选择其他工作目录。' "$_t_value" ;;
    *:resume_conflict_local_only) printf 'Cannot resume existing remote workspace (%s) with --local-only / STACKKIT_LOCAL_ONLY=1. Re-run without --local-only to continue, or choose another workspace.' "$_t_value" ;;
    de:resume_conflict_domain) printf 'Das bestehende Arbeitsverzeichnis (%s) widerspricht der angegebenen Domain %s. Ohne DOMAIN erneut starten oder ein anderes Arbeitsverzeichnis wählen.' "$_t_value" "${3:-}" ;;
    es:resume_conflict_domain) printf 'El espacio de trabajo existente (%s) entra en conflicto con el dominio indicado %s. Vuelve a ejecutar sin DOMAIN o elige otro directorio.' "$_t_value" "${3:-}" ;;
    fr:resume_conflict_domain) printf 'L’espace de travail existant (%s) est en conflit avec le domaine indiqué %s. Relancez sans DOMAIN ou choisissez un autre répertoire.' "$_t_value" "${3:-}" ;;
    hi:resume_conflict_domain) printf 'मौजूदा कार्यस्थान (%s) दिए गए डोमेन %s से टकराता है। DOMAIN के बिना फिर चलाएँ या दूसरा कार्यस्थान चुनें।' "$_t_value" "${3:-}" ;;
    ar:resume_conflict_domain) printf 'تتعارض مساحة العمل الحالية (%s) مع النطاق المحدّد %s. أعد التشغيل دون DOMAIN أو اختر مساحة عمل أخرى.' "$_t_value" "${3:-}" ;;
    zh-Hans:resume_conflict_domain) printf '现有工作目录（%s）与指定的域名 %s 冲突。请不带 DOMAIN 重新运行，或选择其他工作目录。' "$_t_value" "${3:-}" ;;
    *:resume_conflict_domain) printf 'Existing workspace (%s) conflicts with requested domain %s. Re-run without DOMAIN or choose another workspace.' "$_t_value" "${3:-}" ;;
    de:reach_enabling) printf 'Fernzugriff wird aktiviert...' ;;
    es:reach_enabling) printf 'Activando el acceso remoto...' ;;
    fr:reach_enabling) printf 'Activation de l’accès à distance...' ;;
    hi:reach_enabling) printf 'रिमोट पहुँच सक्रिय की जा रही है...' ;;
    ar:reach_enabling) printf 'جارٍ تفعيل الوصول عن بُعد...' ;;
    zh-Hans:reach_enabling) printf '正在启用远程访问...' ;;
    *:reach_enabling) printf 'Enabling remote access...' ;;
    de:reach_left_off) printf 'Der Fernzugriff bleibt aus, so wie du es eingestellt hast. In diesem Ordner schaltet %s ihn ein.' "$_t_value" ;;
    es:reach_left_off) printf 'El acceso remoto sigue desactivado, tal como lo dejaste. En esta carpeta, %s lo activa.' "$_t_value" ;;
    fr:reach_left_off) printf 'L’accès à distance reste désactivé, comme vous l’avez choisi. Dans ce dossier, %s l’active.' "$_t_value" ;;
    hi:reach_left_off) printf 'रिमोट पहुँच बंद ही रहेगी, जैसा आपने चुना था। इसे चालू करने के लिए इसी फ़ोल्डर में %s चलाएँ।' "$_t_value" ;;
    ar:reach_left_off) printf 'يبقى الوصول عن بُعد متوقفًا كما ضبطته. لتشغيله نفّذ %s في هذا المجلد.' "$_t_value" ;;
    zh-Hans:reach_left_off) printf '远程访问按您的设置保持关闭。在此文件夹中运行 %s 即可开启。' "$_t_value" ;;
    *:reach_left_off) printf 'Remote access stays off, as you set it. In this folder, %s turns it on.' "$_t_value" ;;
    de:reach_own_tunnel) printf 'Dein eigener Tunnel bleibt, wie er ist.' ;;
    es:reach_own_tunnel) printf 'Tu propio túnel se queda como está.' ;;
    fr:reach_own_tunnel) printf 'Votre propre tunnel reste tel quel.' ;;
    hi:reach_own_tunnel) printf 'आपकी अपनी टनल जैसी है वैसी ही रहेगी।' ;;
    ar:reach_own_tunnel) printf 'يبقى النفق الخاص بك كما هو.' ;;
    zh-Hans:reach_own_tunnel) printf '您自己的隧道保持不变。' ;;
    *:reach_own_tunnel) printf 'Your own tunnel stays as it is.' ;;
    de:reach_running) printf 'Fernzugriff-Connector läuft.' ;;
    es:reach_running) printf 'El conector de acceso remoto está en ejecución.' ;;
    fr:reach_running) printf 'Le connecteur d’accès à distance est actif.' ;;
    hi:reach_running) printf 'रिमोट पहुँच कनेक्टर चल रहा है।' ;;
    ar:reach_running) printf 'موصّل الوصول عن بُعد قيد التشغيل.' ;;
    zh-Hans:reach_running) printf '远程访问连接器正在运行。' ;;
    *:reach_running) printf 'Remote access connector is running.' ;;
    de:reach_failed) printf 'Der Fernzugriff konnte nicht aktiviert werden. Netzwerkverbindung prüfen und den Installer erneut starten; Hilfe: https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
    es:reach_failed) printf 'No se pudo activar el acceso remoto. Comprueba la conexión de red y vuelve a ejecutar el instalador; ayuda: https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
    fr:reach_failed) printf 'Impossible d’activer l’accès à distance. Vérifiez la connexion réseau puis relancez l’installateur ; aide : https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
    hi:reach_failed) printf 'रिमोट पहुँच सक्रिय नहीं हो सकी। नेटवर्क कनेक्शन जाँचें और इंस्टॉलर दोबारा चलाएँ; सहायता: https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
    ar:reach_failed) printf 'تعذّر تفعيل الوصول عن بُعد. تحقّق من الاتصال بالشبكة وأعد تشغيل المثبّت؛ المساعدة: https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
    zh-Hans:reach_failed) printf '无法启用远程访问。请检查网络连接后重新运行安装程序；帮助：https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
    *:reach_failed) printf 'Could not enable remote access. Check network connectivity and re-run the installer, or see https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
    de:https_waiting) printf 'Warte auf verifizierte HTTPS-Antwort des Homelabs (bis zu %s s)...' "$_t_value" ;;
    es:https_waiting) printf 'Esperando una respuesta HTTPS verificada del homelab (hasta %s s)...' "$_t_value" ;;
    fr:https_waiting) printf 'Attente d’une réponse HTTPS vérifiée du homelab (jusqu’à %s s)...' "$_t_value" ;;
    hi:https_waiting) printf 'होमलैब से सत्यापित HTTPS उत्तर की प्रतीक्षा की जा रही है (%s सेकंड तक)...' "$_t_value" ;;
    ar:https_waiting) printf 'بانتظار استجابة HTTPS موثّقة من الـ homelab (حتى %s ثانية)...' "$_t_value" ;;
    zh-Hans:https_waiting) printf '正在等待 Homelab 的已验证 HTTPS 响应（最多 %s 秒）...' "$_t_value" ;;
    *:https_waiting) printf 'Waiting for a verified HTTPS response from your homelab (up to %ss)...' "$_t_value" ;;
    de:https_live) printf 'Verifizierte HTTPS-Antwort vom Homelab erhalten.' ;;
    es:https_live) printf 'Respuesta HTTPS verificada recibida del homelab.' ;;
    fr:https_live) printf 'Réponse HTTPS vérifiée reçue du homelab.' ;;
    hi:https_live) printf 'होमलैब से सत्यापित HTTPS उत्तर प्राप्त हुआ।' ;;
    ar:https_live) printf 'تم استلام استجابة HTTPS موثّقة من الـ homelab.' ;;
    zh-Hans:https_live) printf '已收到来自 Homelab 的已验证 HTTPS 响应。' ;;
    *:https_live) printf 'Verified HTTPS response received from your homelab.' ;;
    de:https_timeout) printf 'Der Fernzugriff ist aktiv, aber das Homelab hat innerhalb von %s s nicht über verifiziertes HTTPS geantwortet (%s). Die Zertifikatsausstellung kann einige Minuten dauern; den Installer in Kürze erneut starten. Hilfe: https://docs.kombify.io/stackkits/install-in-10-minutes' "$_t_value" "${3:-}" ;;
    es:https_timeout) printf 'El acceso remoto está activo, pero el homelab no respondió por HTTPS verificado en %s s (%s). La emisión del certificado puede tardar unos minutos; vuelve a ejecutar el instalador en breve. Ayuda: https://docs.kombify.io/stackkits/install-in-10-minutes' "$_t_value" "${3:-}" ;;
    fr:https_timeout) printf 'L’accès à distance est actif, mais le homelab n’a pas répondu en HTTPS vérifié sous %s s (%s). L’émission du certificat peut prendre quelques minutes ; relancez l’installateur sous peu. Aide : https://docs.kombify.io/stackkits/install-in-10-minutes' "$_t_value" "${3:-}" ;;
    hi:https_timeout) printf 'रिमोट पहुँच सक्रिय है, लेकिन होमलैब ने %s सेकंड में सत्यापित HTTPS उत्तर नहीं दिया (%s)। प्रमाणपत्र जारी होने में कुछ मिनट लग सकते हैं; थोड़ी देर बाद इंस्टॉलर दोबारा चलाएँ। सहायता: https://docs.kombify.io/stackkits/install-in-10-minutes' "$_t_value" "${3:-}" ;;
    ar:https_timeout) printf 'الوصول عن بُعد مفعّل، لكن الـ homelab لم يستجب عبر HTTPS موثّق خلال %s ثانية (%s). قد يستغرق إصدار الشهادة بضع دقائق؛ أعد تشغيل المثبّت بعد قليل. المساعدة: https://docs.kombify.io/stackkits/install-in-10-minutes' "$_t_value" "${3:-}" ;;
    zh-Hans:https_timeout) printf '远程访问已启用，但 Homelab 在 %s 秒内未通过已验证的 HTTPS 响应（%s）。边缘证书签发可能需要几分钟，请稍后重新运行安装程序完成验证。帮助：https://docs.kombify.io/stackkits/install-in-10-minutes' "$_t_value" "${3:-}" ;;
    *:https_timeout) printf 'Remote access is enabled, but your homelab did not answer over verified HTTPS within %ss (%s). Edge certificate issuance can take a few minutes; re-run this installer shortly to verify and finish. Help: https://docs.kombify.io/stackkits/install-in-10-minutes' "$_t_value" "${3:-}" ;;
    de:https_timeout_invalid) printf 'STACKKIT_EDGE_TLS_TIMEOUT muss eine positive ganze Zahl in Sekunden sein (erhalten: %s).' "$_t_value" ;;
    es:https_timeout_invalid) printf 'STACKKIT_EDGE_TLS_TIMEOUT debe ser un número entero positivo de segundos (recibido: %s).' "$_t_value" ;;
    fr:https_timeout_invalid) printf 'STACKKIT_EDGE_TLS_TIMEOUT doit être un entier positif en secondes (reçu : %s).' "$_t_value" ;;
    hi:https_timeout_invalid) printf 'STACKKIT_EDGE_TLS_TIMEOUT सेकंड में एक धनात्मक पूर्णांक होना चाहिए (प्राप्त: %s)।' "$_t_value" ;;
    ar:https_timeout_invalid) printf 'يجب أن يكون STACKKIT_EDGE_TLS_TIMEOUT عددًا صحيحًا موجبًا بالثواني (القيمة المستلمة: %s).' "$_t_value" ;;
    zh-Hans:https_timeout_invalid) printf 'STACKKIT_EDGE_TLS_TIMEOUT 必须是正整数秒（当前值：%s）。' "$_t_value" ;;
    *:https_timeout_invalid) printf 'STACKKIT_EDGE_TLS_TIMEOUT must be a positive integer number of seconds (got %s).' "$_t_value" ;;
    de:owner_activate_failed) printf 'Der einmalige Owner-Passkey-Link konnte nicht erstellt werden. Den Installer erneut starten, sobald alle Dienste laufen; Hilfe: https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
    es:owner_activate_failed) printf 'No se pudo preparar el enlace único de clave de acceso del propietario. Vuelve a ejecutar el instalador cuando los servicios estén listos; ayuda: https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
    fr:owner_activate_failed) printf 'Impossible de préparer le lien unique de clé d’accès du propriétaire. Relancez l’installateur une fois les services prêts ; aide : https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
    hi:owner_activate_failed) printf 'मालिक का एक-बार का पासकी लिंक तैयार नहीं किया जा सका। सेवाएँ चलने पर इंस्टॉलर दोबारा चलाएँ; सहायता: https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
    ar:owner_activate_failed) printf 'تعذّر تجهيز رابط مفتاح المرور لمرة واحدة للمالك. أعد تشغيل المثبّت بعد استقرار الخدمات؛ المساعدة: https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
    zh-Hans:owner_activate_failed) printf '无法生成一次性所有者通行密钥链接。请在服务就绪后重新运行安装程序；帮助：https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
    *:owner_activate_failed) printf 'Could not prepare the one-time Owner passkey link. Re-run this installer once services are healthy, or see https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
    de:domain_enrolling_notice) printf 'Keine eigene Domain angegeben; registriere automatischen Fernzugriff über kombify Me.' ;;
    es:domain_enrolling_notice) printf 'No se indicó un dominio propio; registrando acceso remoto automático con kombify Me.' ;;
    fr:domain_enrolling_notice) printf 'Aucun domaine personnalisé fourni ; inscription de l’accès à distance automatique avec kombify Me.' ;;
    hi:domain_enrolling_notice) printf 'कोई कस्टम डोमेन नहीं दिया गया; kombify Me के साथ स्वचालित रिमोट पहुँच पंजीकृत की जा रही है।' ;;
    ar:domain_enrolling_notice) printf 'لم يُحدَّد نطاق مخصص؛ جارٍ تسجيل الوصول عن بُعد التلقائي عبر kombify Me.' ;;
    zh-Hans:domain_enrolling_notice) printf '未提供自定义域名；正在通过 kombify Me 自动注册远程访问。' ;;
    *:domain_enrolling_notice) printf 'No custom domain given; enrolling automatic remote access with kombify Me.' ;;
    de:domain_private_notice) printf 'Ausdrücklicher Nur-lokal-Modus: es wird *.lab.home ohne Fernzugriff verwendet.' ;;
    es:domain_private_notice) printf 'Modo solo local explícito: se usa *.lab.home sin acceso remoto.' ;;
    fr:domain_private_notice) printf 'Mode local uniquement explicite : utilisation de *.lab.home sans accès à distance.' ;;
    hi:domain_private_notice) printf 'स्पष्ट केवल-स्थानीय मोड: बिना रिमोट पहुँच के *.lab.home उपयोग हो रहा है।' ;;
    ar:domain_private_notice) printf 'وضع محلي فقط صريح: يُستخدم *.lab.home دون وصول عن بُعد.' ;;
    zh-Hans:domain_private_notice) printf '已显式选择仅本地模式：使用 *.lab.home，不启用远程访问。' ;;
    *:domain_private_notice) printf 'Explicit local-only mode: using *.lab.home with no remote access.' ;;
    de:deploy_notice) printf 'Die Bereitstellung startet jetzt; mit STACKKIT_SKIP_APPLY=1 stoppt sie nach generate.' ;;
    es:deploy_notice) printf 'Desplegando ahora; con STACKKIT_SKIP_APPLY=1 se detiene tras generate.' ;;
    fr:deploy_notice) printf 'Déploiement en cours ; STACKKIT_SKIP_APPLY=1 arrête après generate.' ;;
    hi:deploy_notice) printf 'अभी डिप्लॉय हो रहा है; generate के बाद रोकने के लिए STACKKIT_SKIP_APPLY=1 सेट करें।' ;;
    ar:deploy_notice) printf 'جارٍ النشر الآن؛ STACKKIT_SKIP_APPLY=1 يوقف بعد generate.' ;;
    zh-Hans:deploy_notice) printf '正在部署；设置 STACKKIT_SKIP_APPLY=1 可在 generate 后停止。' ;;
    *:deploy_notice) printf 'Deploying now; set STACKKIT_SKIP_APPLY=1 to stop after generate.' ;;
    de:backup_missing) printf 'Dein Homelab läuft, hat aber noch kein Backup. Behebe den Grund unten und führe in diesem Ordner %s aus.' "$_t_value" ;;
    es:backup_missing) printf 'Tu homelab funciona, pero todavía no tiene copia de seguridad. Corrige el motivo indicado abajo y ejecuta %s en esta carpeta.' "$_t_value" ;;
    fr:backup_missing) printf 'Votre homelab fonctionne, mais il n’a pas encore de sauvegarde. Corrigez la cause ci-dessous, puis lancez %s dans ce dossier.' "$_t_value" ;;
    hi:backup_missing) printf 'आपका होमलैब चल रहा है, लेकिन अभी इसका कोई बैकअप नहीं है। नीचे दिया कारण ठीक करें और इसी फ़ोल्डर में %s चलाएँ।' "$_t_value" ;;
    ar:backup_missing) printf 'الـ homelab يعمل، لكن لا توجد له نسخة احتياطية بعد. أصلح السبب أدناه ثم شغّل %s في هذا المجلد.' "$_t_value" ;;
    zh-Hans:backup_missing) printf '您的 Homelab 已运行，但还没有备份。请解决下面的原因，然后在此文件夹中运行 %s。' "$_t_value" ;;
    *:backup_missing) printf 'Your homelab runs, but it has no backup yet. Fix the reason below, then run %s in this folder.' "$_t_value" ;;
    de:deploy_skip_notice) printf 'apply wird wunschgemäß übersprungen; die Bereitstellung ist vorbereitet.' ;;
    es:deploy_skip_notice) printf 'Se omite apply a petición; la intención de despliegue está lista.' ;;
    fr:deploy_skip_notice) printf 'apply est ignoré sur demande ; l’intention de déploiement est prête.' ;;
    hi:deploy_skip_notice) printf 'अनुरोध पर apply छोड़ा गया; डिप्लॉयमेंट इंटेंट तैयार है।' ;;
    ar:deploy_skip_notice) printf 'تم تخطّي apply بناءً على الطلب؛ نية النشر جاهزة.' ;;
    zh-Hans:deploy_skip_notice) printf '已按请求跳过 apply；部署意图已准备好。' ;;
    *:deploy_skip_notice) printf 'Skipping apply on request; deployment intent is ready.' ;;
    *) printf '' ;;
  esac
}

# Native v2 writes stack-spec.yaml as canonical JSON ("kit":{"slug":"cloud-kit"});
# older workspaces use YAML ("stackkit: cloud-kit").
workspace_spec_kit() {
  _spec="${1:-}"
  [ -f "$_spec" ] || return 0
  for _kit in cloud-kit basement-kit modern-homelab; do
    if grep -Eq "(^|[[:space:]])(stackkit|slug):[[:space:]]*$_kit([[:space:]]|\$)|\"(stackkit|slug)\"[[:space:]]*:[[:space:]]*\"$_kit\"" "$_spec"; then
      printf '%s' "$_kit"
      return 0
    fi
  done
}

resolve_managed_address_parent() {
  _mode="${1:-required}"
  if [ -n "${STACKKIT_MANAGED_DOMAIN:-}" ]; then
    return 0
  fi
  _parent=""
  if command -v stackkit >/dev/null 2>&1 && stackkit reach registration --help 2>&1 | grep -qw defaults; then
    _parent=$(stackkit reach registration defaults --field address-parent 2>/dev/null | tr -d '\r\n' || true)
  fi
  if [ -z "$_parent" ] && [ -f "${_INSTALL_SCRIPT_DIR:-}/foundation/architecture_v2.cue" ]; then
    _parent=$(sed -n 's/^#ManagedAddressParentDomainV1:[[:space:]]*"\([^"]*\)"[[:space:]]*$/\1/p' "${_INSTALL_SCRIPT_DIR}/foundation/architecture_v2.cue" | head -1)
  fi
  if [ -z "$_parent" ]; then
    if [ "$_mode" = "optional" ]; then
      return 1
    fi
    die "$(t cli_too_old_managed)"
  fi
  STACKKIT_MANAGED_DOMAIN="$_parent"
  return 0
}

# `stackkit init` replaces an existing StackSpec only under compare-and-swap
# (--expected-spec-hash). Replacing a placeholder with the first real Owner
# keeps the previous intent; a rerun never changes the kit.
set_aside_previous_spec() {
  _spec="$HOMELAB_DIR/stack-spec.yaml"
  [ -f "$_spec" ] || return 0
  _kept="$_spec.replaced-$(date -u +%Y%m%dT%H%M%SZ)"
  mv "$_spec" "$_kept" || die "Could not move the previous StackSpec aside: $_spec"
  warn "Kept the previous StackSpec as $(basename "$_kept"); initializing a new one."
}

read_host_environment() {
  DETECTED_ENV="${STACKKIT_NETWORK_ENV:-}"
  PUBLIC_SERVER=""
  if [ -z "$DETECTED_ENV" ] && command -v stackkit >/dev/null 2>&1; then
    if stackkit host environment --help >/dev/null 2>&1; then
      _env_json=$(stackkit host environment --json 2>/dev/null || true)
      DETECTED_ENV=$(printf '%s' "$_env_json" | sed -n 's/.*"environment"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')
      PUBLIC_SERVER=$(printf '%s' "$_env_json" | sed -n 's/.*"publicServer"[[:space:]]*:[[:space:]]*\(true\|false\).*/\1/p')
    fi
  fi
  [ -z "$DETECTED_ENV" ] && DETECTED_ENV="unknown"
  if [ "$DETECTED_ENV" = "unknown" ] && [ "$PUBLIC_SERVER" = "true" ]; then
    DETECTED_ENV="vps"
  fi
  refine_home_network_detection
}

valid_owner_email() {
  _email=$(printf '%s' "$1" | tr '[:upper:]' '[:lower:]')
  case "$_email" in
    *[[:space:]]*|*"@"*"@"*) return 1 ;;
    *@*.*) return 0 ;;
    *) return 1 ;;
  esac
}

owner_username_from_email() {
  printf '%s' "$1" | sed 's/@.*//' | tr '[:upper:]' '[:lower:]' | sed 's/[^a-z0-9._-]/-/g; s/^[.-]*//; s/[.-]*$//; s/--*/-/g' | cut -c1-32
}

is_placeholder_owner_email() {
  [ "$1" = "owner@home.test" ]
}

# Generated PocketID placeholders and missing owner.json are not a real account.
# Resume still asks for email and use cases in that case.
workspace_needs_owner_identity() {
  _owner_json="$HOMELAB_DIR/.stackkit/custody/owner.json"
  if [ ! -f "$_owner_json" ]; then
    return 0
  fi
  if grep -Eq '"email"[[:space:]]*:[[:space:]]*"owner@home\.test"' "$_owner_json"; then
    return 0
  fi
  return 1
}

# Owner logins cannot be created from a generated placeholder. Email is
# required before init; the username is suggested from the local part.
collect_owner_identity() {
  if [ -z "${ADMIN_EMAIL:-}" ]; then
    ADMIN_EMAIL="${STACKKIT_ADMIN_EMAIL:-${KOMBIFY_USER_EMAIL:-}}"
  fi
  if is_placeholder_owner_email "$ADMIN_EMAIL"; then
    ADMIN_EMAIL=""
  fi
  if [ -z "$ADMIN_EMAIL" ]; then
    if can_prompt; then
      echo ""
      echo "  $(t email_intro)"
      while true; do
        printf '  %s' "$(t email_prompt)" >/dev/tty
        read -r ADMIN_EMAIL </dev/tty || die "$(t email_required)"
        ADMIN_EMAIL=$(printf '%s' "$ADMIN_EMAIL" | tr -d '\r')
        if valid_owner_email "$ADMIN_EMAIL" && ! is_placeholder_owner_email "$ADMIN_EMAIL"; then
          break
        fi
        echo "  $(t email_invalid)"
      done
    else
      die "$(t email_required)"
    fi
  fi
  if ! valid_owner_email "$ADMIN_EMAIL"; then
    die "$(t email_env_invalid)"
  fi
  if [ -z "${OWNER_USERNAME:-}" ]; then
    OWNER_USERNAME="${STACKKIT_OWNER_USERNAME:-}"
  fi
  _username_derived=""
  if [ -z "$OWNER_USERNAME" ]; then
    OWNER_USERNAME=$(owner_username_from_email "$ADMIN_EMAIL")
    [ -n "$OWNER_USERNAME" ] || OWNER_USERNAME="owner"
    _username_derived="1"
  fi
  OWNER_USERNAME=$(printf '%s' "$OWNER_USERNAME" | tr '[:upper:]' '[:lower:]' | sed 's/[^a-z0-9._-]/-/g; s/^[.-]*//; s/[.-]*$//; s/--*/-/g' | cut -c1-32)
  [ -n "$OWNER_USERNAME" ] || die "Login username cannot be empty."
  if [ -n "$_username_derived" ] && can_prompt; then
    info "$(t username_notice "$OWNER_USERNAME")"
  fi
  BOOTSTRAP_OWNER="true"
}

# --- Mode resolution ------------------------------------------------------------

INSTALL_MODE=$(printf '%s' "${STACKKIT_INSTALL_MODE:-}" | tr '[:upper:]' '[:lower:]')
case "$INSTALL_MODE" in
  quick) warn "STACKKIT_INSTALL_MODE=quick selected; using auto."; INSTALL_MODE="auto" ;;
  wizard|detailed) warn "STACKKIT_INSTALL_MODE=$INSTALL_MODE selected; using expert."; INSTALL_MODE="expert" ;;
  auto|guided|expert|"") ;;
  *) die "Unsupported STACKKIT_INSTALL_MODE '$INSTALL_MODE'. Expected auto, guided, or expert." ;;
esac

if [ -z "$INSTALL_MODE" ]; then
  INSTALL_MODE="auto"
fi
info "$(t mode_label): $INSTALL_MODE"

ADMIN_EMAIL=""
OWNER_USERNAME=""
BOOTSTRAP_OWNER=""

# --- Decision collection --------------------------------------------------------
# Environment-provided values are never re-asked in any mode.

HOMELAB_DIR_SET="${HOMELAB_DIR:+1}"
HOMELAB_DIR="${HOMELAB_DIR:-$HOME/my-homelab}"
info "$(t workspace_label): $HOMELAB_DIR"
# Nothing is written for a workspace that does not tell where it lives.
if [ -f "$HOMELAB_DIR/stack-spec.yaml" ] && [ -z "$(workspace_spec_domain "$HOMELAB_DIR/stack-spec.yaml")" ]; then
  die "$(t resume_conflict_unparsed)"
fi
installer_workspace_begin

LOCAL_ONLY=0
if [ "$CLI_LOCAL_ONLY" = "1" ]; then
  LOCAL_ONLY=1
  STACKKIT_LOCAL_ONLY=1
  export STACKKIT_LOCAL_ONLY
else
  _raw_local_only=$(printf '%s' "${STACKKIT_LOCAL_ONLY:-}" | tr '[:upper:]' '[:lower:]')
  case "$_raw_local_only" in
    ""|0|false|no) LOCAL_ONLY=0 ;;
    1|true|yes) LOCAL_ONLY=1 ;;
    *) die "Unsupported STACKKIT_LOCAL_ONLY '${STACKKIT_LOCAL_ONLY:-}'. Expected 0 or 1." ;;
  esac
fi

SIGN_IN_ORIGIN="${STACKKIT_SIGN_IN_ORIGIN:-}"

RESUME_EXISTING=0
RESUME_INCOMPLETE=0
if workspace_has_deployment_intent; then
  RESUME_EXISTING=1
  if workspace_apply_incomplete; then
    RESUME_INCOMPLETE=1
    warn "Workspace $HOMELAB_DIR has a previous incomplete install; preparing the host and resuming apply."
  else
    warn "Workspace $HOMELAB_DIR already has StackKits intent; skipping init and resuming apply."
  fi
  if workspace_needs_owner_identity; then
    warn "Workspace owner is not a real account yet; email and use cases are required before install."
  fi
fi

DOMAIN_VALUE="${DOMAIN:-}"
# Domain and kit placement are decided after the CLI is installed so we can
# observe whether this host is a home network or a public server.

STACK_NAME="${STACKKIT_NAME:-}"
USE_CASES="${STACKKIT_USE_CASES:-}"

if [ "$INSTALL_MODE" = "expert" ]; then
  if [ -z "${STACKKIT_NAME:-}" ]; then
    _default_name=$(basename "$HOMELAB_DIR")
    info "$(t stack_name_label): $_default_name"
  fi
fi

[ "$USE_CASES" = "none" ] && USE_CASES=""

# Legacy v0.6 knobs: accepted for compatibility, no longer part of native v2 init.
if [ -n "${STACKKIT_MODE:-}" ]; then
  warn "STACKKIT_MODE is a retired v0.6 knob; native v2 install mode is CUE-owned (ignored)."
fi
if [ -n "${STACKKIT_SERVICE_PROFILE:-}" ]; then
  warn "STACKKIT_SERVICE_PROFILE is a retired v0.6 knob; select use cases instead (ignored)."
fi

configure_stackkit_server_image() {
  if [ -n "${STACKKIT_SERVER_IMAGE:-}" ]; then
    ok "  StackKit API image: $STACKKIT_SERVER_IMAGE"
    export STACKKIT_SERVER_IMAGE
    return 0
  fi

  if ! command -v stackkit-server >/dev/null 2>&1; then
    warn "stackkit-server binary not installed; falling back to the configured registry image."
    return 0
  fi

  DOCKER_CMD="docker"
  if ! docker info >/dev/null 2>&1; then
    if [ "${STACKKIT_RUN:-}" = "sg" ] && sg docker -c "docker info" >/dev/null 2>&1; then
      DOCKER_CMD="sg"
    elif command -v sudo >/dev/null 2>&1 && sudo -n docker info >/dev/null 2>&1; then
      DOCKER_CMD="sudo -n docker"
    else
      warn "Docker is not reachable for local stackkit-server image build; falling back to the configured registry image."
      return 0
    fi
  fi

  STACKKIT_SERVER_LOCAL_IMAGE="${STACKKIT_SERVER_LOCAL_IMAGE:-stackkit-server:local}"
  STACKKIT_SERVER_IMAGE_DIR=$(mktemp -d 2>/dev/null || mktemp -d -t stackkit-server-image)

  cp "$(command -v stackkit-server)" "$STACKKIT_SERVER_IMAGE_DIR/stackkit-server"
  chmod +x "$STACKKIT_SERVER_IMAGE_DIR/stackkit-server" 2>/dev/null || true

  STACKKIT_SERVER_CA_CERTS=""
  for STACKKIT_SERVER_CA_CANDIDATE in \
    /etc/ssl/certs/ca-certificates.crt \
    /etc/pki/tls/certs/ca-bundle.crt \
    /etc/ssl/ca-bundle.pem \
    /etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem; do
    if [ -r "$STACKKIT_SERVER_CA_CANDIDATE" ]; then
      cp "$STACKKIT_SERVER_CA_CANDIDATE" "$STACKKIT_SERVER_IMAGE_DIR/ca-certificates.crt"
      STACKKIT_SERVER_CA_CERTS=1
      break
    fi
  done
  if [ -z "$STACKKIT_SERVER_CA_CERTS" ]; then
    warn "Host CA bundle not found; local stackkit-server image will use an empty CA bundle."
    : > "$STACKKIT_SERVER_IMAGE_DIR/ca-certificates.crt"
  fi
  mkdir -p "$STACKKIT_SERVER_IMAGE_DIR/tmp" "$STACKKIT_SERVER_IMAGE_DIR/var/tmp"
  : > "$STACKKIT_SERVER_IMAGE_DIR/tmp/.keep"
  : > "$STACKKIT_SERVER_IMAGE_DIR/var/tmp/.keep"

  cat > "$STACKKIT_SERVER_IMAGE_DIR/Dockerfile" <<'EOF'
FROM scratch
COPY ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY tmp /tmp
COPY var /var
COPY stackkit-server /usr/local/bin/stackkit-server
ENV SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt
ENTRYPOINT ["/usr/local/bin/stackkit-server"]
EOF

  info "Building local stackkit-server image ($STACKKIT_SERVER_LOCAL_IMAGE)"
  if [ "$DOCKER_CMD" = "sg" ]; then
    sg docker -c "docker build -q -t $STACKKIT_SERVER_LOCAL_IMAGE $STACKKIT_SERVER_IMAGE_DIR" >/dev/null       || die "Local stackkit-server image build failed. Set STACKKIT_SERVER_IMAGE to a reachable image and retry."
  elif ! $DOCKER_CMD build -q -t "$STACKKIT_SERVER_LOCAL_IMAGE" "$STACKKIT_SERVER_IMAGE_DIR" >/dev/null; then
    die "Local stackkit-server image build failed. Set STACKKIT_SERVER_IMAGE to a reachable image and retry."
  fi
  rm -rf "$STACKKIT_SERVER_IMAGE_DIR"
  STACKKIT_SERVER_IMAGE_DIR=""
  STACKKIT_SERVER_IMAGE="$STACKKIT_SERVER_LOCAL_IMAGE"
  export STACKKIT_SERVER_IMAGE
  ok "  StackKit API image: $STACKKIT_SERVER_IMAGE"
}

stop_on_hypervisor_host
if [ "$RESUME_EXISTING" = "1" ]; then
  _pre_existing_domain=$(workspace_spec_domain "$HOMELAB_DIR/stack-spec.yaml")
  _pre_existing_domain_lower=$(printf '%s' "$_pre_existing_domain" | tr '[:upper:]' '[:lower:]' | sed 's/\.$//')
  _pre_req_domain_lower=$(printf '%s' "$DOMAIN_VALUE" | tr '[:upper:]' '[:lower:]' | sed 's/\.$//')
  if [ "$LOCAL_ONLY" = "1" ]; then
    if [ -z "$_pre_existing_domain_lower" ]; then
      die "$(t resume_conflict_unparsed)"
    fi
    if [ "$_pre_existing_domain_lower" != "lab.home" ]; then
      die "$(t resume_conflict_local_only "$_pre_existing_domain")"
    fi
  fi
  if [ -n "$_pre_req_domain_lower" ]; then
    if [ -z "$_pre_existing_domain_lower" ]; then
      die "$(t resume_conflict_unparsed)"
    fi
    if [ "$_pre_req_domain_lower" != "$_pre_existing_domain_lower" ]; then
      die "$(t resume_conflict_domain "$_pre_existing_domain" "$DOMAIN_VALUE")"
    fi
  fi
fi
installer_save_inputs

# --- Step 1: Install CLI + basement-kit definitions -------------------------------

info "Step 1/5 -- Installing stackkit CLI + basement-kit"
installer_phase install-cli
STACKKIT_INSTALL_URL="${STACKKIT_INSTALL_URL:-https://install.stackkit.cc}"
installer_ensure_release_kit basement-kit "$STACKKIT_INSTALL_URL" || exit 1
ok "  stackkit $(stackkit version 2>/dev/null | head -1) installed"

SELECTED_KIT="basement-kit"
read_host_environment
info "Detected network: $DETECTED_ENV"

PLACEMENT=$(kit_placement) || exit 2
_existing_kit=$(workspace_spec_kit "$HOMELAB_DIR/stack-spec.yaml")
if [ "$RESUME_EXISTING" = "1" ]; then
  # Saved intent wins over network detection. A rerun is never a kit migration
  # and never authorization to remove the existing applications or data.
  case "$_existing_kit" in
    basement-kit) PLACEMENT="home" ;;
    cloud-kit)
      info "Keeping the saved Cloud Kit intent; continuing with its installer."
      export STACKKIT_PLACEMENT=cloud
      installer_phase handoff-cloud
      installer_run_entry "${STACKKIT_CLOUD_INSTALL_URL:-https://cloud.stackkit.cc}"
      exit $?
      ;;
    *) die "Cannot resume this workspace through the Basement installer; use the installer for its saved kit. Guide: https://docs.kombify.io/guides/stackkits/troubleshooting" ;;
  esac
  _existing_domain=$(workspace_spec_domain "$HOMELAB_DIR/stack-spec.yaml")
  _existing_domain_lower=$(printf '%s' "$_existing_domain" | tr '[:upper:]' '[:lower:]' | sed 's/\.$//')
  _req_domain_lower=$(printf '%s' "$DOMAIN_VALUE" | tr '[:upper:]' '[:lower:]' | sed 's/\.$//')
  if [ "$LOCAL_ONLY" = "1" ]; then
    if [ -z "$_existing_domain_lower" ]; then
      die "$(t resume_conflict_unparsed)"
    fi
    if [ "$_existing_domain_lower" != "lab.home" ]; then
      die "$(t resume_conflict_local_only "$_existing_domain")"
    fi
  fi
  if [ -n "$_req_domain_lower" ]; then
    if [ -z "$_existing_domain_lower" ]; then
      die "$(t resume_conflict_unparsed)"
    fi
    if [ "$_req_domain_lower" != "$_existing_domain_lower" ]; then
      die "$(t resume_conflict_domain "$_existing_domain" "$DOMAIN_VALUE")"
    fi
  fi
fi

if [ "$RESUME_EXISTING" != "1" ]; then
  if [ "$LOCAL_ONLY" = "1" ]; then
    if [ "$PLACEMENT" = "cloud" ]; then
      die "$(t local_only_cloud_kit)"
    fi
    case "$DETECTED_ENV" in
      vps|cloud) die "$(t local_only_public_server)" ;;
    esac
  fi
  installer_require_vps_opt_in "$DOMAIN_VALUE" || exit 1
  if [ "$PLACEMENT" = "cloud" ]; then
    SELECTED_KIT="cloud-kit"
    export STACKKIT_PLACEMENT=cloud
    if [ -z "$HOMELAB_DIR_SET" ]; then
      if [ "$RESUME_EXISTING" != "1" ]; then
        HOMELAB_DIR="$HOME/my-cloud-homelab"
        installer_workspace_begin
      fi
    fi
    info "Using Cloud Kit on this host"
    STACKKIT_NO_BANNER=1 installer_run_entry "$STACKKIT_INSTALL_URL" cloud-kit
    if workspace_has_deployment_intent; then
      info "Preparing Cloud execution-channel access for this host"
      prepare_cloud_install_host || die "Could not prepare this host for Cloud Kit apply. Run the installer again as root on this VPS."
      ok "  Cloud execution-channel account is ready"
    fi
    case "$DOMAIN_VALUE" in
      ""|home|lab.home|home.localhost|homelab|stack.home|home.lab|home.kombify)
        DOMAIN_VALUE=""
        ;;
    esac
  fi

  # Collect owner email before managed-address enrollment so Me registration
  # uses the same email without asking twice and resume keeps it in the journal.
  collect_owner_identity
  installer_save_inputs

  if [ "$SELECTED_KIT" = "cloud-kit" ]; then
    if [ -z "$DOMAIN_VALUE" ]; then
      resolve_managed_address_parent required
      DOMAIN_VALUE="$STACKKIT_MANAGED_DOMAIN"
      info "$(t domain_public_notice "$STACKKIT_MANAGED_DOMAIN")"
    fi
  else
    _domain_lower=$(printf '%s' "$DOMAIN_VALUE" | tr '[:upper:]' '[:lower:]')
    if [ "$LOCAL_ONLY" = "1" ] && [ -n "$_domain_lower" ] && [ "$_domain_lower" != "lab.home" ]; then
      die "$(t local_only_domain_conflict "$DOMAIN_VALUE")"
    fi
    if [ "$LOCAL_ONLY" = "1" ] || [ "$_domain_lower" = "lab.home" ]; then
      LOCAL_ONLY=1
      DOMAIN_VALUE="lab.home"
      # Never leave a previous Me registration behind on a local-only run
      # (zero outbound calls).
      if [ -f "$HOMELAB_DIR/.stackkit/custody/kombify-me/registration.json" ]; then
        warn "Removed the saved local kombify Me registration for local-only mode without contacting kombify Me; any previously allocated address stays reserved until retired by email."
      fi
      rm -f "$HOMELAB_DIR/.stackkit/custody/kombify-me/registration.json" "$HOMELAB_DIR/.stackkit/custody/kombify-me/enrollment-ed25519.key"
      info "$(t domain_private_notice)"
    elif [ -z "$DOMAIN_VALUE" ]; then
      resolve_managed_address_parent required
      if ! stackkit reach registration --help 2>&1 | grep -qw enroll; then
        die "$(t cli_too_old_managed)"
      fi
      _enroll_name="${STACK_NAME:-$(basename "$HOMELAB_DIR")}"
      _managed_domain_re=$(printf '%s' "$STACKKIT_MANAGED_DOMAIN" | sed 's/\./\\./g')
      if can_prompt; then
        info "$(t domain_enrolling_notice)"
        DOMAIN_VALUE=$(cd "$HOMELAB_DIR" && stackkit reach registration enroll --email "$ADMIN_EMAIL" --name "$_enroll_name" --wait) || exit 1
      else
        DOMAIN_VALUE=$(cd "$HOMELAB_DIR" && stackkit reach registration enroll --email "$ADMIN_EMAIL" --name "$_enroll_name" --non-interactive) || exit 1
      fi
      case "$DOMAIN_VALUE" in
        *[!a-z0-9.-]*) die "$(t invalid_managed_domain "$STACKKIT_MANAGED_DOMAIN")" ;;
      esac
      printf '%s\n' "$DOMAIN_VALUE" | grep -Eq "^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\\.${_managed_domain_re}\$" || die "$(t invalid_managed_domain "$STACKKIT_MANAGED_DOMAIN")"
      info "$(t domain_reserved_notice)"
    fi
  fi
fi

pick_use_cases() {
  if [ "$RESUME_EXISTING" = "1" ] && ! workspace_needs_owner_identity; then
    return 0
  fi
  if [ "${STACKKIT_USE_CASES+x}" = "x" ]; then
    USE_CASES="${STACKKIT_USE_CASES}"
    [ "$USE_CASES" = "none" ] && USE_CASES=""
    return 0
  fi
  if can_prompt && command -v stackkit >/dev/null 2>&1 && stackkit use-cases pick --help >/dev/null 2>&1; then
    info "$(t use_cases_notice)"
    USE_CASES=$(stackkit use-cases pick --print </dev/tty) || die "Use-case selection canceled"
    USE_CASES=$(printf '%s\n' "$USE_CASES" | tr -d '\r' | tail -n 1)
  elif can_prompt; then
    die "$(t use_cases_required)"
  else
    USE_CASES="files,photos,vault"
  fi
}

# --- Step 2: Initialize selected kit ----------------------------------------------

if [ "$RESUME_EXISTING" != "1" ] || workspace_needs_owner_identity; then
  collect_owner_identity
fi
pick_use_cases
info "Step 2/5 -- Initializing $SELECTED_KIT"
installer_phase init
mkdir -p "$HOMELAB_DIR"
cd "$HOMELAB_DIR"

if [ "$RESUME_EXISTING" = "1" ] && ! workspace_needs_owner_identity; then
  stackkit validate
  ok "  existing workspace validated in $HOMELAB_DIR"
  if [ "$RESUME_INCOMPLETE" = "1" ] && [ "$SELECTED_KIT" = "cloud-kit" ]; then
    prepare_cloud_install_host || die "Could not prepare this host for Cloud Kit apply. Run the installer again as root on this VPS."
    ok "  host prepared for Cloud Kit apply"
  fi
else
  collect_owner_identity
  installer_save_intent
  set_aside_previous_spec
  # Materialize the release catalog defaults as explicit native intent.
  # Existing workspaces above keep their persisted alternatives and adapters.
  set -- init "$SELECTED_KIT" --catalog-defaults --non-interactive --owner-source=local
  if [ "$LOCAL_ONLY" = "1" ]; then
    if stackkit init --help 2>&1 | grep -q -- '--local-only'; then
      set -- "$@" --local-only
    else
      set -- "$@" --domain lab.home
    fi
  elif [ -n "$DOMAIN_VALUE" ]; then
    set -- "$@" --domain "$DOMAIN_VALUE"
  fi
  if [ -n "$SIGN_IN_ORIGIN" ]; then
    set -- "$@" --sign-in-origin "$SIGN_IN_ORIGIN"
  fi
  if [ -n "$STACK_NAME" ]; then
    set -- "$@" --name "$STACK_NAME"
  fi
  set -- "$@" --owner-email "$ADMIN_EMAIL" --owner-username "$OWNER_USERNAME"
  set -- "$@" --use-case "$USE_CASES"
  stackkit "$@"
  stackkit validate
  ok "  $SELECTED_KIT initialized and validated in $HOMELAB_DIR"
fi


# --- Step 3: Container runtime (Docker) -----------------------------------------
# `stackkit prepare` is external-host-only on the native v2 line; the local
# container runtime is bootstrapped here. `stackkit apply` would also install
# Docker, but the shell additionally activates the docker group for this
# session so non-root runs work without a re-login.

STACKKIT_RUN="direct"
run_stackkit() {
  if [ "$STACKKIT_RUN" = "sg" ]; then
    sg docker -c "stackkit $*"
  else
    stackkit "$@"
  fi
}

report_stackkit_failure() {
  err "Installation step failed ($*)."
  echo "  Re-run this installer with the same workspace ($HOMELAB_DIR) after resolving the issue above."
  echo "  Troubleshooting guide: https://docs.kombify.io/guides/stackkits/troubleshooting"
  exit 1
}

run_stackkit_step() {
  run_stackkit "$@" || report_stackkit_failure "$@"
}

# sudo is how a non-root Basement install changes the host firewall, sshd and
# fail2ban. Cloud Kit apply stays with the invoking user. An expired sudo is
# asked for again; without it the install stops here instead of applying a plan
# as the wrong user. Without apply nobody is asked, and generate can go on as
# the invoking user.
stackkit_apply_as_root() {
  [ "$(id -u)" -ne 0 ] || return 1
  [ "${SELECTED_KIT:-}" != "cloud-kit" ] || return 1
  command -v sudo >/dev/null 2>&1 || return 1
  command -v stackkit >/dev/null 2>&1 || return 1
  if [ "${STACKKIT_SKIP_APPLY:-}" = "1" ]; then
    installer_sudo_ready
    return
  fi
  installer_need_sudo || exit 1
}

# Names sudo must keep for generate, apply, reach and verify. Ubuntu 26.04 ships
# sudo-rs, which ignores bare `sudo -E` and a bare `--preserve-env` and resets
# the environment. Generate and apply then observe different host facts and
# Apply rejects the plan with binding_mismatch. Only names that are set are
# listed, plus any set `STACKKIT_*` variable. Secret values stay in the
# environment, not on the command line.
stackkit_sudo_preserve_env() {
  _sk_preserve_list=""
  _sk_env_snapshot=$(env) || _sk_env_snapshot=""
  for _sk_env_name in \
    HOME PATH TMPDIR USER LOGNAME \
    DOCKER_HOST DOCKER_CONTEXT DOCKER_CONFIG DOCKER_TLS_VERIFY DOCKER_CERT_PATH \
    XDG_CONFIG_HOME XDG_RUNTIME_DIR \
    http_proxy https_proxy HTTP_PROXY HTTPS_PROXY no_proxy NO_PROXY ALL_PROXY
  do
    if printf '%s\n' "$_sk_env_snapshot" | grep -q "^${_sk_env_name}="; then
      if [ -z "$_sk_preserve_list" ]; then
        _sk_preserve_list="$_sk_env_name"
      else
        _sk_preserve_list="${_sk_preserve_list},${_sk_env_name}"
      fi
    fi
  done
  for _sk_env_name in $(printf '%s\n' "$_sk_env_snapshot" | sed -n 's/^\(STACKKIT_[A-Za-z0-9_]*\)=.*/\1/p' | sort -u); do
    if [ -z "$_sk_preserve_list" ]; then
      _sk_preserve_list="$_sk_env_name"
    else
      _sk_preserve_list="${_sk_preserve_list},${_sk_env_name}"
    fi
  done
  printf '%s' "$_sk_preserve_list"
}

# Run one stackkit command as root when sudo exists, then give
# the workspace files back to the invoking user. The script itself stays that
# user. Generate uses this whenever apply will, so both resolutions are the
# same uid and the same preserved environment. Explicit `env HOME=... PATH=...`
# also survives sudoers `secure_path`, which overrides `--preserve-env=PATH`.
run_privileged_stackkit() {
  if ! stackkit_apply_as_root; then
    run_stackkit "$@"
    return
  fi
  _sk_bin=$(command -v stackkit 2>/dev/null)
  _sk_preserve=$(stackkit_sudo_preserve_env)
  _rc=0
  if [ -n "$_sk_preserve" ]; then
    sudo --preserve-env="$_sk_preserve" env "HOME=$HOME" "PATH=$PATH" "$_sk_bin" "$@" || _rc=$?
  else
    sudo env "HOME=$HOME" "PATH=$PATH" "$_sk_bin" "$@" || _rc=$?
  fi
  # Only what root created goes back. A file owned by a service account, such
  # as the remote-access connector's owner-only token, stays with that account,
  # or the service cannot read it at its next start. GNU chown walks through
  # open directories and checks the owner of the entry it changes; find is only
  # for a chown without --from. A long apply can outlast sudo's memory.
  if ! installer_need_sudo; then
    [ "$_rc" -ne 0 ] || exit 1
    return "$_rc"
  fi
  if chown --from=0 --version >/dev/null 2>&1; then
    sudo ${STACKKIT_SKIP_APPLY:+-n} chown -Rh --from=0 "$(id -un):$(id -gn)" "$PWD" >/dev/null 2>&1 || true
  else
    sudo ${STACKKIT_SKIP_APPLY:+-n} find "$PWD" -user 0 -exec chown -h "$(id -un):$(id -gn)" {} + >/dev/null 2>&1 || true
  fi
  return "$_rc"
}

ensure_docker() {
  if [ "${STACKKIT_SKIP_DOCKER_BOOTSTRAP:-}" = "1" ]; then
    warn "Docker bootstrap skipped (STACKKIT_SKIP_DOCKER_BOOTSTRAP=1)."
    return 0
  fi
  if docker info >/dev/null 2>&1; then
    ok "  Docker is ready"
    return 0
  fi
  if ! command -v docker >/dev/null 2>&1; then
    info "Installing Docker (get.docker.com)"
    if [ "$(id -u)" -eq 0 ]; then
      curl -fsSL https://get.docker.com | sh || die "Docker installation failed."
    else
      installer_need_sudo || exit 1
      curl -fsSL https://get.docker.com | sudo sh || die "Docker installation failed."
    fi
  fi
  if [ "$(id -u)" -eq 0 ]; then
    systemctl enable --now docker >/dev/null 2>&1 || true
  else
    sudo systemctl enable --now docker >/dev/null 2>&1 || true
  fi
  if docker info >/dev/null 2>&1; then
    ok "  Docker is ready"
    return 0
  fi
  if [ "$(id -u)" -ne 0 ]; then
    sudo usermod -aG docker "$(id -un)" 2>/dev/null || true
    if sg docker -c "docker info" >/dev/null 2>&1; then
      STACKKIT_RUN="sg"
      ok "  Docker is ready (docker group activated for this session; new shells have it permanently)"
      return 0
    fi
  fi
  die "Docker is installed but not reachable. Start the Docker service or sign in again so Docker group access takes effect, then re-run this installer. Help: https://docs.kombify.io/guides/stackkits/troubleshooting"
}

# provision_storage_roots: the Core host-bootstrap executor creates the
# spec-declared storage roots (0750) and runs as the invoking user; on
# non-root installs the parents under /opt etc. need root once. Pre-create
# them with the invoking user as owner so apply stays user-land.
provision_storage_roots() {
  [ -f "$HOMELAB_DIR/stack-spec.yaml" ] || return 0
  _roots=$(grep -o '"storage":{[^}]*}' "$HOMELAB_DIR/stack-spec.yaml" | grep -o '"/[^"]*"' | tr -d '"' || true)
  for _root in $_roots; do
    case "$_root" in
      /opt/*|/srv/*|/mnt/*|/media/*|/var/lib/stackkits/*) ;;
      *) continue ;;
    esac
    if [ "$(id -u)" -eq 0 ]; then
      install -d -m 0750 "$_root"
    else
      installer_need_sudo || exit 1
      sudo install -d -m 0750 -o "$(id -un)" -g "$(id -gn)" "$_root"
    fi
  done
}

info "Step 3/5 -- Preparing container runtime (Docker)"
installer_phase prepare-runtime
ensure_docker
provision_storage_roots
ok "  System ready"

# --- Step 4: Local stackkit-server image ---------------------------------------

info "Step 4/5 -- Configuring stackkit-server image"
installer_phase prepare-image
configure_stackkit_server_image

# Cloudflare DNS credentials for custom public domains stay environment-driven.
if [ -z "${STACKKIT_DNS_TOKEN:-}" ] && [ -n "${CLOUDFLARE_API_TOKEN:-}" ]; then
  export STACKKIT_DNS_TOKEN="$CLOUDFLARE_API_TOKEN"
fi
if [ -z "${STACKKIT_DNS_EMAIL:-}" ] && [ -n "${CLOUDFLARE_EMAIL:-}" ]; then
  export STACKKIT_DNS_EMAIL="$CLOUDFLARE_EMAIL"
fi

# --- Step 5: Generate + Deploy ------------------------------------------------

info "Step 5/5 -- Deploying homelab stack"
installer_phase host-preflight

# Read-only host admission first: naming an unusable device here costs seconds,
# while discovering it during Apply costs a half-mutated host.
#
# This script is served from the website and installs whichever CLI release is
# current, which may predate the admission command. Ask before calling it, so an
# older CLI simply skips the step instead of printing an unknown-command error.
PREFLIGHT_STATUS=0
set +e
if run_stackkit host preflight --help >/dev/null 2>&1; then
  run_stackkit host preflight
  PREFLIGHT_STATUS=$?
fi
set -e

# Undoable host fixes, unattended mode only.
#
# These are the fixes that carry no decision: bounded container logs, and swap
# on a host that has none. Both are reversible, neither needs a reboot or a
# credential, and each keeps a backup of what it replaced. Anything that does
# need one of those stays advice the preflight output already printed.
#
# Set STACKKIT_REMEDIATE=0 to opt out. A failure here never stops the install:
# the finding it targets was a warning, and refusing to install because an
# optional improvement did not take is the failure this admission exists to
# remove, not to cause.
if [ "$INSTALL_MODE" = "auto" ] && [ "${STACKKIT_REMEDIATE:-1}" != "0" ]; then
  set +e
  if run_stackkit host remediate --help >/dev/null 2>&1; then
    STACKKIT_BIN="$(command -v stackkit 2>/dev/null)"
    if [ "$(id -u)" -eq 0 ]; then
      stackkit host remediate --auto-reversible --yes
    elif [ -n "$STACKKIT_BIN" ] && installer_sudo_ready; then
      sudo "$STACKKIT_BIN" host remediate --auto-reversible --yes
    fi
    run_stackkit host preflight
    PREFLIGHT_STATUS=$?
  fi
  set -e
fi

if [ "$PREFLIGHT_STATUS" -eq 3 ]; then
  echo ""
  err "This host cannot run the StackKit; nothing was applied."
  echo ""
  echo "  Resolve the host requirements reported above on this server, then re-run this installer."
  echo "  Guide: https://docs.kombify.io/guides/stackkits/before-you-start"
  echo ""
  exit 3
fi

# Always resolve the plan for this host as it is now. A plan kept from an
# earlier run predates the host preparation above (Docker, storage roots) or
# the CLI just installed, and Apply rejects it as a binding mismatch. The
# resolution is deterministic, so an unchanged host yields the same plan and
# the apply journal still resumes what already succeeded.
info "Preparing deployment artifacts (stackkit generate)"
installer_phase generate
info "This can take a minute with little extra CLI output"
# Apply below runs as root when sudo exists. Resolve the plan as
# that same root. A user-side plan does not match a root apply: host facts such
# as device nodes differ by uid, and Ubuntu 26.04 sudo-rs drops the environment
# bare `sudo -E` used to keep. Apply then fails with binding_mismatch.
if stackkit_apply_as_root; then
  info "Resolving the plan as root, matching the apply that follows"
  run_privileged_stackkit generate || report_stackkit_failure generate
else
  run_stackkit_step generate
fi
ok "Deployment artifacts are ready"

if [ "${STACKKIT_SKIP_APPLY:-}" = "1" ]; then
  echo ""
  ok "$(t deploy_skip_notice)"
  installer_journal_write state prepared
  echo "  Deployment intent is saved in $HOMELAB_DIR."
  echo "  Re-run this installer without skipping apply when ready to deploy."
  echo "  Guide: https://docs.kombify.io/stackkits/install-in-10-minutes"
  echo ""
  exit 0
fi
info "$(t deploy_notice)"

# One Apply. The canonical ResolvedPlan owns execution order across core
# services and applications, so there is no separate platform-app stage to
# sequence from here; the previous "phase 1/2 then 2/2" pair issued the same
# full Apply twice, which only doubled the exposure to a transient failure.
#
# set -eu would abort this script mid-install on any non-zero exit, leaving the
# operator without a summary or a next step. Capture the status instead and end
# with something actionable.
info "Installing services (stackkit apply)"
installer_phase apply
info "Image download and health waits can take several minutes with little extra output"
if [ "${SELECTED_KIT:-}" = "cloud-kit" ]; then
  prepare_cloud_install_host || die "Could not prepare this host for Cloud Kit apply. Run the installer again as root on this VPS."
fi
set +e
if [ "${SELECTED_KIT:-}" = "cloud-kit" ]; then
  _ssh_user=$(execution_channel_username_from_workspace)
  warn "This apply hardens SSH on this host: root login is disabled and password"
  echo "  authentication is turned off. Keep this session open. Afterwards log in as"
  echo "  ${_ssh_user}:  ssh ${_ssh_user}@<this host>"
  _exec_key="$(cloud_execution_channel_key_dir)/id_ed25519"
  if [ -f "$_exec_key" ]; then
    echo "  If this host had no SSH key, use the workspace key:"
    echo "    ssh -i $_exec_key ${_ssh_user}@<this host>"
  fi
  echo ""
fi
# Apply configures the host firewall, sshd and fail2ban, which only root can
# read and change. A non-root run fails there after the port preflight, so hand
# the one Apply to root when sudo exists. run_privileged_stackkit
# keeps the environment named above and gives the workspace files back.
if [ "$(id -u)" -ne 0 ] && [ "${SELECTED_KIT:-}" != "cloud-kit" ]; then
  if stackkit_apply_as_root; then
    info "Applying as root through sudo (host firewall, sshd and fail2ban need it)"
    run_privileged_stackkit apply --auto-approve
    APPLY_STATUS=$?
  else
    warn "Apply configures the host firewall, SSH hardening and fail2ban, which require administrator privileges."
    echo "  This server has no sudo. If this step fails, re-run this installer as root."
    echo "  Guide: https://docs.kombify.io/stackkits/install-in-10-minutes"
    run_stackkit apply --auto-approve
    APPLY_STATUS=$?
  fi
else
  run_stackkit apply --auto-approve
  APPLY_STATUS=$?
fi
set -e

if [ "$APPLY_STATUS" -eq 3 ]; then
  echo ""
  err "This host cannot run the StackKit."
  echo ""
  echo "  The findings above are from host admission; nothing was applied."
  echo "  Resolve the reported host requirements on this server, then re-run this installer."
  echo "  Guide: https://docs.kombify.io/guides/stackkits/before-you-start"
  echo ""
  exit 3
fi

if [ "$APPLY_STATUS" -ne 0 ]; then
  echo ""
  err "The rollout did not complete."
  echo ""
  echo "  Resolve the error reported above, then re-run this installer with the same workspace ($HOMELAB_DIR)."
  echo "  Re-running is safe: it keeps everything that already succeeded and converges the same plan."
  echo "  Troubleshooting guide: https://docs.kombify.io/guides/stackkits/troubleshooting"
  echo ""
  exit "$APPLY_STATUS"
fi

# Best effort: let this server re-bind itself after it is moved to another
# network. Apply already enables the watcher on root systemd hosts; this covers
# the remaining cases and must never fail the install.
run_stackkit network watch enable >/dev/null 2>&1 || true

DOMAIN_EFFECTIVE=$(workspace_spec_domain "$HOMELAB_DIR/stack-spec.yaml")
[ -n "$DOMAIN_EFFECTIVE" ] || die "Could not determine the applied homelab domain from $HOMELAB_DIR/stack-spec.yaml."

parse_edge_tls_timeout() {
  _raw="${STACKKIT_EDGE_TLS_TIMEOUT:-240}"
  case "$_raw" in
    ''|*[!0-9]*)
      die "$(t https_timeout_invalid "$_raw")"
      ;;
  esac
  # Strip leading zeros so values like "08" are valid decimal in POSIX $((...)).
  _norm=$(printf '%s' "$_raw" | sed 's/^0*//')
  if [ -z "$_norm" ]; then
    die "$(t https_timeout_invalid "$_raw")"
  fi
  printf '%s' "$_norm"
}

wait_for_verified_https() {
  _probe_url="$1"
  _expect_body="$2"
  _deadline="$3"
  _last_diag="no response yet"
  while :; do
    _now=$(date +%s)
    _remaining=$((_deadline - _now))
    if [ "$_remaining" -le 0 ]; then
      break
    fi
    _curl_max=10
    if [ "$_remaining" -lt "$_curl_max" ]; then
      _curl_max="$_remaining"
    fi
    _body_file=$(mktemp 2>/dev/null || mktemp -t stackkit-https-body)
    _err_file=$(mktemp 2>/dev/null || mktemp -t stackkit-https-err)
    set +e
    _http_code=$(curl -sS --max-time "$_curl_max" -o "$_body_file" --write-out '%{http_code}' "$_probe_url" 2>"$_err_file")
    _curl_rc=$?
    set -e
    _curl_err=$(tr '\r\n' ' ' < "$_err_file" | cut -c1-160)
    if [ "$_curl_rc" -eq 0 ]; then
      if [ "$_http_code" = "200" ]; then
        if [ -z "$_expect_body" ] || grep -Fq "$_expect_body" "$_body_file"; then
          rm -f "$_body_file" "$_err_file"
          return 0
        fi
        _last_diag="HTTP 200 without expected homelab response body"
      else
        _last_diag="HTTP ${_http_code}"
      fi
    else
      if [ -n "$_curl_err" ]; then
        _last_diag="curl exit ${_curl_rc}: ${_curl_err}"
      else
        _last_diag="curl exit ${_curl_rc}"
      fi
    fi
    rm -f "$_body_file" "$_err_file"
    _now=$(date +%s)
    _remaining=$((_deadline - _now))
    if [ "$_remaining" -le 0 ]; then
      break
    fi
    _sleep_for=5
    if [ "$_remaining" -lt "$_sleep_for" ]; then
      _sleep_for="$_remaining"
    fi
    sleep "$_sleep_for"
  done
  HTTPS_LAST_DIAG="$_last_diag"
  return 1
}

# Extract a string field from the "data" object of stackkit.command-result/v1 JSON.
json_data_string_field() {
  _json_input="$1"
  _field="$2"
  printf '%s' "$_json_input" | tr -d '\r\n' | sed -E 's/.*"data"[[:space:]]*:[[:space:]]*\{//' | grep -o "\"${_field}\"[[:space:]]*:[[:space:]]*\"[^\"]*\"" | head -1 | sed -E 's/.*:[[:space:]]*"([^"]*)"/\1/' || true
}

# What the Owner decided about the way in from outside: "off" when it was
# switched off, "own" for a tunnel that is not kombify Me's, otherwise nothing.
REACH_CHOICE=""
REACH_ENABLE_COMMAND="sudo stackkit reach enable --kombify-me"
owner_reach_choice() {
  _reach_json=$(run_privileged_stackkit reach status --json) || return 1
  case "$(printf '%s' "$_reach_json" | tr -d '\r\n\t ')" in
    *'"mode":"owner-token"'*|*'"mode":"wallet-item"'*) printf own ;;
    *'"switchedOff":true'*) printf off ;;
  esac
}

# For a managed remote-access homelab (not local-only), enable tunnel-mode reach
# and wait until the homelab itself answers over verified HTTPS before finishing.
if [ "${SELECTED_KIT:-}" = "basement-kit" ] && [ "$LOCAL_ONLY" != "1" ] && [ "$DOMAIN_EFFECTIVE" != "lab.home" ]; then
  if ! resolve_managed_address_parent optional; then
    if [ -f "$HOMELAB_DIR/.stackkit/custody/kombify-me/registration.json" ]; then
      die "$(t cli_too_old_managed)"
    fi
  fi
  if [ -n "${STACKKIT_MANAGED_DOMAIN:-}" ]; then
    case "$DOMAIN_EFFECTIVE" in
      *."$STACKKIT_MANAGED_DOMAIN")
        REACH_CHOICE=$(owner_reach_choice) || { err "$(t reach_failed)"; exit 1; }
        ;;
    esac
    case "$REACH_CHOICE:$DOMAIN_EFFECTIVE" in
      off:*) info "$(t reach_left_off "$REACH_ENABLE_COMMAND")" ;;
      own:*) info "$(t reach_own_tunnel)" ;;
      *."$STACKKIT_MANAGED_DOMAIN")
        info "$(t reach_enabling)"
        installer_phase reach-enable
        if ! run_privileged_stackkit reach enable --kombify-me; then
          err "$(t reach_failed)"
          exit 1
        fi
        ok "  $(t reach_running)"
        installer_phase wait-edge-tls
        _edge_hub_base="https://base.${DOMAIN_EFFECTIVE}"
        _edge_signin_base="https://id.${DOMAIN_EFFECTIVE}"
        if [ -f "$HOMELAB_DIR/.stackkit/access.json" ]; then
          _acc_hub=$(grep -o '"hubUrl"[[:space:]]*:[[:space:]]*"[^"]*"' "$HOMELAB_DIR/.stackkit/access.json" | head -1 | sed -E 's/.*:[[:space:]]*"([^"]+)"/\1/' || true)
          [ -n "$_acc_hub" ] && _edge_hub_base="$_acc_hub"
          _acc_signin=$(grep -o '"signInOriginUrl"[[:space:]]*:[[:space:]]*"[^"]*"' "$HOMELAB_DIR/.stackkit/access.json" | head -1 | sed -E 's/.*:[[:space:]]*"([^"]+)"/\1/' || true)
          [ -n "$_acc_signin" ] && _edge_signin_base="$_acc_signin"
        fi
        _edge_hub_base="${_edge_hub_base%/}"
        _edge_signin_base="${_edge_signin_base%/}"
        _edge_timeout=$(parse_edge_tls_timeout)
        _edge_deadline=$(( $(date +%s) + _edge_timeout ))
        info "$(t https_waiting "$_edge_timeout")"
        HTTPS_LAST_DIAG=""
        if ! wait_for_verified_https "${_edge_hub_base}/device/" '/device/app.js' "$_edge_deadline"; then
          err "$(t https_timeout "$_edge_timeout" "$HTTPS_LAST_DIAG")"
          exit 1
        fi
        if [ -n "$_edge_signin_base" ]; then
          HTTPS_LAST_DIAG=""
          if ! wait_for_verified_https "${_edge_signin_base}/.well-known/openid-configuration" '"issuer"' "$_edge_deadline"; then
            err "$(t https_timeout "$_edge_timeout" "$HTTPS_LAST_DIAG")"
            exit 1
          fi
        fi
        ok "  $(t https_live)"
        ;;
    esac
  fi
fi

# --- Done: verify, activate Owner passkey, mark complete, print summary -------

installer_phase verify
# Verify resolves the plan again and compares it with the applied one, so it
# runs as the same account with the same environment as generate and apply.
run_privileged_stackkit verify || report_stackkit_failure verify

DASH_URL="https://base.${DOMAIN_EFFECTIVE}"
AUTH_URL="https://auth.${DOMAIN_EFFECTIVE}"

ACCESS_JSON="$HOMELAB_DIR/.stackkit/access.json"
SETUP_URL=""
CA_FINGERPRINT=""
LINUX_PROFILE_SHA256=""
HUB_URL=""
SIGN_IN_URL=""
APP_URLS=""
if [ -f "$ACCESS_JSON" ]; then
  SETUP_URL=$(grep -o '"setupUrl"[[:space:]]*:[[:space:]]*"[^"]*"' "$ACCESS_JSON" | head -1 | sed -E 's/.*:[[:space:]]*"([^"]+)"/\1/' || true)
  CA_FINGERPRINT=$(grep -o '"caFingerprint"[[:space:]]*:[[:space:]]*"[^"]*"' "$ACCESS_JSON" | head -1 | sed -E 's/.*:[[:space:]]*"([^"]+)"/\1/' || true)
  LINUX_PROFILE_SHA256=$(grep -o '"linuxProfileSha256"[[:space:]]*:[[:space:]]*"[^"]*"' "$ACCESS_JSON" | head -1 | sed -E 's/.*:[[:space:]]*"([^"]+)"/\1/' || true)
  HUB_URL=$(grep -o '"hubUrl"[[:space:]]*:[[:space:]]*"[^"]*"' "$ACCESS_JSON" | head -1 | sed -E 's/.*:[[:space:]]*"([^"]+)"/\1/' || true)
  SIGN_IN_URL=$(grep -o '"signInOriginUrl"[[:space:]]*:[[:space:]]*"[^"]*"' "$ACCESS_JSON" | head -1 | sed -E 's/.*:[[:space:]]*"([^"]+)"/\1/' || true)
  # Only installed applications carry the reference of their own route.
  APP_URLS=$(awk '
    /^[[:space:]]*"services"[[:space:]]*:/ { list = 1 }
    /^[[:space:]]*"runtime_services"[[:space:]]*:/ { list = 0 }
    !list { next }
    /^    \{/ { app = 0 }
    /"routeRef"[[:space:]]*:/ { app = 1 }
    app && /"url"[[:space:]]*:/ { sub(/^.*"url"[[:space:]]*:[[:space:]]*"/, ""); sub(/".*$/, ""); print }
  ' "$ACCESS_JSON" 2>/dev/null | sort || true)
fi

OWNER_ACTIVATION_STATUS=""
OWNER_ACTIVATION_URL=""
if run_stackkit user owner status --help >/dev/null 2>&1; then
  _status_err=$(mktemp 2>/dev/null || mktemp -t stackkit-owner-status-err)
  set +e
  _status_json=$(run_stackkit user owner status --json 2>"$_status_err")
  _status_rc=$?
  set -e
  rm -f "$_status_err"
  if [ "$_status_rc" -eq 0 ]; then
    OWNER_ACTIVATION_STATUS=$(json_data_string_field "$_status_json" "status")
  fi
fi
if [ "$OWNER_ACTIVATION_STATUS" != "active" ] && run_stackkit user owner activate --help >/dev/null 2>&1; then
  _act_err=$(mktemp 2>/dev/null || mktemp -t stackkit-owner-activate-err)
  set +e
  _act_json=$(run_stackkit user owner activate --owner-approve --json 2>"$_act_err")
  _act_rc=$?
  set -e
  if [ "$_act_rc" -ne 0 ]; then
    err "$(t owner_activate_failed)"
    if [ -s "$_act_err" ]; then
      sed 's/^/  /' "$_act_err" >&2
    fi
    rm -f "$_act_err"
    exit 1
  fi
  rm -f "$_act_err"
  OWNER_ACTIVATION_STATUS=$(json_data_string_field "$_act_json" "status")
  OWNER_ACTIVATION_URL=$(json_data_string_field "$_act_json" "activationURL")
  if [ "$OWNER_ACTIVATION_STATUS" != "active" ] && [ -z "$OWNER_ACTIVATION_URL" ]; then
    err "$(t owner_activate_failed)"
    exit 1
  fi
fi

# Every server has its own backup. Apply sets it up and goes on when that fails,
# so ask once more here: without a backup the installation is not a success.
# The first snapshot follows by itself. Releases before v0.69.10 have no
# `backup ensure`: there the installer configures the backup and starts its
# schedule, unless the owner has stopped it. BACKUP_COMMAND is the command that
# is left to the person when a step fails.
# The homelab already runs here, so a sudo that is not available becomes the
# reason of the missing backup instead of ending before the address is shown.
privileged_backup_step() {
  if [ "$(id -u)" -ne 0 ] && [ "${SELECTED_KIT:-}" != "cloud-kit" ] && command -v sudo >/dev/null 2>&1 && ! installer_sudo_ready; then
    printf 'Error: %s\n' "$(installer_sudo_text "$INSTALLER_SUDO_REASON")" >&2
    return 1
  fi
  run_privileged_stackkit "$@"
}
set_up_backup() {
  if run_stackkit backup --help 2>/dev/null | grep -q '^  ensure '; then
    BACKUP_COMMAND="sudo stackkit backup ensure"
    privileged_backup_step backup ensure
    return
  fi
  BACKUP_COMMAND="sudo stackkit backup configure"
  privileged_backup_step backup configure || return
  if privileged_backup_step backup schedule status --json 2>/dev/null | grep -q '"state": *"not-configured"'; then
    BACKUP_COMMAND="sudo stackkit backup schedule enable --owner-approve"
    privileged_backup_step backup schedule enable --owner-approve
  fi
}
BACKUP_READY=1
BACKUP_REASON=""
_backup_err=$(mktemp 2>/dev/null || mktemp -t stackkit-backup-err)
if ! set_up_backup >/dev/null 2>"$_backup_err"; then
  BACKUP_READY=0
  BACKUP_REASON=$(sed -n 's/^Error: //p' "$_backup_err" | head -1)
fi
rm -f "$_backup_err"

installer_complete

echo ""
ok "$(t summary_running)"
echo ""
printf '\033[38;5;208m'
if [ -n "$SETUP_URL" ]; then
  echo "  Second device (same home network): $SETUP_URL"
  echo "    Open this setup page first; it needs no DNS or certificate setup."
  echo "    Choose your phone or laptop, configure DNS, then approve the homelab CA."
  echo "    Before approving trust, compare this Owner-CA fingerprint with the page:"
  echo "    $CA_FINGERPRINT"
  echo "    Linux adapter SHA-256 (compare the downloaded file before running sudo):"
  echo "    $LINUX_PROFILE_SHA256"
  echo "    Then open the Owner passkey link below and sign in on that device."
  echo ""
fi
echo "  $(t summary_address):  ${HUB_URL:-$DASH_URL}"
printf '\033[0m'
echo ""
echo "  $(t summary_core_services):"
echo "    ${HUB_URL:-$DASH_URL}    $(t summary_base_hub)"
echo "    ${AUTH_URL}    $(t summary_auth)"
if [ -n "$SIGN_IN_URL" ]; then
  echo "    ${SIGN_IN_URL}    $(t summary_sign_in_origin)"
fi
echo ""
if [ -n "$APP_URLS" ]; then
  echo "  $(t summary_apps):"
  printf '%s\n' "$APP_URLS" | sed 's/^/    /'
  _files_login="$HOMELAB_DIR/.stackkit/setup/files-owner.json"
  if [ -f "$_files_login" ] && grep -q '"password"' "$_files_login" 2>/dev/null; then
    echo "    $(t summary_files_login "$_files_login")"
  fi
  echo ""
fi
echo "  $(t summary_passkey_login)"
if [ -n "${ADMIN_EMAIL:-}" ]; then
  echo "    $(t summary_owner_email): ${ADMIN_EMAIL}"
fi
if [ -n "${OWNER_USERNAME:-}" ]; then
  echo "    $(t summary_owner_username): ${OWNER_USERNAME}"
fi
echo ""
echo "  $(t summary_next_steps):"
if [ -n "$OWNER_ACTIVATION_URL" ]; then
  echo "    1. $(t summary_owner_link)"
  echo "       ${OWNER_ACTIVATION_URL}"
elif [ "$OWNER_ACTIVATION_STATUS" = "active" ]; then
  echo "    1. $(t summary_owner_signin "${HUB_URL:-$DASH_URL}")"
else
  echo "    1. $(t summary_owner_open "${HUB_URL:-$DASH_URL}")"
fi
echo "    2. $(t summary_enroll_device "${HUB_URL:-$DASH_URL}")"
echo ""
if [ -z "$SETUP_URL" ]; then
  case "$DOMAIN_EFFECTIVE" in
    localhost|*.localhost)
      echo "  These .localhost links open only on the server. Choose a LAN domain to use another device."
      ;;
    *.local|*.lab|*.lan|*.home|*.internal|*.test|home|homelab)
      echo "  Second-device setup is unavailable; do not try the private names yet."
      echo "  See https://docs.kombify.io/stackkits/install-in-10-minutes for local-only setup steps."
      ;;
    *)
      if [ "$REACH_CHOICE" = off ]; then
        echo "  $(t reach_left_off "$REACH_ENABLE_COMMAND")"
      else
        echo "  $(t summary_public_live "${HUB_URL:-$DASH_URL}")"
      fi
      ;;
  esac
  echo ""
fi
if [ -f "$ACCESS_JSON" ]; then
  echo "  $(t summary_access_json):"
  echo "    $ACCESS_JSON"
  echo ""
fi
echo "  $(t summary_project_dir): $HOMELAB_DIR"
echo "  $(t summary_guide): https://docs.kombify.io/stackkits/install-in-10-minutes"
echo ""
if [ "$BACKUP_READY" = 0 ]; then
  err "$(t backup_missing "$BACKUP_COMMAND")"
  [ -z "$BACKUP_REASON" ] || echo "  $BACKUP_REASON"
  echo ""
  exit 1
fi
