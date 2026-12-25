#!/bin/sh
# =============================================================================
# StackKits Cloud Installer — full cloud-kit deployment in one command.
# =============================================================================
# Usage: curl -sSL https://cloud.stackkit.cc | sh
#        curl -sSL https://cloud.stackkit.cc | DOMAIN=example.com sh
#
# This installer carries you through the COMPLETE installation to a running
# Cloud Kit on a public host. It is a guidance layer over the stackkit CLI:
# every decision maps to a CLI parameter (see docs/INSTALLATION_PROCESSES.md).
#
# Modes (STACKKIT_INSTALL_MODE=auto|guided|expert; default auto):
#   auto    Quick Install: owner email and use cases, then defaults
#           (kombify.me unless DOMAIN is set). Files/Photos/Vault start checked.
#   guided  Same defaults; kept for existing automation.
#   expert  Same defaults; kept for existing automation.
# The installer asks only for the owner email, the use cases and an optional
# DNS token; every other decision is taken from its default, printed as one
# line, and overridden by the environment variable named below. Without a
# terminal it asks nothing and takes the same defaults; a terminal is required
# only where it asks.
#
# Steps:
#   1. Install stackkit CLI + cloud-kit definitions   (via install.stackkit.cc)
#   2. Initialize cloud-kit                           (native v2 init, DOMAIN)
#   3. Prepare the container runtime (Docker install + group activation)
#   4. Build the local stackkit-server image          (registry fallback)
#   5. Generate + deploy the Cloud Kit                (host preflight, apply)
#
# Environment variables (all optional; DOMAIN selects a custom public domain):
#   KOMBIFY_LANG           en | de | es | fr | hi | ar | zh-Hans for the
#                          installer questions and notices (fallback: LC_ALL,
#                          LC_MESSAGES, LANG; default en)
#   DOMAIN                 Custom public domain; omitted uses kombify.me
#   STACKKIT_INSTALL_MODE  auto | guided | expert
#   HOMELAB_DIR            Workspace (default: $HOME/my-cloud-homelab)
#   STACKKIT_NAME          Deployment contract ID (default: workspace name)
#   STACKKIT_ADMIN_EMAIL   Required owner email for logins (KOMBIFY_USER_EMAIL fallback)
#   STACKKIT_OWNER_USERNAME   Login username (default: derived from the email)
#   STACKKIT_USE_CASES     Comma-separated optional workloads; skip the picker.
#                          files,photos,vault are the L3 defaults; none = core only
#   STACKKIT_PLATFORM / STACKKIT_PAAS  Workload runtime adapter: standalone-compose (default) | komodo | coolify
#   STACKKIT_PLACEMENT     home | cloud; picks the kit instead of the detection
#   STACKKIT_SKIP_APPLY=1  Stop after generate; keep the deployment intent
#   STACKKIT_SERVER_IMAGE / STACKKIT_INSTALL_URL
#   CLOUDFLARE_API_TOKEN / STACKKIT_DNS_TOKEN  DNS token for a custom domain
#   CLOUDFLARE_EMAIL       Cloudflare account email for the DNS token
#
# Requirements: Linux host with a public IP, root/sudo access
# =============================================================================
set -eu

