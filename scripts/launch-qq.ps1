# launch-qq.ps1 - bring up QQ account(s) for BreezeFlow multi-QQ (phase 1, Windows).
#
#   .\launch-qq.ps1                 auto: launch every registry account with autoInject=true
#   .\launch-qq.ps1 -qq 1000000001  launch only that account (explicit, ignores autoInject)
#   .\launch-qq.ps1 -dry-run        print decisions without launching (-WhatIf is an alias)
#
# Starts QQ.exe --user-data-dir=<profileDir> and detaches; obrtd's own injector
# attaches to the new process. This script never enumerates or kills QQ.
param(
    [string]$QQ = "",
    [Alias('dry-run')][switch]$DryRun,
    [switch]$WhatIf
)

$ErrorActionPreference = 'Stop'
$script:dryRun = $DryRun -or $WhatIf
$root = Split-Path -Parent $PSScriptRoot
$registry = Join-Path $root "config\instances\registry.json"
$qqExeDefault = "D:\QQapp\QQ.exe"

# Resolve one account: profileDir (registry -> instance.json), qqPath (instance.json -> default).
function Resolve-Instance($uin) {
    $prof = $null
    $qqPath = $qqExeDefault
    $auto = $false
    $instanceId = $null
    $registered = $false

    if (Test-Path $registry) {
        $data = Get-Content $registry -Raw -Encoding UTF8 | ConvertFrom-Json
        $acct = $null
        foreach ($a in $data.accounts) {
            if ("$($a.uin)" -eq "$uin") { $acct = $a; break }
        }
        if ($acct) {
            $registered = $true
            $instanceId = $acct.instanceId
            $prof = $acct.profileDir
            $auto = [bool]($acct.autoInject)
        }
    }

    $inst = Join-Path $root ("config\instances\qq-$uin\instance.json")
    if (Test-Path $inst) {
        $idata = Get-Content $inst -Raw -Encoding UTF8 | ConvertFrom-Json
        if (-not $prof) { $prof = $idata.source.profileDir }
        if ($idata.source.qqPath) { $qqPath = $idata.source.qqPath }
        if (-not $instanceId) { $instanceId = $idata.id }
    }

    if (-not $prof) {
        throw "no profileDir for uin $uin (registry or config\instances\qq-$uin\instance.json)"
    }
    [PSCustomObject]@{
        UIN=$uin; InstanceId=$instanceId; ProfileDir=$prof; QQPath=$qqPath;
        AutoInject=$auto; Registered=$registered
    }
}

function Test-ProfileRunning($dir) {
    $norm = [IO.Path]::GetFullPath($dir).TrimEnd('\').ToLowerInvariant()
    $default = [IO.Path]::GetFullPath((Join-Path $env:APPDATA 'QQ')).TrimEnd('\').ToLowerInvariant()
    $procs = Get-CimInstance Win32_Process -Filter "Name='QQ.exe'" -ErrorAction SilentlyContinue
    foreach ($p in $procs) {
        $cl = [string]$p.CommandLine
        if ($cl -match '--type=') { continue }
        $m = [regex]::Match($cl, '--user-data-dir=(?:"([^"]+)"|(\S+))')
        if ($m.Success) {
            $d = if ($m.Groups[1].Success) { $m.Groups[1].Value } else { $m.Groups[2].Value }
            $d = [IO.Path]::GetFullPath($d).TrimEnd('\').ToLowerInvariant()
        } else { $d = $default }
        if ($d -eq $norm) { return $true }
    }
    return $false
}

function Launch-One($info, [bool]$explicit) {
    if (Test-ProfileRunning $info.ProfileDir) {
        if ($script:dryRun) {
            "dry-run: uin=$($info.UIN) -> skip (already running dir=$($info.ProfileDir))"
        } else {
            "skip uin=$($info.UIN): already running with dir=$($info.ProfileDir)"
        }
        return
    }
    if ($script:dryRun) {
        if ($explicit) {
            "dry-run: single uin=$($info.UIN) -> launch (explicit)"
        } elseif ($info.AutoInject) {
            "dry-run: uin=$($info.UIN) -> launch (autoInject=true)"
        } else {
            "dry-run: uin=$($info.UIN) -> skip (autoInject=false)"
        }
        return
    }
    Start-Process -FilePath $info.QQPath -ArgumentList @("--user-data-dir=`"$($info.ProfileDir)`"") | Out-Null
    "launched: uin=$($info.UIN) qq=$($info.QQPath) dir=$($info.ProfileDir)"
}

if ($QQ -ne "") {
    try {
        $info = Resolve-Instance $QQ
    } catch {
        if ($script:dryRun) { "dry-run: uin=$QQ -> skip ($($_.Exception.Message))" } else { [Console]::Error.WriteLine("skip uin=${QQ}: $($_.Exception.Message)") }
        exit 0
    }
    Launch-One $info $true
    exit 0
}

# auto mode: launch only autoInject=true accounts, skip the rest.
if (-not (Test-Path $registry)) {
    [Console]::Error.WriteLine("registry not found: $registry; nothing to launch")
    exit 1
}
$data = Get-Content $registry -Raw -Encoding UTF8 | ConvertFrom-Json
foreach ($acct in $data.accounts) {
    $uin = "$($acct.uin)"
    if ([bool]$acct.autoInject -ne $true) {
        if ($script:dryRun) { "dry-run: uin=$uin -> skip (autoInject=false)" }
        continue
    }
    try {
        $info = Resolve-Instance $uin
        Launch-One $info $false
    } catch {
        if ($script:dryRun) { "dry-run: uin=$uin -> skip ($($_.Exception.Message))" } else { [Console]::Error.WriteLine("skip uin=${uin}: $($_.Exception.Message)") }
    }
}
exit 0
