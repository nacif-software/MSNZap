#requires -Version 5.1
<#
.SYNOPSIS
Start the local bridge and the configured WLM 2009 client as the normal user.
.DESCRIPTION
First run: -TrustLocalCertificate explicitly trusts this bridge's loopback-only
public server certificate in CurrentUser\Root. Never enter your WhatsApp,
Microsoft or Escargot password in WLM; use the local credentials in the bridge
control page.

-Launcher runs without a console from the installed MSNZap.exe. It logs to
%LOCALAPPDATA%\WhatsMSN\launcher.log and uses dialogs for prompts and errors.
The bridge exits with Messenger. -Autostart is the launcher variant used at
Windows sign-in (no pairing page in the browser).
.EXAMPLE
.\Start-WhatsMSN.ps1 -TrustLocalCertificate
.EXAMPLE
.\Start-WhatsMSN.ps1 -RemoveTrust
.EXAMPLE
.\Start-WhatsMSN.ps1 -Launcher
#>
[CmdletBinding(DefaultParameterSetName='Start')]
param(
    [Parameter(ParameterSetName='Start')][switch]$TrustLocalCertificate,
    [Parameter(ParameterSetName='Start')][switch]$Launcher,
    [Parameter(ParameterSetName='Start')][switch]$Autostart,
    [Parameter(ParameterSetName='Remove',Mandatory=$true)][switch]$RemoveTrust
)
$ErrorActionPreference = 'Stop'
if ($Autostart) { $Launcher = [switch]$true }
$dataDir = Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'WhatsMSN'
if ($Launcher) { Add-Type -AssemblyName System.Windows.Forms }

# Bilingual launcher transcript.
function Say ([string]$Pt, [string]$En, [string]$Color = 'White') {
    Write-Host $Pt -ForegroundColor $Color
    if ($En) { Write-Host "  $En" -ForegroundColor DarkGray }
}

# The manual path keeps its original English messages; the launcher adds a
# Portuguese explanation in front of them.
function Stop-With ([string]$En, [string]$Pt) {
    if ($Launcher -and $Pt) { throw "$Pt`n$En" }
    throw $En
}

function Get-PortOwners {
    $lines = foreach ($c in @(Get-NetTCPConnection -State Listen -ErrorAction SilentlyContinue | Where-Object { $_.LocalPort -in 80,443,1863 })) {
        $name = (Get-Process -Id $c.OwningProcess -ErrorAction SilentlyContinue).ProcessName
        "  $($c.LocalAddress):$($c.LocalPort) -> $name (PID $($c.OwningProcess))"
    }
    if ($lines) { return "`nPortas em uso / Ports in use:`n" + ($lines -join "`n") }
    return ''
}

