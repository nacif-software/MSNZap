#!/bin/sh
# Remove MSNZap for the current user. Asks before deleting the data folder.
set -eu

main() {
  data="${XDG_DATA_HOME:-$HOME/.local/share}/MSNZap"
  dest="$HOME/.local/opt/MSNZap"
  apps="$HOME/.local/share/applications"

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

  rm -rf "$dest"
  rmdir "$HOME/.local/opt" 2>/dev/null || true
  rm -f "$apps/msnzap.desktop" "$HOME/.local/share/icons/hicolor/256x256/apps/msnzap.png"
  if command -v update-desktop-database >/dev/null 2>&1; then
    update-desktop-database "$apps" 2>/dev/null || true
  fi
  echo "MSNZap is removed."

  if [ -d "$data" ]; then
    printf 'Delete %s too? It holds your Messenger and WhatsApp sessions. [y/N] ' "$data"
    answer=n
    read -r answer || true
    case "$answer" in
      y|Y|yes|YES) rm -rf "$data"; echo "Data folder deleted." ;;
      *) echo "Data folder kept." ;;
    esac
  fi
  echo "Also unlink the MSNZap device on your phone: WhatsApp > Settings > Linked devices."
}

# The whole script is read before it deletes the folder it may run from.
main "$@"
exit
