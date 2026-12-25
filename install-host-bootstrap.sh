# Shared installer recovery and host-bootstrap helpers.
# Inlined into all website entrypoints; sourced beside explicitly invoked local
# scripts. Shell journals never replace native Apply recovery or node custody.

# installer_sudo_text KEY prints one sudo notice in the person's language.
installer_sudo_text() {
  case "${KOMBIFY_MSG_LANG:-en}:$1" in
    de:ask) printf 'Die nächsten Schritte brauchen Administratorrechte. Drücke Enter und gib dann das Passwort ein, das du auf diesem Server für sudo nutzt.' ;;
    es:ask) printf 'Los siguientes pasos necesitan permisos de administrador. Pulsa Intro y escribe la contraseña que usas para sudo en este servidor.' ;;
    fr:ask) printf 'Les étapes suivantes demandent des droits d’administrateur. Appuyez sur Entrée, puis tapez le mot de passe que vous utilisez pour sudo sur ce serveur.' ;;
    hi:ask) printf 'अगले चरणों के लिए एडमिन अधिकार चाहिए। Enter दबाएँ, फिर वह पासवर्ड लिखें जो आप इस सर्वर पर sudo के लिए इस्तेमाल करते हैं।' ;;
    ar:ask) printf 'تحتاج الخطوات التالية إلى صلاحيات المسؤول. اضغط Enter ثم اكتب كلمة المرور التي تستخدمها مع sudo على هذا الخادم.' ;;
    zh-Hans:ask) printf '接下来的步骤需要管理员权限。请按 Enter，然后输入你在此服务器上用于 sudo 的密码。' ;;
    *:ask) printf 'The next steps need administrator rights. Press Enter, then type the password you use for sudo on this server.' ;;
    de:no_terminal) printf 'Der nächste Schritt braucht Administratorrechte, aber hier gibt es kein Terminal, um nach deinem Passwort zu fragen. Melde dich auf diesem Server an, öffne ein Terminal und starte dort denselben Installationsbefehl noch einmal. Er macht da weiter, wo er aufgehört hat.' ;;
    es:no_terminal) printf 'El siguiente paso necesita permisos de administrador, pero aquí no hay un terminal para pedirte la contraseña. Inicia sesión en este servidor, abre un terminal y ejecuta allí el mismo comando de instalación. Continúa donde se detuvo.' ;;
    fr:no_terminal) printf 'L’étape suivante demande des droits d’administrateur, mais aucun terminal ne permet ici de vous demander le mot de passe. Connectez-vous à ce serveur, ouvrez un terminal et relancez-y la même commande d’installation. Elle reprend là où elle s’est arrêtée.' ;;
    hi:no_terminal) printf 'अगले चरण के लिए एडमिन अधिकार चाहिए, लेकिन यहाँ पासवर्ड पूछने के लिए कोई टर्मिनल नहीं है। इस सर्वर पर साइन इन करें, टर्मिनल खोलें और वही इंस्टॉल कमांड वहाँ फिर चलाएँ। वह वहीं से आगे बढ़ेगी जहाँ रुकी थी।' ;;
    ar:no_terminal) printf 'تحتاج الخطوة التالية إلى صلاحيات المسؤول، لكن لا توجد هنا طرفية لطلب كلمة المرور. سجّل الدخول إلى هذا الخادم وافتح طرفية وشغّل فيها أمر التثبيت نفسه مرة أخرى. سيتابع من حيث توقف.' ;;
    zh-Hans:no_terminal) printf '下一步需要管理员权限，但这里没有可用来询问密码的终端。请登录此服务器，打开终端并再次运行同一条安装命令。它会从停止的地方继续。' ;;
    *:no_terminal) printf 'The next step needs administrator rights, but there is no terminal here to ask for your password. Sign in to this server, open a terminal and run the same install command there. It continues where it stopped.' ;;
    de:missing) printf 'Der nächste Schritt braucht Administratorrechte, und auf diesem Server gibt es kein sudo. Melde dich als root an und starte dort denselben Installationsbefehl.' ;;
    es:missing) printf 'El siguiente paso necesita permisos de administrador y este servidor no tiene sudo. Inicia sesión como root y ejecuta allí el mismo comando de instalación.' ;;
    fr:missing) printf 'L’étape suivante demande des droits d’administrateur, et ce serveur n’a pas sudo. Connectez-vous en tant que root et lancez-y la même commande d’installation.' ;;
    hi:missing) printf 'अगले चरण के लिए एडमिन अधिकार चाहिए और इस सर्वर पर sudo नहीं है। root के रूप में साइन इन करें और वही इंस्टॉल कमांड वहाँ चलाएँ।' ;;
    ar:missing) printf 'تحتاج الخطوة التالية إلى صلاحيات المسؤول، ولا يوجد sudo على هذا الخادم. سجّل الدخول بحساب root وشغّل أمر التثبيت نفسه هناك.' ;;
    zh-Hans:missing) printf '下一步需要管理员权限，但此服务器上没有 sudo。请以 root 身份登录，然后运行同一条安装命令。' ;;
    *:missing) printf 'The next step needs administrator rights, and this server has no sudo. Sign in as root and run the same install command there.' ;;
    de:not_allowed) printf 'Der nächste Schritt braucht Administratorrechte, aber dieses Konto darf sudo nicht nutzen. Melde dich als root oder mit einem Konto an, das sudo nutzen darf, und starte dort denselben Installationsbefehl.' ;;
    es:not_allowed) printf 'El siguiente paso necesita permisos de administrador, pero esta cuenta no puede usar sudo. Inicia sesión como root o con una cuenta que pueda usar sudo y ejecuta allí el mismo comando de instalación.' ;;
    fr:not_allowed) printf 'L’étape suivante demande des droits d’administrateur, mais ce compte ne peut pas utiliser sudo. Connectez-vous en tant que root ou avec un compte autorisé à utiliser sudo, puis lancez-y la même commande d’installation.' ;;
    hi:not_allowed) printf 'अगले चरण के लिए एडमिन अधिकार चाहिए, लेकिन इस खाते को sudo इस्तेमाल करने की अनुमति नहीं है। root के रूप में या ऐसे खाते से साइन इन करें जो sudo इस्तेमाल कर सकता है, और वही इंस्टॉल कमांड वहाँ चलाएँ।' ;;
    ar:not_allowed) printf 'تحتاج الخطوة التالية إلى صلاحيات المسؤول، لكن لا يُسمح لهذا الحساب باستخدام sudo. سجّل الدخول بحساب root أو بحساب يُسمح له باستخدام sudo، وشغّل أمر التثبيت نفسه هناك.' ;;
    zh-Hans:not_allowed) printf '下一步需要管理员权限，但此账户不能使用 sudo。请以 root 身份或使用可以使用 sudo 的账户登录，然后运行同一条安装命令。' ;;
    *:not_allowed) printf 'The next step needs administrator rights, but this account may not use sudo. Sign in as root or with an account that may use sudo, and run the same install command there.' ;;
    de:refused) printf 'sudo hat das Passwort nicht angenommen. Starte denselben Installationsbefehl noch einmal. Er macht da weiter, wo er aufgehört hat.' ;;
    es:refused) printf 'sudo no aceptó la contraseña. Ejecuta otra vez el mismo comando de instalación. Continúa donde se detuvo.' ;;
    fr:refused) printf 'sudo n’a pas accepté le mot de passe. Relancez la même commande d’installation. Elle reprend là où elle s’est arrêtée.' ;;
    hi:refused) printf 'sudo ने पासवर्ड नहीं माना। वही इंस्टॉल कमांड फिर चलाएँ। वह वहीं से आगे बढ़ेगी जहाँ रुकी थी।' ;;
    ar:refused) printf 'لم يقبل sudo كلمة المرور. شغّل أمر التثبيت نفسه مرة أخرى. سيتابع من حيث توقف.' ;;
    zh-Hans:refused) printf 'sudo 未接受密码。请再次运行同一条安装命令。它会从停止的地方继续。' ;;
    *:refused) printf 'sudo did not accept the password. Run the same install command again. It continues where it stopped.' ;;
  esac
}

