; MSNZap one-click installer (NSIS 3.x, Unicode, MUI2).
; Build with installer/build.sh, which stages the files and passes
; -DSTAGE=<dir> -DOUTFILE=<exe> -DVERSION=<x.y.z>.
;
; Machine-wide only: the elevated installer downloads/verifies/installs the
; Escargot WLM 2009 package when missing, routes it with Configure-WLM.ps1 and
; copies files. All per-user work (certificate trust, %LOCALAPPDATA%, autostart)
; happens in Start-WhatsMSN.ps1 -Launcher, started unelevated.

Unicode true
ManifestDPIAware true
SetCompressor /SOLID lzma

; ---- Rename the product here (display name, folder, shortcuts). ----------
!define PRODUCT_NAME "MSNZap"
; --------------------------------------------------------------------------
!define APP_ID "WhatsMSN" ; internal, stable: uninstall key, mutex
!define PUBLISHER "MSNZap contributors"
!define UNINST_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_ID}"
!define ESCARGOT_PAGE "https://www.escargot.chat/download/msn/lang/en/"
!define LOGFILE "$TEMP\MSNZap-install.log"
!define PSLOG "$TEMP\MSNZap-install-powershell.log"
!define STAGING "$INSTDIR\setup-staging"
; 64-bit Windows PowerShell from this 32-bit installer. -InputFormat None and
; -NonInteractive keep nsExec from hanging on stdin.
!define PS '"$WINDIR\Sysnative\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -NonInteractive -InputFormat None -ExecutionPolicy Bypass -File'

!ifndef VERSION
  !define VERSION "0.1.0"
!endif
!ifndef STAGE
  !error "Pass -DSTAGE=<staging dir> (use installer/build.sh)"
!endif
!ifndef OUTFILE
  !define OUTFILE "MSNZap-Setup.exe"
!endif

Name "${PRODUCT_NAME}"
OutFile "${OUTFILE}"
InstallDir "$PROGRAMFILES64\${PRODUCT_NAME}"
RequestExecutionLevel admin
ShowInstDetails show
ShowUninstDetails show
BrandingText "${PRODUCT_NAME} ${VERSION}"

VIProductVersion "${VERSION}.0"
VIAddVersionKey /LANG=0 "ProductName" "${PRODUCT_NAME}"
VIAddVersionKey /LANG=0 "FileDescription" "${PRODUCT_NAME} Setup"
VIAddVersionKey /LANG=0 "CompanyName" "${PUBLISHER}"
VIAddVersionKey /LANG=0 "FileVersion" "${VERSION}"
VIAddVersionKey /LANG=0 "ProductVersion" "${VERSION}"
VIAddVersionKey /LANG=0 "LegalCopyright" "${PUBLISHER}"

!include "MUI2.nsh"
!include "LogicLib.nsh"
!include "x64.nsh"
!include "WinVer.nsh"
!include "FileFunc.nsh"

Var PrevInstall
Var WlmAttempt

!define MUI_ICON "${STAGE}\MSNZap.ico"
!define MUI_UNICON "${STAGE}\MSNZap.ico"
!define MUI_ABORTWARNING
!define MUI_COMPONENTSPAGE_NODESC

!define MUI_WELCOMEPAGE_TITLE "$(WelcomeTitle)"
!define MUI_WELCOMEPAGE_TEXT "$(WelcomeText)"
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_COMPONENTS
!insertmacro MUI_PAGE_INSTFILES
!define MUI_FINISHPAGE_NOAUTOCLOSE
!define MUI_FINISHPAGE_TEXT "$(FinishText)"
!define MUI_FINISHPAGE_TEXT_LARGE
!define MUI_FINISHPAGE_RUN
!define MUI_FINISHPAGE_RUN_TEXT "$(FinishRun)"
!define MUI_FINISHPAGE_RUN_FUNCTION LaunchUnelevated
!insertmacro MUI_PAGE_FINISH

!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

; First language is the default when the Windows UI language matches neither.
!insertmacro MUI_LANGUAGE "PortugueseBR"
!insertmacro MUI_LANGUAGE "English"

