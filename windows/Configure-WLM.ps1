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
$components = @(Get-WlmComponents)
if ($Action -ne 'Check') { Assert-WlmClosed }
switch ($Action) {
    'Install' {
        if (!$DedicatedInstallation) { throw 'These two INIs affect everyone who uses this WLM installation. Use a dedicated installation or VM; confirm with -DedicatedInstallation.' }
        Set-WlmRouting $components
        Write-Host 'Messenger and its registered Contacts service now route supported requests to 127.0.0.1.'
    }
    'Restore' {
        foreach ($exe in $components) { Restore-WlmIni "$exe-escargot.ini" }
        Write-Host 'Original INIs restored where backups existed. Remove user trust separately with Start-WhatsMSN.ps1 -RemoveTrust.'
    }
    'Check' {
        foreach ($exe in $components) {
            Assert-PrepatchedWlm $exe
            [pscustomobject]@{Executable=$exe; Supported=$true; Routed=Test-RoutedIni "$exe-escargot.ini"}
        }
    }
}