# installer_sudo_denied OUTPUT succeeds when sudo said that the account may not
# use it, in the words of sudo or of the sudo-rs in Ubuntu 26.04.
installer_sudo_denied() {
  case "$1" in
    *"may not run sudo"*|*"not in the sudoers"*|*"is not allowed to"*|*"m afraid I can't do that"*) return 0 ;;
  esac
  return 1
}

# Succeeds when sudo works right now. sudo forgets the password after a few
# minutes, and one image download takes longer, so every step that needs root
# asks here first. It waits for Enter before sudo starts its own time limit:
# nobody has to watch the installer, and nothing runs in the background.
# With STACKKIT_SKIP_APPLY=1 it never asks, because nothing is applied.
# On failure INSTALLER_SUDO_REASON names the notice to show. LC_ALL=C keeps the
# words of sudo readable for installer_sudo_denied.
installer_sudo_ready() {
  [ "$(id -u)" -ne 0 ] || return 0
  INSTALLER_SUDO_REASON=missing
  command -v sudo >/dev/null 2>&1 || return 1
  _sudo_said=$(LC_ALL=C sudo -n true 2>&1) && return 0
  INSTALLER_SUDO_REASON=not_allowed
  ! installer_sudo_denied "$_sudo_said" || return 1
  INSTALLER_SUDO_REASON=no_terminal
  [ "${STACKKIT_SKIP_APPLY:-}" != "1" ] || return 1
  (: </dev/tty >/dev/tty) 2>/dev/null || return 1
  printf '\n%s ' "$(installer_sudo_text ask)" >/dev/tty
  read -r _sudo_enter </dev/tty || return 1
  # What sudo says is shown at once and kept, its exit status travels on fd 3.
  _sudo_said=$({ { LC_ALL=C sudo -v 2>&1 || printf 'sudo_failed\n' >&3; } | tee /dev/tty; } 3>&1) || true
  case "$_sudo_said" in
    *sudo_failed*) ;;
    *) return 0 ;;
  esac
  INSTALLER_SUDO_REASON=refused
  ! installer_sudo_denied "$_sudo_said" || INSTALLER_SUDO_REASON=not_allowed
  return 1
}

