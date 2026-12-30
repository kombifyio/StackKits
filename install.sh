#!/bin/sh
# =============================================================================
# StackKits CLI installer — shared core used by all stackkit installers.
# =============================================================================
# Usage (direct):
#   curl -sSL https://install.stackkit.cc | sh                        # CLI, then ask to install a StackKit
#   curl -sSL https://install.stackkit.cc | STACKKIT_CLI_ONLY=1 sh    # CLI + public kit catalog only
#   curl -sSL https://install.stackkit.cc | sh -s -- basement-kit     # CLI + basement-kit
#   curl -sSL https://install.stackkit.cc | sh -s -- cloud-kit        # CLI + cloud-kit
#   curl -sSL https://install.stackkit.cc | sh -s -- modern-homelab   # CLI + Modern Homelab Preview
#
# StackKits ships Stable only (D-2026-11-07-07): the installer takes the newest
# regular release named by the mirror's latest.json, or the exact
# STACKKIT_RELEASE_VERSION. Test evidence is reported for that release only and
# never selects another one. An unreadable latest.json stops the installer.
#
# Called by the short website entrypoints (`base.stackkit.cc`,
# `cloud.stackkit.cc`) to provide the shared install + kit-download step
# before the kit-specific flow. The retired `base-kit` name is rejected.
# STACKKIT_CLI_ONLY=1 keeps this script from launching a kit installer.
# STACKKIT_PLACEMENT=cloud explicitly selects Cloud Kit Preview; the default
# is Basement Kit. A public VPS requires an explicit address or cloud opt-in.
# KOMBIFY_LANG (or LC_ALL, LC_MESSAGES, LANG) sets the language of the
# installer notices: en, de, es, fr, hi, ar, zh-Hans; default en.
# =============================================================================
set -eu

# BEGIN STACKKIT_BOOTSTRAP_SOURCE
# stdin has no script directory; the website projection inlines these helpers.
case "$0" in
  */install.sh|install.sh)
    _INSTALL_SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd -P)
    # shellcheck source=install-host-bootstrap.sh
    . "$_INSTALL_SCRIPT_DIR/install-host-bootstrap.sh"
    ;;
  *) printf 'Use the complete entrypoint: curl -fsSL https://install.stackkit.cc | sh\n' >&2; exit 2 ;;
esac
# END STACKKIT_BOOTSTRAP_SOURCE

# Installer notices follow the person's language: KOMBIFY_LANG, then LC_ALL,
# LC_MESSAGES, LANG, else English. The value is case-insensitive and its
# language part ends at "_", ".", "-" or "@".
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

# KIT_NAME controls which kit definitions are downloaded alongside the binary.
# ""             → CLI + catalog, then ask to install a StackKit (default yes)
# "basement-kit" → CLI + basement-kit definitions
# "cloud-kit"    → CLI + cloud-kit definitions
# "modern-homelab" → CLI + Modern Homelab Preview definitions
KIT_NAME=""
INSTALL_KITS=""
# Accept --local-only as the explicit opt-in to local-only mode; reject unknown
# options before the journal records one as the kit.
for _arg in "$@"; do
  case "$_arg" in
    --local-only)
      STACKKIT_LOCAL_ONLY=1
      export STACKKIT_LOCAL_ONLY
      ;;
    -*)
      echo "Error: unknown option '${_arg}'. Usage: install.sh [--local-only] [basement-kit|cloud-kit|modern-homelab|all]" >&2
      exit 2
      ;;
    *)
      if [ -n "$KIT_NAME" ]; then
        echo "Error: unexpected argument '${_arg}'. Usage: install.sh [--local-only] [basement-kit|cloud-kit|modern-homelab|all]" >&2
        exit 2
      fi
      KIT_NAME="$_arg"
      ;;
  esac
done

# Allow callers (e.g. base-install.sh) to suppress the banner.
if [ "${STACKKIT_NO_BANNER:-}" != "1" ]; then
  printf '\033[38;5;208m'
  cat <<'BANNER'

     _             _    _    _ _
 ___| |_ __ _  ___| | _| | _(_) |_
