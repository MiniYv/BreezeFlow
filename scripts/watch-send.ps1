# Watch for QQ reading sendMsg, then immediately exercise the send path.
#
# Why a separate script: Start-Job in an interactive session dies with the
# session, so the earlier one-liner never ran a single iteration. This script is
# launched as its own process, logs every poll, and fires both test sends the
# moment the reference appears.
#
# Usage:  pwsh -NoProfile -File scripts\watch-send.ps1 -Pid 1234

param(
    [Parameter(Mandatory = $true)][int]$Pid,
    [string]$Group = "10003",
    [string]$Private = "u_0QUrlThuTDRhmg__N4OjXw",
    [int]$Minutes = 30
)

$ErrorActionPreference = 'Continue'
$root = Split-Path -Parent $PSScriptRoot
$probe = Join-Path $root 'build\qqprobelive.exe'
$send = Join-Path $root 'build\qqsend.exe'
$log = Join-Path $root 'build\watch-send.log'

function Log([string]$m) {
    $line = "{0} {1}" -f (Get-Date -Format 'HH:mm:ss'), $m
    Add-Content -Path $log -Value $line -Encoding UTF8
    Write-Host $line
}

Log "watching pid=$Pid pipe=breezeflow24.$Pid"
$deadline = (Get-Date).AddMinutes($Minutes)
$iter = 0

while ((Get-Date) -lt $deadline) {
    $iter++
    $raw = & $probe "breezeflow24.$Pid" 2>&1 | Out-String
    if ($raw -notmatch '"sendCaptured":(\d+)') {
        Log "iter=$iter probe failed"
        Start-Sleep -Seconds 3
        continue
    }
    $captured = [int]$matches[1]
    if ($captured -ne 1) {
        if ($iter % 10 -eq 0) { Log "iter=$iter still waiting" }
        Start-Sleep -Seconds 3
        continue
    }

    Log "CAPTURED after $iter polls"
    $r1 = & $send -pid $Pid -chat 2 -peer $Group -text "BreezeFlow group test" -timeout 30s 2>&1 | Out-String
    Log ("GROUP  -> " + $r1.Trim())
    $r2 = & $send -pid $Pid -chat 1 -peer $Private -text "BreezeFlow private test" -timeout 30s 2>&1 | Out-String
    Log ("PRIVATE-> " + $r2.Trim())
    Log "done"
    exit 0
}

Log "timed out after $Minutes minutes without capture"
exit 1