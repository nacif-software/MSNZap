# Testing the WhatsMessenger installer

`dist/WhatsMessenger-Setup.exe` is cross-built on macOS (`installer/build.sh`) and has **never been run on Windows**. These checklists cover the first real runs.

Use a **dedicated Windows 10/11 x64 VM or PC**. A Windows 11 **ARM64** VM (for example on an Apple Silicon Mac) is untested: setup should pass its x64 check, and the x64 bridge and the 32-bit Messenger run under emulation there. Report results from it separately. Routing applies to everyone who uses that Messenger installation. Take a VM snapshot before each scenario.

## What the installer does

1. It checks for Windows x64, Windows 10 or later, and that no other copy of the installer is running.
2. It closes Messenger (`msnmsgr.exe`), `wlcomm.exe` and the bridge (`whatsmsn.exe`) if they are running. It asks first.
3. It looks for the registered Escargot WLM 2009 (App Paths `MSNMSGR.EXE` and the Contacts COM server), then checks the `msnmsgr.exe`, `wlcomm.exe` and `escargot.dll` hashes. What it does next depends on the result:
   - **Not installed:** it downloads `escargot-wlm-14.0.8117.0416-en.zip` (27 MB) from Escargot's official storage and checks the ZIP's pinned SHA-256. It then checks the SHA-256 of the inner `escargot-wlm-14.0.8117.0416-en.exe` and runs it with `/S` (silent).
     - If that fails, it offers to run the same installer on screen.
     - If that also fails, it opens Escargot's page in your browser and shows a **Retry/Cancel** box.
   - **Installed but a different build or language:** it stops with an explanation.
4. **Windows 11 24H2 or later only (build 26100+), first install only:** it offers to open Escargot's page for the `EscargotWin24H2` compatibility patcher, then waits for you to click OK.
5. It runs `Configure-WLM.ps1 -Action Install -DedicatedInstallation`, which backs up the two `*-escargot.ini` files and routes them to `127.0.0.1`. If this fails, setup stops and **nothing is left in Program Files**.
6. It copies the files to `C:\Program Files\WhatsMessenger` and creates the uninstaller and the Programs and Features entry. It also creates the **Start menu** shortcut and the optional **Desktop** shortcut, both for all users.
7. On the Finish page, **"Abrir o WhatsMessenger agora"** starts the shortcut through `explorer.exe`, so it runs as you and **not elevated**.

The elevated installer does no per-user work. On first start, the launcher (`Start-WhatsMSN.ps1 -Launcher`) creates the certificate in `%LOCALAPPDATA%\WhatsMSN`, trusts it (one Windows dialog) and creates the optional autostart entry.

## Logs to send back

| File | Written by |
|---|---|
| `%TEMP%\WhatsMessenger-install.log` | installer and uninstaller steps |
| `%TEMP%\WhatsMessenger-install-powershell.log` | transcript of every elevated PowerShell step (detection, download, routing, restore) |
| `%LOCALAPPDATA%\WhatsMSN\launcher.log` | the Start menu launcher (`.old` after 1 MB) |
| A screenshot of the installer's details list | right-click the list, then **Copy Details To Clipboard** |
| A screenshot of the black `whatsmsn.exe` window | if the bridge fails |

To open a log folder, paste `%TEMP%` or `%LOCALAPPDATA%\WhatsMSN` into the Explorer address bar.

**Never send** anything else from `%LOCALAPPDATA%\WhatsMSN`. It holds your WhatsApp keys, local password and message history.

## Scenario A: clean Windows 10/11 VM, Messenger not installed

1. Copy `WhatsMessenger-Setup.exe` to the VM. Optionally check its SHA-256 with `Get-FileHash .\WhatsMessenger-Setup.exe` in PowerShell.
2. Double-click it. **SmartScreen** may warn that the app is unrecognized, because it is unsigned. Click **More info → Run anyway**. **UAC** asks for admin rights; click Yes.
   - Expect the wizard in Portuguese (pt-BR Windows) or English, with the green/blue bubble icon.
