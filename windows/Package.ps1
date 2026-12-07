#requires -Version 5.1
<#
.SYNOPSIS
Build a standalone Windows x64 distribution with Go, or package an existing binary.
.EXAMPLE
.\windows\Package.ps1
.EXAMPLE
.\windows\Package.ps1 -Binary C:\build\whatsmsn.exe -Output C:\release\WhatsMSN.zip
#>
[CmdletBinding()]
param([string]$Binary, [string]$Output = (Join-Path (Split-Path $PSScriptRoot -Parent) 'dist\WhatsMSN-windows-amd64.zip'))
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
$dest = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Output)
if ([IO.File]::Exists($dest)) { throw "Output already exists: $dest. Choose another destination or remove the old release first." }
$stage = Join-Path ([IO.Path]::GetTempPath()) "whatsmsn-release-$([guid]::NewGuid())"
$partial = "$dest.$([guid]::NewGuid()).tmp"
$null = [IO.Directory]::CreateDirectory($stage)
try {
    $target = Join-Path $stage 'whatsmsn.exe'
    if ($Binary) {
        Copy-Item -LiteralPath $Binary -Destination $target
    } else {
        $old = @($env:GOOS, $env:GOARCH, $env:CGO_ENABLED)
        Push-Location -LiteralPath $root
        try {
            $env:GOOS='windows'; $env:GOARCH='amd64'; $env:CGO_ENABLED='0'
            & go build -mod=readonly -trimpath -o $target ./cmd/whatsmsn
            if ($LASTEXITCODE -ne 0) { throw "Go build failed (exit $LASTEXITCODE)." }
        } finally { $env:GOOS=$old[0]; $env:GOARCH=$old[1]; $env:CGO_ENABLED=$old[2]; Pop-Location }
    }
    foreach ($name in 'Configure-WLM.ps1','Start-WhatsMSN.ps1','WlmRouting.ps1','LocalTrust.ps1') {
        Copy-Item -LiteralPath (Join-Path $PSScriptRoot $name) -Destination $stage
    }
    foreach ($name in 'README.md','LICENSE','THIRD_PARTY_NOTICES.txt') {
        $path = Join-Path $root $name
        if ([IO.File]::Exists($path)) { Copy-Item -LiteralPath $path -Destination $stage }
    }
    $null = [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($dest))
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    [IO.Compression.ZipFile]::CreateFromDirectory($stage,$partial)
    [IO.File]::Move($partial,$dest)
    Get-FileHash -LiteralPath $dest
} finally {
    [IO.Directory]::Delete($stage,$true)
    [IO.File]::Delete($partial)
}
