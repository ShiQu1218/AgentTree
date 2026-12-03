# Installs AgentTree for the current user. No administrator rights are needed.
#   irm https://raw.githubusercontent.com/ShiQu1218/AgentTree/main/scripts/install.ps1 | iex
# Fetch this script from the protected main branch, not from the release: anyone who can
# replace release assets could replace a script served from there too.
$ErrorActionPreference = 'Stop'

# Ed25519 signature check (RFC 8032, section 5.1.7). Windows ships no Ed25519 and no
# openssl, so it is written out here; it runs once per install, so speed does not matter.
function Test-Ed25519Signature([byte[]]$PublicKey, [byte[]]$Message, [byte[]]$Signature) {
    if ($PublicKey.Length -ne 32 -or $Signature.Length -ne 64) { return $false }
    $p = [System.Numerics.BigInteger]::Pow(2, 255) - 19
    $q = [System.Numerics.BigInteger]::Pow(2, 252) + [System.Numerics.BigInteger]::Parse('27742317777372353535851937790883648493')
    $mod = { param($a, $m) $r = $a % $m; if ($r.Sign -lt 0) { $r + $m } else { $r } }
    $inv = { param($a) [System.Numerics.BigInteger]::ModPow((& $mod $a $p), $p - 2, $p) }
    $d = & $mod (-121665 * (& $inv 121666)) $p
    $sqrtM1 = [System.Numerics.BigInteger]::ModPow(2, ($p - 1) / 4, $p)
    $int = { param([byte[]]$b) [System.Numerics.BigInteger]::new([byte[]]($b + [byte]0)) }
    # Extended coordinates (X, Y, Z, T) with x = X/Z, y = Y/Z, x*y = T/Z.
    $add = {
        param($P1, $P2)
        $a = & $mod (($P1[1] - $P1[0]) * ($P2[1] - $P2[0])) $p
        $b = & $mod (($P1[1] + $P1[0]) * ($P2[1] + $P2[0])) $p
        $c = & $mod (2 * $P1[3] * $P2[3] * $d) $p
        $dd = & $mod (2 * $P1[2] * $P2[2]) $p
        $e = $b - $a; $f = $dd - $c; $g = $dd + $c; $h = $b + $a
        , @((& $mod ($e * $f) $p), (& $mod ($g * $h) $p), (& $mod ($f * $g) $p), (& $mod ($e * $h) $p))
    }
    $mul = {
        param($s, $P1)
        $acc = @([System.Numerics.BigInteger]::Zero, [System.Numerics.BigInteger]::One, [System.Numerics.BigInteger]::One, [System.Numerics.BigInteger]::Zero)
        while ($s.Sign -gt 0) {
            if (-not $s.IsEven) { $acc = & $add $acc $P1 }
            $P1 = & $add $P1 $P1
            $s = $s / 2
        }
        , $acc
    }
    $recoverX = {
        param($y, $sign)
        if ($y -ge $p) { return $null }
        $x2 = & $mod (($y * $y - 1) * (& $inv ($d * $y * $y + 1))) $p
        if ($x2.IsZero) { if ($sign) { return $null } return $x2 }
        $x = [System.Numerics.BigInteger]::ModPow($x2, ($p + 3) / 8, $p)
        if (-not (& $mod ($x * $x - $x2) $p).IsZero) { $x = & $mod ($x * $sqrtM1) $p }
        if (-not (& $mod ($x * $x - $x2) $p).IsZero) { return $null }
        if ([int](-not $x.IsEven) -ne $sign) { $x = $p - $x }
        $x
    }
    $decode = {
        param([byte[]]$b)
        $b = [byte[]]$b.Clone()
        $sign = ($b[31] -shr 7) -band 1
        $b[31] = $b[31] -band 0x7f
        $y = & $int $b
        $x = & $recoverX $y $sign
        if ($null -eq $x) { return $null }
        , @($x, $y, [System.Numerics.BigInteger]::One, (& $mod ($x * $y) $p))
    }
    $gy = & $mod (4 * (& $inv 5)) $p
    $gx = & $recoverX $gy 0
    $base = @($gx, $gy, [System.Numerics.BigInteger]::One, (& $mod ($gx * $gy) $p))

    $A = & $decode $PublicKey
    $rBytes = [byte[]]$Signature[0..31]
    $R = & $decode $rBytes
    if ($null -eq $A -or $null -eq $R) { return $false }
    $s = & $int ([byte[]]$Signature[32..63])
    if ($s -ge $q) { return $false }
    $sha = [System.Security.Cryptography.SHA512]::Create()
    try { $digest = $sha.ComputeHash([byte[]]($rBytes + $PublicKey + $Message)) } finally { $sha.Dispose() }
    $h = & $mod (& $int $digest) $q
    $left = & $mul $s $base
    $right = & $add $R (& $mul $h $A)
    (& $mod ($left[0] * $right[2] - $right[0] * $left[2]) $p).IsZero -and (& $mod ($left[1] * $right[2] - $right[1] * $left[2]) $p).IsZero
}

