#!/usr/bin/env bash
# ==============================================================================
# dajimux installer
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/SujanPoudel1080/dajimux/main/install.sh | bash
# Or with a specific version:
#   curl -fsSL https://raw.githubusercontent.com/SujanPoudel1080/dajimux/main/install.sh | VERSION=v0.2.1 bash
# The download is always checked against the release's checksums.txt and the
# install aborts on any mismatch. DAJIMUX_SKIP_CHECKSUM=1 disables this.
# ==============================================================================

set -euo pipefail

REPO="SujanPoudel1080/dajimux"
BINARY_NAME="dajimux"

# Color formatting
BOLD="\033[1m"
GREEN="\033[0;32m"
CYAN="\033[0;36m"
YELLOW="\033[1;33m"
RED="\033[0;31m"
RESET="\033[0m"

log_info() {
    printf "${CYAN}[INFO]${RESET} %s\n" "$1"
}

log_success() {
    printf "${GREEN}[SUCCESS]${RESET} %s\n" "$1"
}

log_warn() {
    printf "${YELLOW}[WARN]${RESET} %s\n" "$1"
}

log_error() {
    printf "${RED}[ERROR]${RESET} %s\n" "$1" >&2
}

# 1. Detect Operating System
detect_os() {
    local os
    os="$(uname -s | tr '[:upper:]' '[:lower:]')"
    case "$os" in
        darwin) echo "darwin" ;;
        linux)  echo "linux" ;;
        *)
            log_error "Unsupported operating system: $os. dajimux currently supports macOS (darwin) and Linux."
            exit 1
            ;;
    esac
}

# 2. Detect CPU Architecture
detect_arch() {
    local arch
    arch="$(uname -m)"
    case "$arch" in
        x86_64|amd64)   echo "amd64" ;;
        arm64|aarch64) echo "arm64" ;;
        *)
            log_error "Unsupported CPU architecture: $arch. dajimux provides precompiled binaries for amd64 and arm64."
            exit 1
            ;;
    esac
}

# Download a URL to a file with curl or wget. Fails on HTTP errors.
download() {
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL "$1" -o "$2"
    elif command -v wget >/dev/null 2>&1; then
        wget -qO "$2" "$1"
    else
        return 1
    fi
}

# Print the SHA-256 of a file using whichever tool is available.
sha256_of() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$1" | awk '{print $1}'
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$1" | awk '{print $1}'
    elif command -v openssl >/dev/null 2>&1; then
        openssl dgst -sha256 -r "$1" | awk '{print $1}'
    else
        return 1
    fi
}

# Verify the archive against the release's checksums.txt. Any failure aborts
# the install: this script is piped into a shell, so an unverified binary must
# never be installed. DAJIMUX_SKIP_CHECKSUM=1 bypasses it (not recommended).
verify_checksum() {
    local archive="$1" name="$2" sums="$3" expected actual
    if [ "${DAJIMUX_SKIP_CHECKSUM:-0}" = "1" ]; then
        log_warn "DAJIMUX_SKIP_CHECKSUM=1: skipping checksum verification."
        return 0
    fi
    if ! download "$CHECKSUM_URL" "$sums"; then
        log_error "Could not download checksums.txt for ${TAG}; refusing to install an unverified binary."
        exit 1
    fi
    expected="$(awk -v f="$name" '$2 == f || $2 == "*"f {print $1; exit}' "$sums")"
    if [ -z "$expected" ]; then
        log_error "No checksum listed for ${name} in checksums.txt; refusing to install."
        exit 1
    fi
    if ! actual="$(sha256_of "$archive")"; then
        log_error "No SHA-256 tool found (sha256sum, shasum or openssl); cannot verify the download."
        exit 1
    fi
    if [ "$expected" != "$actual" ]; then
        log_error "Checksum mismatch for ${name}: expected ${expected}, got ${actual}. Aborting."
        exit 1
    fi
    log_success "Checksum verified."
}

# 3. Resolve Target Version
get_latest_version() {
    local latest
    if command -v curl >/dev/null 2>&1; then
        latest=$(curl -sSL "https://api.github.com/repos/${REPO}/releases/latest" | grep '"tag_name":' | head -n1 | sed -E 's/.*"tag_name": *"([^"]+)".*/\1/')
    elif command -v wget >/dev/null 2>&1; then
        latest=$(wget -qO- "https://api.github.com/repos/${REPO}/releases/latest" | grep '"tag_name":' | head -n1 | sed -E 's/.*"tag_name": *"([^"]+)".*/\1/')
    fi

    if [ -z "${latest:-}" ]; then
        latest="v0.2.3"
    fi
    echo "$latest"
}

