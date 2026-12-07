@echo off
rem Per-user cleanup started by the WhatsMessenger uninstaller through
rem explorer.exe, so it runs as the signed-in user, NOT elevated.
rem The uninstaller copies this file, Start-WhatsMSN.ps1 and LocalTrust.ps1
rem into a temporary folder with remove-trust.flag and/or delete-data.flag.
setlocal
title WhatsMessenger
set "HERE=%~dp0"
set "PS=%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe"
cd /d "%TEMP%"
reg delete "HKCU\Software\Microsoft\Windows\CurrentVersion\Run" /v WhatsMSN /f >nul 2>&1
if exist "%LOCALAPPDATA%\WhatsMSN\autostart-applied" del /f /q "%LOCALAPPDATA%\WhatsMSN\autostart-applied" >nul 2>&1
if not exist "%HERE%remove-trust.flag" goto data
echo Removendo a confianca no certificado local do WhatsMessenger.
echo Se o Windows pedir confirmacao, clique em Sim.
echo (Removing WhatsMessenger's local certificate trust. If Windows asks, click Yes.)
echo.
"%PS%" -NoProfile -ExecutionPolicy Bypass -File "%HERE%Start-WhatsMSN.ps1" -RemoveTrust
if errorlevel 1 goto failed
:data
if not exist "%HERE%delete-data.flag" goto done
echo Apagando %LOCALAPPDATA%\WhatsMSN ...
rd /s /q "%LOCALAPPDATA%\WhatsMSN"
:done
echo.
echo Limpeza concluida. / Cleanup finished.
timeout /t 8
goto cleanup
:failed
echo.
echo ERRO: o certificado nao foi removido. Seus dados em %LOCALAPPDATA%\WhatsMSN foram mantidos.
echo Remova manualmente em certmgr.msc ^> Autoridades de Certificacao Raiz Confiaveis ^> localhost.
echo (ERROR: trust was not removed and your data was kept. Remove it in certmgr.msc ^> Trusted Root ^> localhost.)
pause
:cleanup
(goto) 2>nul & rd /s /q "%HERE%"