# The same for a step that cannot go on without root: says what to do. With
# STACKKIT_SKIP_APPLY=1 it leaves the step to sudo, which has its own time limit.
installer_need_sudo() {
  installer_sudo_ready && return 0
  [ "$INSTALLER_SUDO_REASON" != no_terminal ] || [ "${STACKKIT_SKIP_APPLY:-}" != "1" ] || return 0
  printf '%s\n' "$(installer_sudo_text "$INSTALLER_SUDO_REASON")" >&2
  return 1
}

# Explicit opt-in for the published CLI path on a fresh Linux target. CLI-only
# still stops before kit installation; prepare and apply keep their own contracts.
prepare_install_runtime() (
  stop_on_hypervisor_host
  [ "$(uname -s)" = Linux ] || {
    printf 'Host preparation requires Linux. Install Docker on the target before apply.\n' >&2
    exit 1
  }
  _runtime_root=""
  if [ "$(id -u)" -ne 0 ]; then
    installer_need_sudo || exit 1
    _runtime_root="sudo ${STACKKIT_SKIP_APPLY:+-n}"
  fi
  if ! command -v docker >/dev/null 2>&1; then
    _runtime_script=$(mktemp) || exit 1
    trap 'rm -f "$_runtime_script"' EXIT
    curl -fsSL https://get.docker.com -o "$_runtime_script" && [ -s "$_runtime_script" ] || {
      printf 'Docker installer download failed; no installer was executed.\n' >&2
      exit 1
    }
    $_runtime_root sh "$_runtime_script" || exit 1
  fi
  if ! docker --host unix:///var/run/docker.sock info >/dev/null 2>&1; then
    $_runtime_root systemctl enable --now docker || exit 1
  fi
  docker --host unix:///var/run/docker.sock info >/dev/null 2>&1 && docker compose version >/dev/null 2>&1 || {
    printf 'Docker and Compose must be reachable by this user before apply. Re-login after granting Docker group access, or use the full installer.\n' >&2
    exit 1
  }
)

installer_journal_read() {
  [ -f "${INSTALLER_JOURNAL:-}" ] || return 0
  awk -F '\t' -v key="$1" '$1 == key { sub(/^[^\t]*\t/, ""); print; exit }' "$INSTALLER_JOURNAL"
}

installer_journal_write() {
  _journal_key="$1"
  _journal_value="$2"
  # Plain data only: never source/evaluate a saved journal.
  case "$_journal_value" in
    *"$(printf '\t')"*|*'
'*) printf 'Installer journal values must be single-line text.\n' >&2; return 1 ;;
  esac
  _journal_temp=$(mktemp "$INSTALLER_JOURNAL_DIR/.journal.XXXXXX") || return 1
  if [ -f "$INSTALLER_JOURNAL" ]; then
    awk -F '\t' -v key="$_journal_key" '$1 != key' "$INSTALLER_JOURNAL" > "$_journal_temp"
  fi
  printf '%s\t%s\n' "$_journal_key" "$_journal_value" >> "$_journal_temp"
  if [ -n "${INSTALLER_JOURNAL_OWNER:-}" ] && [ "$(id -u)" -eq 0 ]; then
    chown "$INSTALLER_JOURNAL_OWNER" "$_journal_temp"
  fi
  chmod 600 "$_journal_temp"
  mv -f "$_journal_temp" "$INSTALLER_JOURNAL"
}

