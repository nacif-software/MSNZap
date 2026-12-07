# Windows PowerShell 5.1. Only the two executable-specific INIs are writable.
# Configuration reference: https://www.escargot.chat/download/switcher/
# Ports and TLS are *not* configurable in this INI: the upstream Switcher
# substitutes only the hostname in WinINet and DNS calls, not the service.
$WlmRouteBytes = [Text.Encoding]::ASCII.GetBytes("[options]`r`ntype=msn`r`nserver=127.0.0.1`r`nconfigserver=127.0.0.1`r`n[debug]`r`nenable=0`r`nhooks=0`r`n")

function Get-WlmComponents {
    # Use the 32-bit client's actual registered paths, not an adjacent copy of
    # wlcomm.exe: COM starts the LocalServer32 registered by Contacts.msi.
    $lm = [Microsoft.Win32.RegistryKey]::OpenBaseKey('LocalMachine', 'Registry32')
    $cr = [Microsoft.Win32.RegistryKey]::OpenBaseKey('ClassesRoot', 'Registry32')
    try {
        foreach ($s in @(
            @{ Base=$lm; Key='SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\MSNMSGR.EXE'; Name='msnmsgr.exe' },
            @{ Base=$cr; Key='CLSID\{380689D0-AFAA-47E6-B80E-A33436FE314B}\LocalServer32'; Name='wlcomm.exe' }
        )) {
            $sub = $s.Base.OpenSubKey($s.Key)
            if (!$sub) { throw "No registered WLM 2009 $($s.Name). Install Escargot's prepatched Messenger AND Contacts components first. An extracted directory is not an installation." }
            try { $path = ([string]$sub.GetValue('')).Trim().Trim('"') } finally { $sub.Close() }
            if ($path -notmatch '^[a-zA-Z]:\\' -or [IO.Path]::GetFileName($path) -ine $s.Name) { throw "Unexpected registered $($s.Name) path: $path" }
            [IO.Path]::GetFullPath($path)
        }
    } finally { $lm.Close(); $cr.Close() }
}

function Assert-WlmClosed {
    if (Get-Process -Name msnmsgr,wlcomm -ErrorAction SilentlyContinue) {
        throw 'Exit Messenger (including its notification-area icon) and close wlcomm before changing or starting this installation.'
    }
}

function Assert-RegularWlmPath ([string]$Path) {
    $item = Get-Item -Force -LiteralPath $Path -ErrorAction Stop
    while ($item) {
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Refusing linked path: $($item.FullName)" }
        if ($item -is [IO.FileInfo]) { $item = $item.Directory } else { $item = $item.Parent }
    }
}

function Test-RoutedIni ([string]$Path) {
    if (!(Test-Path -LiteralPath $Path -PathType Leaf)) { return $false }
    $bytes = [IO.File]::ReadAllBytes($Path)
    return [Convert]::ToBase64String($bytes) -ceq [Convert]::ToBase64String($WlmRouteBytes)
}

function Assert-PrepatchedWlm ([string]$Exe) {
    # Hash the original English 14.0.8117.0416 package payload, not the
    # installer wrapper. Do not mistake a copied INI or DLL beside an
    # unpatched executable for proof that the component loads Switcher.
    $known = @{
        'msnmsgr.exe' = '59867C3CD9B1A8A4D241B2584A0F4B532BE44100B6AC55AE28B7310C4695D0F9'
        'wlcomm.exe' = '48E25ADD64A01E4973B6B50699DEAC6B8A0696BF2B5A730911FDB1D5ADB03A70'
    }
    $name = [IO.Path]::GetFileName($Exe)
    $dll = Join-Path ([IO.Path]::GetDirectoryName($Exe)) 'escargot.dll'
    foreach ($file in $Exe,$dll,"$Exe-escargot.ini") { Assert-RegularWlmPath $file }
    if (!$known.ContainsKey($name) -or (Get-FileHash -LiteralPath $Exe).Hash -ne $known[$name]) {
        throw "Unrecognized $name. Use the original English Escargot prepatched 14.0.8117.0416 package; this script does not patch binaries."
    }
    # DLLs shipped by the prepatched English MSI and official Switcher ZIP.
    if ((Get-FileHash -LiteralPath $dll).Hash -notin @('A7D7A5104FA82A831A4B9EFC9C84C5220772CE64A5614BC48E91A9C5CECD5CFE','9DD4E0866A6BC850BD8C78E44CF8D7025727D3CF9155A3EA0D32BA27BDDD3F2E')) {
        throw "Unsupported Switcher at $dll; no routing changes made for this DLL."
    }
}

function Restore-WlmIni ([string]$Ini) {
    $backup = "$Ini.whatsmsn-original"
    if (![IO.File]::Exists($backup)) { return }
    Assert-RegularWlmPath $backup
    Assert-RegularWlmPath $Ini
    if (!(Test-RoutedIni $Ini)) { throw "The INI changed after setup; not overwriting it. Compare $Ini and $backup, and restore manually." }
    # File.Replace with $null as the backup path marshals as an empty string
    # on Windows PowerShell. Use a unique backup of the generated content.
    $old = "$Ini.$([guid]::NewGuid()).tmp"
    [IO.File]::Replace($backup, $Ini, $old)
    [IO.File]::Delete($old)
}

function Set-WlmRouting ([string[]]$Components) {
    $changed = @()
    try {
        foreach ($exe in $Components) { Assert-PrepatchedWlm $exe }
        foreach ($exe in $Components) {
            $ini = "$exe-escargot.ini"
            $backup = "$ini.whatsmsn-original"
            if ([IO.File]::Exists($backup)) {
                Assert-RegularWlmPath $backup
                if (!(Test-RoutedIni $ini)) { throw "Conflicting backup $backup; restore or reconcile your INI before reinstalling." }
                continue
            }
            $tmp = "$ini.$([guid]::NewGuid()).tmp"
            try {
                [IO.File]::WriteAllBytes($tmp, $WlmRouteBytes)
                [IO.File]::Replace($tmp, $ini, $backup)
                $changed += $ini
            } finally { [IO.File]::Delete($tmp) }
        }
    } catch {
        foreach ($ini in $changed) { Restore-WlmIni $ini }
        throw
    }
}
