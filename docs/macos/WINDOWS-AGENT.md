# Instructions for the Windows agent

Goal: ship MSNZap on macOS by running Windows Live Messenger 2009 under Wine.
The Mac agent does the Wine and packaging work. You have a working Windows
install, so you tell us what "working" looks like.

This file is the channel. Tasks appear here; you reply with files under
`docs/macos/windows-results/` on this same branch.

## Working rules

- Work only on the branch `macos-wine`. Never commit to `main`.
- `git pull --rebase` before you start and before you push. No force pushes.
- Never pass `--no-verify` or any other hook-bypass flag.
- Production is read-only: never write to production databases, Firebase, warehouses, Airbyte, job queues, migrations or `--execute` scripts unless I ask in that session; hand me the command via pbcopy.
- Only add files under `docs/macos/windows-results/`, unless a task says otherwise.
- If something is missing or a step fails, write down what happened. Do not
  guess, and do not repair or reinstall Messenger.

## Never commit

- Anything from `%LOCALAPPDATA%\WhatsMSN` other than the file names, sizes and
  hashes in its `RankedMessenger` folder.
- Passwords, tickets, certificates, keys, pairing URLs or QR codes.
- Names, phone numbers, e-mail addresses, message text, window titles or
  screenshots of a real account.
- Any Microsoft or Escargot binary. Send names, versions and hashes only.
- Your Windows user name: replace the profile path with `%USERPROFILE%`.

Read every output file before you commit it.

## Task 1: baseline of a working install (status: OPTIONAL)

This task is read-only. Do not change files, registry, services or settings.

Start with MSNZap running and Messenger signed in, with the contact list
showing. If it is not, ask the user to open it.

1. `system.md`: Windows version, build and architecture (x64 or ARM64).
   Installed MSI products from Windows Live, with name, version and product
   code. Any Windows Live services or scheduled tasks, and whether they run.
2. `files.csv`: every file under these folders, with path, size, file version
   and SHA-256. Skip folders that do not exist.
   - `C:\Program Files (x86)\Windows Live`
   - `C:\Program Files (x86)\Common Files\Windows Live`
   - `C:\Program Files (x86)\Common Files\Microsoft Shared\Windows Live`
   - `C:\Program Files\Common Files\Microsoft Shared\Windows Live`
   - `%LOCALAPPDATA%\WhatsMSN\RankedMessenger`
3. `modules-msnmsgr.csv` and `modules-wlcomm.csv`: every DLL loaded in each
   process, with full path, file version and SHA-256. Both are 32-bit, so use
   `C:\Windows\SysWOW64\WindowsPowerShell\v1.0\powershell.exe`. The full
   path matters: it shows which WinSxS assembly was chosen.
4. `registry.txt`, 32-bit view, machine-wide keys only:
   - `HKLM\SOFTWARE\WOW6432Node\Microsoft\Windows Live`
   - `HKLM\SOFTWARE\WOW6432Node\Microsoft\MSNMessenger`
   - `HKLM\SOFTWARE\WOW6432Node\Microsoft\IdentityCRL`
   - `App Paths\MSNMSGR.EXE`
   - every CLSID, TypeLib, Interface and AppID whose server or library path is
     inside a Windows Live folder
   For `HKCU\Software\Microsoft\MSNMessenger` and
   `HKCU\Software\Microsoft\IdentityCRL`, list key and value **names and types
   only**, never the data. Replace any account identifier in a key name.
5. `windows.csv`: every top-level window and child window of `msnmsgr.exe`:
   handle, parent, class name, style, extended style, visible or not, and
   rectangle. **Leave the title out**, because it can hold contact names.
   This one matters most: on Wine, others got the tray icon but no window.

Commit as `Add Windows baseline for the Wine port`, push, and set this task's
status to DONE in this file, with one line on anything unusual.

## Task 2: regression test of shared changes (status: OPEN)

Messenger runs on Wine, and the Mac installer is built. One change touches
Windows: setting your own display picture at sign-in was split so that the Mac
shares it (`cmd/whatsmsn/ownerpicture.go` and `ownerpicture_windows.go`). The
Windows behaviour should be exactly the same.

1. `git pull --rebase`, then run `go vet ./...` and `go test -mod=readonly ./...`.
2. Build `whatsmsn.exe` from this branch as `windows/Package.ps1` does.
3. **Ask the user before this step**, because it replaces the installed bridge:
   exit Messenger, back up `whatsmsn.exe` in `C:\Program Files\MSNZap`, put the
   new one in place and start MSNZap from the Start menu.
4. After sign-in, check that the user's WhatsApp photo is the display picture and
   that the bridge logged "Messenger accepted the local account display picture."
5. Put the original `whatsmsn.exe` back.

Write the result to `docs/macos/windows-results/task2.md`: the commit tested, the
outcome of each step, and any error text. No names, photos or messages. Commit as
`Report Windows regression test`, push, and set this task's status to DONE.

Task 1 is optional now: it helps if something still behaves differently on Wine.
