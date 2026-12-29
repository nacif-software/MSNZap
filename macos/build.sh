#!/usr/bin/env bash
# Build the MSNZap installer for macOS on a Mac.
# Requires: Go, Xcode command line tools, bison 3 and Python 3 with Pillow.
# Output in dist/: MSNZap.pkg, SHA256SUMS-macos.txt and the source of the bundled
# Wine, which must be published together with the installer: MSNZap-macos-source.tar.gz,
# the Wine source tarball and the wine-darwin-nix tarball.
# Env: VERSION=x.y.z, BISON=/path/to/bison 3
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
mac="$root/macos"
wine="$root/wine"
. "$wine/VERSION"
# The prebuilt Unix half of Wine must match the version whose source the DLLs build from.
nix_wine=11.22
[ "$WINE_VERSION" = "$nix_wine" ] || { echo "wine/VERSION is $WINE_VERSION but wine-darwin-nix is pinned at $nix_wine" >&2; exit 1; }
version="${VERSION:?set VERSION=x.y.z}"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "VERSION must be x.y.z, got: $version" >&2; exit 1; }
inputs="$root/dist/macos-inputs"
stage="$root/dist/macos-stage"
plugins="coreelements typefindfunctions playback asf libav audioconvert audioresample audioparsers"
mkdir -p "$inputs"

fetch() { # name, SHA-256, URL
  [ -f "$inputs/$1" ] || { curl -fL --retry 3 -o "$inputs/$1.part" "$3" && mv "$inputs/$1.part" "$inputs/$1"; }
  echo "$2  $inputs/$1" | shasum -a 256 -c - >/dev/null || { echo "$1 is not the pinned file" >&2; exit 1; }
}
echo "==> inputs"
fetch "wine-$nix_wine-patched.zip" 4f67640e82693e063468a0f9bc93b65d1986584fc21b6596b7906900da66ad25 \
  https://github.com/fractuscontext/wine-darwin-nix/releases/download/wine-$nix_wine/wine-$nix_wine-patched.zip
fetch "wine-$WINE_VERSION.tar.xz" "$WINE_SHA256" "$WINE_URL"
fetch llvm-mingw-20261215-ucrt-macos-universal.tar.xz b4351e7d29b9b0a706802a29e9006b0c617e06608d8d781d521d463c783bf46c \
  https://github.com/mstorsjo/llvm-mingw/releases/download/20261215/llvm-mingw-20261215-ucrt-macos-universal.tar.xz
fetch "wine-darwin-nix-$nix_wine.tar.gz" 2e37e44cfbd8eb19242612d899481bdd6452677e6ac4690f577f16f95dcfe732 \
  https://codeload.github.com/fractuscontext/wine-darwin-nix/tar.gz/e94d0cb66a978d55338a1db3e353b9beebc1f930
mingw="$inputs/llvm-mingw-20261215-ucrt-macos-universal"
[ -d "$mingw" ] || tar -xf "$mingw.tar.xz" -C "$inputs"
# Rebuild Wine's DLLs only when a patch, the series or the scripts changed.
key="$(cat "$wine"/patches/*.patch "$wine/patches/series" "$wine/apply-patches.sh" "$wine/VERSION" "$mac/wine/build-dlls.sh" | shasum -a 256)"
if [ "$(cat "$inputs/dlls/.key" 2>/dev/null)" != "$key" ]; then
  "$mac/wine/build-dlls.sh" "$inputs/wine-$WINE_VERSION.tar.xz" "$mingw" "$inputs/wine-build" "$inputs/dlls"
  echo "$key" > "$inputs/dlls/.key"
fi