# BEGIN STACKKIT_BOOTSTRAP_SOURCE
# stdin has no script directory; never load a helper from the caller's cwd.
case "$0" in
  */cloud-install.sh|cloud-install.sh)
    _INSTALL_SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd -P)
    # shellcheck source=install-host-bootstrap.sh
    . "$_INSTALL_SCRIPT_DIR/install-host-bootstrap.sh"
    ;;
  *) printf 'Use the complete entrypoint: curl -fsSL https://cloud.stackkit.cc | sh\n' >&2; exit 2 ;;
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
    de:owner_activate_failed) printf 'Der einmalige Owner-Passkey-Link konnte nicht erstellt werden. Den Installer erneut starten, sobald alle Dienste laufen; Hilfe: https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
    es:owner_activate_failed) printf 'No se pudo preparar el enlace único de clave de acceso del propietario. Vuelve a ejecutar el instalador cuando los servicios estén listos; ayuda: https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
    fr:owner_activate_failed) printf 'Impossible de préparer le lien unique de clé d’accès du propriétaire. Relancez l’installateur une fois les services prêts ; aide : https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
    hi:owner_activate_failed) printf 'मालिक का एक-बार का पासकी लिंक तैयार नहीं किया जा सका। सेवाएँ चलने पर इंस्टॉलर दोबारा चलाएँ; सहायता: https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
    ar:owner_activate_failed) printf 'تعذّر تجهيز رابط مفتاح المرور لمرة واحدة للمالك. أعد تشغيل المثبّت بعد استقرار الخدمات؛ المساعدة: https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
    zh-Hans:owner_activate_failed) printf '无法生成一次性所有者通行密钥链接。请在服务就绪后重新运行安装程序；帮助：https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
    *:owner_activate_failed) printf 'Could not prepare the one-time Owner passkey link. Re-run this installer once services are healthy, or see https://docs.kombify.io/stackkits/install-in-10-minutes' ;;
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
    de:platform_label) printf 'Plattform-Adapter' ;;
    es:platform_label) printf 'Adaptador de plataforma' ;;
    fr:platform_label) printf 'Adaptateur de plateforme' ;;
    hi:platform_label) printf 'प्लेटफ़ॉर्म अडैप्टर' ;;
    ar:platform_label) printf 'محوّل المنصة' ;;
    zh-Hans:platform_label) printf '平台适配器' ;;
    *:platform_label) printf 'Platform adapter' ;;
    de:mode_label) printf 'Installationsmodus' ;;
    es:mode_label) printf 'Modo de instalación' ;;
    fr:mode_label) printf 'Mode d’installation' ;;
    hi:mode_label) printf 'इंस्टॉल मोड' ;;
    ar:mode_label) printf 'وضع التثبيت' ;;
    zh-Hans:mode_label) printf '安装模式' ;;
    *:mode_label) printf 'Install mode' ;;
    de:dns_token_prompt) printf 'Cloudflare-API-Token für %s (Enter = DNS-Automatisierung überspringen): ' "$_t_value" ;;
    es:dns_token_prompt) printf 'Token de API de Cloudflare para %s (Enter = omitir la automatización de DNS): ' "$_t_value" ;;
    fr:dns_token_prompt) printf 'Jeton d’API Cloudflare pour %s (Entrée = ignorer l’automatisation DNS) : ' "$_t_value" ;;
    hi:dns_token_prompt) printf '%s के लिए Cloudflare API टोकन (Enter = DNS ऑटोमेशन छोड़ें): ' "$_t_value" ;;
    ar:dns_token_prompt) printf 'رمز Cloudflare API لـ %s (Enter = تخطّي أتمتة DNS): ' "$_t_value" ;;
    zh-Hans:dns_token_prompt) printf '%s 的 Cloudflare API 令牌（Enter = 跳过 DNS 自动化）：' "$_t_value" ;;
    *:dns_token_prompt) printf 'Cloudflare API token for %s (Enter = skip DNS automation): ' "$_t_value" ;;
    de:dns_skip_notice) printf 'Kein DNS-Token angegeben; die DNS-Automatisierung wird übersprungen. CLOUDFLARE_API_TOKEN (oder STACKKIT_DNS_TOKEN) liefert den Token.' ;;
    es:dns_skip_notice) printf 'No se indicó token de DNS; se omite la automatización de DNS. CLOUDFLARE_API_TOKEN (o STACKKIT_DNS_TOKEN) aporta el token.' ;;
    fr:dns_skip_notice) printf 'Aucun jeton DNS fourni ; l’automatisation DNS est ignorée. CLOUDFLARE_API_TOKEN (ou STACKKIT_DNS_TOKEN) fournit le jeton.' ;;
    hi:dns_skip_notice) printf 'कोई DNS टोकन नहीं दिया गया; DNS ऑटोमेशन छोड़ा जा रहा है। टोकन के लिए CLOUDFLARE_API_TOKEN (या STACKKIT_DNS_TOKEN) सेट करें।' ;;
    ar:dns_skip_notice) printf 'لم يُقدَّم رمز DNS؛ تُتخطّى أتمتة DNS. يوفّر CLOUDFLARE_API_TOKEN (أو STACKKIT_DNS_TOKEN) الرمز.' ;;
    zh-Hans:dns_skip_notice) printf '未提供 DNS 令牌；跳过 DNS 自动化。请设置 CLOUDFLARE_API_TOKEN（或 STACKKIT_DNS_TOKEN）提供令牌。' ;;
    *:dns_skip_notice) printf 'No DNS token given; DNS automation is skipped. Set CLOUDFLARE_API_TOKEN (or STACKKIT_DNS_TOKEN) to supply the token.' ;;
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
    de:domain_public_notice) printf 'Keine eigene Domain angegeben; kombify.me wird für den öffentlichen Zugang verwendet.' ;;
    es:domain_public_notice) printf 'No se indicó un dominio propio; se usa kombify.me para el acceso público.' ;;
    fr:domain_public_notice) printf 'Aucun domaine personnalisé fourni ; kombify.me est utilisé pour l’accès public.' ;;
    hi:domain_public_notice) printf 'कोई कस्टम डोमेन नहीं दिया गया; सार्वजनिक पहुँच के लिए kombify.me उपयोग हो रहा है।' ;;
    ar:domain_public_notice) printf 'لم يُحدَّد نطاق مخصص؛ يُستخدم kombify.me للوصول العام.' ;;
    zh-Hans:domain_public_notice) printf '未提供自定义域名；公开访问使用 kombify.me。' ;;
    *:domain_public_notice) printf 'No custom domain given; using kombify.me for public access.' ;;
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