installer_journal_begin() {
  # Core may run under sudo while its journal belongs to the invoking user.
  # Keep the recipient explicit; workspace journals default to their caller.
  INSTALLER_JOURNAL_OWNER="${3:-}"
  INSTALLER_JOURNAL_DIR="$2"
  mkdir -p "$INSTALLER_JOURNAL_DIR"
  INSTALLER_JOURNAL_DIR=$(cd "$INSTALLER_JOURNAL_DIR" && pwd -P)
  if [ -n "$INSTALLER_JOURNAL_OWNER" ] && [ "$(id -u)" -eq 0 ]; then
    [ "$INSTALLER_JOURNAL_DIR" = "$2" ] || {
      printf 'Installer journal directory is redirected: %s. Keep the original recovery directory; remove its redirection before retrying ownership recovery.\n' "$2" >&2
      return 1
    }
    chown -h "$INSTALLER_JOURNAL_OWNER" "$INSTALLER_JOURNAL_DIR"
  fi
  INSTALLER_JOURNAL="$INSTALLER_JOURNAL_DIR/$1.tsv"
  INSTALLER_PREVIOUS_STATE=""
  if [ -f "$INSTALLER_JOURNAL" ]; then
    [ -r "$INSTALLER_JOURNAL" ] || {
      printf 'Cannot read installer journal: %s. Its private recovery state belongs to another OS user. Keep it and re-run the same installer with sudo for the original invoking user.\n' "$INSTALLER_JOURNAL" >&2
      return 1
    }
    [ "$(installer_journal_read schema)" = "stackkit.installer-journal/v1" ] || {
      printf 'Unsupported installer journal: %s. Inspect it before retrying.\n' "$INSTALLER_JOURNAL" >&2
      return 1
    }
    INSTALLER_PREVIOUS_STATE=$(installer_journal_read state)
    if [ "$INSTALLER_PREVIOUS_STATE" != complete ]; then
      printf 'Resuming after installer phase %s; native checks re-observe the target.\n' "$(installer_journal_read phase)"
    fi
  else
    installer_journal_write schema stackkit.installer-journal/v1
  fi
  installer_journal_write state running
}

installer_phase() { installer_journal_write phase "$1"; }
installer_complete() { installer_journal_write state complete; }
installer_interrupted() {
  [ -n "${INSTALLER_JOURNAL:-}" ] || return 0
  [ "$1" -eq 0 ] && return 0
  [ "$(installer_journal_read state)" = complete ] && return 0
  installer_journal_write state interrupted || true
  printf 'Install interrupted during %s. Re-run the same installer with the same workspace; journal: %s\n' "$(installer_journal_read phase)" "$INSTALLER_JOURNAL" >&2
}

