#!/usr/bin/env sh
set -eu

# immich-go, the Google Photos Takeout importer of the Photos use case
# (kombify-connect `photos.import.*`). StackKits ships the unmodified upstream
# executable beside its own binaries; kombify-connect runs it as its own
# process (`apps.photos.importer`), nothing links it. AGPL-3.0: the upstream
# LICENSE travels with every archive, THIRD-PARTY-NOTICES.md names the source.
#
# Pinned by version and by the SHA-256 of every upstream archive (the values of
# the v0.32.0 release's checksums.txt, recorded here so a changed upstream
# asset fails the release instead of shipping). The archives come from the
# upstream GitHub release at build time and reach a server only inside the
# StackKits release archive, never from a Render origin.
IMMICH_GO_VERSION="0.32.0"
OUT_DIR="${OUT_DIR:-.dist-tools/immich-go}"
DOWNLOAD_DIR="${OUT_DIR}/downloads"
TARGETS="${STACKKIT_RELEASE_TOOL_TARGETS:-linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64}"

pinned_sha256() {
  case "$1" in
    immich-go_Linux_x86_64.tar.gz) printf '%s' "6e2ad86bafdadb9466d6515de7cb882726c0aea1a21d51164dff361d7d480a97" ;;
    immich-go_Linux_arm64.tar.gz) printf '%s' "2c35d9284baae407ef9540bdac5f488971b0bdc7be758a4d7c05ab270af09fdb" ;;
    immich-go_Darwin_x86_64.tar.gz) printf '%s' "35b9456d36c0bbb7d5087d08622b087f849f4f6d9631b15737a22cef39e5a314" ;;
    immich-go_Darwin_arm64.tar.gz) printf '%s' "0c1ce06932a21a738d9adaf2ddafdbf654113fc2791d31b6d2ea0044928e2f43" ;;
    immich-go_Windows_x86_64.zip) printf '%s' "37326f95d6654f7f67a5fde3263e96aa8f9cf288dcbb9a2164aafae0aaa144af" ;;
    *) return 1 ;;
  esac
}

mkdir -p "$DOWNLOAD_DIR"

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

download() {
  url="$1"
  destination="$2"
  echo "Downloading immich-go ${IMMICH_GO_VERSION}: ${url}"
  # A stalled upstream transfer must fail before the archive job expires.
  if ! curl -fsSL --connect-timeout 15 --max-time 120 \
    --speed-limit 1024 --speed-time 30 \
    --retry 2 --retry-delay 2 --retry-max-time 180 --retry-connrefused \
    "$url" -o "$destination"; then
    status="$?"
    echo "immich-go download failed (curl exit ${status}): ${url}" >&2
    return "$status"
  fi
}

asset_os() {
  case "$1" in
    linux) printf '%s' "Linux" ;;
    darwin) printf '%s' "Darwin" ;;
    windows) printf '%s' "Windows" ;;
    *) echo "Unsupported immich-go target OS: $1" >&2; exit 2 ;;
  esac
}

asset_arch() {
  case "$1" in
    amd64) printf '%s' "x86_64" ;;
    arm64) printf '%s' "arm64" ;;
    *) echo "Unsupported immich-go target architecture: $1" >&2; exit 2 ;;
  esac
}

fetch_one() {
  os="$1"
  arch="$2"
  binary="immich-go"
  archive_ext="tar.gz"
  if [ "$os" = "windows" ]; then
    binary="immich-go.exe"
    archive_ext="zip"
  fi
  name="immich-go_$(asset_os "$os")_$(asset_arch "$arch").${archive_ext}"
  if ! expected="$(pinned_sha256 "$name")"; then
    echo "No pinned SHA-256 for ${name}" >&2
    exit 1
  fi
  archive="${DOWNLOAD_DIR}/${name}"
  target_dir="${OUT_DIR}/${os}_${arch}"
  mkdir -p "$target_dir"
  download "https://github.com/simulot/immich-go/releases/download/v${IMMICH_GO_VERSION}/${name}" "$archive"
  actual="$(sha256_of "$archive")"
  if [ "$actual" != "$expected" ]; then
    echo "SHA256 mismatch for ${name}: expected ${expected}, got ${actual}" >&2
    exit 1
  fi
  echo "Verified immich-go ${IMMICH_GO_VERSION} archive ${name} SHA256"
  if [ "$archive_ext" = "zip" ]; then
    if command -v unzip >/dev/null 2>&1; then
      unzip -q -o "$archive" "$binary" LICENSE -d "$target_dir"
    else
      python3 -c 'import sys, zipfile; z = zipfile.ZipFile(sys.argv[1]); [z.extract(n, sys.argv[2]) for n in sys.argv[3:]]' \
        "$archive" "$target_dir" "$binary" LICENSE
    fi
  else
    tar -xzf "$archive" -C "$target_dir" "$binary" LICENSE
  fi
  chmod 755 "${target_dir}/${binary}"
  chmod 644 "${target_dir}/LICENSE"
}

for target in $TARGETS; do
  case "$target" in
    */*) fetch_one "${target%/*}" "${target#*/}" ;;
    *) echo "Invalid StackKit release-tool target: $target" >&2; exit 2 ;;
  esac
done
