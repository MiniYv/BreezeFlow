# Run every test package and print the totals.

$ErrorActionPreference = "Continue"
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

# The race detector needs cgo, which needs a C compiler. Auto-enable it when one
# exists so the same script covers both a bare host and a full toolchain.
$cc = Get-Command gcc, cc, clang -ErrorAction SilentlyContinue | Select-Object -First 1
if ($cc) {
    $raceFlag = "-race"
    $env:CGO_ENABLED = "1"
} else {
    $raceFlag = ""
    $env:CGO_ENABLED = "0"
}

# The media suite is tagged out of the default run: it needs a store and a fake
# bridge, runs slower, and only matters when the media path changed. Pass
# -Media to include it.
$includeMedia = $args -contains "-Media"
$testArgs = @()
$packages = @("./tests/...", "./internal/...", "./sdk/...")
if ($includeMedia) { $testArgs += @("-tags", "media") }
Write-Host "=== running: $($packages -join ' ') (race=$(if ($raceFlag) { 'on' } else { 'off' }), media=$(if ($includeMedia) { 'on' } else { 'off' })) ==="
$args = @("test", "-count=1", "-json") + $testArgs
if ($raceFlag) { $args += $raceFlag }
$args += $packages
$out = & go $args 2>&1
$code = $LASTEXITCODE

$pass = 0; $fail = 0; $skip = 0
foreach ($line in $out) {
    $s = [string]$line
    if ($s -match '"Action":"pass"' -and $s -match '"Test":') { $pass++ }
    elseif ($s -match '"Action":"fail"' -and $s -match '"Test":') { $fail++; Write-Host "  FAIL: $s" }
    elseif ($s -match '"Action":"skip"' -and $s -match '"Test":') { $skip++ }
}

Write-Host ""
Write-Host "=== summary ==="
Write-Host "  tests total : $($pass + $fail + $skip)"
Write-Host "  passed      : $pass"
Write-Host "  failed      : $fail"
Write-Host "  skipped     : $skip"
exit $code