installer_workspace_begin() {
  mkdir -p "$HOMELAB_DIR"
  HOMELAB_DIR=$(cd "$HOMELAB_DIR" && pwd -P)
  export HOMELAB_DIR
  installer_journal_begin workspace "$HOMELAB_DIR/.stackkit/installer"
  INSTALLER_SAVED_KIT=$(installer_journal_read kit)
  # Intent saved before init also survives interruption before a spec exists.
  case "$INSTALLER_SAVED_KIT" in
    basement-kit) STACKKIT_PLACEMENT=home; export STACKKIT_PLACEMENT ;;
    cloud-kit) STACKKIT_PLACEMENT=cloud; export STACKKIT_PLACEMENT ;;
    *)
      if [ "${STACKKIT_PLACEMENT+x}" != x ]; then
        STACKKIT_PLACEMENT=$(installer_journal_read placement)
        export STACKKIT_PLACEMENT
      fi
      ;;
  esac
  # Recover omitted authoring inputs, including an explicitly empty selection
  # saved before init. Supplied environment values always take precedence.
  if [ "${STACKKIT_USE_CASES+x}" != x ] && [ "$(installer_journal_read use_cases_set)" = 1 ]; then
    STACKKIT_USE_CASES=$(installer_journal_read use_cases)
    export STACKKIT_USE_CASES
  fi
  # A homelab with an Owner lives where its StackSpec says: `stackkit user owner
  # migrate-domain` moves the address after the first install. Before that no
  # address can have changed, so the journal keeps what the person asked for and
  # a StackSpec that names something else is refused later.
  _spec_domain=$(workspace_spec_domain "$HOMELAB_DIR/stack-spec.yaml")
  _saved_domain=$(installer_journal_read domain)
  _saved_local_only=$(installer_journal_read local_only)
  if [ -n "$_spec_domain" ] && { [ -f "$HOMELAB_DIR/.stackkit/custody/owner.json" ] ||
    { [ -z "$_saved_domain" ] && [ "$_spec_domain" = lab.home ]; }; }; then
    _saved_domain="$_spec_domain"
    _saved_local_only=""
    [ "$_spec_domain" != lab.home ] || _saved_local_only=1
  fi
  # A DOMAIN given now also replaces a saved home-only choice that no StackSpec
  # holds yet.
  if [ "${DOMAIN+x}" = x ] && ! workspace_has_deployment_intent; then _saved_local_only=""; fi
  if [ "${DOMAIN+x}" != x ]; then DOMAIN="$_saved_domain"; export DOMAIN; fi
  if [ "${STACKKIT_LOCAL_ONLY+x}" != x ] && [ -n "$_saved_local_only" ]; then
    STACKKIT_LOCAL_ONLY="$_saved_local_only"
    export STACKKIT_LOCAL_ONLY
  fi
  if [ "${STACKKIT_ADMIN_EMAIL+x}" != x ]; then STACKKIT_ADMIN_EMAIL=$(installer_journal_read owner_email); export STACKKIT_ADMIN_EMAIL; fi
  if [ "${STACKKIT_OWNER_USERNAME+x}" != x ]; then STACKKIT_OWNER_USERNAME=$(installer_journal_read owner_username); export STACKKIT_OWNER_USERNAME; fi
  if [ "${STACKKIT_NAME+x}" != x ]; then STACKKIT_NAME=$(installer_journal_read name); export STACKKIT_NAME; fi
  if [ "${STACKKIT_PLATFORM+x}" != x ]; then STACKKIT_PLATFORM=$(installer_journal_read platform); export STACKKIT_PLATFORM; fi
  trap 'installer_workspace_exit "$?"' EXIT
  trap 'exit 129' HUP
  trap 'exit 130' INT
  trap 'exit 143' TERM
}

installer_workspace_exit() {
  _workspace_exit_code="$1"
  installer_interrupted "$_workspace_exit_code"
  if [ -n "${STACKKIT_SERVER_IMAGE_DIR:-}" ]; then
    rm -rf "$STACKKIT_SERVER_IMAGE_DIR"
  fi
  return "$_workspace_exit_code"
}

installer_save_inputs() {
  installer_journal_write domain "${DOMAIN_VALUE:-${DOMAIN:-}}"
  installer_journal_write local_only "${LOCAL_ONLY:-${STACKKIT_LOCAL_ONLY:-}}"
  installer_journal_write name "${STACK_NAME:-}"
  installer_journal_write owner_email "${ADMIN_EMAIL:-${STACKKIT_ADMIN_EMAIL:-${KOMBIFY_USER_EMAIL:-}}}"
  installer_journal_write owner_username "${OWNER_USERNAME:-${STACKKIT_OWNER_USERNAME:-}}"
  installer_journal_write platform "${PLATFORM_SELECTION:-}"
  installer_journal_write placement "${STACKKIT_PLACEMENT:-}"
  if [ "${STACKKIT_USE_CASES+x}" = x ] || [ "${INSTALLER_INTENT_COLLECTED:-}" = 1 ]; then
    installer_journal_write use_cases "${USE_CASES:-}"
    installer_journal_write use_cases_set 1
  fi
}

installer_save_intent() {
  installer_journal_write kit "$SELECTED_KIT"
  INSTALLER_INTENT_COLLECTED=1
  installer_save_inputs
}

# A failed/empty download must not look like a successful shell installation.
installer_run_entry() (
  if [ "$1" = --release-asset ]; then
    _entry_asset="$2"
    download_selected_release_asset "$_entry_asset" "$TMP/$_entry_asset" || {
      printf 'Could not download %s for release v%s; no kit installer was executed.\n' "$_entry_asset" "$LATEST" >&2
      return 1
    }
    verify_release_asset "$_entry_asset" || return 1
    STACKKIT_RELEASE_VERSION="v$LATEST" STACKKIT_CLI_INSTALLED_TAG="v$LATEST" sh "$TMP/$_entry_asset"
    return $?
  fi
  _entry_url="$1"
  shift
  _entry_script=$(mktemp) || return 1
  trap 'rm -f "$_entry_script"' EXIT
  curl -fsSL "$_entry_url" -o "$_entry_script" || return 1
  [ -s "$_entry_script" ] || { printf 'Empty installer download: %s\n' "$_entry_url" >&2; return 1; }
  sh "$_entry_script" "$@"
)

