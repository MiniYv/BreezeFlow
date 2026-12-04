param(
    [switch]$Elevated,
    [string]$InjectorPath
)

$Root = Split-Path -Parent $PSCommandPath
Set-Location $Root
if (-not $InjectorPath) {
    $InjectorPath = Join-Path $Root 'build\qqelevate.exe'
}

if (-not $Elevated) {
    # Relaunch self elevated via UAC
    $arguments = @(
        '-NoProfile',
        '-File', "`"$PSCommandPath`"",
        '-Elevated',
        '-InjectorPath', "`"$InjectorPath`""
    )
    Start-Process pwsh -ArgumentList $arguments -Verb RunAs
    exit
}

# Elevated context: locate the QQ main process, then run the injector.
$main = (Get-CimInstance Win32_Process -Filter "Name='QQ.exe'" |
    Where-Object { $_.CommandLine -notmatch '--type' } | Select-Object -First 1).ProcessId
if (-not $main) {
    Write-Output "QQ not running; start QQ first"
    Read-Host "Press Enter to exit"
    exit 1
}
Write-Output ("QQ main pid=" + $main)
Set-Content 'build\target-pid.txt' "$main" -Encoding ASCII

if (-not (Test-Path -LiteralPath $InjectorPath -PathType Leaf)) {
    throw "Injector not found: $InjectorPath"
}

$LogPath = Join-Path $Root 'build\elevate-run.log'
& $InjectorPath 2>&1 | Tee-Object -FilePath $LogPath
Read-Host "Press Enter to exit"