; ---- Strings -----------------------------------------------------------
LangString WelcomeTitle ${LANG_PORTUGUESEBR} "Instalar o ${PRODUCT_NAME}"
LangString WelcomeTitle ${LANG_ENGLISH} "Install ${PRODUCT_NAME}"
LangString WelcomeText ${LANG_PORTUGUESEBR} "O ${PRODUCT_NAME} coloca o seu WhatsApp no Windows Live Messenger 2009 original.$\r$\n$\r$\nSe o Messenger 2009 da Escargot ainda não estiver instalado, ele será baixado do site oficial da Escargot (cerca de 27 MB), conferido e instalado automaticamente.$\r$\n$\r$\nAtenção: projeto não oficial. O WhatsApp pode restringir contas que usam clientes não oficiais. Use por sua conta e risco.$\r$\n$\r$\nClique em Avançar para continuar."
LangString WelcomeText ${LANG_ENGLISH} "${PRODUCT_NAME} brings your WhatsApp to the original Windows Live Messenger 2009.$\r$\n$\r$\nIf Escargot's Messenger 2009 is not installed yet, it is downloaded from Escargot's official site (about 27 MB), verified and installed automatically.$\r$\n$\r$\nWarning: unofficial project. WhatsApp may restrict accounts that use unofficial clients. Use at your own risk.$\r$\n$\r$\nClick Next to continue."
LangString FinishText ${LANG_PORTUGUESEBR} "O ${PRODUCT_NAME} foi instalado.$\r$\n$\r$\nNa primeira vez que abrir, o Windows vai pedir para confiar em um certificado para localhost: clique em Sim. Depois, leia o QR code no celular (WhatsApp > Aparelhos conectados) e entre no Messenger com o e-mail e a senha LOCAIS mostrados na página."
LangString FinishText ${LANG_ENGLISH} "${PRODUCT_NAME} has been installed.$\r$\n$\r$\nThe first time you open it, Windows asks you to trust a certificate for localhost: click Yes. Then scan the QR code with your phone (WhatsApp > Linked devices) and sign in to Messenger with the LOCAL e-mail and password shown on the page."
LangString FinishRun ${LANG_PORTUGUESEBR} "Abrir o ${PRODUCT_NAME} agora"
LangString FinishRun ${LANG_ENGLISH} "Open ${PRODUCT_NAME} now"
LangString SecDesktopName ${LANG_PORTUGUESEBR} "Atalho na área de trabalho"
LangString SecDesktopName ${LANG_ENGLISH} "Desktop shortcut"
LangString SecAutostartName ${LANG_PORTUGUESEBR} "Iniciar com o Windows"
LangString SecAutostartName ${LANG_ENGLISH} "Start with Windows"
LangString MsgNeed64 ${LANG_PORTUGUESEBR} "O ${PRODUCT_NAME} precisa do Windows 64 bits (x64)."
LangString MsgNeed64 ${LANG_ENGLISH} "${PRODUCT_NAME} requires 64-bit Windows (x64)."
LangString MsgNeedWin10 ${LANG_PORTUGUESEBR} "O ${PRODUCT_NAME} precisa do Windows 10 ou mais recente."
LangString MsgNeedWin10 ${LANG_ENGLISH} "${PRODUCT_NAME} requires Windows 10 or later."
LangString MsgAlreadyRunning ${LANG_PORTUGUESEBR} "O instalador do ${PRODUCT_NAME} já está aberto."
LangString MsgAlreadyRunning ${LANG_ENGLISH} "The ${PRODUCT_NAME} installer is already running."
LangString MsgNoPowerShell ${LANG_PORTUGUESEBR} "O Windows PowerShell 64 bits não foi encontrado:$\r$\n$WINDIR\Sysnative\WindowsPowerShell\v1.0\powershell.exe"
LangString MsgNoPowerShell ${LANG_ENGLISH} "64-bit Windows PowerShell was not found:$\r$\n$WINDIR\Sysnative\WindowsPowerShell\v1.0\powershell.exe"
LangString MsgCloseApps ${LANG_PORTUGUESEBR} "O Messenger e/ou o ${PRODUCT_NAME} estão abertos e precisam ser fechados para continuar.$\r$\n$\r$\nFechar agora?"
LangString MsgCloseApps ${LANG_ENGLISH} "Messenger and/or ${PRODUCT_NAME} are running and must be closed to continue.$\r$\n$\r$\nClose them now?"
LangString MsgCloseFailed ${LANG_PORTUGUESEBR} "Não foi possível fechar o Messenger/${PRODUCT_NAME}. Feche-os (inclusive o ícone perto do relógio) e execute o instalador de novo."
LangString MsgCloseFailed ${LANG_ENGLISH} "Could not close Messenger/${PRODUCT_NAME}. Close them (including the notification-area icon) and run setup again."
LangString DetDetect ${LANG_PORTUGUESEBR} "Procurando o Windows Live Messenger 2009 (Escargot)..."
LangString DetDetect ${LANG_ENGLISH} "Looking for Windows Live Messenger 2009 (Escargot)..."
LangString DetDownload ${LANG_PORTUGUESEBR} "Baixando o Messenger 2009 da Escargot (pode levar alguns minutos)..."
LangString DetDownload ${LANG_ENGLISH} "Downloading Escargot's Messenger 2009 (this can take a few minutes)..."
LangString MsgWlmUnsupported ${LANG_PORTUGUESEBR} "Foi encontrado um Windows Live Messenger que não é a versão suportada (Escargot 2009 em inglês, 14.0.8117.0416, já corrigida).$\r$\n$\r$\nDesinstale esse Messenger em Configurações > Aplicativos e execute este instalador de novo. Detalhes: ${PSLOG}"
LangString MsgWlmUnsupported ${LANG_ENGLISH} "A Windows Live Messenger that is not the supported build (Escargot prepatched English 2009, 14.0.8117.0416) was found.$\r$\n$\r$\nUninstall that Messenger in Settings > Apps and run this setup again. Details: ${PSLOG}"
LangString MsgHashMismatch ${LANG_PORTUGUESEBR} "O arquivo baixado da Escargot não confere com a impressão digital esperada e, por segurança, NÃO foi executado.$\r$\n$\r$\nVocê pode instalar o Messenger manualmente pela página oficial da Escargot."
LangString MsgHashMismatch ${LANG_ENGLISH} "The file downloaded from Escargot does not match the expected fingerprint and, for safety, was NOT run.$\r$\n$\r$\nYou can install Messenger manually from Escargot's official page."
LangString MsgSilentFailed ${LANG_PORTUGUESEBR} "A instalação automática do Messenger não terminou.$\r$\n$\r$\nAbrir o instalador do Messenger da Escargot na tela para concluir manualmente?"
LangString MsgSilentFailed ${LANG_ENGLISH} "The automatic Messenger installation did not finish.$\r$\n$\r$\nOpen Escargot's Messenger installer on screen to finish it manually?"
LangString MsgManualWlm ${LANG_PORTUGUESEBR} "Instale o Messenger pela página oficial da Escargot que foi aberta no navegador:$\r$\n$\r$\nWLM 2009 > Download Patched, extraia o ZIP e execute escargot-wlm-14.0.8117.0416-en.exe (não execute RUN_AFTER_INSTALL.exe).$\r$\n$\r$\nDepois clique em Repetir. Cancelar interrompe a instalação."
LangString MsgManualWlm ${LANG_ENGLISH} "Install Messenger from Escargot's official page that opened in your browser:$\r$\n$\r$\nWLM 2009 > Download Patched, extract the ZIP and run escargot-wlm-14.0.8117.0416-en.exe (do not run RUN_AFTER_INSTALL.exe).$\r$\n$\r$\nThen click Retry. Cancel stops the installation."
LangString Msg24H2 ${LANG_PORTUGUESEBR} "Este é o Windows 11 24H2 ou mais recente. Nele, o Messenger pode dizer que a lista de contatos não está disponível (erro -1038).$\r$\n$\r$\nA Escargot oferece um patch de compatibilidade (EscargotWin24H2). Ele precisa ser aplicado ANTES de o ${PRODUCT_NAME} configurar o Messenger.$\r$\n$\r$\nAbrir a página da Escargot para baixar e executar o patch agora?"
LangString Msg24H2 ${LANG_ENGLISH} "This is Windows 11 24H2 or later, where Messenger may report that the contact list is unavailable (error -1038).$\r$\n$\r$\nEscargot offers a compatibility patcher (EscargotWin24H2). It must be applied BEFORE ${PRODUCT_NAME} configures Messenger.$\r$\n$\r$\nOpen Escargot's page to download and run the patcher now?"
LangString Msg24H2Wait ${LANG_PORTUGUESEBR} "Na página da Escargot, baixe o patch para Windows 11 24H2, extraia o ZIP e execute EscargotWin11Patcher.exe. Feche o Messenger se ele abrir.$\r$\n$\r$\nQuando terminar, clique em OK para continuar a instalação."
LangString Msg24H2Wait ${LANG_ENGLISH} "On Escargot's page, download the Windows 11 24H2 patcher, extract the ZIP and run EscargotWin11Patcher.exe. Close Messenger if it opens.$\r$\n$\r$\nWhen finished, click OK to continue setup."
LangString DetConfigure ${LANG_PORTUGUESEBR} "Configurando o Messenger para usar o ${PRODUCT_NAME} (127.0.0.1)..."
LangString DetConfigure ${LANG_ENGLISH} "Routing Messenger to ${PRODUCT_NAME} (127.0.0.1)..."
LangString MsgConfigureFailed ${LANG_PORTUGUESEBR} "Não foi possível configurar o Messenger. Nada foi copiado para Arquivos de Programas.$\r$\n$\r$\nEnvie estes logs:$\r$\n${LOGFILE}$\r$\n${PSLOG}"
LangString MsgConfigureFailed ${LANG_ENGLISH} "Could not configure Messenger. Nothing was copied to Program Files.$\r$\n$\r$\nPlease send these logs:$\r$\n${LOGFILE}$\r$\n${PSLOG}"
LangString MsgUnexpected ${LANG_PORTUGUESEBR} "Erro inesperado (código $0). Envie estes logs:$\r$\n${LOGFILE}$\r$\n${PSLOG}"
LangString MsgUnexpected ${LANG_ENGLISH} "Unexpected error (code $0). Please send these logs:$\r$\n${LOGFILE}$\r$\n${PSLOG}"
LangString MsgAborted ${LANG_PORTUGUESEBR} "Instalação cancelada. Logs: ${LOGFILE}"
LangString MsgAborted ${LANG_ENGLISH} "Setup was cancelled. Logs: ${LOGFILE}"
LangString UnMsgRestoreFailed ${LANG_PORTUGUESEBR} "Não foi possível restaurar totalmente a configuração original do Messenger (a desinstalação continua). Detalhes: ${PSLOG}"
LangString UnMsgRestoreFailed ${LANG_ENGLISH} "Could not fully restore Messenger's original configuration (uninstall continues). Details: ${PSLOG}"
LangString UnMsgTrust ${LANG_PORTUGUESEBR} "Remover também o certificado local que o ${PRODUCT_NAME} marcou como confiável para o seu usuário? (Recomendado)$\r$\n$\r$\nUma janela vai abrir; se o Windows pedir confirmação, clique em Sim."
LangString UnMsgTrust ${LANG_ENGLISH} "Also remove the local certificate ${PRODUCT_NAME} trusted for your Windows user? (Recommended)$\r$\n$\r$\nA window opens; if Windows asks for confirmation, click Yes."
LangString UnMsgData ${LANG_PORTUGUESEBR} "Apagar também os seus dados do ${PRODUCT_NAME} em $LOCALAPPDATA\WhatsMSN?$\r$\n$\r$\nIsso apaga a conexão com o WhatsApp, as conversas salvas e as mensagens não entregues. Não pode ser desfeito.$\r$\n(Remova também o aparelho em WhatsApp > Aparelhos conectados.)"
LangString UnMsgData ${LANG_ENGLISH} "Also delete your ${PRODUCT_NAME} data in $LOCALAPPDATA\WhatsMSN?$\r$\n$\r$\nThis deletes the WhatsApp link, saved conversations and undelivered messages. It cannot be undone.$\r$\n(Also remove the device under WhatsApp > Linked devices.)"
LangString UnMsgDone ${LANG_PORTUGUESEBR} "O Windows Live Messenger continua instalado e volta a usar os servidores da Escargot. Para removê-lo, use Configurações > Aplicativos."
LangString UnMsgDone ${LANG_ENGLISH} "Windows Live Messenger stays installed and goes back to Escargot's servers. To remove it, use Settings > Apps."

