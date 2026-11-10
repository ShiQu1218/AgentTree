# Installs AgentTree for the current user. No administrator rights are needed.
#   irm https://github.com/ShiQu1218/AgentTree/releases/latest/download/install.ps1 | iex
$ErrorActionPreference = 'Stop'

$base = 'https://github.com/ShiQu1218/AgentTree/releases/latest/download'
$asset = 'agenttree-windows-amd64.exe'
$dir = Join-Path ([IO.Path]::GetTempPath()) ("agenttree-" + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $dir | Out-Null

try {
    $exe = Join-Path $dir 'agenttree.exe'
    $sums = Join-Path $dir 'SHA256SUMS'
    Write-Host 'Downloading AgentTree...'
    Invoke-WebRequest -UseBasicParsing -Uri "$base/$asset" -OutFile $exe
    Invoke-WebRequest -UseBasicParsing -Uri "$base/SHA256SUMS" -OutFile $sums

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
