#!/usr/bin/env bash
# Build whatsmsn with the fake WhatsApp of wine/testbridge, leaving the repo untouched.
# usage: overlay.sh <output binary>
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
out="$(cd "$(dirname "$1")" && pwd)/$(basename "$1")"
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
main="$root/cmd/whatsmsn/main.go"
for target in 'h.SetTransport(waClient)' 'waClient.Start(ctx'; do
  if ! grep -qF "$target" "$main"; then
    echo "overlay.sh: '$target' not found in cmd/whatsmsn/main.go" >&2
    exit 1
  fi
done
cp "$root/wine/testbridge/fake.go.txt" "$tmp/fake.go"
sed -e 's/h\.SetTransport(waClient)/fk := newFake(h); h.SetTransport(fk); go fk.control(ctx)/' \
    -e 's/waClient\.Start(ctx/fk.Start(ctx/' "$main" > "$tmp/main.go"
printf '{"Replace":{"%s":"%s","%s":"%s"}}\n' \
  "$root/cmd/whatsmsn/main.go" "$tmp/main.go" "$root/cmd/whatsmsn/fake.go" "$tmp/fake.go" > "$tmp/overlay.json"
cd "$root"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -mod=readonly -overlay "$tmp/overlay.json" -o "$out" ./cmd/whatsmsn
