#!/usr/bin/env bash
set -Eeuo pipefail

##############################################################################################################################
# Install gitintel from its latest release                                                                                   #
#                                                                                                                            #
# Install with cURL, and optionally pass installation flags with -- --flag-name:                                             #
#                                                                                                                            #
#   curl -fsSL https://ingit.dev/redjax/go-gitintel/raw/branch/main/scripts/install/install-gitintel.sh | bash               #
#   curl -fsSL https://ingit.dev/redjax/go-gitintel/raw/branch/main/scripts/install/install-gitintel.sh | bash -s -- --force #
##############################################################################################################################

HOST="${GITINTEL_HOST:-https://ingit.dev}"
REPO="${GITINTEL_REPO:-redjax/go-gitintel}"
BINARY="gitintel"
# BRANCH="main"

FORCE=false
VERIFY=true
VERSION="${GITINTEL_VERSION:-}"
INSTALL_DIR="${GITINTEL_INSTALL_DIR:-$HOME/.local/bin}"

TMP_DIR=""
OS_RE=""
ARCH_RE=""
ASSET_URLS=""

cleanup() {
  if [ -n "$TMP_DIR" ]; then
    rm -rf "$TMP_DIR"
  fi
}
trap cleanup EXIT

log() { printf '%s\n' "$*" >&2; }

errexit() {
  log "error: $*"
  exit 1
}

usage() {
  cat << 'EOF'
Install gitintel from its latest release.

Usage:
  curl -fsSL https://ingit.dev/redjax/go-gitintel/raw/branch/main/scripts/install/install-gitintel.sh | bash
  curl -fsSL https://ingit.dev/redjax/go-gitintel/raw/branch/main/scripts/install/install-gitintel.sh | bash -s -- [options]

Options:
  -f, --force        Overwrite an existing install without asking
      --version TAG  Install this release instead of the latest, such as v1.2.3
      --dir PATH     Install into PATH (default: ~/.local/bin)
      --no-verify    Skip the SHA-256 check
  -h, --help         Show this help

Environment:
  GITINTEL_INSTALL_DIR  Same as --dir
  GITINTEL_VERSION      Same as --version
  GITINTEL_TOKEN        Access token, for a private repository
  GITINTEL_HOST         Forgejo URL (default: https://ingit.dev)
  GITINTEL_REPO         Repository (default: redjax/go-gitintel)
EOF
}

need() {
  command -v "$1" > /dev/null 2>&1 || errexit "$1 is required but was not found"
}

## fetch downloads a URL, sending the token if one is set. curl drops the
#  Authorization header when a redirect leaves the host.
fetch() {
  if [ -n "${GITINTEL_TOKEN:-}" ]; then
    curl -fsSL -H "Authorization: token ${GITINTEL_TOKEN}" "$@"
  else
    curl -fsSL "$@"
  fi
}

parse_args() {
  while [ $# -gt 0 ]; do
    case "$1" in
      -f | --force)
        FORCE=true
        ;;
      --version)
        [ $# -ge 2 ] || errexit "--version needs a value"
        VERSION="$2"
        shift
        ;;
      --dir)
        [ $# -ge 2 ] || errexit "--dir needs a value"
        INSTALL_DIR="$2"
        shift
        ;;
      --no-verify)
        VERIFY=false
        ;;
      -h | --help)
        usage
        exit 0
        ;;
      *)
        errexit "unknown option: $1 (try --help)"
        ;;
    esac
    shift
  done

  ## An unexpanded ~ arrives when the path is quoted.
  INSTALL_DIR="${INSTALL_DIR/#\~/$HOME}"
}

detect_platform() {
  case "$(uname -s)" in
    Linux) OS_RE='linux' ;;
    Darwin) OS_RE='(darwin|macos|osx)' ;;
    *) errexit "unsupported operating system: $(uname -s) (Linux and macOS only)" ;;
  esac

  case "$(uname -m)" in
    x86_64 | amd64) ARCH_RE='(amd64|x86_64|x64)' ;;
    aarch64 | arm64) ARCH_RE='(arm64|aarch64)' ;;
    *) errexit "unsupported architecture: $(uname -m)" ;;
  esac
}

