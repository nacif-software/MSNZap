#requires -Version 5.1
<#
.SYNOPSIS
Machine-wide steps for the MSNZap NSIS installer and uninstaller.
.DESCRIPTION
Runs elevated, from 64-bit Windows PowerShell, next to WlmRouting.ps1 and
Configure-WLM.ps1. It never touches HKCU, %LOCALAPPDATA% or certificate trust:
all per-user work happens later in Start-WhatsMSN.ps1 -Launcher.
Output is plain ASCII English (it is shown in the installer's details list);
a transcript goes to %TEMP%\MSNZap-install-powershell.log.

Exit codes:
  0  success / supported WLM present / nothing running
  10 WLM 2009 not installed            11 WLM present but not the supported Escargot build
  20 Messenger or the bridge running   21 could not close them
  30 download failed                   32 downloaded file failed the SHA-256 pin
  31 Escargot installer failed or timed out
  33 Contacts compatibility step failed; routing was not attempted
  40 routing (Configure-WLM.ps1 -Action Install) failed
  41 restore incomplete (Configure-WLM.ps1 -Action Restore)
  1  unexpected error
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory=$true)][ValidateSet('Detect','Running','StopApps','InstallWlm','Compat24H2','Configure','Restore')][string]$Action,
    [switch]$Interactive
)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

# Official Escargot English WLM 2009 package, linked from
# https://www.escargot.chat/download/msn/lang/en/ ("Download Patched").
# Pinned 2026-12-07. The ZIP holds escargot-wlm-14.0.8117.0416-en.exe (NSIS 3.04
# wrapper around Messenger.msi, Contacts.msi, crt.msi, dw20shared*.msi and
# SegoeFont.msi) plus RUN_AFTER_INSTALL.exe (Escargot's interactive server
# patcher, not needed: Configure-WLM.ps1 writes the routing INIs itself).
# The msnmsgr.exe, wlcomm.exe and escargot.dll inside match WlmRouting.ps1.
# Provenance: this exact ZIP (Wayback SHA-1 digest ZMXUD3YOYKGXSJG7DBRIDZUYULH4Z3PA)
# was archived by web.archive.org from 2024-11-24 through 2026-07-04, i.e.
# before Escargot's 2026-12-05 breach report; HTTP Last-Modified 2024-11-07.
$WlmZipUrl = 'https://storage.levelleap.com/nina/clients/msnp/patched-installer/msn/escargot-wlm-14.0.8117.0416-en.zip'
$WlmZipSize = 28028122
$WlmZipSha256 = '4606CDE0E20FAD5A382EEA6441740332796D37830F76BBDBF948BE9FB47AB08E'
$WlmExeName = 'escargot-wlm-14.0.8117.0416-en.exe'
$WlmExeSha256 = 'E0D0450780AF50CCF46408DD46321A9D611E700D3B9258FBABA0FF995AEB7B75'

# Same official download page, "Windows 11 version 24H2". The January 2025
# Wayback capture has SHA-1 (base32) JXUC3J3JZUJ3XPCA63ZDDBIZ6QRCKVPX.
# No documented silent switch. Read just these two embedded x86 PE images as
# data; the pinned GUI would also change routing. Ranges are file offsets in
# this exact executable, NOT RVAs or signatures to scan for in newer releases.
$CompatZipUrl = 'https://static.nina.chat/distro/EscargotWin24H2.zip'
$CompatZipSize = 21369476
$CompatZipSha256 = '125213062071F17AED267CDE94ECFB3193CA21CACEC2C82F257C0CFDE1F17AE8'
$CompatExeName = 'EscargotWin11Patcher.exe'
$CompatExeSha256 = '07679968F6148ADC3F4F2208C139793B9773A55E52129D3DF9AC7DBA55643729'
$CompatImages = @(
    @{Name='esent.dll'; Offset=20302581; Size=1699328; Hash='6A4D96AC83989D47D80332E41E627F2607A3B2167E1A5D8E21361136C4424633'},
    @{Name='esentprf.dll'; Offset=22001909; Size=38912; Hash='FBDD3BB4BF8F6854AA4E7E6AD4F86EA3E62363C86D87D2DE884DC343A58C7D07'}
)

. "$PSScriptRoot\WlmRouting.ps1"

