#!/usr/bin/env bash
# End-to-end test of the Linux tarball in Docker: Xvfb, openbox and the fake bridge.
# usage: e2e.sh <MSNZap-linux-x86_64.tar.gz>
# Env: E2E_LANG (default en_US.UTF-8; the host LANG is ignored), SIGNIN_TIMEOUT (seconds for first-run setup, default 1800).
# Needs Docker and Go on the host. Artifacts: dist/e2e/.
set -euo pipefail

if [ "${1:-}" != "--inside" ]; then
  [ $# -eq 1 ] || { echo "usage: $0 <MSNZap-linux-x86_64.tar.gz>" >&2; exit 2; }
  root="$(cd "$(dirname "$0")/../.." && pwd)"
  tarball="$(cd "$(dirname "$1")" && pwd)/$(basename "$1")"
  [ -f "$tarball" ] || { echo "no such tarball: $1" >&2; exit 2; }
  out="$root/dist/e2e"
  rm -rf "$out"; mkdir -p "$out"
  # Built on the host, like the other Go binaries in linux/build.sh.
  "$root/linux/test/overlay.sh" "$out/whatsmsn-fake"
  docker build -q --target e2e -t msnzap-linux-e2e -f "$root/linux/Dockerfile" "$root/linux" >/dev/null
  # The home is a tmpfs so nothing reaches ~/.local on the host.
  exec docker run --rm --init --shm-size 512m --user "$(id -u):$(id -g)" \
    --tmpfs "/home/e2e:exec,uid=$(id -u),gid=$(id -g)" \
    -e HOME=/home/e2e -e DISPLAY=:99 -e LANG="${E2E_LANG:-en_US.UTF-8}" \
    -e SIGNIN_TIMEOUT="${SIGNIN_TIMEOUT:-1800}" \
    -v "$tarball:/in/msnzap.tar.gz:ro" -v "$root/linux/test:/test:ro" -v "$out:/out" \
    msnzap-linux-e2e /test/e2e.sh --inside
fi

OUT=/out
L=$OUT/launcher.log
export L OUT
top=/tmp/e2e/MSNZap
data=$HOME/.local/share/MSNZap
user=me@whatsmsn.invalid

log() { echo "[$(date +%T)] $*" | tee -a "$OUT/e2e.log"; }
pass() { log "PASS $*"; }
fail() { log "FAIL $* (see $OUT/e2e.log, launcher.log and the screenshots)"; exit 1; }
shot() { import -window root "$OUT/$1.png"; }
win() { xdotool search --onlyvisible --name "$1" 2>/dev/null | head -1 || true; }
waitwin() {
  local w
  for _ in $(seq 1 "$2"); do
    w=$(win "$1"); [ -n "$w" ] && { echo "$w"; return 0; }
    kill -0 "$launcher" 2>/dev/null || return 1
    sleep 1
  done
  return 1
}
# Sets X, Y, WIDTH, HEIGHT of window $1.
geo() {
  local i; i=$(xwininfo -id "$1")
  X=$(awk '/Absolute upper-left X/{print $NF}' <<<"$i"); Y=$(awk '/Absolute upper-left Y/{print $NF}' <<<"$i")
  WIDTH=$(awk '/Width/{print $NF}' <<<"$i"); HEIGHT=$(awk '/Height/{print $NF}' <<<"$i")
}
control() {
  exec 3<>/dev/tcp/127.0.0.1/18999
  printf 'GET %s HTTP/1.0\r\n\r\n' "$1" >&3
  cat <&3 >/dev/null; exec 3<&-
}
finish() {
  local rc=$?
  [ $rc -eq 0 ] || { shot failure 2>/dev/null || true; log "FAILED, artifacts in $OUT"; }
}
trap finish EXIT
export -f win geo shot log
launcher=0

mkdir -p /tmp/e2e
tar -xzf /in/msnzap.tar.gz -C /tmp/e2e
cp "$OUT/whatsmsn-fake" "$top/whatsmsn"
log "unpacked, fake bridge in place"

Xvfb :99 -screen 0 1280x1024x24 -nolisten tcp >"$OUT/xvfb.log" 2>&1 &
for _ in $(seq 1 20); do xdpyinfo >/dev/null 2>&1 && break; sleep 0.5; done
openbox >"$OUT/openbox.log" 2>&1 &
pulseaudio -n --daemonize=no --exit-idle-time=-1 --load=module-null-sink \
  --load="module-native-protocol-unix socket=/tmp/pulse.sock" >"$OUT/pulse.log" 2>&1 &
export PULSE_SERVER=unix:/tmp/pulse.sock
sleep 2

# In -run mode the launcher logs to its own stdout and stderr.
mkdir -p "$data"
(cd /tmp/e2e && exec "$top/msnzap" -run >"$L" 2>&1) &
launcher=$!

# Window titles are in English with the default LANG; first-run setup runs before this.
w=$(waitwin "Windows Live Messenger" "$SIGNIN_TIMEOUT") || fail "no sign-in window"
sleep 5; geo "$w"; log "sign-in window $w at $X,$Y ${WIDTH}x$HEIGHT"
shot signin
[ -s "$data/data/messenger-password" ] || fail "no $data/data/messenger-password"
pw=$(cat "$data/data/messenger-password")
xdotool mousemove $((X+146)) $((Y+250)) click 1 sleep 0.3 key ctrl+a type --delay 30 "$user"
xdotool mousemove $((X+146)) $((Y+284)) click 1 sleep 0.3 key ctrl+a type --delay 30 "$pw"
xdotool key Return
signed=
for _ in $(seq 1 90); do
  grep -q "accepted the local account display picture" "$L" 2>/dev/null && { signed=1; break; }
  sleep 1
done
signin_at=$(date +%s)
sleep 5; shot list
[ -n "$signed" ] || fail "sign-in did not complete"
log "signed in"

chat() {
  local m c
  m=$(win "Windows Live Messenger"); geo "$m"
  xdotool mousemove $((X+96)) $((Y+100)) click 1 sleep 0.5 key ctrl+a type --delay 30 "Ana"; sleep 1; xdotool key Return
  c=$(waitwin "Ana Teste" 20) || { shot nochat; fail "no chat window"; }
  sleep 3; geo "$c"
  xdotool mousemove $((X+296)) $((Y+220)) sleep 1 mousemove $((X+296)) $((Y+342)) click 1 sleep 0.5 type --delay 30 "oi e2e"
  xdotool key Return
}
chat
sleep 5
# A tall Messenger window here is the save-conversations prompt; the first send is lost until it is answered.
for d in $(xdotool search --onlyvisible --name "Windows Live Messenger"); do
  geo "$d"
  if [ "$HEIGHT" -gt 760 ]; then
    log "save-conversations dialog ${WIDTH}x$HEIGHT at $X,$Y"; shot savedialog
    xdotool windowfocus --sync "$d" key Return; sleep 3
    grep -q "fake: SEND" "$L" || { log "resending"; chat; }
  fi
done
for _ in $(seq 1 20); do grep -q "fake: reply" "$L" && break; sleep 1; done
sleep 3; shot chat

control "/msg?from=ana&text=som+e2e"; sleep 6; shot incoming
control "/msg?from=bruno&text=nova+e2e"; sleep 8; shot newconv

for f in /test/checks/*.sh; do
  [ -e "$f" ] || continue
  log "check $(basename "$f")"
  . "$f"
done

left=$((signin_at + 60 - $(date +%s)))
[ "$left" -le 0 ] || sleep "$left"
shot final
rc=0
check() { # check <description> <command...>
  local d=$1; shift
  if "$@"; then pass "$d"; else log "FAIL $d"; rc=1; fi
}
messenger_alive() { pgrep -f msnmsgr.exe >/dev/null; }
bridge_sent() { grep -q "fake: SEND to" "$L"; }
no_exception() { ! grep -q "Unhandled exception" "$L"; }
# Messenger probes www.microsoft.com after sign-in; refusing it is expected and harmless.
no_refused() { ! grep "proxy: refused" "$L" | grep -qv "proxy: refused www\.microsoft\.com:80$"; }
no_desktop_files() { [ -z "$(find "$HOME/.local/share/applications" -name '*.desktop' 2>/dev/null)" ]; }
check "Messenger alive 60 s after sign-in" messenger_alive
check "bridge log has 'fake: SEND to'" bridge_sent
check "launcher.log has no 'Unhandled exception'" no_exception
check "launcher.log has no unexpected 'proxy: refused'" no_refused
check "no .desktop file written under ~/.local/share/applications" no_desktop_files
if [ $rc -ne 0 ]; then log "FAILED: $L, $OUT/*.png"; exit 1; fi
log "all assertions passed, screenshots in dist/e2e/"
