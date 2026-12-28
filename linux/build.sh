#!/usr/bin/env bash
# Build the MSNZap tarball for Linux x86-64 (needs Docker and Go on the host).
# Output in dist/: MSNZap-linux-x86_64.tar.gz, SHA256SUMS-linux.txt and the source of the
# bundled Wine, which must be published together with it: MSNZap-linux-source.tar.gz and
# the Wine source tarball.
# Env: VERSION=x.y.z, JOBS=n (build processes, default all CPUs), REBUILD_WINE=1.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
lin="$root/linux"
wine="$root/wine"
# shellcheck disable=SC1091
. "$wine/VERSION"
version="${VERSION:?set VERSION=x.y.z}"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "VERSION must be x.y.z, got: $version" >&2; exit 1; }
grep -q "Wine $WINE_VERSION " "$lin/WINE-NOTICE.txt" || { echo "linux/WINE-NOTICE.txt does not name Wine $WINE_VERSION" >&2; exit 1; }
jobs="${JOBS:-$(nproc)}"
[[ "$jobs" =~ ^[1-9][0-9]*$ ]] || { echo "JOBS must be a positive number, got: $jobs" >&2; exit 1; }
(( jobs <= $(nproc --all) )) || jobs="$(nproc --all)"
dist="$root/dist"
wine_tar="$dist/wine-$WINE_VERSION.tar.xz"
wine_out="$dist/linux-wine"
stage="$dist/linux-stage"
top="$stage/MSNZap"
image=msnzap-linux-package
mkdir -p "$dist"

docker_run() {
  docker run --rm --user "$(id -u):$(id -g)" -e HOME=/tmp -e JOBS="$jobs" \
    -v "$root:/src" -w /src "$image" "$@"
}

echo "==> image"
docker build -q --target package -t "$image" -f "$lin/Dockerfile" "$lin" >/dev/null

echo "==> Wine"
# Rebuild Wine only when a patch, the series or the scripts changed.
key="$(cat "$wine"/patches/*.patch "$wine/patches/series" "$wine/apply-patches.sh" "$wine/VERSION" \
  "$lin/wine/build-wine.sh" "$lin/Dockerfile" | sha256sum)"
if [ -n "${REBUILD_WINE:-}" ] || [ ! -x "$wine_out/bin/wine" ] || [ "$(cat "$wine_out/.key" 2>/dev/null)" != "$key" ]; then
  docker_run linux/wine/build-wine.sh "dist/wine-$WINE_VERSION.tar.xz" dist/linux-wine /tmp/wine-build
  echo "$key" > "$wine_out/.key"
else
  echo "reusing $wine_out (REBUILD_WINE=1 to rebuild)"
fi
if [ ! -f "$wine_tar" ]; then curl -fsSLo "$wine_tar.part" "$WINE_URL" && mv "$wine_tar.part" "$wine_tar"; fi
echo "$WINE_SHA256  $wine_tar" | sha256sum -c - >/dev/null

echo "==> programs"
rm -rf "$stage"
mkdir -p "$top/windows" "$top/licenses"
for prog in whatsmsn msnzap; do
  (cd "$root" && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -mod=readonly \
    -ldflags="-s -w" -o "$top/$prog" "./cmd/$prog")
done
cp -a "$wine_out" "$top/wine"
rm -f "$top/wine/.key"
docker_run sh -ec '
  cc=i686-w64-mingw32-clang
  out=dist/linux-stage/MSNZap
  $cc -municode -O2 -s -o $out/windows/setpicture.exe wine/tools/setpicture.c -lole32 -loleaut32 -luuid
  $cc -municode -O2 -s -o $out/windows/trust.exe wine/tools/trust.c -lcrypt32
  $cc -O2 -s -shared -Wno-incompatible-pointer-types -o $out/windows/msnzapband.dll \
    wine/menuband/menuband.c wine/menuband/m.def -lole32 -luuid -luser32
  python3 -I -B -c "
import importlib.util
spec = importlib.util.spec_from_file_location(\"icon\", \"installer/make-icon.py\")
icon = importlib.util.module_from_spec(spec); spec.loader.exec_module(icon)
from PIL import Image
icon.draw().resize((256, 256), Image.LANCZOS).save(\"$out/msnzap.png\")
"
'
echo "$version" > "$top/VERSION"
cp "$wine/msnzap.reg" "$top/windows/"
cp "$lin/msnzap.desktop" "$lin/install.sh" "$lin/uninstall.sh" "$top/"
tar -xf "$wine_tar" -C "$top/licenses" --strip-components 1 \
  "wine-$WINE_VERSION/COPYING.LIB" "wine-$WINE_VERSION/LICENSE" "wine-$WINE_VERSION/AUTHORS"
mv "$top/licenses/LICENSE" "$top/licenses/WINE-LICENSE"
mv "$top/licenses/AUTHORS" "$top/licenses/WINE-AUTHORS"
cp "$root/LICENSE" "$root/THIRD_PARTY_NOTICES.txt" "$lin/WINE-NOTICE.txt" "$top/licenses/"

echo "==> package"
tar_flags=(--sort=name --owner=0 --group=0 --numeric-owner --exclude __pycache__)
tar -czf "$dist/MSNZap-linux-x86_64.tar.gz" "${tar_flags[@]}" -C "$stage" MSNZap
tar -czf "$dist/MSNZap-linux-source.tar.gz" "${tar_flags[@]}" -C "$root" wine linux
rm -rf "$stage"

echo "==> publish these together"
cd "$dist"
sha256sum MSNZap-linux-x86_64.tar.gz MSNZap-linux-source.tar.gz "wine-$WINE_VERSION.tar.xz" | tee SHA256SUMS-linux.txt