main() {
    printf "\n"
    printf "${BOLD}${CYAN}  ██████╗  █████╗      ██╗██╗███╗   ███╗██╗   ██╗██╗  ██╗${RESET}\n"
    printf "${BOLD}${CYAN}  ██╔══██╗██╔══██╗     ██║██║████╗ ████║██║   ██║╚██╗██╔╝${RESET}\n"
    printf "${BOLD}${CYAN}  ██║  ██║███████║     ██║██║██╔████╔██║██║   ██║ ╚███╔╝ ${RESET}\n"
    printf "${BOLD}${CYAN}  ██║  ██║██╔══██║██   ██║██║██║╚██╔╝██║██║   ██║ ██╔██╗ ${RESET}\n"
    printf "${BOLD}${CYAN}  ██████╔╝██║  ██║╚█████╔╝██║██║ ╚═╝ ██║╚██████╔╝██╔╝ ██╗${RESET}\n"
    printf "${BOLD}${CYAN}  ╚═════╝ ╚═╝  ╚═╝ ╚════╝ ╚═╝╚═╝     ╚═╝ ╚═════╝ ╚═╝  ╚═╝${RESET}\n"
    printf "\n"
    log_info "Installer starting..."

    OS="$(detect_os)"
    ARCH="$(detect_arch)"
    log_info "Detected Platform: ${OS}/${ARCH}"

    TAG="${VERSION:-$(get_latest_version)}"
    VERSION_NUM="${TAG#v}"
    log_info "Target Version: ${TAG} (${VERSION_NUM})"

    TAR_NAME="${BINARY_NAME}_${VERSION_NUM}_${OS}_${ARCH}.tar.gz"
    DOWNLOAD_URL="https://github.com/${REPO}/releases/download/${TAG}/${TAR_NAME}"
    CHECKSUM_URL="https://github.com/${REPO}/releases/download/${TAG}/checksums.txt"

    TMP_DIR="$(mktemp -d -t dajimux-install-XXXXXX)"
    trap 'rm -rf "${TMP_DIR}"' EXIT

    log_info "Downloading ${DOWNLOAD_URL}..."
    if command -v curl >/dev/null 2>&1; then
        curl -fSL "$DOWNLOAD_URL" -o "${TMP_DIR}/${TAR_NAME}"
    elif command -v wget >/dev/null 2>&1; then
        wget -qO "${TMP_DIR}/${TAR_NAME}" "$DOWNLOAD_URL"
    else
        log_error "Neither curl nor wget found. Please install curl or wget."
        exit 1
    fi

    log_info "Verifying SHA256 checksum..."
    verify_checksum "${TMP_DIR}/${TAR_NAME}" "${TAR_NAME}" "${TMP_DIR}/checksums.txt"

    log_info "Extracting ${TAR_NAME}..."
    tar -xzf "${TMP_DIR}/${TAR_NAME}" -C "${TMP_DIR}"

    if [ ! -f "${TMP_DIR}/${BINARY_NAME}" ]; then
        log_error "Binary '${BINARY_NAME}' not found inside archive."
        exit 1
    fi
    chmod +x "${TMP_DIR}/${BINARY_NAME}"

    # Determine installation directory
    INSTALL_DIR="${INSTALL_DIR:-}"
    if [ -z "$INSTALL_DIR" ]; then
        if [ -w "/usr/local/bin" ]; then
            INSTALL_DIR="/usr/local/bin"
            USE_SUDO=0
        elif command -v sudo >/dev/null 2>&1 && sudo -n true 2>/dev/null; then
            INSTALL_DIR="/usr/local/bin"
            USE_SUDO=1
        else
            INSTALL_DIR="${HOME}/.local/bin"
            USE_SUDO=0
            mkdir -p "$INSTALL_DIR"
        fi
    else
        USE_SUDO=0
    fi

    TARGET_PATH="${INSTALL_DIR}/${BINARY_NAME}"
    log_info "Installing binary to ${TARGET_PATH}..."

    if [ "${USE_SUDO:-0}" -eq 1 ]; then
        sudo rm -f "${TARGET_PATH}"
        sudo cp "${TMP_DIR}/${BINARY_NAME}" "${TARGET_PATH}"
        sudo chmod 755 "${TARGET_PATH}"
    else
        rm -f "${TARGET_PATH}"
        cp "${TMP_DIR}/${BINARY_NAME}" "${TARGET_PATH}"
        chmod 755 "${TARGET_PATH}"
    fi

    # Terminate running background daemon if present so the updated binary takes effect
    if "${TARGET_PATH}" stop >/dev/null 2>&1; then
        log_info "Stopped existing ${BINARY_NAME} background daemon to apply update."
    elif pgrep -f "${BINARY_NAME} daemon" >/dev/null 2>&1; then
        pkill -f "${BINARY_NAME} daemon" 2>/dev/null || true
    fi

    # Check PATH
    if [[ ":$PATH:" != *":$INSTALL_DIR:"* ]]; then
        log_warn "Notice: ${INSTALL_DIR} is not in your PATH."
        log_warn "Add it to your ~/.bashrc or ~/.zshrc:"
        log_warn "  export PATH=\"${INSTALL_DIR}:\$PATH\""
    fi

    log_success "dajimux successfully installed!"
    if command -v "${TARGET_PATH}" >/dev/null 2>&1; then
        INSTALLED_VER="$("${TARGET_PATH}" version 2>/dev/null || true)"
        log_info "Installed: ${INSTALLED_VER}"
    fi

    printf "\n"
    printf "${BOLD}${GREEN}Get Started:${RESET}\n"
    printf "  • Launch interactive multiplexer:    ${BOLD}dajimux${RESET}\n"
    printf "  • List active sessions:             ${BOLD}dajimux list${RESET}\n"
    printf "  • Trigger command mode:             ${BOLD}Press Space twice (<Space><Space>)${RESET}\n"
    printf "  • Split horizontally / vertically:  ${BOLD}Space Space s  /  Space Space v${RESET}\n"
    printf "  • Detach session:                   ${BOLD}Space Space d${RESET}\n"
    printf "  • View documentation:               ${BOLD}https://github.com/${REPO}${RESET}\n"
    printf "\n"
}

main "$@"