continue_with_basement_installer() {
  info "This host is a home network. Continuing with Basement Kit."
  export STACKKIT_PLACEMENT=home
  export STACKKIT_NO_BANNER=1
  export STACKKIT_KIT_HANDOFF=basement
  if [ "$RESUME_EXISTING" != 1 ] && [ -z "$HOMELAB_DIR_SET" ] && [ "${HOMELAB_DIR:-}" = "$HOME/my-cloud-homelab" ]; then
    unset HOMELAB_DIR
  fi
  installer_phase handoff-basement
  installer_run_entry "${STACKKIT_BASE_INSTALL_URL:-https://base.stackkit.cc}"
  exit $?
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

HOMELAB_DIR_SET="${HOMELAB_DIR:+1}"
HOMELAB_DIR="${HOMELAB_DIR:-$HOME/my-cloud-homelab}"
info "$(t workspace_label): $HOMELAB_DIR"
installer_workspace_begin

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

# Cloud Kit uses a custom DOMAIN when provided, otherwise kombify.me.
# Placement is confirmed after the CLI is installed.

STACK_NAME="${STACKKIT_NAME:-}"
USE_CASES="${STACKKIT_USE_CASES:-}"
PLATFORM_SELECTION=$(printf '%s' "${STACKKIT_PLATFORM:-${STACKKIT_PAAS:-}}" | tr '[:upper:]' '[:lower:]')

if [ "$INSTALL_MODE" = "expert" ]; then
  if [ -z "${STACKKIT_NAME:-}" ]; then
    _default_name=$(basename "$HOMELAB_DIR")
    info "$(t stack_name_label): $_default_name"
  fi
fi

[ "$USE_CASES" = "none" ] && USE_CASES=""

case "$PLATFORM_SELECTION" in
  ""|coolify|komodo|standalone-compose) ;;
  dokploy) die "Platform 'dokploy' is draft-only and not installable through this installer." ;;
  *) die "Unsupported platform '$PLATFORM_SELECTION'. Expected standalone-compose, komodo or coolify." ;;
esac

# Custom public domains need DNS automation credentials for TLS. A terminal is
# required only here: without one the token comes from the environment or DNS
# automation is skipped, and the notice names the variable that supplies it.
if [ -n "${DOMAIN:-}" ] && [ -z "${CLOUDFLARE_API_TOKEN:-}" ] && [ -z "${STACKKIT_DNS_TOKEN:-}" ]; then
  if can_prompt; then
    printf '  %s' "$(t dns_token_prompt "$DOMAIN")" >/dev/tty
    _tty_state=$(stty -g </dev/tty 2>/dev/null) || _tty_state=""
    trap 'stty "$_tty_state" </dev/tty 2>/dev/null || true' EXIT
    trap 'exit 130' HUP INT TERM
    stty -echo </dev/tty 2>/dev/null || true
    read -r CLOUDFLARE_API_TOKEN </dev/tty || CLOUDFLARE_API_TOKEN=""
    stty "$_tty_state" </dev/tty 2>/dev/null || true
    trap - EXIT
    trap - HUP INT TERM
    printf '\n'
    [ -n "$CLOUDFLARE_API_TOKEN" ] || info "$(t dns_skip_notice)"
  else
    info "$(t dns_skip_notice)"
  fi
