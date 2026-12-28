#!/usr/bin/env python3
"""Apply patches/shreg-hkcu.patch to the kernelbase.dll of the pinned Wine build.

usage: patch-kernelbase.py <kernelbase.dll>

That DLL carries the Wine build's own changes for Apple silicon, so it is not
rebuilt: the patch only widens two flag checks, which are single constants in the
machine code. The second check in SHRegCreateUSKeyW compiles to "flags != 0" and
needs no change.
"""
import hashlib
import sys

ORIGINAL = "29a81ea4f24f0eb48856e59571b830c3836cd8090b0f429745fcbc3201604540"
BASE = 0x7B000000
CHANGES = [  # address, old, new
    (0x7B05310D, "f7c1fdffffff", "f7c1fcffffff"),  # test ecx, ~FORCE_HKCU -> ~(HKCU | FORCE_HKCU)
    (0x7B053F85, "f6c30a", "f6c30f"),  # test bl, FORCE_* -> any of the four targets
]

path = sys.argv[1]
data = bytearray(open(path, "rb").read())
if hashlib.sha256(data).hexdigest() != ORIGINAL:
    raise SystemExit("unexpected kernelbase.dll: check the addresses for this Wine build")
word = lambda at: int.from_bytes(data[at:at + 4], "little")
pe = word(0x3C)
sections = pe + 24 + int.from_bytes(data[pe + 20:pe + 22], "little")
for address, old, new in CHANGES:
    for i in range(int.from_bytes(data[pe + 6:pe + 8], "little")):
        header = sections + 40 * i
        start, size, raw = word(header + 12), word(header + 16), word(header + 20)
        if start <= address - BASE < start + size:
            at = raw + address - BASE - start
            if data[at:at + len(old) // 2].hex() != old:
                raise SystemExit(f"unexpected code at {address:#x}")
            data[at:at + len(new) // 2] = bytes.fromhex(new)
            break
    else:
        raise SystemExit(f"{address:#x} is not in the file")
open(path, "wb").write(data)
