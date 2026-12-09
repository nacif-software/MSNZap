# Testing the MSNZap installer

`dist/MSNZap-Setup.exe` is built with `installer/build.sh`. These checklists cover installation, repair and removal.

Use a **dedicated Windows 10/11 x64 VM or PC**. A Windows 11 **ARM64** VM (for example on an Apple Silicon Mac) is untested: setup should pass its x64 check, and the x64 bridge and the 32-bit Messenger run under emulation there. Report results from it separately. Routing applies to everyone who uses that Messenger installation. Take a VM snapshot before each scenario.

## What the installer does

1. It checks for Windows x64, Windows 10 or later, and that no other copy of the installer is running.
2. It closes Messenger (`msnmsgr.exe`), `wlcomm.exe` and the bridge (`whatsmsn.exe`) if they are running. It asks first.
3. It looks for the registered Escargot WLM 2009 (App Paths `MSNMSGR.EXE` and the Contacts COM server), then checks the `msnmsgr.exe`, `wlcomm.exe` and `escargot.dll` hashes. What it does next depends on the result:
   - **Not installed:** it downloads `escargot-wlm-14.0.8117.0416-en.zip` (27 MB) from Escargot's official storage and checks the ZIP's pinned SHA-256. It then checks the SHA-256 of the inner `escargot-wlm-14.0.8117.0416-en.exe` and runs it with `/S` (silent).
     - If that fails, it offers to run the same installer on screen.
     - If that also fails, it opens Escargot's page in your browser and shows a **Retry/Cancel** box.
   - **Installed but a different build or language:** it stops with an explanation.
4. **Build 26100+ (Windows 11 24H2 and later), including repair:** it verifies the two app-local Contacts compatibility DLLs and installs any missing ones from the pinned official download. It never launches the upstream GUI or opens a compatibility-patcher page.
5. It runs `Configure-WLM.ps1 -Action Install -DedicatedInstallation`, which backs up the two `*-escargot.ini` files and routes them to `127.0.0.1`. If this fails, setup stops; Messenger and its prerequisites stay installed.
6. It copies the files to `C:\Program Files\MSNZap` and creates the uninstaller and the Programs and Features entry. It also creates the **Start menu** shortcut and the optional **Desktop** shortcut, both for all users.
7. On the Finish page, **"Abrir o MSNZap agora"** starts the shortcut through `explorer.exe`, so it runs as you and **not elevated**.

The elevated installer does no per-user work. On first start, the launcher (`Start-WhatsMSN.ps1 -Launcher`) creates the certificate in `%LOCALAPPDATA%\WhatsMSN`, trusts it (one Windows dialog) and creates the optional autostart entry.

## Logs to send back

| File | Written by |
|---|---|
| `%TEMP%\MSNZap-install.log` | installer and uninstaller steps |
| `%TEMP%\MSNZap-install-powershell.log` | transcript of every elevated PowerShell step (detection, download, routing, restore) |
| `%LOCALAPPDATA%\WhatsMSN\launcher.log` | the Start menu launcher (`.old` after 1 MB) |
| A screenshot of the installer's details list | right-click the list, then **Copy Details To Clipboard** |
| A screenshot of the black `whatsmsn.exe` window | if the bridge fails |

To open a log folder, paste `%TEMP%` or `%LOCALAPPDATA%\WhatsMSN` into the Explorer address bar.

**Never send** anything else from `%LOCALAPPDATA%\WhatsMSN`. It holds your WhatsApp keys, local password and message history.

## Scenario A: clean Windows 10/11 VM, Messenger not installed

1. Copy `MSNZap-Setup.exe` to the VM. Optionally check its SHA-256 with `Get-FileHash .\MSNZap-Setup.exe` in PowerShell.
2. Double-click it. **SmartScreen** may warn that the app is unrecognized, because it is unsigned. Click **More info → Run anyway**. **UAC** asks for admin rights; click Yes.
   - Expect the wizard in Portuguese (pt-BR Windows) or English, with the green/blue bubble icon.
