#requires -Version 5.1
<#
.SYNOPSIS
Route a dedicated Escargot-prepatched WLM 2009 installation, or restore its original INIs.
.DESCRIPTION
Routing belongs to this WLM installation, not the Windows logon. Do not use a
shared installation without all users' consent. If Program Files denies access,
run only this script from a trusted elevated PowerShell, then close that shell.
The bridge and trust setup run as the normal interactive user. No binary or
registry edits, services, firewall changes or machine trust are required.
.EXAMPLE
.\Configure-WLM.ps1 -Action Install -DedicatedInstallation
.EXAMPLE
.\Configure-WLM.ps1 -Action Restore
#>
[CmdletBinding()]
param([ValidateSet('Check','Install','Restore')][string]$Action='Check', [switch]$DedicatedInstallation)
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot\WlmRouting.ps1"
if ($Action -eq 'Restore') {
    # Best effort: Restore must still work when Messenger was uninstalled or
    # its registration is broken, so fall back to the default install paths.
    try { $components = @(Get-WlmComponents) } catch {
        Write-Warning "Registered WLM paths unavailable ($($_.Exception.Message)). Trying the default locations."
        $x86 = [Environment]::GetFolderPath('ProgramFilesX86')
        if (!$x86) { $x86 = ${env:ProgramFiles(x86)} }
        $components = @()
        if ($x86) { $components = @((Join-Path $x86 'Windows Live\Messenger\msnmsgr.exe'), (Join-Path $x86 'Windows Live\Contacts\wlcomm.exe')) }
    }
} else { $components = @(Get-WlmComponents) }
if ($Action -ne 'Check') { Assert-WlmClosed }
switch ($Action) {
    'Install' {
        if (!$DedicatedInstallation) { throw 'These two INIs affect everyone who uses this WLM installation. Use a dedicated installation or VM; confirm with -DedicatedInstallation.' }
        Set-WlmRouting $components
        Write-Host 'Messenger and its registered Contacts service now route supported requests to 127.0.0.1.'
    }
    'Restore' {
        # Attempt every INI even if one fails, then report all failures together.
        $failed = @()
        foreach ($exe in $components) {
            $ini = "$exe-escargot.ini"
            if (![IO.File]::Exists("$ini.whatsmsn-original")) { Write-Host "No WhatsMSN backup for $ini; nothing to restore."; continue }
            if (![IO.File]::Exists($ini)) { Write-Warning "$ini is missing (Messenger uninstalled?). Leaving its backup in place: $ini.whatsmsn-original"; continue }
            try { Restore-WlmIni $ini; Write-Host "Restored $ini" } catch { $failed += $ini; Write-Warning "Could not restore ${ini}: $($_.Exception.Message)" }
        }
        if ($failed) { throw "Could not restore: $($failed -join ', '). The other INIs were processed." }
        Write-Host 'Original INIs restored where backups existed. Remove user trust separately with Start-WhatsMSN.ps1 -RemoveTrust.'
    }
    'Check' {
        foreach ($exe in $components) {
            Assert-PrepatchedWlm $exe
            [pscustomobject]@{Executable=$exe; Supported=$true; Routed=Test-RoutedIni "$exe-escargot.ini"}
        }
    }
}