function Sync-Autostart {
    # The elevated installer only drops autostart.flag next to this script;
    # the per-user Run entry is created here, as the user, once.
    $runKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
    $marker = Join-Path $dataDir 'autostart-applied'
    $wanted = [IO.File]::Exists((Join-Path $PSScriptRoot 'autostart.flag'))
    $cmd = "`"$PSScriptRoot\MSNZap.exe`" -Autostart"
    if ($wanted -and (![IO.File]::Exists($marker) -or [IO.File]::ReadAllText($marker) -ne $cmd)) {
        $null = New-ItemProperty -Path $runKey -Name 'WhatsMSN' -Value $cmd -PropertyType String -Force
        [IO.File]::WriteAllText($marker, $cmd)
        Say 'Inicio automatico ativado: o MSNZap abrira quando voce entrar no Windows.' 'Autostart enabled for your Windows user.' Green
    } elseif (!$wanted -and [IO.File]::Exists($marker)) {
        Remove-ItemProperty -Path $runKey -Name 'WhatsMSN' -ErrorAction SilentlyContinue
        [IO.File]::Delete($marker)
    }
}

function Read-VerifiedMessengerFile ([string]$Path, [string]$ExpectedHash) {
    $bytes = [IO.File]::ReadAllBytes($Path)
    $sha = [Security.Cryptography.SHA256]::Create()
    try { $hash = [BitConverter]::ToString($sha.ComputeHash($bytes)).Replace('-', '') }
    finally { $sha.Dispose() }
    if ($hash -ne $ExpectedHash) {
        throw "Unsupported $([IO.Path]::GetFileName($Path)). Restore the English Escargot WLM 14.0.8117.0416 installation."
    }
    return ,$bytes
}

# Keep the registered installation and its hash checks intact. Only the
# launcher's per-user copy uses the numeric order and name-only captions.
function Get-RankedMessenger ([string]$Exe, [string]$DataRoot) {
    $source = [IO.Path]::GetDirectoryName($Exe)
    $dll = Join-Path $source 'uxcontacts.dll'
    $bytes = Read-VerifiedMessengerFile $dll '9379A15CCCA83AF41FBF6CA1CB409EF62063B053C4B38E750E971621549435EB'

    # uxcontacts.dll 14.0.8117.0416: use CompareFavoriteListItems (RVA
    # 30C8E) in place of CompareContactListItems (30B73). Both take two
    # IListItem**. Keep the qsort pointer relocation and relative CALL intact.
    # Bulk sort: PUSH 70C30C8E. CAbListItem::Compare: CALL rel32 FFFF6735.
    $bytes[0x20C64] = 0x8E
    $bytes[0x20C65] = 0x0C
    $bytes[0x39955] = 0x35
    $bytes[0x39956] = 0x67

    # In the private EXE take the existing "no address" branch at RVA
    # 1C0412 (JLE -> JMP to 1C0426). Leave resource 323 unchanged: a
    # name-only format can return zero before the name has loaded, which
    # WLM treats as a fatal allocation failure.
    $client = Read-VerifiedMessengerFile $Exe '59867C3CD9B1A8A4D241B2584A0F4B532BE44100B6AC55AE28B7310C4695D0F9'
    $client[0x1BF812] = 0xEB
    $dest = Join-Path $DataRoot 'RankedMessenger'
    $null = [IO.Directory]::CreateDirectory($dest)
    foreach ($file in [IO.Directory]::EnumerateFiles($source)) {
        $name = [IO.Path]::GetFileName($file)
        if ($name -eq 'uxcontacts.dll') { continue }
        if ($name -ne 'msnmsgr.exe-escargot.ini' -and
            [IO.Path]::GetExtension($file) -notin @('.dll','.mct','.thm','.wma','.xml')) { continue }
        $target = Join-Path $dest $name
        if (![IO.File]::Exists($target) -or (Get-FileHash -LiteralPath $file).Hash -ne (Get-FileHash -LiteralPath $target).Hash) {
            [IO.File]::Copy($file, $target, $true)
        }
    }
    [IO.File]::WriteAllBytes((Join-Path $dest 'uxcontacts.dll'), $bytes)
    $path = Join-Path $dest 'msnmsgr.exe'
    [IO.File]::WriteAllBytes($path, $client)
    return $path
}

function Invoke-WhatsMSN {
    $principal = [Security.Principal.WindowsPrincipal]::new([Security.Principal.WindowsIdentity]::GetCurrent())
    if ($principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        Stop-With 'Use a normal, non-elevated PowerShell for bridge startup and user trust.' 'Abra o MSNZap como usuario normal (sem "Executar como administrador").'
    }
    . "$PSScriptRoot\LocalTrust.ps1"
    if ($RemoveTrust) { Set-LoopbackTrust $dataDir Remove; return }
    . "$PSScriptRoot\WlmRouting.ps1"
    try { $components = @(Get-WlmComponents) } catch {
        Stop-With $_.Exception.Message 'O Windows Live Messenger 2009 (Escargot) nao foi encontrado. Execute o instalador do MSNZap novamente.'
    }
    foreach ($exe in $components) {
        try { Assert-PrepatchedWlm $exe } catch {
            Stop-With $_.Exception.Message 'A instalacao do Messenger nao e a versao suportada. Execute o instalador do MSNZap novamente.'
        }
        if (!(Test-RoutedIni "$exe-escargot.ini")) {
            Stop-With "Routing not configured for $exe. Run Configure-WLM.ps1 first." 'O Messenger nao esta configurado para o MSNZap. Execute o instalador do MSNZap novamente (reparar).'
        }
    }
    $bridge = Join-Path $PSScriptRoot 'whatsmsn.exe'
    if (!(Test-Path -LiteralPath $bridge -PathType Leaf)) { throw 'Missing whatsmsn.exe alongside the scripts. Extract the entire built distribution together.' }
    if ($Launcher) {
        $session = (Get-Process -Id $PID).SessionId
        if (@(Get-Process -Name whatsmsn -ErrorAction SilentlyContinue | Where-Object SessionId -eq $session).Count -gt 0) {
            if (@(Get-Process -Name msnmsgr -ErrorAction SilentlyContinue | Where-Object SessionId -eq $session).Count -gt 0) {
                Say 'O MSNZap ja esta aberto (veja o icone do Messenger perto do relogio).' 'MSNZap is already running.' Green
                return
            }
            Say 'A ponte ja esta rodando; abrindo o Messenger...' 'The bridge is already running; opening Messenger...' Green
            $client = Get-RankedMessenger $components[0] $dataDir
            Start-Process -FilePath $client -WorkingDirectory ([IO.Path]::GetDirectoryName($client))
            return
        }
        $open = @(Get-Process -Name msnmsgr,wlcomm -ErrorAction SilentlyContinue | Where-Object SessionId -eq $session)
        if ($open.Count -gt 0) {
            Say 'O Messenger esta aberto sem o MSNZap e precisa ser fechado antes.' 'Messenger is open without the bridge and must be closed first.' Yellow
            $answer = [Windows.Forms.MessageBox]::Show("Fechar o Messenger agora?`nClose Messenger now to start MSNZap?", 'MSNZap', 'YesNo', 'Question', 'Button2')
            if ($answer -ne 'Yes') { return }
            $open | Stop-Process -Force -ErrorAction SilentlyContinue
            $until = [DateTime]::UtcNow.AddSeconds(15)
            while (@(Get-Process -Name msnmsgr,wlcomm -ErrorAction SilentlyContinue).Count -gt 0 -and [DateTime]::UtcNow -lt $until) { Start-Sleep -Milliseconds 250 }
        }
    }
    try { Assert-WlmClosed } catch { Stop-With $_.Exception.Message 'Feche o Messenger (inclusive o icone perto do relogio) e abra o MSNZap de novo.' }
    $client = Get-RankedMessenger $components[0] $dataDir
    $certPath = Join-Path $dataDir 'loopback-cert.pem'
    $keyPath = Join-Path $dataDir 'loopback-key.pem'
    if (![IO.File]::Exists($certPath) -or ![IO.File]::Exists($keyPath)) {
        if (!$TrustLocalCertificate -and !$Launcher) { throw 'First run: use -TrustLocalCertificate to initialize your per-user TLS keypair and trust the public leaf.' }
        if ($Launcher) { Say 'Primeira execucao: criando o certificado local (so vale para 127.0.0.1)...' 'First run: creating the local loopback certificate...' Cyan }
        & $bridge -init-tls -data $dataDir
        if ($LASTEXITCODE -ne 0) { throw "TLS initialization failed (exit $LASTEXITCODE)." }
    }
    if ($Launcher) {
        # Install is idempotent: it returns without a prompt when already trusted.
        $trusted = $true
        try { Set-LoopbackTrust $dataDir Check } catch { $trusted = $false }
        if (!$trusted) {
            Say 'O Windows vai perguntar se voce confia em um certificado para "localhost". Clique em SIM.' 'Windows will ask whether to trust a certificate for "localhost". Click YES.' Yellow
            Say 'Ele vale so para este PC (127.0.0.1) e para o seu usuario.' 'It is valid only for 127.0.0.1 and only for your Windows user.' Yellow
            try { Set-LoopbackTrust $dataDir Install } catch {
                Stop-With "Could not trust the local certificate: $($_.Exception.Message)" 'Nao foi possivel confiar no certificado local. Se voce clicou em Nao, abra o MSNZap de novo e clique em Sim.'
            }
            Say 'Certificado local confiado.' 'Local certificate trusted.' Green
        }
    } elseif ($TrustLocalCertificate) { Set-LoopbackTrust $dataDir Install } else { Set-LoopbackTrust $dataDir Check }
    if (!(Get-Command Get-NetTCPConnection -ErrorAction SilentlyContinue)) {
        throw 'Get-NetTCPConnection (NetTCPIP module, Windows 10 or later) is unavailable, so the bridge listeners cannot be verified. WLM was not started.'
    }
    if ($Launcher) { Say 'Iniciando a ponte MSNZap...' 'Starting the bridge...' Cyan }
    # Check actual socket ownership, not just a connect() to an arbitrary local service.
    if ($Launcher) {
        $info = [Diagnostics.ProcessStartInfo]::new($bridge, '-follow-messenger')
        if ($Autostart) { $info.Arguments += ' -no-browser' }
        $info.WorkingDirectory = $PSScriptRoot
        $info.UseShellExecute = $false
        $info.CreateNoWindow = $true
        $info.RedirectStandardInput = $true
        $process = [Diagnostics.Process]::Start($info)
    } else {
        $process = Start-Process -FilePath $bridge -WorkingDirectory $PSScriptRoot -PassThru
    }
    $null = $process.Handle # keeps ExitCode readable after exit
    try {
        $until = [DateTime]::UtcNow.AddSeconds(30)
        do {
            if ($process.HasExited) {
                $msg = "Bridge exited before becoming ready (exit $($process.ExitCode)). Ports 80, 443 and 1863 must be free."
                if ($Launcher) { Stop-With ($msg + (Get-PortOwners)) 'A ponte fechou ao iniciar. Normalmente outro programa (servidor web, IIS, Skype antigo) esta usando as portas 80, 443 ou 1863 deste PC.' }
                throw $msg
            }
            $listeners = @(Get-NetTCPConnection -State Listen -LocalAddress '127.0.0.1' -ErrorAction SilentlyContinue | Where-Object OwningProcess -eq $process.Id | ForEach-Object LocalPort)
            if (80 -in $listeners -and 443 -in $listeners -and 1863 -in $listeners) { break }
            Start-Sleep -Milliseconds 250
            if ([DateTime]::UtcNow -ge $until) { throw 'Bridge did not own all required loopback listeners within 30 seconds. WLM was not started.' }
        } while ($true)
        # Exercise Schannel's normal name/chain checks against the actual listener.
        # A group policy can disallow user trust even when a store write succeeded.
        $tcp = [Net.Sockets.TcpClient]::new()
        try {
            $tcp.Connect('127.0.0.1', 443)
            $tcp.ReceiveTimeout = 5000
            $tcp.SendTimeout = 5000
            $tls = [Net.Security.SslStream]::new($tcp.GetStream(), $false)
            try {
                $tls.AuthenticateAsClient('127.0.0.1', $null, [Security.Authentication.SslProtocols]::Tls12, $true)
                $expected = Read-LoopbackLeaf $certPath
                if ($tls.RemoteCertificate.GetRawCertDataString() -cne $expected.GetRawCertDataString()) { throw 'Unexpected certificate on the local HTTPS listener.' }
            } finally { $tls.Dispose() }
        } finally { $tcp.Dispose() }
        $messenger = Start-Process -FilePath $client -WorkingDirectory ([IO.Path]::GetDirectoryName($client)) -PassThru
        if ($Launcher) {
            $process.StandardInput.WriteLine($messenger.Id)
            $process.StandardInput.Close()
            Say 'Pronto! O Messenger esta abrindo.' 'Ready! Messenger is starting.' Green
            Say 'Primeira vez: na pagina que abriu no navegador, leia o QR code no celular (WhatsApp > Aparelhos conectados) e entre no Messenger com o e-mail e a senha LOCAIS mostrados nela.' 'First time: scan the QR code on the page that opened in your browser, then sign in to Messenger with the LOCAL e-mail and password shown there.'
        } else {
            Write-Host 'Use the bridge control page to link WhatsApp, then enter the displayed LOCAL credentials in Messenger. Exit WLM before stopping the bridge.'
        }
    } catch {
        if (!$process.HasExited) { $process.Kill(); $process.WaitForExit() }
        throw
    } finally { $process.Dispose() }
    if ($Launcher) {
        try { Sync-Autostart } catch { Say "Aviso: nao foi possivel ajustar o inicio automatico: $($_.Exception.Message)" 'Warning: could not update autostart.' Yellow }
    }
}

if (!$Launcher) { Invoke-WhatsMSN; return }

# Launcher mode: no console. Keep diagnostics and surface errors in a dialog.
$log = Join-Path $dataDir 'launcher.log'
$transcript = $false
try {
    $null = [IO.Directory]::CreateDirectory($dataDir)
    if ([IO.File]::Exists($log) -and (Get-Item -LiteralPath $log).Length -gt 1MB) { Move-Item -LiteralPath $log -Destination "$log.old" -Force }
    $null = Start-Transcript -Path $log -Append
    $transcript = $true
} catch { Write-Host "(log unavailable: $($_.Exception.Message))" -ForegroundColor DarkGray }
try {
    Say 'MSNZap' 'WhatsApp no Windows Live Messenger 2009' Cyan
    Invoke-WhatsMSN
} catch {
    $message = "$($_.Exception.Message)`n`nLog: $log"
    Write-Host $message
    $null = [Windows.Forms.MessageBox]::Show($message, 'MSNZap', 'OK', 'Error')
} finally {
    if ($transcript) { try { $null = Stop-Transcript } catch { } }
}
exit 0
