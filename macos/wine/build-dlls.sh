#!/usr/bin/env bash
# Build the patched 32-bit Wine DLLs from the untouched Wine source and patches/.
# usage: build-dlls.sh <wine-11.22.tar.xz> <llvm-mingw folder> <work folder> <output folder>
# Needs Xcode command line tools and bison 3 (set BISON when it is not on PATH).
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
tar="$1"; mingw="$(cd "$2" && pwd)"; work="$3"; out="$4"
dlls="combase inetcomm rsaenh shcore wininet"
echo "f172e9c1be73e862057deae1f0e03ce95919986c5df8a18e1c0829c34863c9ee  $tar" | shasum -a 256 -c -
rm -rf "$work"; mkdir -p "$work/source" "$work/build" "$out"
work="$(cd "$work" && pwd)"; out="$(cd "$out" && pwd)"
tar -xf "$tar" -C "$work/source" --strip-components 1
for p in combase-callertid inetcomm-international rsaenh-ipsec shcore-memstream wininet-connect; do
  patch -d "$work/source" -p1 --fuzz=0 < "$here/patches/$p.patch"
done
export PATH="$mingw/bin:${BISON:+$(dirname "$BISON"):}$PATH"
cd "$work/build"
# no debug information and no paths of this Mac in the DLLs
CROSSCFLAGS="-O2 -ffile-prefix-map=$work=." "$work/source/configure" -q --enable-archs=i386 --without-x --without-freetype --without-gnutls --without-gstreamer \
  --without-vulkan --without-opengl --without-cups --without-sdl --without-ffmpeg --without-pcap --without-usb \
  --without-krb5 --without-gphoto --without-sane --disable-tests
targets=(); for d in $dlls; do targets+=("dlls/$d/i386-windows/$d.dll"); done
make -s -j"$(($(sysctl -n hw.ncpu) - 2))" "${targets[@]}"
for d in $dlls; do cp "dlls/$d/i386-windows/$d.dll" "$out/"; done
(cd "$out" && shasum -a 256 *.dll)
