#!/bin/sh
# Install MSNZap for the current user. Needs no root.
set -eu
src="$(cd "$(dirname "$0")" && pwd)"
data="${XDG_DATA_HOME:-$HOME/.local/share}/MSNZap"
opt="$HOME/.local/opt"
dest="$opt/MSNZap"
apps="$HOME/.local/share/applications"
icons="$HOME/.local/share/icons/hicolor/256x256/apps"

for f in msnzap whatsmsn wine/bin/wine windows msnzap.png msnzap.desktop; do
  [ -e "$src/$f" ] || { echo "$src/$f is missing: run this script from the unpacked MSNZap folder." >&2; exit 1; }
done

# Stop the launcher by exact path and wait for it, then its Wine session.
for _ in $(seq 50); do
  found=
  for exe in /proc/[0-9]*/exe; do
    [ "$(readlink "$exe" 2>/dev/null)" = "$dest/msnzap" ] || continue
    found=1
    kill "$(basename "$(dirname "$exe")")" 2>/dev/null || true
  done
  [ -n "$found" ] || break
  sleep 0.2
done
if [ -x "$dest/wine/bin/wineserver" ]; then
  WINEPREFIX="$data/wine" "$dest/wine/bin/wineserver" -k 2>/dev/null || true
  WINEPREFIX="$data/wine" "$dest/wine/bin/wineserver" -w 2>/dev/null || true
fi

mkdir -p "$opt" "$apps" "$icons"
new="$opt/.MSNZap.new.$$"
old="$opt/.MSNZap.old.$$"
trap 'rm -rf "$new" "$old"' EXIT
rm -rf "$new"
cp -a "$src" "$new"
# The old copy is put back when the second rename fails.
if [ -e "$dest" ]; then mv "$dest" "$old"; fi
if ! mv "$new" "$dest"; then
  [ ! -e "$old" ] || mv "$old" "$dest"
  echo "Could not replace $dest; the previous copy was restored." >&2
  exit 1
fi

# Desktop Entry quoting: backslash is escaped twice, and % is the field-code marker.
exec_path="$(printf '%s' "$dest/msnzap" | sed -e 's/\\/\\\\\\\\/g' -e 's/[$"`]/\\&/g' -e 's/%/%%/g')"
EXEC_PATH="$exec_path" awk '/^Exec=/ { print "Exec=\"" ENVIRON["EXEC_PATH"] "\""; next } { print }' \
  "$src/msnzap.desktop" > "$apps/msnzap.desktop"
cp "$src/msnzap.png" "$icons/msnzap.png"
if command -v update-desktop-database >/dev/null 2>&1; then
  update-desktop-database "$apps" 2>/dev/null || true
fi

echo "MSNZap is installed in $dest. Open it from the application menu."