fi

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
installer_save_inputs

# --- Step 1: Install CLI + cloud-kit definitions -------------------------------

info "Step 1/5 -- Installing stackkit CLI + cloud-kit"
installer_phase install-cli
STACKKIT_INSTALL_URL="${STACKKIT_INSTALL_URL:-https://install.stackkit.cc}"
installer_ensure_release_kit cloud-kit "$STACKKIT_INSTALL_URL" || exit 1
ok "  stackkit $(stackkit version 2>/dev/null | head -1) installed"

if workspace_has_deployment_intent && [ "$(workspace_spec_kit "$HOMELAB_DIR/stack-spec.yaml")" = "cloud-kit" ]; then
  info "Preparing Cloud execution-channel access for this host"
  prepare_cloud_install_host || die "Could not prepare this host for Cloud Kit apply. Run the installer again as root on this VPS."
  ok "  Cloud execution-channel account is ready"
fi

read_host_environment
info "Detected network: $DETECTED_ENV"

_existing_kit=$(workspace_spec_kit "$HOMELAB_DIR/stack-spec.yaml")
if [ "$RESUME_EXISTING" = "1" ]; then
  case "$_existing_kit" in
    cloud-kit) info "Keeping the saved Cloud Kit intent on this host." ;;
    basement-kit) continue_with_basement_installer ;;
    *) die "Cannot resume this workspace through the Cloud installer. Inspect stackkit validate; use the entrypoint for its saved kit." ;;
  esac
elif [ "$DETECTED_ENV" = "home" ] && [ "${STACKKIT_KIT_HANDOFF:-}" != "basement" ] && [ "${STACKKIT_PLACEMENT:-}" != "cloud" ]; then
  continue_with_basement_installer
fi

if [ "$RESUME_EXISTING" != "1" ] || workspace_needs_owner_identity; then
  collect_owner_identity
fi
if [ "$RESUME_EXISTING" != "1" ]; then
  if [ -z "${DOMAIN:-}" ]; then
    DOMAIN="kombify.me"
    info "$(t domain_public_notice)"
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

# --- Step 2: Initialize cloud-kit -------------------------------------------------

pick_use_cases
if [ "$INSTALL_MODE" = "expert" ] && [ -n "$USE_CASES" ] && [ -z "$PLATFORM_SELECTION" ]; then
  PLATFORM_SELECTION="standalone-compose"
  info "$(t platform_label): $PLATFORM_SELECTION"
fi
info "Step 2/5 -- Initializing cloud-kit"
installer_phase init
mkdir -p "$HOMELAB_DIR"
cd "$HOMELAB_DIR"

if [ "$RESUME_EXISTING" = "1" ] && ! workspace_needs_owner_identity; then
  stackkit validate
  ok "  existing workspace validated in $HOMELAB_DIR"
  if [ "$RESUME_INCOMPLETE" = "1" ]; then
    prepare_cloud_install_host || die "Could not prepare this host for Cloud Kit apply. Run the installer again as root on this VPS."
    ok "  host prepared for Cloud Kit apply"
  fi
else
  collect_owner_identity
  if [ -z "${DOMAIN:-}" ]; then
    # Re-initializing a resumed workspace keeps its public domain.
    DOMAIN=$(grep -o '"domain":{"base":"[^"]*"' "$HOMELAB_DIR/stack-spec.yaml" 2>/dev/null | head -1 | sed -E 's/.*"base":"([^"]+)".*/\1/' || true)
    DOMAIN="${DOMAIN:-kombify.me}"
  fi
  SELECTED_KIT="cloud-kit"
  installer_save_intent
  set_aside_previous_spec
  # Materialize the release catalog defaults as explicit native intent.
  # Existing workspaces above keep their persisted alternatives and adapters.
  set -- init cloud-kit --catalog-defaults --non-interactive --owner-source=local --domain "$DOMAIN"
  if [ -n "$STACK_NAME" ]; then
    set -- "$@" --name "$STACK_NAME"
  fi
  set -- "$@" --owner-email "$ADMIN_EMAIL" --owner-username "$OWNER_USERNAME"
  set -- "$@" --use-case "$USE_CASES"
  if [ -n "$USE_CASES" ]; then
    if [ -n "$PLATFORM_SELECTION" ]; then
      set -- "$@" --platform "$PLATFORM_SELECTION"
    fi
  fi
  stackkit "$@"
  stackkit validate
  ok "  cloud-kit initialized and validated in $HOMELAB_DIR"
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
  err "stackkit $* failed."
  echo "  Retry in $HOMELAB_DIR: stackkit apply"
  echo "  Inspect: stackkit verify --json"
  echo "  Logs:    stackkit logs latest --json"
  exit 1
}