## version_of prints the x.y.z a binary reports, or nothing if it has no
#  --version flag.
version_of() {
  "$1" --version 2> /dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -n 1 || true
}

## confirm asks a yes/no question. It returns 0 for yes, 1 for no, and 2 when
#  there is no terminal to ask on. When the script is piped from curl, stdin is
#  the script itself, so the answer is read from /dev/tty.
confirm() {
  local reply=""

  if [ -t 0 ]; then
    printf '%s [y/N] ' "$1" >&2
    read -r reply || return 1
  elif (exec < /dev/tty) 2> /dev/null; then
    printf '%s [y/N] ' "$1" >&2
    read -r reply < /dev/tty || return 1
  else
    return 2
  fi

  case "$reply" in
    y | Y | yes | Yes | YES) return 0 ;;
    *) return 1 ;;
  esac
}

## pick_archive prints the URL of the .tar.gz asset for this platform.
pick_archive() {
  local url name
  while IFS= read -r url; do
    name="${url##*/}"
    case "$name" in *.tar.gz) ;; *) continue ;; esac
    printf '%s\n' "$name" | grep -qiE "$OS_RE" || continue
    printf '%s\n' "$name" | grep -qiE "$ARCH_RE" || continue
    printf '%s\n' "$url"
    return 0
  done << EOF
$ASSET_URLS
EOF
  return 1
}

## pick_checksums prints the URL of the checksums asset, if the release has one.
pick_checksums() {
  local url name
  while IFS= read -r url; do
    name="${url##*/}"
    case "$name" in
      *checksums*.txt | *SHA256SUMS* | *sha256sums*)
        printf '%s\n' "$url"
        return 0
        ;;
    esac
  done << EOF
$ASSET_URLS
EOF
  return 1
}

verify_checksum() {
  local file="$1" name="$2" sums="$3" expected actual

  expected="$(awk -v f="$name" '$2 == f || $2 == "*" f { print $1; exit }' "$sums")"
  [ -n "$expected" ] || errexit "no checksum is listed for $name"

  if command -v sha256sum > /dev/null 2>&1; then
    actual="$(sha256sum "$file" | awk '{ print $1 }')"
  elif command -v shasum > /dev/null 2>&1; then
    actual="$(shasum -a 256 "$file" | awk '{ print $1 }')"
  else
    errexit "neither sha256sum nor shasum was found; use --no-verify to skip the check"
  fi

  [ "$actual" = "$expected" ] || errexit "checksum mismatch for $name"
}