installer_ensure_release_kit() {
  if [ -z "${STACKKIT_CLI_INSTALLED_TAG:-}" ]; then
    STACKKIT_NO_BANNER=1 installer_run_entry "$2" "$1"
    return $?
  fi
  if [ "$STACKKIT_CLI_INSTALLED_TAG" = "${STACKKIT_RELEASE_VERSION:-}" ] &&
    [ -r "$HOME/.stackkits/$1/stackkit.yaml" ] &&
    [ "$(stackkit version 2>/dev/null | sed -nE '1s/^stackkit version v?([^[:space:]]+)[[:space:]]*$/v\1/p')" = "$STACKKIT_CLI_INSTALLED_TAG" ]; then
    return 0
  fi
  printf 'Expected stackkit and %s from %s; refusing to re-fetch the bootstrap.\n' "$1" "$STACKKIT_CLI_INSTALLED_TAG" >&2
  return 1
}

kit_placement() {
  case "${STACKKIT_PLACEMENT:-}" in
    home|cloud) printf '%s' "$STACKKIT_PLACEMENT" ;;
    "") printf 'home' ;;
    *) printf "Unsupported STACKKIT_PLACEMENT '%s'. Expected home or cloud.\n" "$STACKKIT_PLACEMENT" >&2; return 2 ;;
  esac
}

installer_require_vps_opt_in() {
  case "$DETECTED_ENV" in vps|cloud) ;; *) return 0 ;; esac
  [ -n "${1:-}" ] || [ "${STACKKIT_PLACEMENT:-}" = cloud ] || {
    case "$KOMBIFY_MSG_LANG" in
      de) printf '%s\n' 'Public Beta: Standard ist ein Heimserver (Basement Kit mit kombify.me-Fernzugriff).' \
        'Für einen öffentlichen VPS (Preview) erneut mit DOMAIN=example.com (eigene Domain, ACME Preview) starten.' \
        'Alternativ DOMAIN=<registrierter-name>.kombify.me oder STACKKIT_PLACEMENT=cloud setzen.' ;;
      *) printf '%s\n' 'Public Beta defaults to a home server (Basement Kit with kombify.me remote access).' \
        'For a public VPS (Preview), rerun with DOMAIN=example.com (your own domain, ACME Preview).' \
        'Or explicitly opt in with DOMAIN=<registered-name>.kombify.me or STACKKIT_PLACEMENT=cloud.' ;;
    esac >&2
    return 1
  }
}

cloud_execution_channel_key_dir() {
  printf '%s' "$HOMELAB_DIR/.stackkit/cloud-host-security/execution-channel"
}