run_stackkit_step() {
  run_stackkit "$@" || report_stackkit_failure "$@"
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
  die "Docker is installed but not reachable. Re-login (docker group membership) or start the daemon, then continue: cd $HOMELAB_DIR && stackkit generate && stackkit apply"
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

if [ -z "${STACKKIT_DNS_TOKEN:-}" ] && [ -n "${CLOUDFLARE_API_TOKEN:-}" ]; then
  export STACKKIT_DNS_TOKEN="$CLOUDFLARE_API_TOKEN"
fi
if [ -z "${STACKKIT_DNS_EMAIL:-}" ] && [ -n "${CLOUDFLARE_EMAIL:-}" ]; then
  export STACKKIT_DNS_EMAIL="$CLOUDFLARE_EMAIL"
fi

# --- Step 5: Generate + Deploy ------------------------------------------------

info "Step 5/5 -- Deploying Cloud Kit"
installer_phase host-preflight
# Read-only host admission first: naming an unusable host here costs seconds,
# while discovering it during Apply costs a half-mutated machine.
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
  err "This host cannot run the Cloud Kit; nothing was applied."
  echo ""
  echo "  To attempt the rollout anyway (it may fail on the same condition):"
  echo "    cd $HOMELAB_DIR && STACKKIT_PREFLIGHT=skip stackkit apply --auto-approve"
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
run_stackkit_step generate
ok "Deployment artifacts are ready"

if [ "${STACKKIT_SKIP_APPLY:-}" = "1" ]; then
  echo ""
  ok "$(t deploy_skip_notice)"
  installer_journal_write state prepared
  echo "  Continue manually:"
  echo "    cd $HOMELAB_DIR"
  echo "    stackkit plan"
  echo "    stackkit apply"
  echo ""
  echo "  Project directory: $HOMELAB_DIR"
  exit 0
fi
info "$(t deploy_notice)"

# One Apply. The canonical ResolvedPlan owns execution order across core
# services and applications, so there is no separate platform-app stage to
# sequence from here; the previous "phase 1/2 then 2/2" pair issued the same
# full Apply twice.
#
# set -eu would abort mid-install on any non-zero exit, leaving the operator
# without a summary or a next step. Capture the status and end with something
# actionable instead.
info "Installing services (stackkit apply)"
installer_phase apply
info "Image download and health waits can take several minutes with little extra output"
prepare_cloud_install_host || die "Could not prepare this host for Cloud Kit apply. Run the installer again as root on this VPS."
set +e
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
run_stackkit apply --auto-approve
APPLY_STATUS=$?
set -e

if [ "$APPLY_STATUS" -eq 3 ]; then
  echo ""
  err "This host cannot run the Cloud Kit."
  echo ""
  echo "  The findings above are from host admission; nothing was applied."
  echo "    cd $HOMELAB_DIR && stackkit host preflight"
  echo ""
  echo "  To attempt the rollout anyway (it may fail on the same condition):"
  echo "    cd $HOMELAB_DIR && STACKKIT_PREFLIGHT=skip stackkit apply --auto-approve"
  echo ""
  exit 3
fi

if [ "$APPLY_STATUS" -ne 0 ]; then
  echo ""
  err "The rollout did not complete."
  echo ""
  echo "  What ran, and what failed:"
  echo "    cd $HOMELAB_DIR && stackkit verify --json"
  echo "    cd $HOMELAB_DIR && stackkit logs latest --json"
  echo ""
  echo "  Re-run the installer; it prepares this host and converges the same plan:"
  echo "    curl -sSL https://cloud.stackkit.cc | sh"
  echo ""
  echo "  Applying again is safe: it converges the same plan and keeps what"
  echo "  already succeeded."
  echo ""
  echo "  Project directory: $HOMELAB_DIR"
  exit "$APPLY_STATUS"
fi

# --- Done: print access summary -----------------------------------------------

TFVARS="$HOMELAB_DIR/deploy/terraform.tfvars.json"
PAAS=""
ADMIN_PASSWORD=""
# tfvars_value KEY: exact-key extraction that stays correct on single-line JSON.
tfvars_value() {
  grep -o "\"$1\"[[:space:]]*:[[:space:]]*\"[^\"]*\"" "$TFVARS" 2>/dev/null | head -1 | sed -E 's/.*"([^"]*)"$/\1/' || true
}
if [ -f "$TFVARS" ]; then
  PAAS="coolify" # Legacy tfvars use the historical default.
  _paas=$(tfvars_value paas)
  [ -n "$_paas" ] && PAAS="$_paas"
  ADMIN_PASSWORD=$(tfvars_value admin_password_plaintext)
  _admin_email=$(tfvars_value admin_email)
  [ -n "$_admin_email" ] && ADMIN_EMAIL="$_admin_email"
fi

case "$PAAS" in
  komodo) PAAS_ROUTE="komodo"; PAAS_LABEL="Komodo" ;;
  dokploy) PAAS_ROUTE="dokploy"; PAAS_LABEL="Dokploy" ;;
  coolify) PAAS_ROUTE="coolify"; PAAS_LABEL="Coolify" ;;
  *) PAAS_ROUTE=""; PAAS_LABEL="" ;;