main() {
  parse_args "$@"

  need curl
  need tar
  need grep
  need sed
  need awk

  detect_platform

  local api="${HOST%/}/api/v1/repos/${REPO}"
  local json

  if [ -n "$VERSION" ]; then
    case "$VERSION" in v*) ;; *) VERSION="v${VERSION}" ;; esac
    json="$(fetch "${api}/releases/tags/${VERSION}")" ||
      errexit "release ${VERSION} was not found at ${HOST}/${REPO}"
  else
    json="$(fetch "${api}/releases/latest")" ||
      errexit "could not read the latest release of ${HOST}/${REPO} (for a private repository, set GITINTEL_TOKEN)"
  fi

  local tag
  tag="$(printf '%s' "$json" |
    grep -o '"tag_name"[[:space:]]*:[[:space:]]*"[^"]*"' |
    head -n 1 |
    sed 's/.*"\([^"]*\)"$/\1/' || true)"
  [ -n "$tag" ] || errexit "the release response did not contain a tag"

  ASSET_URLS="$(printf '%s' "$json" |
    grep -o '"browser_download_url"[[:space:]]*:[[:space:]]*"[^"]*"' |
    sed 's/.*"\([^"]*\)"$/\1/' || true)"

  local archive_url archive_name
  archive_url="$(pick_archive || true)"
  if [ -z "$archive_url" ]; then
    log "Assets in release ${tag}:"
    printf '%s\n' "$ASSET_URLS" | sed 's#.*/#  #' >&2
    errexit "no .tar.gz asset matches this platform ($(uname -s)/$(uname -m))"
  fi
  archive_name="${archive_url##*/}"

  ## Decide what to do about an existing install before downloading anything.
  local target="${INSTALL_DIR}/${BINARY}"
  local latest_version="${tag#v}"

  if [ -e "$target" ]; then
    local installed
    installed="$(version_of "$target")"

    if [ "$FORCE" = true ]; then
      log "Overwriting ${target}${installed:+ (version ${installed})} with ${tag}."
    else
      if [ -n "$installed" ] && [ "$installed" = "$latest_version" ]; then
        log "${BINARY} ${installed} is already installed at ${target} and is the latest release."
        log "Use --force to reinstall it."
        exit 0
      fi

      local answer=0
      confirm "${BINARY} is already installed at ${target} (version ${installed:-unknown}). Install ${tag}?" ||
        answer=$?

      case "$answer" in
        0) ;;
        2) errexit "${BINARY} is already installed at ${target} and there is no terminal to ask on; use --force to overwrite" ;;
        *)
          log "Not installing. Use --force to overwrite without asking."
          exit 0
          ;;
      esac
    fi
  fi

  TMP_DIR="$(mktemp -d 2> /dev/null || mktemp -d -t gitintel)"

  log "Downloading ${archive_name} (${tag})"
  fetch -o "${TMP_DIR}/${archive_name}" "$archive_url" ||
    errexit "could not download ${archive_url}"

  if [ "$VERIFY" = true ]; then
    local checksums_url
    checksums_url="$(pick_checksums || true)"
    [ -n "$checksums_url" ] ||
      errexit "release ${tag} has no checksums file; use --no-verify to install without checking"

    fetch -o "${TMP_DIR}/checksums.txt" "$checksums_url" ||
      errexit "could not download ${checksums_url}"

    verify_checksum "${TMP_DIR}/${archive_name}" "$archive_name" "${TMP_DIR}/checksums.txt"
    log "Checksum OK."
  else
    log "Skipping checksum verification."
  fi

  mkdir -p "${TMP_DIR}/extract"
  tar -xzf "${TMP_DIR}/${archive_name}" -C "${TMP_DIR}/extract" ||
    errexit "could not unpack ${archive_name}"

  local found
  found="$(find "${TMP_DIR}/extract" -type f -name "$BINARY" | head -n 1)"
  [ -n "$found" ] || errexit "${BINARY} was not found inside ${archive_name}"

  mkdir -p "$INSTALL_DIR" || errexit "could not create ${INSTALL_DIR}"

  ## Copy beside the destination, then rename, so the swap is atomic.
  local staged="${INSTALL_DIR}/.${BINARY}.new.$$"
  cp "$found" "$staged" || errexit "could not write to ${INSTALL_DIR}"
  chmod 755 "$staged"
  mv -f "$staged" "$target" || {
    rm -f "$staged"
    errexit "could not replace ${target}"
  }

  local reported
  reported="$(version_of "$target")"
  log "Installed ${BINARY} ${reported:-$latest_version} to ${target}"

  case ":${PATH}:" in
    *":${INSTALL_DIR}:"*) ;;
    *)
      log "Note: ${INSTALL_DIR} is not on your PATH. Add this to your shell profile:"
      log "  export PATH=\"${INSTALL_DIR}:\$PATH\""
      ;;
  esac

  local on_path
  on_path="$(command -v "$BINARY" 2> /dev/null || true)"
  if [ -n "$on_path" ] && [ "$on_path" != "$target" ]; then
    log "Note: ${on_path} comes first on your PATH and will run instead of ${target}."
  fi
}

main "$@"