3. **Welcome → Next. Components:** "Atalho na área de trabalho" is checked and "Iniciar com o Windows" is unchecked. Check autostart if you want to test it. Click **Install**.
4. The details list shows:
   - `Procurando o Windows Live Messenger 2009…`, then a helper exit code of `10` (not installed).
   - `Downloading 26.7 MB…` with percentage lines every 5%. Escargot's server can be slow, so this can take several minutes. If the connection drops, it retries and resumes.
   - `SHA-256 4606CDE0…`, then `Verified. Running the Escargot Messenger installer…`. No Escargot window should appear (silent mode). Wait for `Escargot installer exit code: 0`.
   - Detection again, ending with `Supported Escargot WLM 2009 found`.
   - If the Escargot installer opened Messenger, you get a "close it?" prompt. Answer **Yes**.
   - **Windows 11 24H2+:** the compatibility step completes before routing; see [Scenario C](#scenario-c-windows-11-24h2-and-esent--1038).
   - `Configure-WLM.ps1 … route supported requests to 127.0.0.1.`, then the files are copied.
5. Things to report if they happen:
   - The silent install shows windows or hangs.
   - The "Abrir o instalador do Messenger na tela?" prompt appears. Report it, then answer Yes and finish the Escargot wizard.
   - You end up at the manual Retry/Cancel box.
6. **Finish page:** leave "Abrir o MSNZap agora" checked and click Finish. A **PowerShell console window titled "MSNZap"** opens, not as administrator.
   - First run: `Primeira execucao: criando o certificado local (so vale para 127.0.0.1)...`
   - A Windows **Security Warning** asks you to install a certificate for `localhost`. Click **Yes**.
   - `Iniciando a ponte MSNZap...`. A second, black `whatsmsn.exe` window opens: that is the bridge. Keep it open.
   - The browser opens the private pairing page with a QR code. Scan it with **WhatsApp → Linked devices → Link a device**.
   - Messenger 2009 opens. Sign in with the **local** e-mail (`me@whatsmsn.invalid`) and the password shown on the pairing page.
   - The MSNZap console says `Pronto!` and closes after 15 s.
7. Check that the contact list loads, then send and receive a message with a consenting contact.
8. **Second start:** exit Messenger, including its tray icon, then close the black bridge window. Open **MSNZap** from the Start menu again. There should be no certificate prompt this time, and Messenger should open.
9. **Already running:** with the bridge running, exit only Messenger and click the shortcut again. Expect `A ponte ja esta rodando; abrindo o Messenger...`.
10. **Errors:** if the MSNZap console shows `ERRO / ERROR`, it stays open until you press Enter. Send `launcher.log`.
11. **Autostart** (only if you checked it): after the first launch, the MSNZap console says `Inicio automatico ativado`. Sign out and back in to Windows. The launcher should start minimized and open Messenger, without opening the pairing page in the browser.

## Scenario B: Messenger already installed

1. Install Escargot's **English** WLM 2009 yourself first. On <https://www.escargot.chat/download/msn/lang/en/>, use **WLM 2009 → Download Patched**, extract the ZIP and run `escargot-wlm-14.0.8117.0416-en.exe`. Do **not** run `RUN_AFTER_INSTALL.exe`; it is not needed.
2. Open and exit Messenger once, so its tray icon is running when you start setup.
3. Run `MSNZap-Setup.exe`. Expect:
   - the "O Messenger e/ou o MSNZap estão abertos… Fechar agora?" prompt; answer Yes;
   - **no Messenger download**: detection ends with `Supported Escargot WLM 2009 found`;
   - routing, copy and Finish, as in Scenario A step 6.
4. **Unsupported Messenger** (optional): on another snapshot, install a different build, such as the *unpatched* `wlm-14.0.8117.0416-en.exe`. Setup must stop with "não é a versão suportada" and leave Program Files untouched.
5. **Re-run / repair:** run the same `MSNZap-Setup.exe` again over an existing install. Already verified compatibility DLLs and local routing INIs should be left untouched. A missing compatibility DLL on build 26100+ must be installed even on repair.

## Uninstall (both scenarios)

1. **Settings → Apps → MSNZap → Uninstall**, or `C:\Program Files\MSNZap\uninstall.exe`.
2. If Messenger or the bridge is running, it offers to close them.
3. It restores the original INIs. This is best effort: a warning box appears if a file changed or Messenger is gone, and uninstall still continues.
4. It asks two questions:
   - **"Remover também o certificado local…?"** Yes by default.
   - **"Apagar também os seus dados…?"** No by default.

   If you answer Yes to either, a separate **non-admin** console window opens. If Windows asks to delete the certificate, click Yes. The window closes itself after 8 s.
5. Files, shortcuts and the Programs and Features entry are removed. A final box says that **Messenger stays installed** and goes back to Escargot's servers.
6. Then verify:
   - Run `certmgr.msc` and open **Trusted Root Certification Authorities → Certificates**. There should be no `localhost` certificate from WhatsMSN, if you chose to remove it.
   - In `C:\Program Files (x86)\Windows Live\Messenger\` and `...\Contacts\`, there should be no `*.whatsmsn-original` files, and the `-escargot.ini` files should read `[options]` / `type=msn`.
   - `%LOCALAPPDATA%\WhatsMSN` should still exist, unless you chose to delete it.
   - In `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, there should be no `WhatsMSN` value.
7. Remove the linked device on your phone (**WhatsApp → Linked devices**).

## Scenario C: Windows 11 24H2 and ESENT -1038

This is the Contacts/address-book compatibility issue, not a diagnosis for earlier sign-in failures. Use a disposable VM with the supported English WLM installed. Do not remove the contacts database.

1. Start setup on build 26100+. In the details, `Compat24H2` must finish before `Configure`. Expect no patcher window, browser, or public-server INIs. Check SHA-256 for the following files under `C:\Program Files (x86)\Windows Live\Contacts`:
   - `esent.dll` — `6A4D96AC83989D47D80332E41E627F2607A3B2167E1A5D8E21361136C4424633`
   - `esentprf.dll` — `FBDD3BB4BF8F6854AA4E7E6AD4F86EA3E62363C86D87D2DE884DC343A58C7D07`
2. With both verified files present, disconnect networking and repeat setup. Expect `already verified; no download needed`. File timestamps and existing `.whatsmsn-original` backups must remain unchanged.
3. On a snapshot with just one matching DLL, retry online. Only the missing file should be installed. With an unexpected DLL instead, setup must stop before routing, not overwrite it. With neither DLL present and a blocked download, setup must also stop before routing.
4. On build 26099 or earlier there must be no compatibility download or DLL writes. On either build, uninstall restores routing; the fix stays with Messenger.

**Provenance:** [Escargot's English download page](https://www.escargot.chat/download/msn/lang/en/) links [EscargotWin24H2.zip](https://static.nina.chat/distro/EscargotWin24H2.zip). Its SHA-1 matches the [January 2025 Wayback capture](https://web.archive.org/web/20250115013914/https://static.nina.chat/distro/EscargotWin24H2.zip). Setup pins SHA-256 for the ZIP, `EscargotWin11Patcher.exe`, and each embedded x86 DLL (exact byte ranges in `Installer-Helper.ps1`). This is an app-local installation of the upstream payload, not a Microsoft-supported OS servicing operation. Neither a documented unattended switch nor a source or redistribution license was found on the download page or in the ZIP. The DLL version resources identify Microsoft, all rights reserved; hashes establish byte identity, not publisher signatures. Do not include these third-party files in a release.

## Known limitations to keep in mind while testing

- The launcher's console messages are plain ASCII Portuguese without accents ("execucao", "ja esta"), on purpose, so that Windows PowerShell 5.1 reads the scripts correctly.

- The installer is **unsigned**, so SmartScreen warns about it.
- An **AllSigned execution policy set by Group Policy** overrides `-ExecutionPolicy Bypass`. The launcher then fails; this is expected on managed PCs.
- **Over-the-shoulder UAC** means a standard user who types an admin's password. In that case the per-user uninstall questions look at the *admin's* profile, and `%TEMP%` logs land in the admin's temp folder. Test with an admin account first.
- The built-in **Administrator** account with UAC off always runs elevated. The launcher refuses to start in that case, by design.
- The pairing page opens in the browser on every manual start. It does not open on autostart; the URL is printed in the bridge window.