function Test-Wlm {
    try { $components = @(Get-WlmComponents) } catch {
        if ($_.Exception.Message -like 'No registered*') { Write-Host "Windows Live Messenger 2009 not found: $($_.Exception.Message)"; return 10 }
        Write-Host "Windows Live Messenger registration not usable: $($_.Exception.Message)"; return 11
    }
    try { foreach ($exe in $components) { Assert-PrepatchedWlm $exe } } catch {
        Write-Host "Installed Messenger is not the supported build: $($_.Exception.Message)"; return 11
    }
    Write-Host "Supported Escargot WLM 2009 found: $($components -join '; ')"
    return 0
}

function Get-Running { @(Get-Process -Name msnmsgr,wlcomm,whatsmsn -ErrorAction SilentlyContinue) }

function Test-Running {
    $p = Get-Running
    if ($p.Count -eq 0) { Write-Host 'Messenger and the bridge are not running.'; return 0 }
    foreach ($x in $p) { Write-Host "Running: $($x.ProcessName).exe (PID $($x.Id), session $($x.SessionId))" }
    return 20
}

function Stop-Apps {
    # Messenger first, so COM does not restart wlcomm behind us.
    foreach ($name in 'msnmsgr','whatsmsn','wlcomm') {
        Get-Process -Name $name -ErrorAction SilentlyContinue | ForEach-Object {
            Write-Host "Closing $($_.ProcessName).exe (PID $($_.Id))"
            try { $_.Kill() } catch { Write-Host "  could not close it: $($_.Exception.Message)" }
        }
        Start-Sleep -Milliseconds 500
    }
    $until = [DateTime]::UtcNow.AddSeconds(15)
    while ((Get-Running).Count -gt 0 -and [DateTime]::UtcNow -lt $until) { Start-Sleep -Milliseconds 250 }
    if ((Get-Running).Count -gt 0) { [void](Test-Running); return 21 }
    Write-Host 'Closed.'
    return 0
}

function New-AdminOnlyDirectory {
    # The elevated installer runs the download, so keep it out of the user's
    # writable %TEMP%: only Administrators and SYSTEM can write here.
    $acl = New-Object Security.AccessControl.DirectorySecurity
    $acl.SetAccessRuleProtection($true, $false)
    foreach ($sid in 'S-1-5-32-544','S-1-5-18') {
        $id = New-Object Security.Principal.SecurityIdentifier $sid
        $acl.AddAccessRule((New-Object Security.AccessControl.FileSystemAccessRule($id, 'FullControl', 'ContainerInherit,ObjectInherit', 'None', 'Allow')))
    }
    $dir = Join-Path $env:ProgramData ('MSNZap-setup-' + [guid]::NewGuid().ToString('N'))
    $null = [IO.Directory]::CreateDirectory($dir, $acl)
    return $dir
}

function Get-Download ([string]$Url, [string]$Path, [long]$Expected) {
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
    Write-Host ("Downloading {0:N1} MB from {1}" -f ($Expected / 1MB), ([Uri]$Url).Host)
    Write-Host 'This can take several minutes on a slow connection.'
    $fs = [IO.File]::Open($Path, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::None)
    try {
        $done = 0L; $attempt = 0; $next = 0
        while ($done -lt $Expected) {
            $attempt++
            try {
                $req = [Net.HttpWebRequest]::Create($Url)
                $req.UserAgent = 'MSNZap-Setup'
                $req.Timeout = 60000
                $req.ReadWriteTimeout = 60000
                if ($done -gt 0) { $req.AddRange($done) }
                $resp = $req.GetResponse()
                try {
                    if ($done -gt 0 -and [int]$resp.StatusCode -ne 206) {
                        Write-Host 'Server does not support resuming; starting over.'
                        $fs.SetLength(0); $done = 0L; $next = 0
                    }
                    $stream = $resp.GetResponseStream()
                    $buf = New-Object byte[] 65536
                    while (($n = $stream.Read($buf, 0, $buf.Length)) -gt 0) {
                        if ($done + $n -gt $Expected) { throw 'The server sent more data than expected.' }
                        $fs.Write($buf, 0, $n)
                        $done += $n
                        $pct = [int][Math]::Floor(100 * $done / $Expected)
                        if ($pct -ge $next) { Write-Host ("  {0,3}%  {1:N1} / {2:N1} MB" -f $pct, ($done / 1MB), ($Expected / 1MB)); $next = $pct + 5 }
                    }
                } finally { $resp.Close() }
                if ($done -lt $Expected) { throw "Connection closed after $done of $Expected bytes." }
            } catch {
                if ($attempt -ge 6) { throw }
                Write-Host "Download interrupted ($($_.Exception.Message)). Retrying in 5 seconds ($attempt/5)..."
                Start-Sleep -Seconds 5
            }
        }
    } finally { $fs.Dispose() }
}

