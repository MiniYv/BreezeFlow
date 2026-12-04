# Media suite only. The media tests carry the "media" build tag so the default
# run stays fast; run this when the media pipeline or the injected-message path
# changed.
$ErrorActionPreference = "Continue"
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

$cc = Get-Command gcc, cc, clang -ErrorAction SilentlyContinue | Select-Object -First 1
if ($cc) { $raceFlag = "-race"; $env:CGO_ENABLED = "1" } else { $raceFlag = ""; $env:CGO_ENABLED = "0" }

$args = @("test", "-count=1", "-json", "-tags", "media")
if ($raceFlag) { $args += $raceFlag }
$args += "./tests/media/..."
Write-Host "=== running: ./tests/media/... (race=$(if ($raceFlag) { 'on' } else { 'off' })) ==="
$out = & go $args 2>&1
$code = $LASTEXITCODE

$pass = 0; $fail = 0
foreach ($line in $out) {
    $s = [string]$line
    if ($s -match '"Action":"pass"' -and $s -match '"Test":') { $pass++ }
    elseif ($s -match '"Action":"fail"' -and $s -match '"Test":') { $fail++; Write-Host "  FAIL: $s" }
}
Write-Host ""
Write-Host "=== summary ==="
Write-Host "  media tests : $($pass + $fail)"
Write-Host "  passed      : $pass"
Write-Host "  failed      : $fail"
exit $code