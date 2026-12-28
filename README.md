<h1 align="center">MSNZap</h1>

<p align="center">
  <b>Chat on WhatsApp from the real Windows Live Messenger 2009.</b><br>
  The original MSN window and its classic sounds, talking to your own WhatsApp account. Everything runs on your PC.
</p>

<p align="center">
  <img src="docs/media/demo.gif" alt="Replying to a WhatsApp contact from a Windows Live Messenger 2009 chat window" width="800">
</p>

<p align="center"><sub>Contact names and messages are blurred for privacy.</sub></p>

<p align="center"><a href="https://msnzap.com"><b>msnzap.com</b></a> · <a href="https://github.com/nacif-software/MSNZap/releases/latest/download/MSNZap-Setup.exe"><b>Download for Windows</b></a></p>

---

MSNZap is a small Go program that runs on your PC. It pretends to be the old Messenger servers for the original **Windows Live Messenger 2009** client, and connects to WhatsApp as a **linked device**, the same way WhatsApp Web does. Your WhatsApp chats and groups appear in your MSN contact list, and you can reply from the classic chat window.

- 🖥️ **Real client.** This is the original `msnmsgr.exe`, not a web remake.
- 🔒 **Local only.** It listens only on `127.0.0.1`. There is no server in the middle, no account to create and no telemetry.
- 📱 **Your phone stays in charge.** You link it with a QR code, and you can unlink it from WhatsApp → *Linked devices* at any time.

