#!/usr/bin/env bash
# Build the patched WoW64 Wine named in wine/VERSION into a relocatable folder.
# usage: build-wine.sh <wine source tar.xz> <output folder> [work folder]
# The tarball is downloaded when missing. Runs in the wine-build stage of linux/Dockerfile.
set -euo pipefail
wine="$(cd "$(dirname "$0")/../../wine" && pwd)"
# shellcheck disable=SC1091
. "$wine/VERSION"
tar="$1"; out="$2"; work="${3:-${TMPDIR:-/tmp}/wine-build}"
if [ ! -f "$tar" ]; then
  mkdir -p "$(dirname "$tar")"
  curl -fsSLo "$tar.part" "$WINE_URL"
  mv "$tar.part" "$tar"
fi
echo "$WINE_SHA256  $tar" | sha256sum -c -
rm -rf "$work" "$out"; mkdir -p "$work/source" "$work/build" "$out"
work="$(cd "$work" && pwd)"; out="$(cd "$out" && pwd)"
tar -xf "$tar" -C "$work/source" --strip-components 1
"$wine/apply-patches.sh" "$work/source"
cd "$work/build"
# no debug information and no build paths in the binaries
flags="-O2 -ffile-prefix-map=$work=."
CFLAGS="$flags" CROSSCFLAGS="$flags" "$work/source/configure" -q --prefix=/ \
  --enable-archs=i386,x86_64 --disable-tests \
  --without-cups --without-sane --without-gphoto --without-pcap --without-krb5 --without-capi
make -s -j"${JOBS:-$(nproc)}"
make -s install-lib DESTDIR="$out"
"$out/bin/wine" --version