; ---- Helpers -----------------------------------------------------------
!macro Log text
  DetailPrint "${text}"
  Push "${text}"
  !ifdef __UNINSTALL__
    Call un.WriteLog
  !else
    Call WriteLog
  !endif
!macroend
!define Log "!insertmacro Log"

!macro WriteLogFn un
Function ${un}WriteLog
  Exch $R9
  Push $R8
  ClearErrors
  FileOpen $R8 "${LOGFILE}" a
  ${IfNot} ${Errors}
    FileSeek $R8 0 END
    FileWrite $R8 "$R9$\r$\n"
    FileClose $R8
  ${EndIf}
  Pop $R8
  Pop $R9
FunctionEnd
!macroend
!insertmacro WriteLogFn ""
!insertmacro WriteLogFn "un."

; Run Installer-Helper.ps1 from DIR with ARGS; exit code (or "error") in $0.
!macro Helper dir args
  ${Log} "helper: ${args}"
  nsExec::ExecToLog '${PS} "${dir}\Installer-Helper.ps1" ${args}'
  Pop $0
  ${Log} "helper exit: $0"
!macroend
!define Helper "!insertmacro Helper"

; Explorer starts the target as the signed-in user, not elevated.
!macro RunUnelevated target
  Exec '"$WINDIR\explorer.exe" "${target}"'
