#!/usr/bin/env python3
"""Rename Wine's loader to MSNZap in the property list embedded in it.

usage: brand-loader.py <loader> <version>

macOS takes the name in the menu bar, Dock and app switcher from there.
Re-sign the file afterwards: codesign -f -s - <loader>
"""
import struct
import sys

PLIST = """<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleAllowMixedLocalizations</key><true/>
<key>CFBundleExecutable</key><string>MSNZap</string>
<key>CFBundleIdentifier</key><string>com.msnzap.app.messenger</string>
<key>CFBundleInfoDictionaryVersion</key><string>6.0</string>
<key>CFBundleName</key><string>MSNZap</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>{0}</string>
<key>CFBundleVersion</key><string>{0}</string>
<key>NSPrincipalClass</key><string>WineApplication</string>
<key>LSUIElement</key><string>1</string>
</dict></plist>"""

loader, version = sys.argv[1:]
data = bytearray(open(loader, "rb").read())
offset, done = 32, False
for _ in range(struct.unpack_from("<I", data, 16)[0]):
    command, size = struct.unpack_from("<II", data, offset)
    if command == 0x19:  # LC_SEGMENT_64
        for i in range(struct.unpack_from("<I", data, offset + 64)[0]):
            s = offset + 72 + 80 * i
            if data[s:s + 16].rstrip(b"\0") == b"__info_plist":
                _, length, start = struct.unpack_from("<QQI", data, s + 32)
                plist = PLIST.format(version).encode()
                if len(plist) > length:
                    raise SystemExit(f"property list too long: {len(plist)} > {length}")
                data[start:start + length] = plist.ljust(length, b"\n")
                done = True
    offset += size
if not done:
    raise SystemExit("no embedded property list found")
open(loader, "wb").write(data)