function Expand-PinnedMember ($Zip, $ZipHash, $Name, $MemberHash) {
    $hash = (Get-FileHash -LiteralPath $Zip -Algorithm SHA256).Hash
    Write-Host "SHA-256 $hash"
    if ($hash -ne $ZipHash) { throw "ZIP SHA-256 mismatch: expected $ZipHash." }
    Add-Type -AssemblyName System.IO.Compression
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $exe = Join-Path ([IO.Path]::GetDirectoryName($Zip)) $Name
    $archive = [IO.Compression.ZipFile]::OpenRead($Zip)
    try {
        $entry = $archive.GetEntry($Name)
        if (!$entry) { throw "$Name not found in verified ZIP." }
        [IO.Compression.ZipFileExtensions]::ExtractToFile($entry, $exe, $false)
    } finally { $archive.Dispose() }
    if ((Get-FileHash -LiteralPath $exe -Algorithm SHA256).Hash -ne $MemberHash) {
        throw "$Name SHA-256 mismatch: expected $MemberHash."
    }
    return $exe
}

function Install-Wlm {
    $dir = New-AdminOnlyDirectory
    try {
        $zip = Join-Path $dir 'escargot-wlm-14.0.8117.0416-en.zip'
        try { Get-Download $WlmZipUrl $zip $WlmZipSize } catch { Write-Host "Download failed: $($_.Exception.Message)"; return 30 }
        try { $exe = Expand-PinnedMember $zip $WlmZipSha256 $WlmExeName $WlmExeSha256 }
        catch { Write-Host "Verification failed. The file was NOT run: $($_.Exception.Message)"; return 32 }
        Write-Host 'Verified. Running the Escargot Messenger installer...'
        if ($Interactive) { $p = Start-Process -FilePath $exe -WorkingDirectory $dir -PassThru }
        else { $p = Start-Process -FilePath $exe -ArgumentList '/S' -WorkingDirectory $dir -PassThru }
        $null = $p.Handle # keeps ExitCode readable after exit
        # Wait for the wrapper itself, not for a Messenger it may launch at the end.
        if (!$p.WaitForExit(30 * 60 * 1000)) { Write-Host 'The Escargot installer is still running after 30 minutes.'; return 31 }
        Write-Host "Escargot installer exit code: $($p.ExitCode)"
        if ($p.ExitCode -ne 0) { return 31 }
        return 0
    } finally {
        try { Remove-Item -LiteralPath $dir -Recurse -Force } catch { Write-Host "Could not remove $dir ($($_.Exception.Message))" }
    }
}

function Test-CompatImage ($Folder, $Image) {
    $file = Join-Path $Folder $Image.Name
    if (!(Test-Path -LiteralPath $file)) { return $false }
    Assert-RegularWlmPath $file
    if ((Get-FileHash -LiteralPath $file -Algorithm SHA256).Hash -ne $Image.Hash) {
        throw "Unexpected $file. Refusing to overwrite it. Check the Contacts installation."
    }
    return $true
}