!macroend

!macro Shortcut lnk
  SetOutPath "$INSTDIR" ; becomes the shortcut's working directory
  ClearErrors
  CreateShortcut "${lnk}" "$WINDIR\System32\WindowsPowerShell\v1.0\powershell.exe" '-NoProfile -ExecutionPolicy Bypass -File "$INSTDIR\Start-WhatsMSN.ps1" -Launcher' "$INSTDIR\MSNZap.ico" 0 SW_SHOWNORMAL "" "${PRODUCT_NAME}"
  ${If} ${Errors}
    ${Log} "WARNING: could not create shortcut ${lnk}"
  ${Else}
    ${Log} "Shortcut ${lnk}"
  ${EndIf}
!macroend

!macro Fail msg
  ${Log} "FAILED (code $0)"
  MessageBox MB_OK|MB_ICONSTOP "${msg}" /SD IDOK
  Abort
!macroend

; Ask to close Messenger/the bridge if they are running. DIR holds the helper.
!macro EnsureClosed dir
  ${Helper} "${dir}" "-Action Running"
  ${If} $0 == 20
    ${IfNot} ${Cmd} `MessageBox MB_YESNO|MB_ICONQUESTION "$(MsgCloseApps)" /SD IDYES IDYES`
      !insertmacro Fail "$(MsgCloseFailed)"
    ${EndIf}
    ${Helper} "${dir}" "-Action StopApps"
    ${If} $0 != 0
      !insertmacro Fail "$(MsgCloseFailed)"
    ${EndIf}
  ${ElseIf} $0 != 0
    !insertmacro Fail "$(MsgUnexpected)"
  ${EndIf}