/ __| __/ _` |/ __| |/ / |/ / | __|
\__ \ || (_| | (__|   <|   <| | |_
|___/\__\__,_|\___|_|\_\_|\_\_|\__|

BANNER
  printf '\033[0m'
fi

REPO="${STACKKIT_RELEASE_REPO:-kombifyio/stackKits}"
# Releases download from the Cloudflare R2 mirror on assets.kombify.io
# (scripts/release/mirror-releases-r2.mjs); its index.json and latest.json
# keep the GitHub release-list shape. Another STACKKIT_RELEASE_REPO reads
# GitHub directly unless it names its own STACKKIT_RELEASE_MIRROR_URL.
RELEASE_MIRROR_URL="${STACKKIT_RELEASE_MIRROR_URL:-}"
if [ -z "$RELEASE_MIRROR_URL" ] && [ "$REPO" = kombifyio/stackKits ]; then
  RELEASE_MIRROR_URL="https://assets.kombify.io/stackkits/releases"
fi
RELEASE_MIRROR_URL="${RELEASE_MIRROR_URL%/}"
# One source names the release to install: the mirror's latest.json, a source
# the caller names, or GitHub Latest for a repository without a mirror. It is
# never replaced by another source, which could name an older release.
RELEASE_FROM_GITHUB=0
if [ -n "${STACKKIT_RELEASE_API_URL:-}" ]; then
  RELEASE_API_URL=$STACKKIT_RELEASE_API_URL
elif [ -n "$RELEASE_MIRROR_URL" ]; then
  RELEASE_API_URL="$RELEASE_MIRROR_URL/latest.json"
else
  RELEASE_API_URL="https://api.github.com/repos/$REPO/releases/latest"
  RELEASE_FROM_GITHUB=1
fi
RELEASES_PAGE_URL="${STACKKIT_RELEASES_PAGE_URL:-https://github.com/$REPO/releases/latest}"
# recommended.json carries the test evidence of the newest release:
# recommended_tag repeats newest_tag once every declared test lane passed on it
# and is null before. A caller that names its own release API has none.
EVIDENCE_URL="${STACKKIT_RELEASE_RECOMMENDED_URL:-}"
if [ -z "$EVIDENCE_URL" ] && [ -n "$RELEASE_MIRROR_URL" ] && [ -z "${STACKKIT_RELEASE_API_URL:-}" ]; then
  EVIDENCE_URL="$RELEASE_MIRROR_URL/recommended.json"
fi
# STACKKIT_INSTALL_DIR relocates the binaries (default /usr/local/bin); the
# provider mirror goes to ../lib/stackkit/providers beside that directory.
INSTALL_DIR="${STACKKIT_INSTALL_DIR:-/usr/local/bin}"

# Kit definitions belong to the INVOKING user, even under `curl | sudo sh`:
# with plain $HOME they would land in /root/.stackkits and the printed next
# steps (stackkit init as the normal user) would not find them.
TARGET_USER="$(id -un)"
TARGET_HOME="$HOME"
if [ "$(id -u)" -eq 0 ] && [ -n "${SUDO_USER:-}" ] && [ "$SUDO_USER" != "root" ]; then
  sudo_home="$(getent passwd "$SUDO_USER" 2>/dev/null | cut -d: -f6 || true)"
  if [ -n "$sudo_home" ] && [ -d "$sudo_home" ]; then
    TARGET_USER="$SUDO_USER"
    TARGET_HOME="$sudo_home"
  fi
fi

installer_journal_begin core "$(cd "$TARGET_HOME" && pwd -P)/.stackkits/installer" "$TARGET_USER"
TMP=""
trap '_installer_exit_code=$?; installer_interrupted "$_installer_exit_code"; [ -z "$TMP" ] || rm -rf "$TMP"' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
# An interrupted core install starts again with the newest release and installs
# its whole payload. The release saved in the journal never selects a version;
# only STACKKIT_RELEASE_VERSION of this run pins one.
if [ "$INSTALLER_PREVIOUS_STATE" != complete ]; then
  [ "$#" -ne 0 ] || KIT_NAME=$(installer_journal_read kit)
  if [ "${STACKKIT_CLI_ONLY+x}" != x ]; then
    STACKKIT_CLI_ONLY=$(installer_journal_read cli_only)
    export STACKKIT_CLI_ONLY
  fi
fi
installer_journal_write kit "$KIT_NAME"
installer_journal_write cli_only "${STACKKIT_CLI_ONLY:-}"
installer_phase resolve-release

GITHUB_AUTH_HEADER=""
if [ -n "${STACKKIT_GITHUB_TOKEN:-}" ]; then
  GITHUB_AUTH_HEADER="Authorization: Bearer ${STACKKIT_GITHUB_TOKEN}"
fi

# The GitHub token goes to GitHub only, never to the download mirror.
curl_release() {
  if [ -n "$GITHUB_AUTH_HEADER" ]; then
    for _curl_arg in "$@"; do
      case "$_curl_arg" in
        https://api.github.com/*|https://github.com/*)
          curl -H "$GITHUB_AUTH_HEADER" "$@"
          return
          ;;
      esac
    done
  fi
  curl "$@"
}

# release_tag FIELD reads one exact x.y.z release tag from release JSON on
# stdin. It prints nothing when the field is missing, malformed or ambiguous.
release_tag() {
  grep -Eo "\"$1\"[[:space:]]*:[[:space:]]*(\"[^\"]*\"|null)" | sort -u |
    awk 'NR == 1 { line = $0 } END { if (NR == 1) print line }' |
    sed -nE 's/^[^:]*:[[:space:]]*"v([0-9]+\.[0-9]+\.[0-9]+)"$/\1/p'
}

fetch_release_document() {
  curl_release -fsSL --connect-timeout 10 --max-time 30 "$1" 2>/dev/null || true
}

resolve_release_from_redirect() {
  effective_url="$(curl -fsSL -I -o /dev/null -w '%{url_effective}' "$RELEASES_PAGE_URL" 2>/dev/null || true)"
  printf '%s' "$effective_url" | sed -nE 's#.*/releases/tag/v([0-9]+\.[0-9]+\.[0-9]+)$#\1#p' | head -1
}

download_release_asset() {
  src="$1"
  dst="$2"
  case "$src" in
    https://github.com/*)
      if [ -n "$GITHUB_AUTH_HEADER" ]; then
        if curl_release -fsSL "$src" -o "$dst"; then
          return 0
        fi
        echo "  -> Authenticated download failed; retrying without GitHub token"
      fi
      ;;
  esac
  curl -fsSL "$src" -o "$dst"
}

# --- Detect platform ----------------------------------------------------------

if [ "${STACKKIT_SKIP_RELEASE_INSTALL:-}" != "1" ]; then
OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m)
case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) echo "Error: unsupported architecture: $ARCH" >&2; exit 1 ;;
esac
case "$OS" in
  linux|darwin) ;;
  *) echo "Error: unsupported OS: $OS" >&2; exit 1 ;;
esac

# --- Resolve latest release ---------------------------------------------------

echo "Resolving the newest stackkit release..."
RELEASE_JSON=""
# version_newer A B: A is a later x.y.z than B.
version_newer() {
  printf '%s\n%s\n' "$1" "$2" | awk -F. 'NR == 1 { a = $1; b = $2; c = $3; next }
    { exit !(a > $1 || (a == $1 && (b > $2 || (b == $2 && c > $3)))) }'
}
if [ -n "${STACKKIT_RELEASE_VERSION:-}" ]; then
  LATEST=$(printf '%s' "$STACKKIT_RELEASE_VERSION" | sed -E 's/^v//')
  echo "  -> pinned to v${LATEST} via STACKKIT_RELEASE_VERSION (existence verified at download)"
else
  LATEST=$(fetch_release_document "$RELEASE_API_URL" | release_tag tag_name)
  if [ -z "$LATEST" ] && [ "$RELEASE_FROM_GITHUB" = 1 ]; then
    # The same GitHub Latest, without the token and without the API rate limit.
    echo "  -> Latest-release lookup did not return a tag; checking the GitHub release redirect"
    LATEST=$(resolve_release_from_redirect)
  fi
  if [ -z "$LATEST" ]; then
    DIAG_STATUS=$(curl_release -sSL --connect-timeout 10 --max-time 30 -o /dev/null -w '%{http_code}' "$RELEASE_API_URL" 2>/dev/null || true)
    echo "Error: could not determine the newest release; nothing was installed." >&2
    echo "  diagnostics: $RELEASE_API_URL -> HTTP ${DIAG_STATUS:-000}" >&2
    case "${DIAG_STATUS:-000}" in
      403) echo "  hint: HTTP 403 from GitHub usually means an unauthenticated rate limit; set STACKKIT_GITHUB_TOKEN and retry." >&2 ;;
      000) echo "  hint: the request did not complete; check network, DNS and proxy, then run the same command again." >&2 ;;
      *) echo "  hint: run the same command again in a few minutes, or set STACKKIT_RELEASE_VERSION=<tag> to install one exact release." >&2 ;;
    esac
    echo "Check https://github.com/$REPO/releases" >&2
    exit 1
  fi
  EVIDENCE_DOC=""
  [ -z "$EVIDENCE_URL" ] || EVIDENCE_DOC=$(fetch_release_document "$EVIDENCE_URL")
  EVIDENCE_NEWEST=$(printf '%s\n' "$EVIDENCE_DOC" | release_tag newest_tag)
  EVIDENCE_PASSED=$(printf '%s\n' "$EVIDENCE_DOC" | release_tag recommended_tag)
  if [ -n "$EVIDENCE_NEWEST" ] && version_newer "$EVIDENCE_NEWEST" "$LATEST"; then
    echo "Error: the release sources disagree about the newest release (v${LATEST} and v${EVIDENCE_NEWEST}); nothing was installed." >&2
    echo "  A release may be publishing right now. Run the same command again in a few minutes." >&2
    exit 1
  fi
  # The installer never moves a host backwards: a newer stackkit already in
  # INSTALL_DIR stays unless STACKKIT_RELEASE_VERSION names the release.
  INSTALLED_VERSION=""
  if [ -x "$INSTALL_DIR/stackkit" ]; then
    INSTALLED_VERSION=$("$INSTALL_DIR/stackkit" version 2>/dev/null \
      | sed -nE '1s/^stackkit version v?([0-9]+\.[0-9]+\.[0-9]+)[[:space:]]*$/\1/p' || true)
  fi
  if [ -n "$INSTALLED_VERSION" ] && version_newer "$INSTALLED_VERSION" "$LATEST"; then
    echo "  -> keeping the installed v${INSTALLED_VERSION}: it is newer than the published v${LATEST}"
    LATEST=$INSTALLED_VERSION
  elif [ -n "$EVIDENCE_URL" ]; then
    if [ "$EVIDENCE_NEWEST" = "$LATEST" ] && [ "$EVIDENCE_PASSED" = "$LATEST" ]; then
      # The declared test lanes run Linux amd64 guests only.
      LANE_SCOPE="Linux amd64 guests"
      if [ "$OS/$ARCH" != linux/amd64 ]; then
        LANE_SCOPE="Linux amd64 guests; no lane ran this ${OS}/${ARCH} build"
      fi
      echo "  -> newest release v${LATEST}: every declared test lane passed on it (${LANE_SCOPE}; https://stackkit.cc/compatibility)"
    elif [ "$EVIDENCE_NEWEST" = "$LATEST" ]; then
      echo "  -> newest release v${LATEST}: not every declared test lane has passed on it yet (https://stackkit.cc/compatibility)"
    else
      echo "  -> newest release v${LATEST}: no test evidence for it could be read (https://stackkit.cc/compatibility)"
    fi
  fi
fi
echo "  -> v${LATEST} (${OS}/${ARCH})"

# --- Select archive -----------------------------------------------------------
# Kit bundles include the binary plus the public StackKit definitions.

case "$KIT_NAME" in
  basement-kit)
    ARCHIVE="stackkits-basement-kit_${LATEST}_${OS}_${ARCH}.tar.gz"
    INSTALL_KITS="basement-kit"
    ;;
  cloud-kit)
    ARCHIVE="stackkits-cloud-kit_${LATEST}_${OS}_${ARCH}.tar.gz"
    INSTALL_KITS="cloud-kit"
    ;;
  modern-homelab)
    ARCHIVE="stackkits-modern-homelab_${LATEST}_${OS}_${ARCH}.tar.gz"
    INSTALL_KITS="modern-homelab"
    ;;
  base-kit)
    echo "Error: 'base-kit' is retired. Use basement-kit." >&2
    exit 1
    ;;
  all)
    ARCHIVE="stackkits_${LATEST}_${OS}_${ARCH}.tar.gz"
    INSTALL_KITS="basement-kit cloud-kit modern-homelab"
    ;;
  "")
    ARCHIVE="stackkits_${LATEST}_${OS}_${ARCH}.tar.gz"
    INSTALL_KITS="basement-kit cloud-kit modern-homelab"
    ;;
  *)
    echo "Error: unknown kit '${KIT_NAME}'. Available: basement-kit, cloud-kit, modern-homelab, all" >&2
    exit 1
    ;;
esac

# --- Download & install binary ------------------------------------------------

DOWNLOAD_BASE_OVERRIDE="${STACKKIT_RELEASE_DOWNLOAD_BASE_URL:-}"
GITHUB_DOWNLOAD_BASE="https://github.com/$REPO/releases/download/v${LATEST}"
if [ -n "$DOWNLOAD_BASE_OVERRIDE" ]; then
  DOWNLOAD_BASE=$DOWNLOAD_BASE_OVERRIDE
elif [ -n "$RELEASE_MIRROR_URL" ]; then
  DOWNLOAD_BASE="$RELEASE_MIRROR_URL/v${LATEST}"
else
  DOWNLOAD_BASE=$GITHUB_DOWNLOAD_BASE
fi
URL="${DOWNLOAD_BASE%/}/${ARCHIVE}"
installer_journal_write release "$LATEST"
installer_phase download
TMP=$(mktemp -d)

release_asset_api_url() {
  asset_name="$1"
  printf '%s\n' "$RELEASE_JSON" | awk -v target="$asset_name" '
    /"url": "https:\/\/api.github.com\/repos\/.*\/releases\/assets\/[0-9]+"/ {
      api_url=$0
      sub(/.*"url": "/, "", api_url)
      sub(/".*/, "", api_url)
      next
    }
    /"name":/ {
      name=$0
      sub(/.*"name": "/, "", name)
      sub(/".*/, "", name)
      if (name == target && api_url != "") {
        print api_url
        exit
      }
    }
    /^[[:space:]]*}/ {
      api_url=""
    }
  '
}

ASSET_API_URL=""
if [ -n "$GITHUB_AUTH_HEADER" ] && [ -z "$DOWNLOAD_BASE_OVERRIDE" ] && [ "${STACKKIT_USE_RELEASE_ASSET_API:-0}" = "1" ]; then
  if [ -z "$RELEASE_JSON" ]; then
    RELEASE_TAG_API_URL="${STACKKIT_RELEASE_TAG_API_URL:-https://api.github.com/repos/$REPO/releases/tags/v${LATEST}}"
    RELEASE_JSON=$(curl_release -sSL "$RELEASE_TAG_API_URL")
  fi
  ASSET_API_URL=$(release_asset_api_url "$ARCHIVE")
  if [ -z "$ASSET_API_URL" ]; then
    echo "Error: release v${LATEST} does not contain asset ${ARCHIVE}." >&2
    echo "Check https://github.com/$REPO/releases/tag/v${LATEST}" >&2
    exit 1
  fi
fi

if [ -n "$ASSET_API_URL" ]; then
  echo "Downloading ${URL} via GitHub release asset API..."
  curl_release -H "Accept: application/octet-stream" -fsSL "$ASSET_API_URL" -o "$TMP/$ARCHIVE"
else
  echo "Downloading ${URL}..."
  if ! download_release_asset "$URL" "$TMP/$ARCHIVE"; then
    # The mirror keeps recent releases; an older pinned release (or one still
    # being mirrored) comes from GitHub Releases, never from a Render origin.
    if [ -n "$DOWNLOAD_BASE_OVERRIDE" ] || [ "$DOWNLOAD_BASE" = "$GITHUB_DOWNLOAD_BASE" ]; then
      exit 1
    fi
    DOWNLOAD_BASE=$GITHUB_DOWNLOAD_BASE
    URL="${DOWNLOAD_BASE}/${ARCHIVE}"
    echo "  -> v${LATEST} is not on the download mirror; downloading ${URL}..."
    download_release_asset "$URL" "$TMP/$ARCHIVE"
  fi
fi

# --- Verify the archive against the release checksums ------------------------
# Every release publishes checksums.txt next to its archives. The install fails
# closed when the checksum file is missing or does not match; set
# STACKKIT_SKIP_CHECKSUM_VERIFY=1 only after verifying the archive yourself.

CHECKSUMS_FILE="checksums.txt"

sha256_of_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  elif command -v openssl >/dev/null 2>&1; then
    openssl dgst -sha256 "$1" | awk '{print $NF}'
  else
    return 1
  fi
}

download_selected_release_asset() (
  _selected_name="$1"
  _selected_dst="$2"
  if [ -n "$ASSET_API_URL" ]; then
    _selected_url=$(release_asset_api_url "$_selected_name")
    [ -n "$_selected_url" ] && curl_release -H "Accept: application/octet-stream" -fsSL "$_selected_url" -o "$_selected_dst"
  else
    download_release_asset "${DOWNLOAD_BASE%/}/$_selected_name" "$_selected_dst" ||
      { [ -z "$DOWNLOAD_BASE_OVERRIDE" ] && [ "$DOWNLOAD_BASE" != "$GITHUB_DOWNLOAD_BASE" ] &&
        download_release_asset "$GITHUB_DOWNLOAD_BASE/$_selected_name" "$_selected_dst"; }
  fi
)

load_release_checksums() {
  if ! download_selected_release_asset "$CHECKSUMS_FILE" "$TMP/$CHECKSUMS_FILE" || [ ! -s "$TMP/$CHECKSUMS_FILE" ]; then
    echo "Error: could not download ${CHECKSUMS_FILE} for release v${LATEST}; refusing to execute unverified release assets." >&2
    return 1
  fi
}

verify_release_asset() (
  _verified_name="$1"
  EXPECTED_SHA256=$(awk -v name="$_verified_name" '$2 == name { print $1; exit }' "$TMP/$CHECKSUMS_FILE")
  if [ -z "$EXPECTED_SHA256" ]; then
    echo "Error: ${CHECKSUMS_FILE} of release v${LATEST} has no entry for ${_verified_name}." >&2
    return 1
  fi
  if ! ACTUAL_SHA256=$(sha256_of_file "$TMP/$_verified_name"); then
    echo "Error: no sha256sum, shasum, or openssl available to verify ${_verified_name}." >&2
    return 1
  fi
  if [ "$ACTUAL_SHA256" != "$EXPECTED_SHA256" ]; then
    echo "Error: checksum mismatch for ${_verified_name}." >&2
    echo "  expected: ${EXPECTED_SHA256}" >&2
    echo "  actual:   ${ACTUAL_SHA256}" >&2
    return 1
  fi
  echo "Verified ${_verified_name} against ${CHECKSUMS_FILE} (sha256 ${EXPECTED_SHA256})."
)

if [ "${STACKKIT_SKIP_CHECKSUM_VERIFY:-0}" != "1" ]; then
  load_release_checksums
  verify_release_asset "$ARCHIVE"
fi

installer_phase verify-archive
tar xzf "$TMP/$ARCHIVE" -C "$TMP"

if [ ! -f "$TMP/tofu" ]; then
  echo "Error: release archive is missing packaged OpenTofu binary." >&2
  echo "This StackKit release is invalid; OpenTofu must ship with the package." >&2
  exit 1
fi

installer_phase install-toolchain
if [ "$(id -u)" -eq 0 ]; then
  install -m 755 "$TMP/stackkit" "$INSTALL_DIR/stackkit"
  install -m 755 "$TMP/tofu" "$INSTALL_DIR/tofu"
  if [ -f "$TMP/terramate" ]; then
    install -m 755 "$TMP/terramate" "$INSTALL_DIR/terramate"
  fi
  if [ -f "$TMP/stackkit-server" ]; then
    install -m 755 "$TMP/stackkit-server" "$INSTALL_DIR/stackkit-server"
  fi
  if [ -f "$TMP/stackkit-mcp" ]; then
    install -m 755 "$TMP/stackkit-mcp" "$INSTALL_DIR/stackkit-mcp"
  fi
  if [ -f "$TMP/stackkit-content-bridge" ]; then
    install -m 755 "$TMP/stackkit-content-bridge" "$INSTALL_DIR/stackkit-content-bridge"
  fi
else
  echo "  -> Need sudo to install to $INSTALL_DIR"
  installer_need_sudo || exit 1
  sudo install -m 755 "$TMP/stackkit" "$INSTALL_DIR/stackkit"
  sudo install -m 755 "$TMP/tofu" "$INSTALL_DIR/tofu"
  if [ -f "$TMP/terramate" ]; then
    sudo install -m 755 "$TMP/terramate" "$INSTALL_DIR/terramate"
  fi
  if [ -f "$TMP/stackkit-server" ]; then
    sudo install -m 755 "$TMP/stackkit-server" "$INSTALL_DIR/stackkit-server"
  fi
  if [ -f "$TMP/stackkit-mcp" ]; then
    sudo install -m 755 "$TMP/stackkit-mcp" "$INSTALL_DIR/stackkit-mcp"
  fi
  if [ -f "$TMP/stackkit-content-bridge" ]; then
    sudo install -m 755 "$TMP/stackkit-content-bridge" "$INSTALL_DIR/stackkit-content-bridge"
  fi
fi

# The OpenTofu executor installs providers only from the packaged offline
# mirror; the CLI resolves it at ../lib/stackkit/providers beside its binary.
if [ -d "$TMP/providers" ]; then
  as_root=""
  [ "$(id -u)" -eq 0 ] || as_root="sudo"
  $as_root mkdir -p "$INSTALL_DIR/../lib/stackkit"
  PROVIDERS_DIR="$(cd "$INSTALL_DIR/../lib/stackkit" && pwd)/providers"
  $as_root rm -rf "$PROVIDERS_DIR"
  $as_root cp -R "$TMP/providers" "$PROVIDERS_DIR"
  $as_root chmod -R a+rX,go-w "$PROVIDERS_DIR"
  echo "  -> Installed the OpenTofu provider mirror to $PROVIDERS_DIR"
fi

# The Coolify relocation engine (`stackkit relocate`, Linux only) lives beside
# the provider mirror; the CLI resolves ../lib/stackkit/coolify-mirror and
# accepts only the build pinned by this release.
if [ -f "$TMP/coolify-mirror" ]; then
  as_root=""
  [ "$(id -u)" -eq 0 ] || as_root="sudo"
  $as_root mkdir -p "$INSTALL_DIR/../lib/stackkit"
  ENGINE_PATH="$(cd "$INSTALL_DIR/../lib/stackkit" && pwd)/coolify-mirror"
  $as_root install -m 755 "$TMP/coolify-mirror" "$ENGINE_PATH"
  echo "  -> Installed the Coolify relocation engine to $ENGINE_PATH"
fi

# immich-go, the Takeout importer of the Photos import (AGPL-3.0, run as its own
# process by kombify-connect, never linked). It lives beside the relocation
# engine with its upstream license; kombify-connect takes this path as
# `apps.photos.importer` (/usr/local/lib/stackkit/immich-go by default).
if [ -f "$TMP/immich-go" ]; then
  as_root=""
  [ "$(id -u)" -eq 0 ] || as_root="sudo"
  $as_root mkdir -p "$INSTALL_DIR/../lib/stackkit/licenses/immich-go"
  IMPORTER_PATH="$(cd "$INSTALL_DIR/../lib/stackkit" && pwd)/immich-go"
  $as_root install -m 755 "$TMP/immich-go" "$IMPORTER_PATH"
  if [ -f "$TMP/licenses/immich-go/LICENSE" ]; then
    $as_root install -m 644 "$TMP/licenses/immich-go/LICENSE" "$INSTALL_DIR/../lib/stackkit/licenses/immich-go/LICENSE"
  fi
  echo "  -> Installed the Photos importer (immich-go) to $IMPORTER_PATH"
fi

# The offline failure resolution snapshot (`stackkit failures lookup`); the CLI
# resolves ../lib/stackkit/failure-resolutions.sqlite beside its binary.
if [ -f "$TMP/failure-resolutions.sqlite" ]; then
  as_root=""
  [ "$(id -u)" -eq 0 ] || as_root="sudo"
  $as_root mkdir -p "$INSTALL_DIR/../lib/stackkit"
  SNAPSHOT_PATH="$(cd "$INSTALL_DIR/../lib/stackkit" && pwd)/failure-resolutions.sqlite"
  $as_root install -m 644 "$TMP/failure-resolutions.sqlite" "$SNAPSHOT_PATH"
  echo "  -> Installed the failure resolution snapshot to $SNAPSHOT_PATH"
fi

# --- Optional short `sk` alias ------------------------------------------------
# Create a convenience `sk -> stackkit` symlink, but never clobber an existing
# `sk` command: `skim` (the fuzzy finder) and other tools also ship an `sk`
# binary. Only our own prior symlink is refreshed. Opt out with
# STACKKIT_SKIP_SK_SYMLINK=1.
maybe_link_sk() {
  [ "${STACKKIT_SKIP_SK_SYMLINK:-0}" = "1" ] && return 0
  sk_target="$INSTALL_DIR/sk"
  sk_existing="$(command -v sk 2>/dev/null || true)"
  # Skip when some other `sk` is on PATH, or when our target path exists as a
  # real file rather than our own symlink (do not overwrite a real binary).
  if [ -n "$sk_existing" ] && { [ "$sk_existing" != "$sk_target" ] || [ ! -L "$sk_target" ]; }; then
    echo "  -> 'sk' is already provided by $sk_existing; skipping the short alias (add 'alias sk=stackkit' if you prefer ours)"
    return 0
  fi
  if [ "$(id -u)" -eq 0 ]; then
    ln -sf "$INSTALL_DIR/stackkit" "$sk_target" 2>/dev/null && echo "  -> Linked short alias: sk -> stackkit"
  else
    sudo ln -sf "$INSTALL_DIR/stackkit" "$sk_target" 2>/dev/null && echo "  -> Linked short alias: sk -> stackkit"
  fi
  return 0
}
maybe_link_sk

# --- Install kit definitions --------------------------------------------------
# Kits are stored in ~/.stackkits/<kit-name>/ so the CLI can find them.
# Shared directories sit alongside them at ~/.stackkits/.

# install_kit_definitions <stackkits-dir> <owner> installs the shared schemas,
# module catalog and selected kits into one ~/.stackkits directory and hands
# it to its owner.
install_kit_definitions() {
  STACKKITS_DIR="$1"
  mkdir -p "$STACKKITS_DIR"

  # Shared CUE schemas — needed inside each kit dir for module resolution.
  if [ -d "$TMP/foundation" ]; then
    cp -r "$TMP/foundation" "$STACKKITS_DIR/"
  fi

  if [ -d "$TMP/cue.mod" ]; then
    cp -r "$TMP/cue.mod" "$STACKKITS_DIR/"
  fi

  # Shared module contracts/catalog — used for service URL generation,
  # composition, and module fragment rendering.
  if [ -d "$TMP/modules" ]; then
    cp -r "$TMP/modules" "$STACKKITS_DIR/"
  fi

  # Kit directories
  for kit in $INSTALL_KITS; do
    if [ -d "$TMP/$kit" ]; then
      rm -rf "$STACKKITS_DIR/$kit"
      cp -r "$TMP/$kit" "$STACKKITS_DIR/"
      # Also place shared schemas inside the kit dir for CUE module resolution.
      if [ -d "$TMP/foundation" ]; then
        rm -rf "$STACKKITS_DIR/$kit/foundation"
        cp -r "$TMP/foundation" "$STACKKITS_DIR/$kit/"
      fi
      echo "  -> Installed $kit to $STACKKITS_DIR/$kit"
    fi
  done

  # Under `curl | sudo sh` the copies are root-owned inside the invoking
  # user's home — hand them back so `stackkit init` works without sudo.
  if [ "$(id -u)" -eq 0 ] && [ "$2" != "root" ]; then
    chown -R "$2" "$STACKKITS_DIR" 2>/dev/null || true
  fi
}

if [ -n "$INSTALL_KITS" ]; then
  installer_phase install-definitions
  install_kit_definitions "$TARGET_HOME/.stackkits" "$TARGET_USER"
  # A full sudo-run install passes the same release to Stage 2 as root.
  # CLI-only runs need only refresh a root copy that already exists.
  if [ "$TARGET_HOME" != "$HOME" ] && { [ -d "$HOME/.stackkits" ] ||
    { [ -z "$KIT_NAME" ] && [ "${STACKKIT_CLI_ONLY:-}" != 1 ]; }; }; then
    install_kit_definitions "$HOME/.stackkits" "$(id -un)"
  fi
fi
fi
command -v stackkit >/dev/null 2>&1 || { printf 'stackkit is not on PATH; add %s and re-run this installer.\n' "$INSTALL_DIR" >&2; exit 1; }
case "${STACKKIT_PREPARE_HOST:-0}" in
  1)
    installer_phase prepare-runtime
    prepare_install_runtime
    ;;
  0) ;;
  *) printf 'STACKKIT_PREPARE_HOST must be 0 or 1.\n' >&2; exit 1 ;;
esac
installer_complete

# --- Summary ------------------------------------------------------------------

if [ "${STACKKIT_SKIP_RELEASE_INSTALL:-}" != "1" ]; then
  echo ""
  stackkit version
  echo ""
  echo "StackKit CLI installed successfully."
  if command -v stackkit-mcp >/dev/null 2>&1; then
    echo "stackkit-mcp is installed for local agent/MCP workflows."
  fi
fi

print_cli_chain() {
  kit="$1"
  [ "$kit" != all ] || kit=basement-kit
  echo "  CLI path (you drive every step; fully parameterizable/automatable):"
  echo "    mkdir my-homelab && cd my-homelab"
  # Basement Kit without a domain registers a kombify.me address and waits for
  # the email link, which --non-interactive refuses on a fresh workspace.
  init_hint=""
  case "$kit" in
    cloud-kit|modern-homelab) init_args=" --non-interactive --domain <your-domain>" ;;
    *)
      case "$(printf '%s' "${STACKKIT_LOCAL_ONLY:-}" | tr '[:upper:]' '[:lower:]')" in
        1|true|yes) init_args=" --non-interactive --local-only" ;;
        *)
          init_args=""
          init_hint="      # waits for one email confirmation; home network only (also in scripts): add --non-interactive --local-only"
          ;;
      esac
      ;;
  esac
  echo "    stackkit init $kit --catalog-defaults --owner-source=local --owner-email you@example.com$init_args"
  [ -z "$init_hint" ] || echo "$init_hint"
  echo "    stackkit generate                            # resolve + render artifacts"
  if [ "$kit" = modern-homelab ]; then
    echo "    stackkit plan                               # inspect the authored topology"
    echo "  Modern multi-site apply requires Homelab. The standalone CLI runs Standard Mode only."
    return 0
  fi
  echo "    stackkit apply --auto-approve                # deploy on the prepared Docker host"
  echo "    stackkit verify --json                       # inspect the observed result"
}

can_prompt() {
  [ -t 1 ] && [ -r /dev/tty ] && [ -w /dev/tty ]
}

# t KEY prints one localized installer notice.
t() {
  case "$KOMBIFY_MSG_LANG:$1" in
    de:blueprint_notice) printf 'StackKit Blueprint wird jetzt installiert. Mit STACKKIT_CLI_ONLY=1 wird nur die CLI installiert.' ;;
    es:blueprint_notice) printf 'Instalando StackKit Blueprint ahora. Define STACKKIT_CLI_ONLY=1 para instalar solo la CLI.' ;;
    fr:blueprint_notice) printf 'Installation de StackKit Blueprint en cours. Définissez STACKKIT_CLI_ONLY=1 pour n’installer que la CLI.' ;;
    hi:blueprint_notice) printf 'StackKit Blueprint अभी इंस्टॉल हो रहा है। केवल CLI इंस्टॉल करने के लिए STACKKIT_CLI_ONLY=1 सेट करें।' ;;
    ar:blueprint_notice) printf 'جارٍ تثبيت StackKit Blueprint الآن. اضبط STACKKIT_CLI_ONLY=1 لتثبيت CLI فقط.' ;;
    zh-Hans:blueprint_notice) printf '正在安装 StackKit Blueprint。设置 STACKKIT_CLI_ONLY=1 可只安装 CLI。' ;;
    *:blueprint_notice) printf 'Installing StackKit Blueprint now. Set STACKKIT_CLI_ONLY=1 to install only the CLI.' ;;
    *) printf '' ;;
  esac
}

# Kit-specific callers (base.stackkit.cc / cloud.stackkit.cc) only need the
# CLI + definitions. STACKKIT_CLI_ONLY=1 is the explicit CLI-only path.
if [ -n "$KIT_NAME" ] || [ "${STACKKIT_CLI_ONLY:-}" = "1" ]; then
  if [ -n "$INSTALL_KITS" ]; then
    echo ""
    echo "  Installed kit definitions: $INSTALL_KITS"
  fi
  echo ""
  print_cli_chain "${KIT_NAME:-basement-kit}"
  echo ""
  exit 0
fi

# Website default: confirm the CLI, then hand off to the kit installer.
[ "${STACKKIT_SKIP_RELEASE_INSTALL:-}" != 1 ] || {
  echo 'Error: the full installer requires a selected release for its verified kit installer. Use STACKKIT_CLI_ONLY=1 to stop after the CLI.' >&2
  exit 1
}
echo ""
echo "  $(t blueprint_notice)"
echo ""

stop_on_hypervisor_host
echo "  Checking whether this host is a home network or a public server..."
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
echo "  Detected network: $DETECTED_ENV"

KIT_PLACEMENT=$(kit_placement) || exit 2
installer_require_vps_opt_in "${DOMAIN:-}" || exit 1
if [ "$KIT_PLACEMENT" = "cloud" ]; then
  KIT_INSTALL_ASSET=stackkit-cloud-install.sh
else
  KIT_INSTALL_ASSET=stackkit-base-install.sh
fi
export STACKKIT_PLACEMENT="$KIT_PLACEMENT"
export STACKKIT_NETWORK_ENV="$DETECTED_ENV"

[ -s "$TMP/$CHECKSUMS_FILE" ] || load_release_checksums
echo "  Continuing with ${KIT_INSTALL_ASSET} from v${LATEST}..."
export STACKKIT_NO_BANNER=1
installer_run_entry --release-asset "$KIT_INSTALL_ASSET"