# The version named by the signed "# agenttree-release vX.Y.Z" line, or $null when there is
# no such line or more than one. The line binds the signature to one release, so an older,
# validly signed release cannot pass as the latest.
function Get-ReleaseVersion([string]$Sums) {
    $lines = @($Sums -split "`n" | Where-Object { $_.StartsWith('# agenttree-release') })
    if ($lines.Count -ne 1 -or $lines[0] -cnotmatch '^# agenttree-release (v[0-9]+\.[0-9]+\.[0-9]+)$') { return $null }
    $Matches[1]
}

# True when version A is older than version B; false when either is not a vX.Y.Z version
# (a "dev" build, say), as agenttree's own comparison does.
function Test-VersionOlder([string]$A, [string]$B) {
    $pattern = '^v?([0-9]+)\.([0-9]+)\.([0-9]+)(-.*)?$'
    if ($A -cnotmatch $pattern) { return $false }
    $x = $Matches[1..3] | ForEach-Object { [System.Numerics.BigInteger]::Parse($_) }
    if ($B -cnotmatch $pattern) { return $false }
    $y = $Matches[1..3] | ForEach-Object { [System.Numerics.BigInteger]::Parse($_) }
    for ($i = 0; $i -lt 3; $i++) {
        if ($x[$i] -ne $y[$i]) { return $x[$i] -lt $y[$i] }
    }
    $false
}

# Stops the install, unless AGENTTREE_ALLOW_DOWNGRADE=1 asks for the downgrade on purpose; then it only warns.
function Assert-NoDowngrade([string]$Reason) {
    if ($env:AGENTTREE_ALLOW_DOWNGRADE -eq '1') {
        # Not Write-Warning: its prefix is translated, and this line should read the same everywhere.
        [Console]::Error.WriteLine("WARNING: $Reason Installing it anyway because AGENTTREE_ALLOW_DOWNGRADE=1.")
        return
    }
    throw "$Reason Nothing was installed. To downgrade on purpose, set `$env:AGENTTREE_ALLOW_DOWNGRADE = '1' and run this again."
}

$base = 'https://github.com/ShiQu1218/AgentTree/releases/latest/download'
$asset = 'agenttree-windows-amd64.exe'
# The release signing key (releasePublicKey in cmd/agenttree/update.go). SHA256SUMS is
# trusted only after its signature checks out against this key, so replacing the
# release's binary and checksums together is not enough to get code installed.
$releaseKey = 'zk4puuQKozY5WTzPT6b+CgtX6FJt2zGzf06yNMfxWAw='
$dir = Join-Path ([IO.Path]::GetTempPath()) ("agenttree-" + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $dir | Out-Null

try {
    $exe = Join-Path $dir 'agenttree.exe'
    $sums = Join-Path $dir 'SHA256SUMS'
    $sig = Join-Path $dir 'SHA256SUMS.sig'
    Write-Host 'Downloading AgentTree...'
    Invoke-WebRequest -UseBasicParsing -Uri "$base/$asset" -OutFile $exe
    Invoke-WebRequest -UseBasicParsing -Uri "$base/SHA256SUMS" -OutFile $sums
    Invoke-WebRequest -UseBasicParsing -Uri "$base/SHA256SUMS.sig" -OutFile $sig

    # -ne $true, not -not: stray output would turn the result into an array, which -not reads as true.
    if ((Test-Ed25519Signature ([Convert]::FromBase64String($releaseKey)) ([IO.File]::ReadAllBytes($sums)) ([IO.File]::ReadAllBytes($sig))) -ne $true) {
        throw 'SHA256SUMS is not signed by the AgentTree release key. Nothing was installed.'
    }

    $version = Get-ReleaseVersion ([IO.File]::ReadAllText($sums))
    $installedExe = Join-Path (Join-Path $env:LOCALAPPDATA 'AgentTree') 'agenttree.exe'
    $installed = ''
    if (Test-Path -LiteralPath $installedExe -PathType Leaf) {
        try { $installed = "$(& $installedExe version)".Trim() } catch { $installed = '' }
    }
    if (-not $version) {
        Assert-NoDowngrade 'SHA256SUMS names no release version, so it may be an old release.'
    }
    elseif (Test-VersionOlder $version $installed) {
        Assert-NoDowngrade "This release ($version) is older than the installed AgentTree ($installed)."
    }

    $line = Get-Content $sums | Where-Object { $_ -match "\s\*?$([regex]::Escape($asset))$" } | Select-Object -First 1
    if (-not $line) { throw "SHA256SUMS has no entry for $asset." }
    $expected = ($line -split '\s+')[0].ToLower()
    $actual = (Get-FileHash -Algorithm SHA256 -Path $exe).Hash.ToLower()
    if ($expected -ne $actual) { throw 'The download does not match its checksum. Nothing was installed.' }

    & $exe install
    if ($LASTEXITCODE -ne 0) { throw 'agenttree install failed.' }
}
finally {
    Remove-Item -Recurse -Force -Path $dir -ErrorAction SilentlyContinue
}