execution_channel_username_from_workspace() {
  _user="${OWNER_USERNAME:-}"
  if [ -z "$_user" ] && [ -f "$HOMELAB_DIR/.stackkit/custody/owner.json" ]; then
    _owner_json="$HOMELAB_DIR/.stackkit/custody/owner.json"
    _user=$(sed -n '/"pocketId"/,/}/p' "$_owner_json" 2>/dev/null | sed -n 's/.*"username"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -1)
    if [ -z "$_user" ]; then
      _user=$(sed -n 's/.*"username"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$_owner_json" 2>/dev/null | head -1)
    fi
  fi
  if [ -z "$_user" ]; then
    _user="kombify"
  fi
  printf '%s' "$_user" | tr '[:upper:]' '[:lower:]' | sed 's/[^a-z0-9._-]/-/g; s/^[.-]*//; s/[.-]*$//; s/--*/-/g' | cut -c1-32
}

install_execution_channel_pubkey() {
  _home="${1:-}"
  _pub="${2:-}"
  _user="${3:-}"
  [ -n "$_home" ] && [ -s "$_pub" ] || return 0
  [ "$(id -u)" -eq 0 ] || return 0
  if [ -z "$_user" ]; then
    _user=$(basename "$_home")
  fi
  if ! id "$_user" >/dev/null 2>&1; then
    return 1
  fi
  _uid=$(id -u "$_user")
  _gid=$(id -g "$_user")
  _ssh_dir="$_home/.ssh"
  mkdir -p "$_ssh_dir"
  chown "$_uid:$_gid" "$_ssh_dir"
  chmod 700 "$_ssh_dir"
  touch "$_ssh_dir/authorized_keys"
  chown "$_uid:$_gid" "$_ssh_dir/authorized_keys"
  chmod 600 "$_ssh_dir/authorized_keys"
  _line=$(head -n 1 "$_pub")
  [ -n "$_line" ] || return 1
  if grep -Fqx "$_line" "$_ssh_dir/authorized_keys" 2>/dev/null; then
    return 0
  fi
  printf '%s\n' "$_line" >> "$_ssh_dir/authorized_keys"
}

install_execution_channel_pub_on_root() {
  install_execution_channel_pubkey "/root" "${1:-}" root
}

ensure_execution_channel_linux_user() {
  _user="${1:-}"
  [ -n "$_user" ] || return 1
  [ "$(id -u)" -eq 0 ] || return 1
  if id "$_user" >/dev/null 2>&1; then
    return 0
  fi
  command -v useradd >/dev/null 2>&1 || return 1
  useradd --create-home --shell /bin/bash "$_user"
}

install_execution_channel_sudoers() {
  _user="${1:-}"
  [ -n "$_user" ] || return 1
  [ "$(id -u)" -eq 0 ] || return 1
  _sudoers="/etc/sudoers.d/60-stackkits-execution-channel"
  _content="# Managed by StackKits Cloud host security. Do not edit.
$_user ALL=(ALL) NOPASSWD:ALL
"
  if [ -f "$_sudoers" ] && grep -Fq "$_user ALL=(ALL) NOPASSWD:ALL" "$_sudoers" 2>/dev/null; then
    return 0
  fi
  printf '%s' "$_content" > "$_sudoers"
  chmod 440 "$_sudoers"
}

provision_execution_channel_account() {
  _pub="${1:-}"
  _user="${2:-}"
  [ -s "$_pub" ] && [ -n "$_user" ] || return 1
  ensure_execution_channel_linux_user "$_user" || return 1
  _home=$(getent passwd "$_user" 2>/dev/null | cut -d: -f6)
  [ -n "$_home" ] || _home="/home/$_user"
  install_execution_channel_pubkey "$_home" "$_pub" "$_user" || return 1
  install_execution_channel_sudoers "$_user" || return 1
}

ensure_cloud_execution_channel_key() {
  _key_dir=$(cloud_execution_channel_key_dir)
  _key="$_key_dir/id_ed25519"
  _pub="$_key.pub"
  command -v ssh-keygen >/dev/null 2>&1 || return 1
  if [ ! -s "$_key" ] || [ ! -s "$_pub" ]; then
    mkdir -p "$_key_dir"
    chmod 700 "$_key_dir"
    rm -f "$_key" "$_pub"
    ssh-keygen -q -t ed25519 -N '' -C stackkits-cloud-execution-channel -f "$_key"
    chmod 600 "$_key"
    chmod 644 "$_pub"
  fi
  if [ "$(id -u)" -ne 0 ]; then
    return 0
  fi
  # POSIX sh has no locals: the helpers below reassign _user, so keep the
  # channel account name in its own variable.
  _channel_user=$(execution_channel_username_from_workspace)
  install_execution_channel_pub_on_root "$_pub" || return 1
  provision_execution_channel_account "$_pub" "$_channel_user" || return 1
}

verify_execution_channel_account_ready() {
  _user=$(execution_channel_username_from_workspace)
  _pub="$(cloud_execution_channel_key_dir)/id_ed25519.pub"
  [ -s "$_pub" ] || return 1
  id "$_user" >/dev/null 2>&1 || return 1
  _home=$(getent passwd "$_user" 2>/dev/null | cut -d: -f6)
  [ -n "$_home" ] || return 1
  _line=$(head -n 1 "$_pub")
  [ -n "$_line" ] || return 1
  grep -Fqx "$_line" "$_home/.ssh/authorized_keys" 2>/dev/null
}

# StackKits install into a guest VM on a hypervisor, never onto the hypervisor
# host: Docker and the StackKit services would share the host with its guests.
stop_on_hypervisor_host() {
  [ -d /etc/pve ] || command -v pveversion >/dev/null 2>&1 || return 0
  [ "${STACKKIT_ALLOW_HYPERVISOR_HOST:-}" = "1" ] && return 0
  printf '\033[1;31m==> %s\033[0m\n' "This host is a Proxmox VE hypervisor. StackKits install into a guest VM, not onto the hypervisor host." >&2
  echo "  Create an Ubuntu 26.04 LTS VM on this host (or let kombify Homelab create it) and run the installer inside that VM (Ubuntu 24.04 LTS is the other target; which release has lifecycle evidence on each system is at https://stackkit.cc/compatibility):" >&2
  echo "    curl -sSL https://install.stackkit.cc | sh" >&2
  echo "  To install on the hypervisor host anyway, rerun with STACKKIT_ALLOW_HYPERVISOR_HOST=1." >&2
  exit 1
}

# `stackkit host environment` (CLI releases up to v0.32.1) compares the public
# IP it sees with the interface addresses. On a dual-stack home network that
# public IP is the host's own global IPv6 address, which sits on the interface,
# so a home server reads as a public server. A public server carries its public
# IPv4 on an interface or answers a cloud metadata endpoint; a home server
# reaches the internet through NAT with a private IPv4. Re-check a "vps" verdict
# over IPv4 and export the corrected environment for the CLI steps that follow.
refine_home_network_detection() {
  [ "${DETECTED_ENV:-}" = "vps" ] || return 0
  [ -z "${STACKKIT_NETWORK_ENV:-}" ] || return 0
  command -v curl >/dev/null 2>&1 || return 0
  if curl -s -o /dev/null --connect-timeout 1 --max-time 2 http://169.254.169.254/ 2>/dev/null; then
    return 0
  fi
  _public_ipv4=$(curl -4 -fsS --max-time 5 https://api.ipify.org 2>/dev/null || true)
  case "$_public_ipv4" in
    ''|*[!0-9.]*) return 0 ;;
  esac
  if command -v ip >/dev/null 2>&1; then
    _local_ipv4=$(ip -4 -o addr show 2>/dev/null | awk '{print $4}' | cut -d/ -f1)
  else
    _local_ipv4=$(hostname -I 2>/dev/null || true)
  fi
  [ -n "$_local_ipv4" ] || return 0
  if printf '%s\n' $_local_ipv4 | grep -Fxq "$_public_ipv4"; then
    return 0
  fi
  DETECTED_ENV="home"
  PUBLIC_SERVER="false"
  STACKKIT_NETWORK_ENV="home"
  export STACKKIT_NETWORK_ENV
}

workspace_spec_domain() {
  _spec="${1:-}"
  [ -f "$_spec" ] || return 0
  # Match compact or pretty-printed JSON ("domain": { "base": "..." })
  _d=$(tr -d '\r\n\t ' < "$_spec" | grep -o '"domain":{"base":"[^"]*"' | head -1 | sed -E 's/.*"base":"([^"]+)".*/\1/' || true)
  if [ -z "$_d" ]; then
    # Match nested YAML:
    #   domain:
    #     base: example.com
    _d=$(awk '
      /^[[:space:]]*domain:[[:space:]]*$/ { in_dom=1; next }
      in_dom && /^[[:space:]]*base:[[:space:]]*/ {
        sub(/^[[:space:]]*base:[[:space:]]*/, "")
        gsub(/["'\''[:space:]]/, "")
        print
        exit
      }
      in_dom && /^[^[:space:]]/ { in_dom=0 }
    ' "$_spec" || true)
  fi
  if [ -z "$_d" ]; then
    _d=$(sed -nE 's/^[[:space:]]*domain:[[:space:]]*([A-Za-z0-9.-]+)[[:space:]]*$/\1/p' "$_spec" | head -1 || true)
  fi
  printf '%s' "$_d"
}

workspace_has_deployment_intent() {
  [ -f "$HOMELAB_DIR/stack-spec.yaml" ] || \
  [ -f "$HOMELAB_DIR/.stackkit/resolved-plan.json" ] || \
  [ -f "$HOMELAB_DIR/deploy/.stackkit/resolved-plan.json" ]
}

workspace_apply_incomplete() {
  workspace_has_deployment_intent || return 1
  [ -f "$HOMELAB_DIR/.stackkit/access.json" ] && return 1
  return 0
}

# `stackkit host prepare` reads the workspace from its working directory, and
# the installer calls this before it changes into the workspace, so run it
# there explicitly.
run_stackkit_host_prepare() {
  command -v stackkit >/dev/null 2>&1 || return 0
  stackkit host prepare --help >/dev/null 2>&1 || return 0
  if [ "$(id -u)" -eq 0 ]; then
    (cd "$HOMELAB_DIR" && stackkit host prepare)
  elif command -v sudo >/dev/null 2>&1; then
    _stackkit_bin=$(command -v stackkit 2>/dev/null)
    [ -n "$_stackkit_bin" ] || return 1
    installer_need_sudo || return 1
    (cd "$HOMELAB_DIR" && sudo ${STACKKIT_SKIP_APPLY:+-n} "$_stackkit_bin" host prepare)
  fi
}

prepare_cloud_install_host() {
  case "${SELECTED_KIT:-cloud-kit}" in
    cloud-kit) ;;
    *) return 0 ;;
  esac
  ensure_cloud_execution_channel_key || return 1
  run_stackkit_host_prepare || return 1
  if [ "$(id -u)" -eq 0 ]; then
    verify_execution_channel_account_ready || return 1
  fi
}
