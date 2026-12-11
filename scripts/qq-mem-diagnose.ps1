<#
.SYNOPSIS
  Analyze a qq-mem-monitor.log to locate a memory leak.
.DESCRIPTION
  Parses the newest monitor log (or -LogPath), reports per-PID private-memory
  growth sorted descending, handle/thread start-end trends, total-memory trend
  (monotonic vs spiky), and a LEAK LIKELY / STABLE verdict.
.EXAMPLE
  .\qq-mem-diagnose.ps1
  .\qq-mem-diagnose.ps1 -LogPath E:\ai-agent\obrt\.work\probes\20261212\qq-mem-monitor.log
#>
[CmdletBinding()]
param(
    [string]$LogPath = ''
)

$root = Split-Path -Parent $PSScriptRoot

if ($LogPath -eq '') {
    $probesRoot = Join-Path $root '.work\probes'
    $newest = Get-ChildItem -Path $probesRoot -Recurse -Filter 'qq-mem-monitor.log' -ErrorAction SilentlyContinue |
        Sort-Object LastWriteTime -Descending | Select-Object -First 1
    if ($null -eq $newest) {
        Write-Host "No qq-mem-monitor.log found under $probesRoot"
        exit 2
    }
    $LogPath = $newest.FullName
}

if (-not (Test-Path -LiteralPath $LogPath)) {
    Write-Host "Log not found: $LogPath"
    exit 2
}

# Parse the log into rounds of per-PID samples plus totals.
$rounds = @()
$cur = $null
foreach ($line in (Get-Content -LiteralPath $LogPath)) {
    if ($line -match '^=== ROUND (\d+) ') {
        if ($null -ne $cur) { $rounds += $cur }
        $cur = @{ Num = [int]$Matches[1]; Procs = @{}; TotalPriv = [long]0; TotalWs = [long]0 }
    }
    elseif (($line -match '^PID=(\d+) WS=(\d+) PRIV=(\d+) CPU=([\d.]+) HANDLES=(\d+) THREADS=(\d+)') -and ($null -ne $cur)) {
        $procId = [int]$Matches[1]
        $cur.Procs[$procId] = @{
            WS = [long]$Matches[2]; Priv = [long]$Matches[3]
            Handles = [int]$Matches[5]; Threads = [int]$Matches[6]
        }
    }
    elseif (($line -match '^TOTAL WS=(\d+) PRIV=(\d+) COUNT=(\d+)') -and ($null -ne $cur)) {
        $cur.TotalWs = [long]$Matches[1]
        $cur.TotalPriv = [long]$Matches[2]
    }
}
if ($null -ne $cur) { $rounds += $cur }

if ($rounds.Count -eq 0) {
    Write-Host "No parseable rounds in log: $LogPath"
    exit 2
}

$MB = 1048576.0
$thresholdBytes = 1.5 * 1024.0 * 1024.0 * 1024.0

$first = $rounds[0]
$last = $rounds[-1]

Write-Host ("Log: {0}" -f $LogPath)
Write-Host ("Rounds: {0}" -f $rounds.Count)
Write-Host ""

# Per-PID private growth, sorted descending.
$allPids = @{}
foreach ($r in $rounds) { foreach ($k in $r.Procs.Keys) { $allPids[$k] = $true } }

$rows = @()
foreach ($procId in ($allPids.Keys | Sort-Object)) {
    $firstPriv = $null; $lastPriv = $null
    $firstH = $null; $lastH = $null
    $firstT = $null; $lastT = $null
    foreach ($r in $rounds) {
        if ($r.Procs.ContainsKey($procId)) {
            $p = $r.Procs[$procId]
            if ($null -eq $firstPriv) { $firstPriv = $p.Priv; $firstH = $p.Handles; $firstT = $p.Threads }
            $lastPriv = $p.Priv; $lastH = $p.Handles; $lastT = $p.Threads
        }
    }
    $rec = @{
        PID = $procId
        FirstPriv = $firstPriv
        LastPriv = $lastPriv
        Delta = $lastPriv - $firstPriv
        FirstH = $firstH
        LastH = $lastH
        FirstT = $firstT
        LastT = $lastT
    }
    $rows += ,$rec
}
$rows = @($rows | Sort-Object -Property Delta -Descending)

Write-Host "=== Per-PID private memory (sorted by growth) ==="
Write-Host ("{0,-8} {1,14} {2,14} {3,14}" -f 'PID', 'First(MB)', 'Last(MB)', 'Delta(MB)')
foreach ($r in $rows) {
    Write-Host ("{0,-8} {1,14:N2} {2,14:N2} {3,14:N2}" -f $r.PID, ($r.FirstPriv / $MB), ($r.LastPriv / $MB), ($r.Delta / $MB))
}
Write-Host ""

Write-Host "=== Handle / thread start -> end ==="
foreach ($r in $rows) {
    $hTrend = 'flat'; if ($r.LastH -gt $r.FirstH) { $hTrend = 'up' } elseif ($r.LastH -lt $r.FirstH) { $hTrend = 'down' }
    $tTrend = 'flat'; if ($r.LastT -gt $r.FirstT) { $tTrend = 'up' } elseif ($r.LastT -lt $r.FirstT) { $tTrend = 'down' }
    Write-Host ("PID {0}: handles {1} -> {2} ({3}); threads {4} -> {5} ({6})" -f $r.PID, $r.FirstH, $r.LastH, $hTrend, $r.FirstT, $r.LastT, $tTrend)
}
Write-Host ""

# Total private trend: monotonic linear vs spiky.
$totals = @()
foreach ($r in $rounds) { $totals += $r.TotalPriv }
$diffs = @()
for ($i = 1; $i -lt $totals.Count; $i++) { $diffs += ($totals[$i] - $totals[$i-1]) }
$decreases = @($diffs | Where-Object { $_ -lt 0 }).Count
$increases = @($diffs | Where-Object { $_ -gt 0 }).Count
$linear = ($decreases -eq 0)

if ($linear) {
    $trend = "monotonic linear growth ({0} rounds, no decrease)" -f $totals.Count
} else {
    $trend = "spiky / fluctuating ({0} increases, {1} decreases)" -f $increases, $decreases
}
Write-Host "=== Total private memory trend ==="
Write-Host ("Trend: {0}" -f $trend)
Write-Host ("Series (MB): {0}" -f (($totals | ForEach-Object { '{0:N1}' -f ($_ / $MB) }) -join ' -> '))
Write-Host ""

# Verdict.
$totalDelta = $last.TotalPriv - $first.TotalPriv
$verdict = 'STABLE'
if ($linear -and ($totalDelta -gt $thresholdBytes)) { $verdict = 'LEAK LIKELY' }
Write-Host "=== Verdict ==="
Write-Host ("Total private delta: {0:N2} MB" -f ($totalDelta / $MB))
Write-Host ("Verdict: {0}" -f $verdict)