!macroend

Function .onInit
  ${IfNot} ${RunningX64}
    MessageBox MB_OK|MB_ICONSTOP "$(MsgNeed64)" /SD IDOK
    Abort
  ${EndIf}
  ${IfNot} ${AtLeastWin10}
    MessageBox MB_OK|MB_ICONSTOP "$(MsgNeedWin10)" /SD IDOK
    Abort
  ${EndIf}
  System::Call 'kernel32::CreateMutex(p 0, i 0, t "${APP_ID}-Setup") p .r1 ?e'
  Pop $0
  ${If} $0 = 183
    MessageBox MB_OK|MB_ICONEXCLAMATION "$(MsgAlreadyRunning)" /SD IDOK
    Abort
  ${EndIf}
  SetRegView 64
  SetShellVarContext all
  ReadRegStr $PrevInstall HKLM "${UNINST_KEY}" "InstallLocation"
  ${If} $PrevInstall != ""
    StrCpy $INSTDIR $PrevInstall
  ${EndIf}
  StrCpy $WlmAttempt 0
FunctionEnd

Function .onInstFailed
  ${Log} "Installation failed or was cancelled."
  SetOutPath "$TEMP"
  RMDir /r "${STAGING}"
  RMDir "$INSTDIR" ; only if empty, i.e. a first install that failed early
FunctionEnd

Function LaunchUnelevated
  !insertmacro RunUnelevated "$SMPROGRAMS\${PRODUCT_NAME}.lnk"
FunctionEnd

