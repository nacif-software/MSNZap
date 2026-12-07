function Read-LoopbackLeaf ([string]$Path, [switch]$AllowExpired) {
    $pem = [IO.File]::ReadAllText($Path)
    if ($pem -cnotmatch '(?s)^\s*-----BEGIN CERTIFICATE-----\s*([A-Za-z0-9+/=\s]+)-----END CERTIFICATE-----\s*$') { throw "Expected one public certificate in $Path" }
    $leaf = [Security.Cryptography.X509Certificates.X509Certificate2]::new([Convert]::FromBase64String($Matches[1]))
    $eku = $leaf.Extensions['2.5.29.37']
    $usage = $leaf.Extensions['2.5.29.15']
    $basic = $leaf.Extensions['2.5.29.19']
    $alt = $leaf.Extensions['2.5.29.17']
    # DER GeneralNames: exactly DNS:localhost and IP:127.0.0.1 in either order.
    # Do not import a CA, wildcard, unrelated key, or certificate for other hosts.
    $dns = '82-09-6C-6F-63-61-6C-68-6F-73-74'; $ip = '87-04-7F-00-00-01'
    if (!$basic -or $basic.CertificateAuthority -or !$eku -or $eku.EnhancedKeyUsages.Count -ne 1 -or $eku.EnhancedKeyUsages[0].Value -ne '1.3.6.1.5.5.7.3.1' -or
        !$alt -or [BitConverter]::ToString($alt.RawData) -notin "30-11-$dns-$ip","30-11-$ip-$dns" -or
        !$usage -or ($usage.KeyUsages -band [Security.Cryptography.X509Certificates.X509KeyUsageFlags]::KeyCertSign) -or
        $leaf.Subject -ne $leaf.Issuer -or $leaf.HasPrivateKey) { throw "Not a WhatsMSN loopback-only server leaf: $Path" }
    if (!$AllowExpired -and (($leaf.NotAfter -le [DateTime]::Now) -or ($leaf.NotBefore -gt [DateTime]::Now))) { throw 'Loopback certificate is outside its validity period. Remove user trust, retire the old PEM pair, and initialize again.' }
    return $leaf
}

function Set-LoopbackTrust ([string]$DataDir, [ValidateSet('Install','Check','Remove')][string]$Action) {
    # The ownership marker is written *before* addition so interrupted installs
    # can be retried or undone. Never remove a pre-existing user trust entry.
    $marker = Join-Path $DataDir 'windows-trusted-leaf.cer'
    if ($Action -eq 'Remove' -and ![IO.File]::Exists($marker)) { Write-Host 'No WhatsMSN-managed user trust entry to remove.'; return }
    if ($Action -eq 'Remove') { $leaf = Read-LoopbackLeaf $marker -AllowExpired }
    else { $leaf = Read-LoopbackLeaf (Join-Path $DataDir 'loopback-cert.pem') }
    $store = [Security.Cryptography.X509Certificates.X509Store]::new('Root','CurrentUser')
    try {
        if ($Action -eq 'Check') { $store.Open('ReadOnly') } else { $store.Open('ReadWrite') }
        $found = $store.Certificates.Find('FindByThumbprint', $leaf.Thumbprint, $false)
        # Thumbprints index the store. Compare the exact DER bytes as well.
        $matching = @($found | Where-Object { $_.GetRawCertDataString() -ceq $leaf.GetRawCertDataString() })
        if ($Action -eq 'Remove') {
            foreach ($cert in $matching) { $store.Remove($cert) }
            [IO.File]::Delete($marker)
            Write-Host "Removed managed CurrentUser trust: $($leaf.Thumbprint)"
            return
        }
        if ([IO.File]::Exists($marker)) {
            $managed = Read-LoopbackLeaf $marker -AllowExpired
            if ($managed.GetRawCertDataString() -cne $leaf.GetRawCertDataString()) { throw 'A different WhatsMSN leaf is still managed; use -RemoveTrust before replacing it.' }
        }
        if ($matching.Count -gt 0) { return }
        if ($Action -eq 'Check') { throw 'Local certificate not trusted. Review the leaf, then run Start-WhatsMSN.ps1 -TrustLocalCertificate as your normal Windows user.' }
        Write-Host "Trusting ONLY the following public server leaf in CurrentUser\Root: $($leaf.Thumbprint), expires $($leaf.NotAfter). Windows may ask for confirmation."
        [IO.File]::Copy((Join-Path $DataDir 'loopback-cert.pem'), $marker, $true)
        $store.Add($leaf)
    } finally { $store.Close() }
}
