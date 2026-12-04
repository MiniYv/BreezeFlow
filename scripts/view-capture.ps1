# View a BreezeFlow capture file as UTF-8.
#
# Why this exists: the capture ring stores UTF-8, but a Windows PowerShell
# console defaults to GBK (code page 936). Piping the JSON through the
# console re-decodes every byte as GBK, so Chinese text turns into mojibake
# ("涓嶇煡閬?"). The bytes on disk are always correct -- only the console is
# lying. Reading the file with -Encoding UTF8 and setting the output
# encoding fixes it without touching the hook.
#
# Usage:
#   pwsh -File scripts\view-capture.ps1 build\jsn-probe.jsonl
#   pwsh -File scripts\view-capture.ps1 build\jsn-probe.jsonl -Kind json
#   pwsh -File scripts\view-capture.ps1 build\jsn-probe.jsonl -Kind notify

param(
    [Parameter(Mandatory = $true)][string]$Path,
    # all    = every captured line
    # json   = only entries that are a complete JSON object (structured events)
    # notify = only notification lines carrying a group name + summary
    # msg    = only the message-content summaries
    [ValidateSet('all', 'json', 'notify', 'msg')][string]$Kind = 'all',
    [int]$Limit = 40
)

$ErrorActionPreference = 'Stop'

# The whole point: make the console speak UTF-8 before printing anything.
$OutputEncoding = [System.Text.Encoding]::UTF8
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8

if (-not (Test-Path $Path)) { throw "capture file not found: $Path" }

$lines = Get-Content -Path $Path -Encoding UTF8
$entries = New-Object System.Collections.Generic.List[string]

foreach ($line in $lines) {
    if ([string]::IsNullOrWhiteSpace($line)) { continue }
    try { $frame = $line | ConvertFrom-Json } catch { continue }
    $msgs = $frame.body.data.messages
    if ($null -eq $msgs) { continue }
    foreach ($m in $msgs) { $entries.Add([string]$m) }
}

$selected = switch ($Kind) {
    'json'   { $entries | Where-Object { $_ -match '^\{.*\}$' } }
    'notify' { $entries | Where-Object { $_ -match 'onRecentContactNotification triggered' } }
    'msg'    { $entries | Where-Object { $_ -match 'contents->' } }
    default  { $entries }
}

Write-Host "file: $Path" -ForegroundColor Cyan
Write-Host "frames: $($lines.Count)  entries: $($entries.Count)  showing: $Kind" -ForegroundColor Cyan
Write-Host ""

$selected | Select-Object -First $Limit | ForEach-Object { $_; Write-Host "" }