function Install-CompatImages ($Folder, $Patcher, $Missing) {
    # Stage in the destination so files inherit its ACL and can be published
    # atomically without replacing anything (including a concurrent install).
    $staged = @{}
    $created = @()
    $stream = [IO.File]::OpenRead($Patcher)
    try {
        $buf = New-Object byte[] 65536
        foreach ($image in $Missing) {
            $tmp = Join-Path $Folder ([guid]::NewGuid().ToString('N') + '.tmp')
            $out = [IO.File]::Open($tmp, 'CreateNew', 'Write', 'None')
            $staged[$image.Name] = $tmp
            try {
                $stream.Position = $image.Offset
                $left = $image.Size
                while ($left -gt 0) {
                    $n = $stream.Read($buf, 0, [Math]::Min($left, $buf.Length))
                    if (!$n) { throw "Truncated $($image.Name) in compatibility package." }
                    $out.Write($buf, 0, $n)
                    $left -= $n
                }
            } finally { $out.Dispose() }
            if ((Get-FileHash -LiteralPath $tmp -Algorithm SHA256).Hash -ne $image.Hash) {
                throw "Embedded $($image.Name) SHA-256 mismatch."
            }
        }
        foreach ($image in $Missing) {
            $dest = Join-Path $Folder $image.Name
            [IO.File]::Move($staged[$image.Name], $dest)
            $created += $dest
        }
        foreach ($image in $CompatImages) {
            if (!(Test-CompatImage $Folder $image)) { throw "Installed $($image.Name) missing." }
        }
    } catch {
        foreach ($file in $created) { [IO.File]::Delete($file) }
        throw
    } finally {
        $stream.Dispose()
        foreach ($tmp in $staged.Values) { [IO.File]::Delete($tmp) }
    }
}

function Install-Compat24H2 {
    $build = [int](Get-ItemProperty -LiteralPath 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion' -Name CurrentBuildNumber).CurrentBuildNumber
    if ($build -lt 26100) { Write-Host "Windows build $build does not require the Contacts fix."; return 0 }
    try {
        Assert-WlmClosed
        $components = @(Get-WlmComponents)
        foreach ($exe in $components) { Assert-PrepatchedWlm $exe }
        $folder = Join-Path ([Environment]::GetFolderPath('ProgramFilesX86')) 'Windows Live\Contacts'
        if ($components -notcontains (Join-Path $folder 'wlcomm.exe')) {
            throw "Refusing to install compatibility DLLs outside the supported Contacts folder: $folder."
        }
        $missing = @($CompatImages | Where-Object { !(Test-CompatImage $folder $_) })
        if (!$missing.Count) { Write-Host 'Contacts compatibility files already verified; no download needed.'; return 0 }
        $dir = New-AdminOnlyDirectory
        try {
            $zip = Join-Path $dir 'EscargotWin24H2.zip'
            Get-Download $CompatZipUrl $zip $CompatZipSize
            $exe = Expand-PinnedMember $zip $CompatZipSha256 $CompatExeName $CompatExeSha256
            Assert-WlmClosed
            Install-CompatImages $folder $exe $missing
            Write-Host "Verified Contacts compatibility files in $folder. The patcher was not run."
        } finally { Remove-Item -LiteralPath $dir -Recurse -Force }
        return 0
    } catch { Write-Host "Contacts compatibility failed: $($_.Exception.Message)"; return 33 }
}

function Invoke-Configure ([string]$Mode) {
    try {
        if ($Mode -eq 'Install') { & "$PSScriptRoot\Configure-WLM.ps1" -Action Install -DedicatedInstallation }
        else { & "$PSScriptRoot\Configure-WLM.ps1" -Action Restore }
        return 0
    } catch {
        Write-Host "Configure-WLM.ps1 -Action $Mode failed: $($_.Exception.Message)"
        if ($Mode -eq 'Install') { return 40 }
        return 41
    }
}

$code = 1
$transcript = $false
try { $null = Start-Transcript -Path (Join-Path $env:TEMP 'MSNZap-install-powershell.log') -Append; $transcript = $true } catch { }
try {
    Write-Host "Installer-Helper.ps1 -Action $Action ($([Environment]::OSVersion.VersionString), 64-bit process: $([Environment]::Is64BitProcess))"
    $result = switch ($Action) {
        'Detect'     { Test-Wlm }
        'Running'    { Test-Running }
        'StopApps'   { Stop-Apps }
        'InstallWlm' { Install-Wlm }
        'Compat24H2' { Install-Compat24H2 }
        'Configure'  { Invoke-Configure 'Install' }
        'Restore'    { Invoke-Configure 'Restore' }
    }
    $code = [int](@($result)[-1])
} catch {
    Write-Host "ERROR: $($_.Exception.Message)"
    $code = 1
} finally {
    Write-Host "Exit code $code"
    if ($transcript) { try { $null = Stop-Transcript } catch { } }
}
exit $code