; Make sure a supported Escargot WLM 2009 is installed, installing it if not.
Function EnsureWlm
  retry:
    DetailPrint "$(DetDetect)"
    ${Helper} "${STAGING}" "-Action Detect"
    ${If} $0 == 0
      Return
    ${ElseIf} $0 == 11
      !insertmacro Fail "$(MsgWlmUnsupported)"
    ${ElseIf} $0 != 10
      !insertmacro Fail "$(MsgUnexpected)"
    ${EndIf}
    ; Not installed. 1st: silent; 2nd: on screen; then: manual + Retry.
    IntOp $WlmAttempt $WlmAttempt + 1
    ${If} $WlmAttempt == 1
      DetailPrint "$(DetDownload)"
      ${Helper} "${STAGING}" "-Action InstallWlm"
      ${If} $0 == 0
        Goto retry
      ${ElseIf} $0 == 32
        MessageBox MB_OK|MB_ICONEXCLAMATION "$(MsgHashMismatch)" /SD IDOK
        IntOp $WlmAttempt $WlmAttempt + 1 ; skip the on-screen attempt
      ${ElseIf} $0 == 30
        IntOp $WlmAttempt $WlmAttempt + 1 ; download failed: go manual
      ${Else}
        Goto retry ; maybe it did install; re-detect, then offer on-screen
      ${EndIf}
    ${ElseIf} $WlmAttempt == 2
      MessageBox MB_YESNO|MB_ICONQUESTION "$(MsgSilentFailed)" /SD IDNO IDNO retry
      DetailPrint "$(DetDownload)"
      ${Helper} "${STAGING}" "-Action InstallWlm -Interactive"
      ${If} $0 == 32
        MessageBox MB_OK|MB_ICONEXCLAMATION "$(MsgHashMismatch)" /SD IDOK
      ${EndIf}
      Goto retry
    ${EndIf}
    ; Manual fallback: open the official page as the user and wait for Retry.
    ${Log} "Manual Messenger installation requested."
    !insertmacro RunUnelevated "${ESCARGOT_PAGE}"
    MessageBox MB_RETRYCANCEL|MB_ICONINFORMATION "$(MsgManualWlm)" /SD IDCANCEL IDRETRY retry
    !insertmacro Fail "$(MsgAborted)"
FunctionEnd