3. **Welcome → Next. Components:** "Atalho na área de trabalho" is checked and "Iniciar com o Windows" is unchecked. Check autostart if you want to test it. Click **Install**.
4. The details list shows:
   - `Procurando o Windows Live Messenger 2009…`, then a helper exit code of `10` (not installed).
   - `Downloading 26.7 MB…` with percentage lines every 5%. Escargot's server can be slow, so this can take several minutes. If the connection drops, it retries and resumes.
   - `SHA-256 4606CDE0…`, then `Verified. Running the Escargot Messenger installer…`. No Escargot window should appear (silent mode). Wait for `Escargot installer exit code: 0`.
   - Detection again, ending with `Supported Escargot WLM 2009 found`.
   - If the Escargot installer opened Messenger, you get a "close it?" prompt. Answer **Yes**.
   - **Windows 11 24H2+:** the patcher prompt appears; see [Scenario C](#scenario-c-windows-11-24h2-and-esent--1038).
   - `Configure-WLM.ps1 … route supported requests to 127.0.0.1.`, then the files are copied.
5. Things to report if they happen:
   - The silent install shows windows or hangs.
   - The "Abrir o instalador do Messenger na tela?" prompt appears. Report it, then answer Yes and finish the Escargot wizard.
   - You end up at the manual Retry/Cancel box.
6. **Finish page:** leave "Abrir o WhatsMessenger agora" checked and click Finish. A **PowerShell console window titled "WhatsMessenger"** opens, not as administrator.
   - First run: `Primeira execucao: criando o certificado local (so vale para 127.0.0.1)...`
   - A Windows **Security Warning** asks you to install a certificate for `localhost`. Click **Yes**.
   - `Iniciando a ponte WhatsMessenger...`. A second, black `whatsmsn.exe` window opens: that is the bridge. Keep it open.
   - The browser opens the private pairing page with a QR code. Scan it with **WhatsApp → Linked devices → Link a device**.
   - Messenger 2009 opens. Sign in with the **local** e-mail (`me@whatsmsn.invalid`) and the password shown on the pairing page.
   - The WhatsMessenger console says `Pronto!` and closes after 15 s.
7. Check that the contact list loads, then send and receive a message with a consenting contact.
8. **Second start:** exit Messenger, including its tray icon, then close the black bridge window. Open **WhatsMessenger** from the Start menu again. There should be no certificate prompt this time, and Messenger should open.
9. **Already running:** with the bridge running, exit only Messenger and click the shortcut again. Expect `A ponte ja esta rodando; abrindo o Messenger...`.
10. **Errors:** if the WhatsMessenger console shows `ERRO / ERROR`, it stays open until you press Enter. Send `launcher.log`.
11. **Autostart** (only if you checked it): after the first launch, the WhatsMessenger console says `Inicio automatico ativado`. Sign out and back in to Windows. The launcher should start minimized and open Messenger, without opening the pairing page in the browser.

## Scenario B: Messenger already installed

1. Install Escargot's **English** WLM 2009 yourself first. On <https://www.escargot.chat/download/msn/lang/en/>, use **WLM 2009 → Download Patched**, extract the ZIP and run `escargot-wlm-14.0.8117.0416-en.exe`. Do **not** run `RUN_AFTER_INSTALL.exe`; it is not needed.
2. Open and exit Messenger once, so its tray icon is running when you start setup.
3. Run `WhatsMessenger-Setup.exe`. Expect:
   - the "O Messenger e/ou o WhatsMessenger estão abertos… Fechar agora?" prompt; answer Yes;
   - **no download**: detection ends with `Supported Escargot WLM 2009 found`;
   - routing, copy and Finish, as in Scenario A step 6.
4. **Unsupported Messenger** (optional): on another snapshot, install a different build, such as the *unpatched* `wlm-14.0.8117.0416-en.exe`. Setup must stop with "não é a versão suportada" and leave Program Files untouched.
5. **Re-run / repair:** run the same `WhatsMessenger-Setup.exe` again over an existing install. It should complete without the 24H2 prompt and without changing the INIs again (Configure is idempotent).

## Uninstall (both scenarios)

1. **Settings → Apps → WhatsMessenger → Uninstall**, or `C:\Program Files\WhatsMessenger\uninstall.exe`.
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

Symptom: Messenger signs in, but says the contact list is unavailable, or `wlcomm` reports error `-1038`. Escargot's fix is `EscargotWin24H2.zip`, which contains `EscargotWin11Patcher.exe`. It is a GUI .NET app that patches `esent.dll` for the Contacts folder and also rewrites the Switcher INIs to Escargot's servers. Because it rewrites routing, it must run **before** routing.

- **During setup (recommended):** on build 26100+, setup asks whether to open Escargot's page. Answer **Yes**. Download the 24H2 patcher, extract it, run `EscargotWin11Patcher.exe` and apply it to Messenger. Close Messenger if it opens, then click **OK** in setup.
- **If you ran the patcher after WhatsMessenger was installed,** routing is gone. Both repair and uninstall refuse to overwrite the changed INIs and report "Conflicting backup" or "INI changed". To recover:
  1. Exit Messenger and the bridge.
  2. Delete the two `*-escargot.ini.whatsmsn-original` files in `C:\Program Files (x86)\Windows Live\Messenger\` and `...\Contacts\`. They only hold Escargot's default `type=msn` content, and the patcher has just rewritten the INIs anyway.
  3. Run `WhatsMessenger-Setup.exe` again. It backs up the current INIs and routes them again.

If the patcher also changes `msnmsgr.exe`, `wlcomm.exe` or `escargot.dll`, the hash check refuses the installation ("não é a versão suportada"). Report that, with the PowerShell log, because the pins would then need updating.

## Known limitations to keep in mind while testing

- The launcher's console messages are plain ASCII Portuguese without accents ("execucao", "ja esta"), on purpose, so that Windows PowerShell 5.1 reads the scripts correctly.

- The installer is **unsigned**, so SmartScreen warns about it.
- An **AllSigned execution policy set by Group Policy** overrides `-ExecutionPolicy Bypass`. The launcher then fails; this is expected on managed PCs.
- **Over-the-shoulder UAC** means a standard user who types an admin's password. In that case the per-user uninstall questions look at the *admin's* profile, and `%TEMP%` logs land in the admin's temp folder. Test with an admin account first.
- The built-in **Administrator** account with UAC off always runs elevated. The launcher refuses to start in that case, by design.
- The pairing page opens in the browser on every manual start. It does not open on autostart; the URL is printed in the bridge window.