esac

ACCESS_JSON="$HOMELAB_DIR/.stackkit/access.json"
HUB_URL=""
installer_phase verify
run_stackkit_step verify

# Apply already created the Owner in PocketID, so PocketID's own /setup page
# refuses. Prepare the Owner's one-time passkey link the same way the base
# installer does, so the summary can print it instead of a dead /setup URL.
json_data_string_field() {
  _json_input="$1"
  _field="$2"
  printf '%s' "$_json_input" | tr -d '\r\n' | sed -E 's/.*"data"[[:space:]]*:[[:space:]]*\{//' | grep -o "\"${_field}\"[[:space:]]*:[[:space:]]*\"[^\"]*\"" | head -1 | sed -E 's/.*:[[:space:]]*"([^"]*)"/\1/' || true
}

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
set_up_backup() {
  if run_stackkit backup --help 2>/dev/null | grep -q '^  ensure '; then
    BACKUP_COMMAND="sudo stackkit backup ensure"
    run_stackkit backup ensure
    return
  fi
  BACKUP_COMMAND="sudo stackkit backup configure"
  run_stackkit backup configure || return
  if run_stackkit backup schedule status --json 2>/dev/null | grep -q '"state": *"not-configured"'; then
    BACKUP_COMMAND="sudo stackkit backup schedule enable --owner-approve"
    run_stackkit backup schedule enable --owner-approve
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

# backup_or_fail ends the installation as a failure while there is no backup.
backup_or_fail() {
  [ "$BACKUP_READY" = 0 ] || return 0
  echo ""
  err "$(t backup_missing "$BACKUP_COMMAND")"
  [ -z "$BACKUP_REASON" ] || echo "  $BACKUP_REASON"
  exit 1
}

DOMAIN_EFFECTIVE=""
if [ -f "$ACCESS_JSON" ]; then
  HUB_URL=$(grep -o '"hubUrl"[[:space:]]*:[[:space:]]*"[^"]*"' "$ACCESS_JSON" | head -1 | sed -E 's/.*:[[:space:]]*"([^"]+)"/\1/' || true)
  DOMAIN_EFFECTIVE=$(grep -o '"domain"[[:space:]]*:[[:space:]]*"[^"]*"' "$ACCESS_JSON" | head -1 | sed -E 's/.*:[[:space:]]*"([^"]+)"/\1/' || true)
fi
if [ -z "$DOMAIN_EFFECTIVE" ] && [ -f "$HOMELAB_DIR/stack-spec.yaml" ]; then
  DOMAIN_EFFECTIVE=$(grep -o '"domain":{"base":"[^"]*"' "$HOMELAB_DIR/stack-spec.yaml" | head -1 | sed -E 's/.*"base":"([^"]+)".*/\1/' || true)
fi
if [ -z "$DOMAIN_EFFECTIVE" ] && [ "$RESUME_EXISTING" != "1" ]; then
  DOMAIN_EFFECTIVE="${DOMAIN:-}"
fi
if [ -z "$DOMAIN_EFFECTIVE" ]; then
  warn "Apply completed, but the saved access domain could not be read."
  echo "  Inspect the deployment: cd $HOMELAB_DIR && stackkit verify --json"
  echo "  Service URLs and setup evidence: $ACCESS_JSON"
  backup_or_fail
  exit 0
fi
DOMAIN="$DOMAIN_EFFECTIVE"
DASH_URL="https://base.${DOMAIN}"
PAAS_URL="https://${PAAS_ROUTE}.${DOMAIN}"
AUTH_URL="https://auth.${DOMAIN}"
ID_URL="https://id.${DOMAIN}"

echo ""
ok "Your homelab is running!"
echo ""
printf '\033[38;5;208m'
echo "  Dashboard:  ${HUB_URL:-$DASH_URL}"
printf '\033[0m'
echo ""
echo "  Core services at *.${DOMAIN}:"
echo "    ${HUB_URL:-$DASH_URL}    Base hub"
if [ -n "$PAAS_ROUTE" ]; then
  echo "    ${PAAS_URL}    ${PAAS_LABEL} controller"
fi
echo "    ${AUTH_URL}    Authentication"
echo "    ${ID_URL}    Identity (PocketID)"
echo ""
echo "  Initial admin login credentials:"
if [ -f "$TFVARS" ]; then
  echo "    Use for: TinyAuth gateway and ${PAAS_LABEL} initial admin"
  echo "    Email:    ${ADMIN_EMAIL:-generated (see $TFVARS)}"
  if [ -n "$ADMIN_PASSWORD" ]; then
    echo "    Password: ${ADMIN_PASSWORD}"
  fi
else
  # Native v2: TinyAuth federates to PocketID; there is no shared admin
  # password. The Owner registers a passkey through the one-time link below.
  echo "    Identity: PocketID passkey (no shared admin password on native v2)"
  if [ -n "${ADMIN_EMAIL:-}" ]; then
    echo "    Owner email: ${ADMIN_EMAIL}"
  fi
  if [ -n "${OWNER_USERNAME:-}" ]; then
    echo "    Login username: ${OWNER_USERNAME}"
  fi
fi
echo ""
echo "  Next steps:"
echo "    1. Point DNS for *.${DOMAIN} at this host (unless automated via Cloudflare)"
if [ -n "$OWNER_ACTIVATION_URL" ]; then
  echo "    2. Register your Owner passkey with this one-time link:"
  echo "       ${OWNER_ACTIVATION_URL}"
  echo "    3. Sign in at ${AUTH_URL} as ${OWNER_USERNAME:-owner}"
elif [ "$OWNER_ACTIVATION_STATUS" = "active" ]; then
  echo "    2. Sign in at ${AUTH_URL} as ${OWNER_USERNAME:-owner} with your Owner passkey"
else
  echo "    2. Create your Owner passkey: cd $HOMELAB_DIR && stackkit user owner activate --owner-approve"
  echo "    3. Sign in at ${AUTH_URL} as ${OWNER_USERNAME:-owner}"
fi
echo ""
echo "  Commands:"
echo "    stackkit verify --json Check the applied routes and services"
echo "    stackkit verify --http Run HTTP route checks"
echo "    stackkit logs latest   Show the latest rollout run"
echo ""
echo "  Uninstall: deletes ALL StackKits projects and application volumes on this host."
echo "    Back up needed data first. This is not limited to the project directory."
echo "    Review the scope, then confirm interactively:"
printf "    (cd -- '"
printf '%s' "$HOMELAB_DIR" | sed "s/'/'\\\\''/g"
printf "' && stackkit remove)\n"
echo "    Only after explicitly consenting to that deletion, run without a prompt:"
printf "    (cd -- '"
printf '%s' "$HOMELAB_DIR" | sed "s/'/'\\\\''/g"
printf "' && stackkit remove --auto-approve)\n"
echo ""
echo "  SSH access from now on: root login is disabled by the host hardening."
_ssh_user=$(execution_channel_username_from_workspace)
echo "    ssh ${_ssh_user}@${DOMAIN}   (passwordless sudo, your SSH key)"
_exec_key="$(cloud_execution_channel_key_dir)/id_ed25519"
if [ -f "$_exec_key" ]; then
  echo "    ssh -i $_exec_key ${_ssh_user}@${DOMAIN}"
fi
echo ""
if [ -f "$ACCESS_JSON" ]; then
  echo "  Machine-readable access summary:"
  echo "    $ACCESS_JSON"
  echo ""
fi
echo "  Project directory: $HOMELAB_DIR"
echo ""
backup_or_fail