> [!WARNING]
> **Unofficial hobby project**, not affiliated with or endorsed by Meta/WhatsApp, Microsoft or Escargot. MSN, Windows Live Messenger and WhatsApp are trademarks of their respective owners. It uses an unofficial WhatsApp protocol library ([whatsmeow](https://github.com/tulir/whatsmeow)). [WhatsApp's terms](https://faq.whatsapp.com/1217634902127718) forbid unofficial clients and can temporarily or permanently ban accounts that use them. Use it at your own risk.
>
> MSNZap never asks for your Microsoft, Escargot or WhatsApp password, and it needs no Escargot account.

## Features

| | |
|---|---|
| 💬 **Text chats** | Send and receive 1:1 messages in the native MSN conversation window. |
| 👥 **Groups** | WhatsApp groups appear as `[Grupo] name`. Incoming messages show who wrote them; replies go to the group. Groups you can't post in are marked `(somente leitura)`. |
| 🖼️ **Photos** | Send a JPEG or PNG with MSN's **Send a file**. Incoming photos arrive as native file-transfer invitations. Captions arrive as text. |
| **Audio and video** | Accept voice notes, audio and videos as files, then open them in a media player. Use **Send a file** to send audio or video up to 16 MiB. |
| 🧑 **Display pictures** | Messenger sets your own display picture from WhatsApp at sign-in. Contacts' pictures appear when their privacy settings allow it. |
| 📇 **Contact list** | Saved contacts, people you've chatted with, and your groups. If you have more than 1,500, the most recently active ones are included; the rest stay searchable on the history page. |
| 🟢 **"Online" = recently active** | A contact shows online if *you* messaged them in the last 60 days, so the people you actually talk to rise to the top. (This is not WhatsApp's real presence.) |
| ✉️ **Offline messages** | Messages that arrive while Messenger is closed are queued. At sign-in, only those from the last 30 minutes open a window; older ones arrive when you open a chat with that contact, and all of them are on the history page. Texting an offline contact works too. |
| 🙈 **Discreet read receipts** | Opening a chat, viewing a photo or browsing history never sends blue ticks. Receipts go out only after you reply from Messenger. |
| 🗂️ **History browser** | A private local web page to search all conversations, read both sides, import recent chats from your phone, or request older messages. |
| ⏪ **History recovery** | A temporary second linked device asks your phone for up to 60 days of history. Click **Finish** to remove it; an unfinished session expires after 15 minutes. |
| 📜 **Native MSN history** | Optionally write saved WhatsApp messages into Messenger's own history viewer. Your existing logs are preserved. |
| 🔔 **Classic sounds & emoticons** | The original new-message sound, toast and window flash. Text emoticons arrive on WhatsApp as plain text. (Nudges stay local and aren't sent to WhatsApp.) |

### Screenshots

<p align="center">
  <img src="docs/media/contact-list.png" alt="Signed in to Messenger with WhatsApp groups as [Grupo] contacts" width="800"><br>
  <sub>Your WhatsApp groups and chats in the Messenger contact list.</sub>
</p>
<p align="center">
  <img src="docs/media/chat.png" alt="A WhatsApp conversation inside an MSN chat window" width="800"><br>
  <sub>A WhatsApp conversation in the classic chat window.</sub>
</p>

### Not supported (yet)

- No inline audio or video player. Documents, stickers and unsupported media arrive as a short notice to check your phone. Locations arrive with a map link, and contact cards and polls arrive as text summaries. View-once media is never shown.
- Voice/video calls, nudges, WhatsApp Status, reactions, message edits and deletions, and typing indicators.
- Your MSN status and personal message are not sent to WhatsApp, and contacts never show as Away or Busy.
- Creating or managing groups. Use your phone for that.

## How it works

```
 Your phone (WhatsApp)  ⇄  WhatsApp servers  ⇄  whatsmeow (linked device)
                                                       │
                                            whatsmsn.exe (127.0.0.1)
                       ┌───────────────────────────────┼────────────────────────────┐
                 :1863 MSNP18 server        :443 / :80 Messenger web services    random port
                 (chats, presence,          (sign-in, address book,              private pairing &
                  files, avatars)            offline messages)                   history page
                       └──────────────── Windows Live Messenger 2009 ─────────────────┘
                                 (Escargot Switcher INIs → 127.0.0.1)
```

1. The Escargot-patched Messenger reads two small "Switcher" INI files that tell it which server to use. MSNZap points them at `127.0.0.1`.
2. `whatsmsn.exe` implements just enough of the Messenger protocols to sign in, load the contact list, chat and transfer files. Messenger needs HTTPS on 443, so the bridge generates a local certificate valid only for `localhost` / `127.0.0.1`, and you trust it for your Windows user only.
3. On the WhatsApp side, the bridge is a regular linked device. Incoming messages are written to a local SQLite database before they are acknowledged, and are delivered when Messenger next signs in.

Code map: `internal/msnwire` (MSNP server), `internal/msnweb` (SOAP/web services), `internal/wa` (WhatsApp client), `internal/bridge` (state, roster, history), `internal/pairui` (private web page), `internal/wlmhistory` (native history export), `windows/` (setup scripts), `cmd/msnzap` (launchers), `macos/` (Mac installer and Wine changes).

## Requirements

- Windows 10 or later, x64 (a dedicated Windows install or VM is recommended), a [Mac](#on-a-mac), or [Linux](#on-linux).
- The English [Escargot-prepatched Windows Live Messenger 2009](https://www.escargot.chat/download/msn/lang/en/) (build 14.0.8117.0416). The installer downloads it for you if it's missing; MSNZap does not ship any Microsoft or Escargot files.
- A phone with WhatsApp to link.
- Free local ports 80, 443 and 1863 (on a Mac or Linux: 1863, 18080, 18443 and 18888).

## Install

1. Download **`MSNZap-Setup.exe`** from [Releases](../../releases) and run it. Windows SmartScreen may warn because the installer isn't code-signed yet. Click **More info → Run anyway**, then approve the admin prompt.
2. The installer handles the rest:
   - If Messenger 2009 isn't installed, it downloads the official [Escargot Messenger 2009](https://www.escargot.chat/download/msn/lang/en/) package, checks its SHA-256 against a pinned hash, and installs it. MSNZap itself never redistributes Microsoft or Escargot files.
   - On Windows 11 24H2 and later, it verifies the two compatibility DLLs beside `wlcomm.exe`. If either is missing, it downloads the [official Escargot compatibility package](https://static.nina.chat/distro/EscargotWin24H2.zip) and installs only the missing, hash-verified DLLs. It never launches the patcher or replaces Windows system DLLs.
   - It points Messenger at `127.0.0.1`, backing up the two Switcher INIs first, and adds Start menu and Desktop shortcuts.
3. Open **MSNZap** from the Start menu. On first run, Windows asks you to trust a certificate for `localhost` / `127.0.0.1`, for your user only. Click **Yes**.
4. A private page opens in your browser. On your phone: **WhatsApp → Linked devices → Link a device**, then scan the QR code. If the code expires before you scan it, restart MSNZap to get a new one.
5. Messenger opens. Sign in with the **local ID and password shown on that page**. Never type your real Microsoft, Escargot or WhatsApp password into Messenger.

The installed app runs in the background without a terminal. To stop it, **exit Messenger from its notification-area icon**. Closing the contact list alone leaves Messenger running. Use a dedicated Windows install, since routing applies to everyone using that copy of Messenger.

<details>
<summary>Manual install (ZIP + PowerShell, no installer)</summary>

1. Install the English Escargot-prepatched Messenger 2009 (build 14.0.8117.0416) with its Windows Live Communications Platform. Exit Messenger and `wlcomm`.
2. Extract `WhatsMSN-windows-amd64.zip`. From **administrator** PowerShell in that folder, run `./Configure-WLM.ps1 -Action Install -DedicatedInstallation`. It verifies the Messenger binaries' hashes and rewrites only the two Switcher INIs. It installs no service and doesn't touch your proxy, HOSTS file or firewall.
3. From a **normal (non-admin)** PowerShell, run `./Start-WhatsMSN.ps1 -TrustLocalCertificate` the first time, then `./Start-WhatsMSN.ps1` after that.

If PowerShell refuses to run the scripts, your execution policy is blocking them. On a managed PC, ask your administrator; don't weaken a policy you don't own.
</details>

### On a Mac

Needs macOS 15 or later, on an Apple silicon or Intel Mac, and about 2 GB of disk space. Tested on macOS 27 with Apple silicon. Messenger runs on a private copy of [Wine](https://www.winehq.org), inside the app. Apple plans to limit Rosetta, which Wine needs on Apple silicon, from macOS 28.

1. Download **`MSNZap.pkg`** from [Releases](../../releases) and open it. It isn't signed yet, so macOS blocks it the first time. Go to **System Settings → Privacy & Security**, click **Open Anyway** and open it again. It adds Apple's Rosetta if your Mac needs it.
2. Open **MSNZap** from Applications. The first time, it downloads the same hash-checked Escargot packages as the Windows installer and sets up Messenger, which takes a minute or two.
3. Scan the QR code and sign in with the **local ID and password**, as in steps 4 and 5 above.

Closing the Messenger window leaves it running. Open MSNZap again to bring the window back. To stop it, choose **MSNZap → Quit MSNZap** in the menu bar. Everything is stored in `~/Library/Application Support/MSNZap`; received files go to `Documents/My Received Files`. Writing WhatsApp messages into Messenger's own history viewer is not available on the Mac; the history page is.

### On Linux

Linux support is new. It has been tested in a container (Xvfb and a fake bridge) and on one Wayland desktop (Arch). See the [known issues](#known-issues-on-linux).

Needs an x86-64 PC with glibc 2.36 or later: Debian 12+, Ubuntu 24.04+ and its derivatives (Mint 22+, Pop!_OS 24.04+), Fedora 37+, or a current rolling distro (Arch, openSUSE Tumbleweed). Ubuntu 22.04 is not supported. Messenger runs on a private copy of [Wine](https://www.winehq.org) that comes with MSNZap, so you don't install Wine. You also need:

- An X11 session, or a Wayland session with XWayland.
- These libraries (package names for Debian/Ubuntu / Fedora / Arch). If one is missing, MSNZap tells you which before it starts:
  - `libgnutls.so.30`: `libgnutls30` / `gnutls` / `gnutls`
  - `libfreetype.so.6`: `libfreetype6` / `freetype` / `freetype2`
  - `libfontconfig.so.1`: `libfontconfig1` / `fontconfig` / `fontconfig`
  - `libX11.so.6`: `libx11-6` / `libX11` / `libx11`
  - `libXext.so.6`: `libxext6` / `libXext` / `libxext`
  - `libXrender.so.1`: `libxrender1` / `libXrender` / `libxrender`
- Recommended: Mesa (`libEGL`, `libGL`), PulseAudio or ALSA for sound, GStreamer with its base and good plugins, and the other X11 libraries (`libXrandr`, `libXi`, `libXcursor`, `libXinerama`, `libXcomposite`, `libXfixes`). Most desktops have them.
- Recommended: `zenity` or `kdialog`, to show setup and error messages in a window. Without them, errors show as a desktop notification if `notify-send` is installed, and the setup note is not shown.

1. Download **`MSNZap-linux-x86_64.tar.gz`** from [Releases](../../releases) and unpack it.
2. In the unpacked `MSNZap` folder, run `./install.sh`. It needs no root. It copies MSNZap to `~/.local/opt/MSNZap` and adds **MSNZap** to your application menu.
3. Open **MSNZap** from the application menu. The first time, it downloads the same hash-checked Escargot packages as the Windows installer and sets up Messenger, which takes a minute or two.
4. Scan the QR code and sign in with the **local ID and password**, as in steps 4 and 5 of the Windows install.

To upgrade, unpack the new tarball and run `./install.sh` again. It stops MSNZap and replaces the old copy. Your data stays.

Closing the Messenger window leaves it running. To bring the window back, open MSNZap from the application menu again (this works once it has been running for about 8 seconds). To stop it, try Messenger's own menu: press **Alt** to show the menu bar, then choose **File → Exit**. This has not been checked on a real desktop yet. The tray icon may not show (see the known issues; GNOME has no system tray by default).

MSNZap uses ports 1863, 18080, 18443 and 18888 on `127.0.0.1`. Everything is stored in `${XDG_DATA_HOME:-~/.local/share}/MSNZap`, including `launcher.log`, which shows what went wrong if MSNZap doesn't start.

#### Known issues on Linux

- The tray icon did not show on the one desktop tested. Wine uses the older XEmbed tray; trays that only support StatusNotifierItem (for example waybar) need a bridge such as `snixembed`.
- Not yet checked: X11 sessions, other desktops, and PCs with a webcam. Webcam support is turned off.

**Windows 11 24H2 and later:** use `MSNZap-Setup.exe`, including to repair a previous installation. The installer applies the Contacts fix before configuring routing; `Configure-WLM.ps1` by itself only handles routing. If setup reports an unexpected DLL in `Windows Live\Contacts`, it has left it alone; check the installer details before retrying. Don't delete the contacts database. This fix targets the “contact list is not available” error, not every sign-in error.

See the [usage guide](docs/USAGE.md) for details on groups, photos, read receipts, history import/recovery and display pictures.

## Privacy & security

- **Everything stays local.** All listeners are bound to `127.0.0.1`. Browser requests are rejected by the Messenger endpoints, and the private page uses a random secret URL with strict CSP. There is no telemetry.
- **Your data folder is sensitive.** `%LOCALAPPDATA%\WhatsMSN` holds your WhatsApp linked-device keys, the local Messenger credentials and **plaintext** message history. Don't share it in bug reports, and stop the bridge before backing it up.
- **Treat the pairing page, its URL and its QR code as passwords.**
- **Unlinking wipes local history.** If you unlink the device from your phone, the bridge clears its local database (history and queued messages) on its next connection.
- **Other people on the same PC.** Other Windows users on the same machine can reach `127.0.0.1` too. The randomly generated local password is what keeps them out, so use a dedicated Windows install.

## Uninstall

1. Uninstall **MSNZap** from Windows **Settings → Apps**. This restores the original INIs and offers to remove the local certificate. (Manual install: run `./Start-WhatsMSN.ps1 -RemoveTrust` in normal PowerShell, then `./Configure-WLM.ps1 -Action Restore` in admin PowerShell.)
2. On your phone, remove the device under **Linked devices**.
3. Optionally, delete `%LOCALAPPDATA%\WhatsMSN`. This discards the link, saved conversations and undelivered messages. Messenger's own history (and any `.whatsmsn-original` backups) live in the folder shown in its **Tools → Options → Messages** settings.

**On a Mac:** open **Uninstall MSNZap** in Applications → Utilities. It asks whether to keep your conversations. Then remove the device on your phone.

**On Linux:** run `~/.local/opt/MSNZap/uninstall.sh`. It asks whether to delete the data folder, which holds your Messenger and WhatsApp sessions. Then remove the device on your phone.

Messenger and its verified Contacts compatibility DLLs stay installed. Uninstalling MSNZap does not remove other clients' prerequisites.

The local certificate is valid for one year. To renew it, remove its trust, delete the old PEM certificate and key, then run the first-time trust step again.

## Build from source

Requires Go 1.26+. Run on Windows x64:

```powershell
go test -mod=readonly ./...
./windows/Package.ps1        # writes dist/WhatsMSN-windows-amd64.zip
```

The installer is cross-built on macOS/Linux with Go and NSIS (`brew install makensis`). It writes `dist/MSNZap-Setup.exe`; see [installer/TESTING.md](installer/TESTING.md).

```sh
VERSION=0.2.0 installer/build.sh
```

The Mac installer is built on a Mac with Go, the Xcode command line tools, bison 3 and Python 3 with Pillow. It downloads the pinned Wine build and source, and writes `dist/MSNZap.pkg`. Publish it together with the source files listed in [macos/WINE-NOTICE.txt](macos/WINE-NOTICE.txt).

```sh
VERSION=0.3.0 BISON=/opt/homebrew/opt/bison/bin/bison macos/build.sh
```

The Linux tarball is built on Linux with Docker and Go. It builds the patched Wine in a container, which takes a long time the first time. `JOBS=n` limits the build processes; `REBUILD_WINE=1` forces a new Wine build. It writes `dist/MSNZap-linux-x86_64.tar.gz` and `dist/SHA256SUMS-linux.txt`. Publish it together with `MSNZap-linux-source.tar.gz` and the Wine source tarball, both also in `dist/`. To test the tarball in Docker, run `linux/test/e2e.sh dist/MSNZap-linux-x86_64.tar.gz`; `E2E_LANG` sets the locale.

```sh
VERSION=0.3.0 linux/build.sh
```

Cross-compiling from macOS/Linux also works: `GOOS=windows GOARCH=amd64 go build ./cmd/whatsmsn`.

**Manual acceptance check:** send a short text to a consenting contact and confirm it reaches their phone. Have them reply, and check that both messages appear under the same contact. Then restart the bridge and Messenger without unlinking, and confirm the history is still there.

## FAQ

**Is this an Escargot server?** No. Escargot is a public revival network where MSN users talk to each other. MSNZap runs only on your own PC, and the only people you talk to are your WhatsApp contacts.

**Can I get banned from WhatsApp?** Possibly. MSNZap uses the same multi-device protocol as WhatsApp Web, through whatsmeow, and doesn't automate or bulk-send anything. But WhatsApp's terms don't allow unofficial clients, and WhatsApp can restrict accounts that use them. Consider trying it with a secondary number first.

**Mac or Linux?** There are installers for the Mac and for Linux, which run Messenger on a bundled, patched Wine. See [On a Mac](#on-a-mac) and [On Linux](#on-linux); Linux support is new. A standard Wine doesn't work: the fixes Messenger 2009 needs are in [wine/patches](wine/patches).

## Credits

- [whatsmeow](https://github.com/tulir/whatsmeow) by Tulir Asokan, for the WhatsApp multi-device protocol.
- [Escargot](https://escargot.chat), for keeping Messenger alive and for the patched client and Switcher.
- The MSN protocol documentation community.

Third-party licenses are in [THIRD_PARTY_NOTICES.txt](THIRD_PARTY_NOTICES.txt). WhatsApp is a trademark of WhatsApp LLC / Meta; MSN and Windows Live are trademarks of Microsoft. They are used here only to describe compatibility.

## License

MSNZap is free software, licensed under the [GNU General Public License v3.0 or later](LICENSE). Release builds include [whatsmeow](https://github.com/tulir/whatsmeow) (MPL-2.0) and [libsignal](https://github.com/tulir/libsignal) (GPL-3.0); see [THIRD_PARTY_NOTICES.txt](THIRD_PARTY_NOTICES.txt).

