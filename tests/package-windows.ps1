param(
    [Parameter(Mandatory = $true)]
    [string]$Archive
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
Add-Type -AssemblyName System.IO.Compression.FileSystem

function Assert-Amd64Pe([byte[]]$Bytes, [string]$Name) {
    if ($Bytes.Length -lt 256 -or $Bytes[0] -ne 0x4D -or $Bytes[1] -ne 0x5A) {
        throw "$Name is not a valid PE image"
    }
    $peOffset = [BitConverter]::ToInt32($Bytes, 0x3C)
    if ($peOffset -lt 0 -or $peOffset + 6 -gt $Bytes.Length) {
        throw "$Name has an invalid PE header offset"
    }
    if ($Bytes[$peOffset] -ne 0x50 -or $Bytes[$peOffset + 1] -ne 0x45 -or
        $Bytes[$peOffset + 2] -ne 0 -or $Bytes[$peOffset + 3] -ne 0) {
        throw "$Name has no PE signature"
    }
    $machine = [BitConverter]::ToUInt16($Bytes, $peOffset + 4)
    if ($machine -ne 0x8664) {
        throw "$Name machine 0x$($machine.ToString('x4')) is not AMD64"
    }
}

$full = (Resolve-Path $Archive).Path
$zip = [System.IO.Compression.ZipFile]::OpenRead($full)
try {
    $names = @($zip.Entries | ForEach-Object { $_.FullName.Replace('\', '/') })
    $configEntry = ($names | Where-Object { $_ -match '^breezeflow-0\.3\.19-windows-amd64(?:-[^/]+)?/obrt\.json$' } | Select-Object -First 1)
    if (-not $configEntry) { throw "release archive has no 0.3.19 Windows config" }
    $rootName = $configEntry.Substring(0, $configEntry.Length - '/obrt.json'.Length)
    foreach ($required in @("$rootName/bin/tools/ffmpeg.exe", "$rootName/bin/tools/ffprobe.exe")) {
        if ($names -notcontains $required) { throw "release archive missing $required" }
        $zipEntry = $zip.Entries | Where-Object { $_.FullName.Replace('\', '/') -eq $required } | Select-Object -First 1
        if ($null -eq $zipEntry) { throw "release archive entry not found: $required" }
        if ($zipEntry.Length -lt 1MB) { throw "$required is unexpectedly small ($($zipEntry.Length) bytes)" }
        $stream = $zipEntry.Open()
        try {
            $memory = [System.IO.MemoryStream]::new()
            $stream.CopyTo($memory)
            $bytes = $memory.ToArray()
            $memory.Dispose()
        } finally { $stream.Dispose() }
        Assert-Amd64Pe $bytes ([System.IO.Path]::GetFileName($required))
        Write-Host "PE AMD64 ok: $required ($($zipEntry.Length) bytes)"
    }
} finally { $zip.Dispose() }

$temp = Join-Path ([System.IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $temp | Out-Null
try {
    Expand-Archive -LiteralPath $full -DestinationPath $temp
    $base = Join-Path $temp ($rootName + '\bin\tools')
    foreach ($tool in @('ffmpeg.exe', 'ffprobe.exe')) {
        $path = Join-Path $base $tool
        $output = & $path -version 2>&1
        $exitCode = $LASTEXITCODE
        $firstLine = ($output | Select-Object -First 1).ToString()
        if ($exitCode -ne 0 -or $firstLine -notmatch '^ff(?:mpeg|probe) version') {
            throw "$tool failed -version (exit=$exitCode): $firstLine"
        }
        Write-Host "$tool runs: $firstLine"
    }
} finally {
    Remove-Item -LiteralPath $temp -Recurse -Force
}
