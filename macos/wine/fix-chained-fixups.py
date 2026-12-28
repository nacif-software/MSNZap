#!/usr/bin/env python3
"""Repair Mach-O libraries that newer macOS refuses to load with
"chained fixups, seg_count exceeds number of segments".

usage: fix-chained-fixups.py <library>...

The nix build of libswresample declares one segment more than it has, which
breaks libgstlibav and with it every Messenger sound (.wma). Only trailing,
empty entries are dropped. Re-sign each changed file: codesign -f -s - <library>

GStreamer also needs GST_PLUGIN_SYSTEM_PATH_1_0 set to a folder holding only the
plug-ins Messenger uses: coreelements typefindfunctions playback asf libav
audioconvert audioresample audioparsers.
"""
import struct
import sys

LC_SEGMENT_64 = 0x19
LC_DYLD_CHAINED_FIXUPS = 0x80000034


def fix(path):
    data = bytearray(open(path, "rb").read())
    if struct.unpack_from("<I", data)[0] != 0xFEEDFACF:
        raise SystemExit(f"{path}: not a thin 64-bit Mach-O file")
    segments, fixups, offset = 0, None, 32
    for _ in range(struct.unpack_from("<I", data, 16)[0]):
        command, size = struct.unpack_from("<II", data, offset)
        if command == LC_SEGMENT_64:
            segments += 1
        elif command == LC_DYLD_CHAINED_FIXUPS:
            fixups = struct.unpack_from("<I", data, offset + 8)[0]
        offset += size
    if fixups is None:
        return False
    starts = fixups + struct.unpack_from("<I", data, fixups + 4)[0]
    count = struct.unpack_from("<I", data, starts)[0]
    if count <= segments:
        return False
    if any(struct.unpack_from(f"<{count}I", data, starts + 4)[segments:]):
        raise SystemExit(f"{path}: an extra segment entry is in use")
    struct.pack_into("<I", data, starts, segments)
    open(path, "wb").write(data)
    return True


for name in sys.argv[1:]:
    print(name, "repaired" if fix(name) else "unchanged")
