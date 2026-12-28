#!/usr/bin/env python3
"""Remove the Mac libraries that nothing in the app can load.

usage: prune-libraries.py <lib/wine/x86_64-unix> <GStreamer plug-in>...

The Wine build carries every GStreamer plug-in with all its libraries. Messenger
needs a few of them. What Wine's own modules and the named plug-ins mention,
directly or through another library, stays.
"""
import os
import re
import sys

folder, plugins = sys.argv[1], sys.argv[2:]
names = set(os.listdir(folder))
todo = [n for n in names if not n.endswith(".dylib")] + [f"libgst{p}.dylib" for p in plugins]
missing = [n for n in todo if n not in names]
if missing:
    raise SystemExit(f"not in this Wine build: {missing}")
keep = set()
while todo:
    name = todo.pop()
    if name in keep:
        continue
    keep.add(name)
    path = os.path.join(folder, name)
    if os.path.islink(path):
        todo.append(os.path.basename(os.path.realpath(path)))
        continue
    for found in re.findall(rb"[A-Za-z0-9_+.@/-]+\.dylib", open(path, "rb").read()):
        library = os.path.basename(found.decode())
        if library in names:
            todo.append(library)
for name in names - keep:
    os.remove(os.path.join(folder, name))
print(f"{len(keep)} libraries and modules kept, {len(names - keep)} removed")
