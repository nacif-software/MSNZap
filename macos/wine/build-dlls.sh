#!/usr/bin/env bash
# Build the patched 32-bit Wine DLLs from the untouched Wine source and wine/patches.
# usage: build-dlls.sh <wine source tar.xz> <llvm-mingw folder> <work folder> <output folder>
# Needs Xcode command line tools and bison 3 (set BISON when it is not on PATH).
set -euo pipefail
wine="$(cd "$(dirname "$0")/../../wine" && pwd)"
. "$wine/VERSION"
tar="$1"; mingw="$(cd "$2" && pwd)"; work="$3"; out="$4"
dlls="combase inetcomm rsaenh shcore wininet"
sha256() { if command -v shasum >/dev/null; then shasum -a 256 "$@"; else sha256sum "$@"; fi; }
cpus="$(sysctl -n hw.ncpu 2>/dev/null || nproc)"
echo "$WINE_SHA256  $tar" | sha256 -c -
rm -rf "$work"; mkdir -p "$work/source" "$work/build" "$out"
work="$(cd "$work" && pwd)"; out="$(cd "$out" && pwd)"
tar -xf "$tar" -C "$work/source" --strip-components 1
"$wine/apply-patches.sh" "$work/source"
export PATH="$mingw/bin:${BISON:+$(dirname "$BISON"):}$PATH"
cd "$work/build"
# no debug information and no paths of this Mac in the DLLs
CROSSCFLAGS="-O2 -ffile-prefix-map=$work=." "$work/source/configure" -q --enable-archs=i386 --without-x --without-freetype --without-gnutls --without-gstreamer \
  --without-vulkan --without-opengl --without-cups --without-sdl --without-ffmpeg --without-pcap --without-usb \
  --without-krb5 --without-gphoto --without-sane --disable-tests
targets=(); for d in $dlls; do targets+=("dlls/$d/i386-windows/$d.dll"); done
make -s -j"$((cpus > 2 ? cpus - 2 : 1))" "${targets[@]}"
for d in $dlls; do cp "dlls/$d/i386-windows/$d.dll" "$out/"; done
(cd "$out" && sha256 *.dll)
