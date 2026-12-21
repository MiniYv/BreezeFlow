# launch-qq.ps1 - bring up QQ account(s) for BreezeFlow multi-QQ (phase 1, Windows).
#
#   .\launch-qq.ps1                 auto: launch every registry account with autoInject=true
#   .\launch-qq.ps1 -qq 1000000001  launch only that account (explicit, ignores autoInject)
#   .\launch-qq.ps1 -dry-run        print decisions without launching (-WhatIf is an alias)
#
# Starts QQ.exe --user-data-dir=<profileDir> and detaches; obrtd's own injector
# attaches to the new process. This script never enumerates or kills QQ.
param(
    [int]$QQ,
    [switch]$DryRun,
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
        $data = Get-Content $registry -Raw | ConvertFrom-Json
        $acct = $null
        foreach ($a in $data.accounts) {
            if ($a.uin -eq $uin) { $acct = $a; break }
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
        $idata = Get-Content $inst -Raw | ConvertFrom-Json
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

function Launch-One($info) {
    if ($script:dryRun) {
        if ($PSBoundParameters.ContainsKey('QQ')) {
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

if ($QQ -ne 0) {
    $info = Resolve-Instance $QQ
    Launch-One $info
    exit 0
}

# auto mode: launch only autoInject=true accounts, skip the rest.
if (-not (Test-Path $registry)) {
    "registry not found: $registry; nothing to launch" >&2
    exit 1
}
$data = Get-Content $registry -Raw | ConvertFrom-Json
foreach ($acct in $data.accounts) {
    $uin = [int]$acct.uin
    if ([bool]$acct.autoInject -ne $true) {
        if ($script:dryRun) { "dry-run: uin=$uin -> skip (autoInject=false)" }
        continue
    }
    try {
        $info = Resolve-Instance $uin
        Launch-One $info
    } catch {
        "skip uin=$uin: $_" >&2
    }
}
exit 0
