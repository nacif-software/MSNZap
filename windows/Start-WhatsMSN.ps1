#requires -Version 5.1
<#
.SYNOPSIS
Start the local bridge and the configured WLM 2009 client as the normal user.
.DESCRIPTION
First run: -TrustLocalCertificate explicitly trusts this bridge's loopback-only
public server certificate in CurrentUser\Root. Never enter your WhatsApp,
Microsoft or Escargot password in WLM; use the local credentials in the bridge
control page. Sign out and exit WLM before ending the bridge console.
.EXAMPLE
.\Start-WhatsMSN.ps1 -TrustLocalCertificate
.EXAMPLE
.\Start-WhatsMSN.ps1 -RemoveTrust
#>
[CmdletBinding(DefaultParameterSetName='Start')]
param(
    [Parameter(ParameterSetName='Start')][switch]$TrustLocalCertificate,
    [Parameter(ParameterSetName='Remove',Mandatory=$true)][switch]$RemoveTrust
)
$ErrorActionPreference = 'Stop'
$principal = [Security.Principal.WindowsPrincipal]::new([Security.Principal.WindowsIdentity]::GetCurrent())
if ($principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) { throw 'Use a normal, non-elevated PowerShell for bridge startup and user trust.' }
. "$PSScriptRoot\LocalTrust.ps1"
$dataDir = Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'WhatsMSN'
if ($RemoveTrust) { Set-LoopbackTrust $dataDir Remove; return }
. "$PSScriptRoot\WlmRouting.ps1"
$components = @(Get-WlmComponents)
foreach ($exe in $components) {
    Assert-PrepatchedWlm $exe
    if (!(Test-RoutedIni "$exe-escargot.ini")) { throw "Routing not configured for $exe. Run Configure-WLM.ps1 first." }
}
Assert-WlmClosed
$bridge = Join-Path $PSScriptRoot 'whatsmsn.exe'
if (!(Test-Path -LiteralPath $bridge -PathType Leaf)) { throw 'Missing whatsmsn.exe alongside the scripts. Extract the entire built distribution together.' }
$certPath = Join-Path $dataDir 'loopback-cert.pem'
$keyPath = Join-Path $dataDir 'loopback-key.pem'
if (![IO.File]::Exists($certPath) -or ![IO.File]::Exists($keyPath)) {
    if (!$TrustLocalCertificate) { throw 'First run: use -TrustLocalCertificate to initialize your per-user TLS keypair and trust the public leaf.' }
    & $bridge -init-tls -data $dataDir
    if ($LASTEXITCODE -ne 0) { throw "TLS initialization failed (exit $LASTEXITCODE)." }
}
if ($TrustLocalCertificate) { Set-LoopbackTrust $dataDir Install } else { Set-LoopbackTrust $dataDir Check }
# Check actual socket ownership, not just a connect() to an arbitrary local service.
$process = Start-Process -FilePath $bridge -WorkingDirectory $PSScriptRoot -PassThru
try {
    $until = [DateTime]::UtcNow.AddSeconds(30)
    do {
        if ($process.HasExited) { throw "Bridge exited before becoming ready (exit $($process.ExitCode)). Check the bridge console; ports 80, 443 and 1863 must be free." }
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
    Start-Process -FilePath $components[0] -WorkingDirectory ([IO.Path]::GetDirectoryName($components[0]))
    Write-Host 'Use the bridge control page to link WhatsApp, then enter the displayed LOCAL credentials in Messenger. Exit WLM before stopping the bridge.'
} catch {
    if (!$process.HasExited) { $process.Kill(); $process.WaitForExit() }
    throw
} finally { $process.Dispose() }
