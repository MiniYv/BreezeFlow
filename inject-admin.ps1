param(
    [switch]$Elevated
)
Set-Location 'E:\ai智能体\obrt'

if (-not $Elevated) {
    # Relaunch self elevated via UAC
    Start-Process pwsh -ArgumentList "-NoProfile", "-File", "$PSCommandPath", "-Elevated" -Verb RunAs
    exit
}

# Elevated context: enable SeDebugPrivilege, then run the injector.
$main = (Get-CimInstance Win32_Process -Filter "Name='QQ.exe'" |
    Where-Object { $_.CommandLine -notmatch '--type' } | Select-Object -First 1).ProcessId
if (-not $main) {
    Write-Output "QQ not running; start QQ first"
    Read-Host "Press Enter to exit"
    exit 1
}
Write-Output ("QQ main pid=" + $main)
Set-Content 'build\target-pid.txt' "$main" -Encoding ASCII

& "$PWD\build\qqelevate.exe" 2>&1 | Tee-Object -FilePath 'build\elevate-run.log'
Read-Host "Press Enter to exit"
