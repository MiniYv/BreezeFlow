<#
.SYNOPSIS
  Detect a QQ crash: all QQ processes gone, or a Tencent crash report window.
.DESCRIPTION
  Without -Watch, checks once and prints OK or CRASH. With -Watch, polls every
  second and prints CRASH DETECTED with evidence when the QQ process set becomes
  empty or a process/window name contains Crash / Repair / Report (or their CN
  equivalents).
.EXAMPLE
  .\qq-crash-check.ps1 -Watch
#>
[CmdletBinding()]
param(
    [switch]$Watch
)

# CN keywords built from code points so this file stays ASCII-only.
$crashCn = "$([char]0x5D29)$([char]0x6E83)"  # crash (CN)
$fbCn    = "$([char]0x53CD)$([char]0x9988)"  # feedback (CN)
$keywordRegex = "Crash|Repair|Report|$crashCn|$fbCn"

function Get-QQProcesses {
    $p = Get-Process -Name 'QQ' -ErrorAction SilentlyContinue
    if ($null -eq $p) { return @() }
    return @($p)
}

function Get-CrashEvidence {
    # crashpad_handler is an always-running crash dump helper, not a crash report
    # window; exclude it from name matching. Title matches require a non-empty title.
    $evidence = @()
    foreach ($proc in (Get-Process -ErrorAction SilentlyContinue)) {
        $name = ''
        $title = ''
        try { $name = [string]$proc.ProcessName } catch {}
        try { $title = [string]$proc.MainWindowTitle } catch {}
        $nameHit = ($name -match $keywordRegex) -and ($name -notmatch '^crashpad_handler')
        $titleHit = ($title.Length -gt 0) -and ($title -match $keywordRegex)
        if ($nameHit -or $titleHit) {
            $evidence += ("{0} (PID={1}) title='{2}'" -f $name, $proc.Id, $title)
        }
    }
    return $evidence
}

if ($Watch) {
    $baseline = (Get-QQProcesses).Count
    Write-Host ("Watching... baseline QQ process count = {0} (Ctrl+C to stop)" -f $baseline)
    while ($true) {
        $qq = Get-QQProcesses
        if (($baseline -gt 0) -and ($qq.Count -eq 0)) {
            Write-Host ("CRASH DETECTED: QQ process count went from {0} to 0" -f $baseline)
            exit 1
        }
        $evidence = Get-CrashEvidence
        if ($evidence.Count -gt 0) {
            Write-Host "CRASH DETECTED: crash report window/process found"
            foreach ($e in $evidence) { Write-Host ("  " + $e) }
            exit 1
        }
        Start-Sleep -Seconds 1
    }
} else {
    $qq = Get-QQProcesses
    $evidence = Get-CrashEvidence
    if ($qq.Count -eq 0) {
        Write-Host "CRASH: no QQ process"
        exit 1
    } elseif ($evidence.Count -gt 0) {
        Write-Host "CRASH: crash report window/process found"
        foreach ($e in $evidence) { Write-Host ("  " + $e) }
        exit 1
    } else {
        Write-Host ("OK (not crashed): {0} QQ process(es)" -f $qq.Count)
        exit 0
    }
}
