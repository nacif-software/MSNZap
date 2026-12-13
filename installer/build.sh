#!/usr/bin/env bash
# Build the MSNZap Windows installer from macOS, Linux, or Git Bash on Windows.
# Requires: Go (see go.mod) and NSIS 3.x makensis on PATH.
# Output: dist/MSNZap-Setup.exe (+ its SHA-256).
# Env: VERSION=x.y.z (default 0.2.0)
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
version="${VERSION:-0.2.0}"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "VERSION must be x.y.z, got: $version" >&2; exit 1; }
stage="$root/dist/installer-stage"
out="$root/dist/MSNZap-Setup.exe"
command -v makensis >/dev/null || { echo "makensis not found: brew install makensis" >&2; exit 1; }

rm -rf "$stage"
mkdir -p "$stage"
echo "==> go build (windows/amd64)"
(cd "$root" && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -mod=readonly -o "$stage/whatsmsn.exe" ./cmd/whatsmsn)
(cd "$root" && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -mod=readonly -ldflags="-H windowsgui" -o "$stage/MSNZap.exe" ./cmd/msnzap)

echo "==> staging"
for f in Configure-WLM.ps1 Start-WhatsMSN.ps1 WlmRouting.ps1 LocalTrust.ps1; do cp "$root/windows/$f" "$stage/"; done
cp "$root/installer/Installer-Helper.ps1" "$root/installer/MSNZap.ico" "$stage/"
# cmd.exe labels/goto are unreliable with LF-only line endings.
sed 's/\r$//; s/$/\r/' "$root/installer/Cleanup-User.cmd" > "$stage/Cleanup-User.cmd"
for f in README.md THIRD_PARTY_NOTICES.txt LICENSE; do [ -f "$root/$f" ] && cp "$root/$f" "$stage/"; done

# Windows PowerShell 5.1 reads BOM-less scripts as ANSI: keep them ASCII.
if perl -ne 'if (/[^\x00-\x7f]/) { print "$ARGV:$.: $_"; $bad = 1 } close ARGV if eof; END { exit($bad ? 0 : 1) }' "$stage"/*.ps1 "$stage/Cleanup-User.cmd"; then
  echo "Non-ASCII characters found in scripts (Windows PowerShell 5.1 would misread them)." >&2; exit 1
fi

echo "==> makensis"
mkdir -p "$(dirname "$out")"
rm -f "$out"
makensis -V2 -WX -INPUTCHARSET UTF8 -DVERSION="$version" -DSTAGE="$stage" -DOUTFILE="$out" "$root/installer/MSNZap.nsi"

echo "==> done"
ls -l "$out"
if command -v sha256sum >/dev/null; then
  sha256sum "$out"
else
  shasum -a 256 "$out"
fi
