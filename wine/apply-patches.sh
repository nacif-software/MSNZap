#!/usr/bin/env bash
# usage: apply-patches.sh <wine source dir>
# Applies wine/patches/series; fails when the series and the folder disagree.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
src="${1:?usage: apply-patches.sh <wine source dir>}"
series="$here/patches/series"
listed="$(grep -v '^[[:space:]]*\(#\|$\)' "$series" | LC_ALL=C sort)"
present="$(cd "$here/patches" && ls -- *.patch | LC_ALL=C sort)"
if [ "$listed" != "$present" ]; then
  echo "wine/patches/series and the .patch files differ:" >&2
  diff <(echo "$listed") <(echo "$present") >&2 || true
  exit 1
fi
while read -r p || [ -n "$p" ]; do
  case "$p" in ''|'#'*) continue ;; esac
  patch -d "$src" -p1 --fuzz=0 < "$here/patches/$p"
done < "$series"
