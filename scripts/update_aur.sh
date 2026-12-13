#!/usr/bin/env bash
# Bump both AUR packages (packaging/aur/dajimux and dajimux-bin) to a released
# version: sets pkgver, resets pkgrel, and fills in real SHA-256 sums from the
# GitHub release and tag archive. Updates PKGBUILD and .SRCINFO together.
#
# Usage: scripts/update_aur.sh 0.2.4
set -euo pipefail

VERSION="${1:?usage: $0 <version, e.g. 0.2.4>}"
VERSION="${VERSION#v}"
REPO="SujanPoudel1080/dajimux"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"

sha256_of() {
    if command -v sha256sum >/dev/null 2>&1; then sha256sum | awk '{print $1}'
    else shasum -a 256 | awk '{print $1}'; fi
}

sums="$(curl -fsSL "https://github.com/${REPO}/releases/download/v${VERSION}/checksums.txt")"
lookup() { awk -v f="$1" '$2 == f {print $1}' <<<"$sums"; }
amd64="$(lookup "dajimux_${VERSION}_linux_amd64.tar.gz")"
arm64="$(lookup "dajimux_${VERSION}_linux_arm64.tar.gz")"
src="$(curl -fsSL "https://github.com/${REPO}/archive/refs/tags/v${VERSION}.tar.gz" | sha256_of)"
for v in amd64 arm64; do
    [ -n "${!v}" ] || { echo "No linux_${v} archive in v${VERSION} checksums.txt" >&2; exit 1; }
done

# Replace "key=value" in a PKGBUILD or "key = value" in a .SRCINFO, and the
# version inside any URLs and file names.
bump() {
    local file="$1"
    sed -E -i.bak \
        -e "s/^pkgver=.*/pkgver=${VERSION}/" \
        -e "s/^pkgrel=.*/pkgrel=1/" \
        -e "s/^(\tpkgver = ).*/\1${VERSION}/" \
        -e "s/^(\tpkgrel = ).*/\11/" \
        -e "/^\t(source|source_x86_64|source_aarch64) = /s/[0-9]+\.[0-9]+\.[0-9]+/${VERSION}/g" \
        "$file"
    rm -f "${file}.bak"
}

src_dir="${ROOT}/packaging/aur/dajimux"
bin_dir="${ROOT}/packaging/aur/dajimux-bin"
for f in "$src_dir/PKGBUILD" "$src_dir/.SRCINFO" "$bin_dir/PKGBUILD" "$bin_dir/.SRCINFO"; do bump "$f"; done

sed -E -i.bak \
    -e "s/^sha256sums=.*/sha256sums=('${src}')/" \
    -e "s/^(\tsha256sums = ).*/\1${src}/" \
    "$src_dir/PKGBUILD" "$src_dir/.SRCINFO"
sed -E -i.bak \
    -e "s/^sha256sums_x86_64=.*/sha256sums_x86_64=('${amd64}')/" \
    -e "s/^sha256sums_aarch64=.*/sha256sums_aarch64=('${arm64}')/" \
    -e "s/^(\tsha256sums_x86_64 = ).*/\1${amd64}/" \
    -e "s/^(\tsha256sums_aarch64 = ).*/\1${arm64}/" \
    "$bin_dir/PKGBUILD" "$bin_dir/.SRCINFO"
rm -f "$src_dir"/*.bak "$src_dir"/.SRCINFO.bak "$bin_dir"/*.bak "$bin_dir"/.SRCINFO.bak

echo "Updated AUR packages to ${VERSION}:"
echo "  dajimux      source  ${src}"
echo "  dajimux-bin  x86_64  ${amd64}"
echo "  dajimux-bin  aarch64 ${arm64}"