echo "==> Wine"
rm -rf "$stage"
app="$stage/root/Applications/MSNZap.app/Contents"
res="$app/Resources"
unix="$res/wine/lib/wine/x86_64-unix"
mkdir -p "$app/MacOS" "$res/windows" "$res/gstreamer" "$res/licenses"
unzip -q "$inputs/wine-$nix_wine-patched.zip" -d "$stage/unzipped"
mv "$stage/unzipped/wine-patched-$nix_wine" "$res/wine"
chmod -R u+w "$res/wine"
rm -rf "$res/wine/share/man"
# shellcheck disable=SC2086
python3 -I "$mac/wine/prune-libraries.py" "$unix" $plugins
for p in $plugins; do ln -s "../wine/lib/wine/x86_64-unix/libgst$p.dylib" "$res/gstreamer/"; done
python3 -I "$mac/wine/fix-chained-fixups.py" "$unix"/*-libswresample.*.dylib
codesign -f -s - "$unix"/*-libswresample.*.dylib
cp "$inputs/dlls/"*.dll "$res/wine/lib/wine/i386-windows/"
python3 -I "$mac/wine/patch-kernelbase.py" "$res/wine/lib/wine/i386-windows/kernelbase.dll"

echo "==> programs"
# Wine's loader goes into an inner bundle, so that macOS shows Messenger as MSNZap.
# Its own identifier keeps "open MSNZap" working while Messenger runs: that brings
# a closed window back. Opened by itself, from the Dock, it opens the outer app.
inner="$app/Helpers/MSNZap.app/Contents"
mkdir -p "$inner/MacOS" "$inner/Resources"
python3 -I "$mac/wine/brand-loader.py" "$unix/wine" "$version"
codesign -f -s - "$unix/wine" # before the move: inside a bundle, this would sign the bundle
mv "$unix/wine" "$inner/MacOS/MSNZap"
clang -arch x86_64 -mmacosx-version-min=15.0 -Wall -Werror -O2 -o "$unix/wine" "$mac/wine/trampoline.c"
clang -arch arm64 -arch x86_64 -mmacosx-version-min=15.0 -Wall -Werror -O2 -o "$inner/MacOS/open-msnzap" "$mac/tools/open-msnzap.c"
codesign -f -s - "$unix/wine"
universal() { # package, output
  for arch in arm64 amd64; do
    (cd "$root" && GOOS=darwin GOARCH=$arch CGO_ENABLED=0 go build -trimpath -mod=readonly -ldflags="-s -w" -o "$stage/$arch" "$1")
  done
  lipo -create -output "$2" "$stage/arm64" "$stage/amd64"
}
universal ./cmd/whatsmsn "$res/whatsmsn"
universal ./cmd/msnzap "$app/MacOS/MSNZapLauncher"
codesign -f -s - "$res/whatsmsn"
cc="$mingw/bin/i686-w64-mingw32-clang"
"$cc" -municode -O2 -s -o "$res/windows/setpicture.exe" "$wine/tools/setpicture.c" -lole32 -loleaut32 -luuid
"$cc" -municode -O2 -s -o "$res/windows/trust.exe" "$wine/tools/trust.c" -lcrypt32
"$cc" -O2 -s -shared -Wno-incompatible-pointer-types -o "$res/windows/msnzapband.dll" \
  "$wine/menuband/menuband.c" "$wine/menuband/m.def" -lole32 -luuid -luser32
cp "$wine/msnzap.reg" "$res/windows/"

echo "==> app"
mkdir "$stage/MSNZap.iconset"
python3 - "$root/installer" "$stage/MSNZap.iconset" <<'PY'
import importlib.util, sys
from PIL import Image
spec = importlib.util.spec_from_file_location("icon", sys.argv[1] + "/make-icon.py")
icon = importlib.util.module_from_spec(spec); spec.loader.exec_module(icon)
art = icon.draw()
canvas = Image.new("RGBA", (1024, 1024), (0, 0, 0, 0))  # the margin macOS icons have
canvas.paste(art.resize((848, 848), Image.LANCZOS), (88, 88))
for size in (16, 32, 128, 256, 512):
    canvas.resize((size, size), Image.LANCZOS).save(f"{sys.argv[2]}/icon_{size}x{size}.png")
    canvas.resize((size * 2, size * 2), Image.LANCZOS).save(f"{sys.argv[2]}/icon_{size}x{size}@2x.png")
PY
iconutil -c icns -o "$res/MSNZap.icns" "$stage/MSNZap.iconset"
# Without the usage texts, macOS ends an app that opens the microphone or camera.
info() { # folder, identifier, executable
  cat > "$1/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleName</key><string>MSNZap</string>
<key>CFBundleDisplayName</key><string>MSNZap</string>
<key>CFBundleIdentifier</key><string>$2</string>
<key>CFBundleExecutable</key><string>$3</string>
<key>CFBundleIconFile</key><string>MSNZap</string>
<key>CFBundleInfoDictionaryVersion</key><string>6.0</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>$version</string>
<key>CFBundleVersion</key><string>$version</string>
<key>LSApplicationCategoryType</key><string>public.app-category.social-networking</string>
<key>LSMinimumSystemVersion</key><string>15.0</string>
<key>LSUIElement</key><true/>
<key>NSCameraUsageDescription</key><string>Messenger uses the camera only when you start video. / O Messenger só usa a câmera quando você inicia um vídeo.</string>
<key>NSDocumentsFolderUsageDescription</key><string>Messenger saves received files in Documents. / O Messenger salva os arquivos recebidos em Documentos.</string>
<key>NSMicrophoneUsageDescription</key><string>Messenger uses the microphone only when you record or call. / O Messenger só usa o microfone quando você grava ou liga.</string>
<key>NSHighResolutionCapable</key><true/>
<key>NSPrincipalClass</key><string>WineApplication</string>
</dict></plist>
PLIST
}
info "$app" com.msnzap.app MSNZapLauncher
info "$inner" com.msnzap.app.messenger open-msnzap
cp "$res/MSNZap.icns" "$inner/Resources/"
codesign -f -s - "$(dirname "$inner")"
cp "$root/LICENSE" "$root/THIRD_PARTY_NOTICES.txt" "$mac/WINE-NOTICE.txt" "$res/licenses/"
tar -xf "$inputs/wine-$WINE_VERSION.tar.xz" -C "$res/licenses" "wine-$WINE_VERSION/COPYING.LIB" "wine-$WINE_VERSION/LICENSE" "wine-$WINE_VERSION/AUTHORS"
codesign -f -s - "$(dirname "$app")"
codesign --verify --strict "$(dirname "$app")"

echo "==> uninstaller"
mkdir -p "$stage/root/Applications/Utilities"
uninstall="$stage/root/Applications/Utilities/Uninstall MSNZap.app"
osacompile -o "$uninstall" "$mac/pkg/uninstall.applescript"
cp "$res/MSNZap.icns" "$uninstall/Contents/Resources/applet.icns"
codesign -f -s - "$uninstall"

echo "==> package"
pkgbuild --quiet --analyze --root "$stage/root" "$stage/components.plist"
# Always install in Applications, even when a copy of the app exists elsewhere.
python3 - "$stage/components.plist" <<'PY'
import plistlib, sys
parts = plistlib.load(open(sys.argv[1], "rb"))
for part in parts:
    part["BundleIsRelocatable"] = False
    part["BundleIsVersionChecked"] = False
    part["BundleOverwriteAction"] = "upgrade"
plistlib.dump(parts, open(sys.argv[1], "wb"))
PY
mkdir "$stage/resources"
cp "$mac/pkg/welcome.html" "$root/LICENSE" "$stage/resources/"
pkgbuild --quiet --root "$stage/root" --component-plist "$stage/components.plist" --scripts "$mac/pkg/scripts" \
  --identifier com.msnzap.app --version "$version" --install-location / --min-os-version 15.0 "$stage/MSNZap-component.pkg"
sed "s/@VERSION@/$version/; s/@MINOS@/15.0/" "$mac/pkg/distribution.xml" > "$stage/distribution.xml"
productbuild --quiet --distribution "$stage/distribution.xml" --resources "$stage/resources" --package-path "$stage" "$root/dist/MSNZap.pkg"

echo "==> source of the Wine changes"
tar -czf "$root/dist/MSNZap-macos-source.tar.gz" --uid 0 --gid 0 --uname root --gname wheel \
  --exclude __pycache__ --exclude .DS_Store -C "$root" wine macos
cp "$inputs/wine-$WINE_VERSION.tar.xz" "$inputs/wine-darwin-nix-$nix_wine.tar.gz" "$root/dist/"

echo "==> publish these together"
cd "$root/dist"
shasum -a 256 MSNZap.pkg MSNZap-macos-source.tar.gz "wine-$WINE_VERSION.tar.xz" "wine-darwin-nix-$nix_wine.tar.gz" | tee SHA256SUMS-macos.txt
