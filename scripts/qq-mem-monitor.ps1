<#
.SYNOPSIS
  Sample QQ process memory/CPU/handles/threads over time to detect leaks.
.DESCRIPTION
  Polls all QQ processes every -IntervalSec seconds for -Minutes. Each round logs
  per-process WorkingSet64, PrivateMemorySize64, CPU, HandleCount and Threads, plus
  totals, to a log under .work\probes\<date>. Exits early with
  "QQ CRASHED (no QQ process)" when the QQ process set becomes empty.
.EXAMPLE
  .\qq-mem-monitor.ps1 -Minutes 10 -IntervalSec 30
#>
[CmdletBinding()]
param(
    [double]$Minutes = 10,
    [int]$IntervalSec = 30
)

$root = Split-Path -Parent $PSScriptRoot
$dateStr = Get-Date -Format 'yyyyMMdd'
$probeDir = Join-Path (Join-Path $root '.work\probes') $dateStr
if (-not (Test-Path -LiteralPath $probeDir)) {
    New-Item -ItemType Directory -Path $probeDir -Force | Out-Null
}
$logPath = Join-Path $probeDir 'qq-mem-monitor.log'

function Write-Line {
    param([string]$Line)
    Write-Host $Line
    Add-Content -LiteralPath $logPath -Value $Line
}

function Get-QQProcesses {
    $p = Get-Process -Name 'QQ' -ErrorAction SilentlyContinue
    if ($null -eq $p) { return @() }
    return @($p)
}

$MB = 1048576.0
$thresholdBytes = 1.5 * 1024.0 * 1024.0 * 1024.0

$endTime = (Get-Date).AddMinutes($Minutes)
$round = 0
$firstPrivTotal = $null
$lastPrivTotal = $null

Write-Line "qq-mem-monitor start: interval=$IntervalSec sec, duration=$Minutes min, log=$logPath"

while ($true) {
    $procs = Get-QQProcesses
    if ($procs.Count -eq 0) {
        Write-Line ("{0} QQ CRASHED (no QQ process)" -f (Get-Date -Format 'yyyy-MM-dd HH:mm:ss'))
        exit 1
    }

    $round++
    $wsTotal = 0L
    $privTotal = 0L
    Write-Line ("=== ROUND {0} {1} ===" -f $round, (Get-Date -Format 'yyyy-MM-dd HH:mm:ss'))

    foreach ($p in $procs) {
        $procId = $p.Id
        $ws = 0L; $priv = 0L; $cpu = 0.0; $handles = 0; $threads = 0
        try {
            $ws = [long]$p.WorkingSet64
            $priv = [long]$p.PrivateMemorySize64
            $cpu = [double]$p.CPU
            $handles = [int]$p.HandleCount
            $threads = @($p.Threads).Count
        } catch {
            # process exited between enumeration and property read; record zeros
        }
        $wsTotal += $ws
        $privTotal += $priv
        Write-Line ("PID={0} WS={1} PRIV={2} CPU={3:F2} HANDLES={4} THREADS={5}" -f $procId, $ws, $priv, $cpu, $handles, $threads)
    }

    Write-Line ("TOTAL WS={0} PRIV={1} COUNT={2}" -f $wsTotal, $privTotal, $procs.Count)

    if ($null -eq $firstPrivTotal) { $firstPrivTotal = $privTotal }
    $lastPrivTotal = $privTotal

    if ((Get-Date) -ge $endTime) { break }
    Start-Sleep -Seconds $IntervalSec
}

$delta = $lastPrivTotal - $firstPrivTotal
$deltaMB = $delta / $MB
if ($delta -gt $thresholdBytes) { $verdict = 'EXCEEDED' } else { $verdict = 'NOT exceeded' }
Write-Line ("SUMMARY: Private total {0} -> {1} (delta {2:N2} MB), 1.5GB threshold: {3}" -f $firstPrivTotal, $lastPrivTotal, $deltaMB, $verdict)