; ---- Sections ----------------------------------------------------------
Section "-Core" SecCore
  SetRegView 64
  SetShellVarContext all
  SetDetailsPrint both
  ${GetTime} "" "L" $1 $2 $3 $4 $5 $6 $7
  ${Log} "==== ${PRODUCT_NAME} ${VERSION} setup $3-$2-$1 $5:$6:$7 -> $INSTDIR"
  ${IfNot} ${FileExists} "$WINDIR\Sysnative\WindowsPowerShell\v1.0\powershell.exe"
    !insertmacro Fail "$(MsgNoPowerShell)"
  ${EndIf}

  ; Stage the elevated scripts in an admin-only folder (not the user-writable
  ; %TEMP%). Only this staging folder exists until Messenger is present and
  ; routing succeeded; .onInstFailed removes it again.
  SetOutPath "${STAGING}"
  File "${STAGE}\Installer-Helper.ps1"
  File "${STAGE}\WlmRouting.ps1"
  File "${STAGE}\Configure-WLM.ps1"

  !insertmacro EnsureClosed "${STAGING}"
  Call EnsureWlm

  ; Windows 11 24H2+ (build 26100): offer Escargot's ESENT patcher before routing.
  ReadRegStr $1 HKLM "SOFTWARE\Microsoft\Windows NT\CurrentVersion" "CurrentBuildNumber"
  ${Log} "Windows build $1"
  ${If} $PrevInstall == ""
  ${AndIf} $1 >= 26100
    MessageBox MB_YESNO|MB_ICONINFORMATION "$(Msg24H2)" /SD IDNO IDNO skip24h2
      ${Log} "Opening Escargot page for the 24H2 patcher."
      !insertmacro RunUnelevated "${ESCARGOT_PAGE}"
      MessageBox MB_OK|MB_ICONINFORMATION "$(Msg24H2Wait)" /SD IDOK
      Call EnsureWlm
    skip24h2:
  ${EndIf}

  ; The Escargot installer may have launched Messenger; routing needs it closed.
  !insertmacro EnsureClosed "${STAGING}"
  DetailPrint "$(DetConfigure)"
  ${Helper} "${STAGING}" "-Action Configure"
  ${If} $0 != 0
    !insertmacro Fail "$(MsgConfigureFailed)"
  ${EndIf}

  SetOutPath "$INSTDIR"
  File "${STAGE}\whatsmsn.exe"
  File "${STAGE}\Start-WhatsMSN.ps1"
  File "${STAGE}\LocalTrust.ps1"
  File "${STAGE}\WlmRouting.ps1"
  File "${STAGE}\Configure-WLM.ps1"
  File "${STAGE}\Installer-Helper.ps1"
  File "${STAGE}\Cleanup-User.cmd"
  File "${STAGE}\MSNZap.ico"
  File "${STAGE}\README.md"
  File "${STAGE}\THIRD_PARTY_NOTICES.txt"
  !if /FileExists "${STAGE}\LICENSE"
    File "${STAGE}\LICENSE"
  !endif
  Delete "$INSTDIR\autostart.flag" ; re-created below only if still selected
  ; Leftovers of the 0.1.0-rc1 test build, named "WhatsMessenger".
  Delete "$SMPROGRAMS\WhatsMessenger.lnk"
  Delete "$DESKTOP\WhatsMessenger.lnk"
  Delete "$INSTDIR\WhatsMessenger.ico"
  WriteUninstaller "$INSTDIR\uninstall.exe"

  ; All-users Start menu entry -> PowerShell launcher (keeps its console visible).
  ; The link stores the literal System32 path; 64-bit Explorer resolves it to
  ; 64-bit PowerShell.
  !insertmacro Shortcut "$SMPROGRAMS\${PRODUCT_NAME}.lnk"

  WriteRegStr HKLM "${UNINST_KEY}" "DisplayName" "${PRODUCT_NAME}"
  WriteRegStr HKLM "${UNINST_KEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKLM "${UNINST_KEY}" "Publisher" "${PUBLISHER}"
  WriteRegStr HKLM "${UNINST_KEY}" "DisplayIcon" "$INSTDIR\MSNZap.ico"
  WriteRegStr HKLM "${UNINST_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKLM "${UNINST_KEY}" "UninstallString" '"$INSTDIR\uninstall.exe"'
  WriteRegStr HKLM "${UNINST_KEY}" "QuietUninstallString" '"$INSTDIR\uninstall.exe" /S'
  WriteRegDWORD HKLM "${UNINST_KEY}" "NoModify" 1
  WriteRegDWORD HKLM "${UNINST_KEY}" "NoRepair" 1
  SetOutPath "$INSTDIR"
  RMDir /r "${STAGING}"
  ${GetSize} "$INSTDIR" "/S=0K" $1 $2 $3
  WriteRegDWORD HKLM "${UNINST_KEY}" "EstimatedSize" $1
  ${Log} "Core files installed."
SectionEnd

Section "$(SecDesktopName)" SecDesktop
  SetShellVarContext all
  !insertmacro Shortcut "$DESKTOP\${PRODUCT_NAME}.lnk"
SectionEnd

; The elevated installer only drops a marker; the launcher creates the
; per-user Run entry the first time the user opens MSNZap.
Section /o "$(SecAutostartName)" SecAutostart
  FileOpen $1 "$INSTDIR\autostart.flag" w
  FileWrite $1 "Start-WhatsMSN.ps1 -Launcher creates HKCU Run\WhatsMSN for each user on first start.$\r$\n"
  FileClose $1
  ${Log} "Autostart marker written."
SectionEnd

Section "-Finish"
  ${Log} "Setup finished."
SectionEnd

; ---- Uninstaller -------------------------------------------------------
Function un.onInit
  SetRegView 64
  SetShellVarContext all
FunctionEnd

Section "Uninstall"
  SetRegView 64
  SetShellVarContext all
  ${Log} "==== ${PRODUCT_NAME} uninstall from $INSTDIR"
  ${If} ${FileExists} "$INSTDIR\Installer-Helper.ps1"
  ${AndIf} ${FileExists} "$WINDIR\Sysnative\WindowsPowerShell\v1.0\powershell.exe"
    ${Helper} "$INSTDIR" "-Action Running"
    ${If} $0 == 20
      ${IfNot} ${Cmd} `MessageBox MB_YESNO|MB_ICONQUESTION "$(MsgCloseApps)" /SD IDYES IDYES`
        !insertmacro Fail "$(MsgCloseFailed)"
      ${EndIf}
      ${Helper} "$INSTDIR" "-Action StopApps"
    ${EndIf}
    ; Best effort: restore Escargot's original INIs, never block uninstall.
    ${Helper} "$INSTDIR" "-Action Restore"
    ${If} $0 != 0
      MessageBox MB_OK|MB_ICONEXCLAMATION "$(UnMsgRestoreFailed)" /SD IDOK
    ${EndIf}
  ${Else}
    ${Log} "Helper or 64-bit PowerShell missing: skipping INI restore."
  ${EndIf}
  nsExec::ExecToLog '"$SYSDIR\taskkill.exe" /F /IM whatsmsn.exe'
  Pop $0

  ; Per-user cleanup (trust, optional data) runs unelevated as the signed-in
  ; user via explorer.exe. Skipped in silent mode.
  ${IfNot} ${Silent}
    SetShellVarContext current
    StrCpy $1 "0"
    StrCpy $2 "0"
    ${If} ${FileExists} "$LOCALAPPDATA\WhatsMSN\windows-trusted-leaf.cer"
      ${If} ${Cmd} `MessageBox MB_YESNO|MB_ICONQUESTION "$(UnMsgTrust)" IDYES`
        StrCpy $1 "1"
      ${EndIf}
    ${EndIf}
    ${If} ${FileExists} "$LOCALAPPDATA\WhatsMSN\*.*"
      ${If} ${Cmd} `MessageBox MB_YESNO|MB_ICONEXCLAMATION|MB_DEFBUTTON2 "$(UnMsgData)" IDYES`
        StrCpy $2 "1"
      ${EndIf}
    ${EndIf}
    DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "${APP_ID}"
    Delete "$LOCALAPPDATA\WhatsMSN\autostart-applied" ; so a reinstall can re-enable it
    ${If} $1 == "1"
    ${OrIf} $2 == "1"
      StrCpy $3 "$TEMP\MSNZap-cleanup"
      RMDir /r "$3"
      CreateDirectory "$3"
      CopyFiles /SILENT "$INSTDIR\Cleanup-User.cmd" "$3"
      CopyFiles /SILENT "$INSTDIR\Start-WhatsMSN.ps1" "$3"
      CopyFiles /SILENT "$INSTDIR\LocalTrust.ps1" "$3"
      ${If} $1 == "1"
        FileOpen $4 "$3\remove-trust.flag" w
        FileClose $4
      ${EndIf}
      ${If} $2 == "1"
        FileOpen $4 "$3\delete-data.flag" w
        FileClose $4
      ${EndIf}
      ${Log} "Starting per-user cleanup (trust=$1 data=$2)."
      !insertmacro RunUnelevated "$3\Cleanup-User.cmd"
    ${EndIf}
    SetShellVarContext all
  ${EndIf}

  Delete "$SMPROGRAMS\${PRODUCT_NAME}.lnk"
  Delete "$DESKTOP\${PRODUCT_NAME}.lnk"
  Delete "$INSTDIR\whatsmsn.exe"
  Delete "$INSTDIR\Start-WhatsMSN.ps1"
  Delete "$INSTDIR\LocalTrust.ps1"
  Delete "$INSTDIR\WlmRouting.ps1"
  Delete "$INSTDIR\Configure-WLM.ps1"
  Delete "$INSTDIR\Installer-Helper.ps1"
  Delete "$INSTDIR\Cleanup-User.cmd"
  Delete "$INSTDIR\MSNZap.ico"
  Delete "$INSTDIR\README.md"
  Delete "$INSTDIR\THIRD_PARTY_NOTICES.txt"
  Delete "$INSTDIR\LICENSE"
  Delete "$INSTDIR\autostart.flag"
  Delete "$INSTDIR\uninstall.exe"
  RMDir /r "${STAGING}"
  RMDir "$INSTDIR"
  DeleteRegKey HKLM "${UNINST_KEY}"
  ${Log} "Uninstall finished."
  MessageBox MB_OK|MB_ICONINFORMATION "$(UnMsgDone)" /SD IDOK
SectionEnd
