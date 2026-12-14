# acceptance.ps1 - OneBot interface acceptance per the 20261214 spec:
# 84 registered actions, 21 hard SKIP, 63 to test. Every tested action uses a
# real parameter harvested from a prior query; a value that cannot be obtained
# honestly is marked NEED-MANUAL instead of fabricating an id. Latency (ms) is
# recorded on every call so the operator can find slow actions.
#
# Usage:
#   .\acceptance.ps1 -Group <id> -Target <uin>   # run the 63-action acceptance
#   .\acceptance.ps1 -Monitor 5                  # run only the 30s stability sampler
param(
    [string]$Base     = 'http://127.0.0.1:3000',
    [string]$Ws       = 'ws://127.0.0.1:3001/event',
    [string]$Group    = '',   # test group id (required, passed by the operator at runtime)
    [string]$Target   = '',   # small account id (mute/admin/card target, required)
    [int]   $Monitor  = 0,    # >0: stability sampler only, run N minutes
    [string]$Csv      = '',   # stability CSV path (default: script dir)
    [string]$MediaDir = ''    # optional dir with image.png/voice.amr/video.mp4/file.txt
)

$ErrorActionPreference = 'Continue'
# Self identity is resolved live (get_cookies -> uin, member list -> nickname).
# Never hardcode the account numbers here and never read them from obrt.json.
$SelfUin  = ''
$SelfNick = ''

# ---- hard SKIP (21): destructive / identity-only / meta / capability-probe ----
$Skip = @(
    'set_group_kick', 'set_group_leave', 'set_group_add_request',
    'delete_friend', 'set_friend_add_request', 'set_doubt_friends_add_request',
    'send_poke', 'get_call_state', 'hangup_call', 'send_private_audio_call',
    'fetch_ptt_text', 'bf_api_type', 'bf_list_actions',
    'get_login_info', 'get_status', 'get_version_info',
    'get_online_clients', 'get_group_at_all_remain', 'get_stranger_info',
    'can_send_image', 'can_send_record'
)

$Results = [System.Collections.Generic.List[object]]::new()

function Add-Result([string]$Name, [string]$Category, [string]$Verdict, [int]$Retcode, [long]$Ms, [string]$Note = '') {
    $Results.Add([pscustomobject]@{
        name = $Name; category = $Category; verdict = $Verdict
        retcode = $Retcode; ms = $Ms; note = $Note
    })
    $line = "[{0}] {1}: {2}" -f $Category, $Name, $Verdict
    if ($Ms -gt 0) { $line += " {0}ms" -f $Ms }
    if ($Note) { $line += " | $Note" }
    Write-Output $line
}

function Invoke-OneBot([string]$Name, [hashtable]$Params, [string]$Echo = '') {
    $body = @{ action = $Name; params = $Params; echo = $Echo }
    $json = $body | ConvertTo-Json -Depth 20 -Compress
    $sw = [System.Diagnostics.Stopwatch]::StartNew()
    try {
        $r = Invoke-RestMethod -Uri $Base -Method Post -Body $json -ContentType 'application/json' -TimeoutSec 60
        $sw.Stop()
        return [pscustomobject]@{ retcode = [int]$r.retcode; status = [string]$r.status; data = $r.data; wording = [string]$r.wording; ms = $sw.ElapsedMilliseconds }
    } catch {
        $sw.Stop()
        return [pscustomobject]@{ retcode = -1; status = 'error'; data = $null; wording = "http: $($_.Exception.Message)"; ms = $sw.ElapsedMilliseconds }
    }
}

# Empty data on a query is a field-write-back bug (C side returned nothing).
function Is-EmptyData($data) {
    if ($null -eq $data) { return $true }
    if ($data -is [string] -and $data.Trim() -eq '') { return $true }
    if ($data -is [System.Collections.ICollection] -and $data.Count -eq 0) { return $true }
    return $false
}

# Query actions must return real (non-empty) data: empty = FAIL. Execution
# actions (send/set/add/delete/move/upload/...) legitimately answer empty/null on
# success. Request-queue queries are excluded because an empty queue is a valid
# result here (no pending requests exist), not a bug.
$Query = @(
    'get_msg','get_forward_msg','get_group_msg_history','get_private_msg_history',
    'get_friend_list','get_group_list','get_group_member_list','get_group_member_info',
    'get_friends_with_category','get_group_info','get_group_detail_info',
    'get_group_shut_list','get_group_honor_info','_get_group_notice',
    'get_group_root_files','get_group_files_by_folder','get_group_file_url','get_private_file_url',
    'get_qzone_msg_list','get_qzone_msg_detail','get_qzone_profile','get_cookies',
    'fetch_custom_face','fetch_custom_face_detail'
)
function Is-Query([string]$Name) { return $Query -contains $Name }

# Verdict of one call: a query needs retcode 0 + non-empty data; an execution
# action needs only retcode 0 (empty data is its normal success shape).
function Call-And-Result([string]$Name, [string]$Category, [hashtable]$Params, [string]$Note = '') {
    if ($null -eq $Params) {
        Add-Result $Name $Category 'NEED-MANUAL' 0 0 $Note
        return $null
    }
    $r = Invoke-OneBot $Name $Params $Name
    $w = $r.wording
    if ($r.retcode -eq 0) {
        $v = 'PASS'
        if ((Is-Query $Name) -and (Is-EmptyData $r.data)) { $v = 'FAIL(empty data)' }
    }
    elseif ($r.retcode -eq -1) { $v = 'FAIL' }
    elseif ($w -match '不支持|not supported|unsupported|disabled|未实现|not implemented') { $v = 'UNIMPLEMENTED' }
    else { $v = "FAIL($($r.retcode))" }
    Add-Result $Name $Category $v $r.retcode $r.ms ($Note + (if ($w -and $v -ne 'PASS') { " | $w" } else { '' }))
    return $r
}

# Verdict for an inline (non-Call-And-Result) query call: same empty-data rule.
function QueryVerdict([string]$Name, $r) {
    if ($r.retcode -eq 0) {
        if ((Is-Query $Name) -and (Is-EmptyData $r.data)) { return 'FAIL(empty data)' }
        return 'PASS'
    }
    return "FAIL($($r.retcode))"
}

# ---- deep key search: pull a real id out of an arbitrary qzone/raw payload ----
function Find-Key($obj, [string]$key) {
    if ($null -eq $obj) { return $null }
    if ($obj -is [System.Collections.IDictionary]) {
        foreach ($k in $obj.Keys) {
            if ($k -eq $key) { return $obj[$k] }
            $hit = Find-Key $obj[$k] $key
            if ($null -ne $hit) { return $hit }
        }
    } elseif ($obj -is [System.Collections.IEnumerable] -and $obj -isnot [string]) {
        foreach ($item in $obj) {
            $hit = Find-Key $item $key
            if ($null -ne $hit) { return $hit }
        }
    }
    return $null
}

# ---- stability sampler (30s interval -> CSV; >2GB leak, process gone = crash) ----
if ($Monitor -gt 0) {
    $csv = $Csv
    if (-not $csv) { $csv = Join-Path (Split-Path -Parent $MyInvocation.MyCommand.Path) ("stability-{0}.csv" -f (Get-Date -Format 'yyyyMMdd-HHmmss')) }
    "timestamp,pid,alive,workingSetMB,handleCount,threadCount" | Set-Content -Path $csv -Encoding UTF8
    $deadline = (Get-Date).AddMinutes($Monitor)
    Write-Output "[MONITOR] sampling every 30s for $Monitor min -> $csv"
    while ((Get-Date) -lt $deadline) {
        $qq = Get-Process -Name 'QQ' -ErrorAction SilentlyContinue | Sort-Object WorkingSet64 -Descending | Select-Object -First 1
        $ts = Get-Date -Format 'yyyy-MM-dd HH:mm:ss'
        if (-not $qq) {
            Add-Content -Path $csv -Value "$ts,,0,,," -Encoding UTF8
            Write-Output "[MONITOR] $ts QQ process gone -> CRASH"
            break
        }
        $mb = [math]::Round($qq.WorkingSet64 / 1MB)
        $th = 0
        try { $th = $qq.Threads.Count } catch { $th = 0 }
        Add-Content -Path $csv -Value ("{0},{1},1,{2},{3},{4}" -f $ts, $qq.Id, $mb, $qq.HandleCount, $th) -Encoding UTF8
        $flag = ''
        if ($qq.WorkingSet64 -gt 2147483648) { $flag = ' >2GB LEAK' }
        Write-Output ("[MONITOR] {0} WS={1}MB H={2} T={3}{4}" -f $ts, $mb, $qq.HandleCount, $th, $flag)
        Start-Sleep -Seconds 30
    }
    Write-Output "[MONITOR] done. CSV: $csv"
    return
}

Write-Output "===== acceptance start (Base=$Base Group=$Group Target=$Target) ====="

if (-not $Group -or -not $Target) {
    Write-Output "usage: .\acceptance.ps1 -Group <group_id> -Target <user_id> [-Monitor N] [-MediaDir dir]"
    exit 1
}

# resolve self uin live from the cookie string (uin=o<digits>), never from config.
try {
    $ck = (Invoke-OneBot 'get_cookies' @{}).data.cookies
    if ($ck -and "$ck" -match 'uin=o(\d+)') { $SelfUin = $Matches[1] }
} catch { }
if (-not $SelfUin) { Write-Output "[WARN] self uin not resolved from get_cookies; self-dependent actions degrade" }

# ---- temp media files (generate real image/file; voice/video need real assets) ----
$tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("bf-accept-" + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $tmp -Force | Out-Null
# 1x1 transparent PNG
$pngB64 = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII='
[System.IO.File]::WriteAllBytes((Join-Path $tmp 'img.png'), [Convert]::FromBase64String($pngB64))
[System.IO.File]::WriteAllText((Join-Path $tmp 'file.txt'), "breezeflow acceptance file $(Get-Date -Format o)")
$imgPath = Join-Path $tmp 'img.png'
$filePath = Join-Path $tmp 'file.txt'
$voicePath = $null; $videoPath = $null
if ($MediaDir -and (Test-Path $MediaDir)) {
    if (Test-Path (Join-Path $MediaDir 'image.png')) { $imgPath = Join-Path $MediaDir 'image.png' }
    if (Test-Path (Join-Path $MediaDir 'file.txt'))  { $filePath = Join-Path $MediaDir 'file.txt' }
    if (Test-Path (Join-Path $MediaDir 'voice.amr')) { $voicePath = Join-Path $MediaDir 'voice.amr' }
    if (Test-Path (Join-Path $MediaDir 'voice.silk')) { $voicePath = Join-Path $MediaDir 'voice.silk' }
    if (Test-Path (Join-Path $MediaDir 'video.mp4')) { $videoPath = Join-Path $MediaDir 'video.mp4' }
}

# ---- harvest real ids from read actions (never fabricate) ----
$cat = @{}   # live category table from bf_list_actions
try {
    $catalog = (Invoke-OneBot 'bf_list_actions' @{}).data.actions
    foreach ($a in $catalog) { $cat[[string]$a.name] = [string]$a.category }
} catch { }

$friends = (Invoke-OneBot 'get_friend_list' @{}).data
$groups  = (Invoke-OneBot 'get_group_list' @{}).data
$members = (Invoke-OneBot 'get_group_member_list' @{ group_id = [long]$Group }).data
$ginfo   = (Invoke-OneBot 'get_group_info' @{ group_id = [long]$Group }).data

$friend = $null; $selfMember = $null; $targetMember = $null; $groupName = ''
if ($friends) { $friend = $friends | Where-Object { "$($_.user_id)" -eq $Target } | Select-Object -First 1 }
if ($members) {
    $selfMember   = $members | Where-Object { "$($_.user_id)" -eq $SelfUin } | Select-Object -First 1
    $targetMember = $members | Where-Object { "$($_.user_id)" -eq $Target } | Select-Object -First 1
}
if ($ginfo -and $ginfo.group_name) { $groupName = [string]$ginfo.group_name }
if (-not $groupName -and $groups) {
    $g = $groups | Where-Object { "$($_.group_id)" -eq $Group } | Select-Object -First 1
    if ($g) { $groupName = [string]$g.group_name }
}
if ($selfMember -and $selfMember.nickname) { $SelfNick = [string]$selfMember.nickname }

# ---- G (part): event dedup via WS - send 1 group text, count message events ----
function Test-EventDedup {
    $mark = "dedup-$([DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds())"
    $sent = Invoke-OneBot 'send_group_msg' @{ group_id = [long]$Group; message = $mark }
    $events = [System.Collections.Generic.List[string]]::new()
    try {
        $ws = [System.Net.WebSockets.ClientWebSocket]::new()
        $ct = [System.Threading.CancellationToken]::None
        $ws.ConnectAsync([Uri]$Ws, $ct).Wait(5000) | Out-Null
        $deadline = (Get-Date).AddSeconds(5)
        while ((Get-Date) -lt $deadline) {
            $buf = New-Object byte[] 65536
            $seg = [ArraySegment[byte]]::new($buf)
            try {
                $r = $ws.ReceiveAsync($seg, $ct).GetAwaiter().GetResult()
                if ($r.MessageType -eq [System.Net.WebSockets.WebSocketMessageType]::Close) { break }
                $events.Add([System.Text.Encoding]::UTF8.GetString($buf, 0, $r.Count))
            } catch { break }
        }
        $ws.Dispose()
    } catch { }
    $matches = $events | ForEach-Object {
        try { $j = $_ | ConvertFrom-Json } catch { return }
        if ($j.post_type -eq 'message' -and "$($j.group_id)" -eq $Group -and ("$($j.raw_message)" -match $mark -or "$($j.message)" -match $mark)) { $j }
    }
    $n = @($matches).Count
    $verdict = if ($n -eq 1) { 'PASS' } elseif ($n -gt 1) { 'FAIL' } else { 'FAIL' }
    Add-Result 'event_dedup' '回归' $verdict 0 0 ("group send produced $n message event(s); expected exactly 1")
}

# ================= batch A: message chain =================
Write-Output "----- A: 消息链路 -----"
$msg = @{}
foreach ($kind in @('text','image','record','video','file')) {
    $seg = $null
    switch ($kind) {
        'text'   { $seg = @{ type = 'text'; data = @{ text = "bf验收$kind $(Get-Date -Format HHmmss)" } } }
        'image'  { $seg = @{ type = 'image'; data = @{ file = $imgPath } } }
        'record' { if ($voicePath) { $seg = @{ type = 'record'; data = @{ file = $voicePath } } } }
        'video'  { if ($videoPath) { $seg = @{ type = 'video'; data = @{ file = $videoPath } } } }
        'file'   { $seg = @{ type = 'file'; data = @{ file = $filePath; name = '验收.txt' } } }
    }
    $msg[$kind] = $seg
}

# send_group_msg across media kinds; keep the text message_id for get_msg/delete_msg
$lastGroupMsgId = $null
foreach ($kind in @('text','image','record','video','file')) {
    $seg = $msg[$kind]
    if ($null -eq $seg) {
        Add-Result "send_group_msg[$kind]" '消息' 'NEED-MANUAL' 0 0 "no real $kind asset (drop voice.amr/video.mp4 into -MediaDir)"
        continue
    }
    $r = Invoke-OneBot 'send_group_msg' @{ group_id = [long]$Group; message = @($seg) }
    if ($r.retcode -eq 0) { $lastGroupMsgId = $r.data.message_id }
    $v = if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }
    Add-Result "send_group_msg[$kind]" '消息' $v $r.retcode $r.ms $r.wording
}

# send_private_msg to target
foreach ($kind in @('text','image','record','video','file')) {
    $seg = $msg[$kind]
    if ($null -eq $seg) {
        Add-Result "send_private_msg[$kind]" '消息' 'NEED-MANUAL' 0 0 "no real $kind asset"
        continue
    }
    $r = Invoke-OneBot 'send_private_msg' @{ user_id = [long]$Target; message = @($seg) }
    $v = if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }
    Add-Result "send_private_msg[$kind]" '消息' $v $r.retcode $r.ms $r.wording
}

# send_msg (auto-route to group)
$r = Invoke-OneBot 'send_msg' @{ message_type = 'group'; group_id = [long]$Group; message = @($msg['text']) }
$v = if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }
Add-Result 'send_msg' '消息' $v $r.retcode $r.ms $r.wording

# get_msg on the last group message id
if ($null -ne $lastGroupMsgId) {
    $r = Invoke-OneBot 'get_msg' @{ message_id = [int]$lastGroupMsgId }
    $v = QueryVerdict 'get_msg' $r
    Add-Result 'get_msg' '消息' $v $r.retcode $r.ms $r.wording
} else {
    Add-Result 'get_msg' '消息' 'NEED-MANUAL' 0 0 'no group text send produced a message_id'
}

# history must return non-empty messages with non-empty content (a real group chat
# that was just sent into cannot legitimately come back empty).
function History-Check([string]$Name, [hashtable]$Params) {
    $r = Invoke-OneBot $Name $Params $Name
    $v = "FAIL($($r.retcode))"
    if ($r.retcode -eq 0) {
        $msgs = @($r.data.messages)
        if ($msgs.Count -eq 0) { $v = 'FAIL(empty data)' }
        else {
            $hasContent = $false
            foreach ($m in $msgs) { if ("$($m.raw_message)" -ne '' -or "$($m.message)" -ne '') { $hasContent = $true; break } }
            $v = if ($hasContent) { 'PASS' } else { 'FAIL(empty message content)' }
        }
    }
    Add-Result $Name '消息' $v $r.retcode $r.ms $r.wording
    return $r
}
History-Check 'get_group_msg_history' @{ group_id = [long]$Group; count = 10 } | Out-Null
History-Check 'get_private_msg_history' @{ user_id = [long]$Target; count = 10 } | Out-Null

# forward: send self-authored nodes then read one back (needs a real self uin+nick)
$nodes = $null
if ($SelfUin -and $SelfNick) {
    $nodes = @(@{ type = 'node'; data = @{ user_id = [long]$SelfUin; nickname = $SelfNick; content = @(@{ type='text'; data=@{ text='验收合并转发' } }) } })
}
if ($nodes) {
    $fr = Invoke-OneBot 'send_group_forward_msg' @{ group_id = [long]$Group; messages = $nodes }
    $fv = if ($fr.retcode -eq 0) { 'PASS' } else { "FAIL($($fr.retcode))" }
    Add-Result 'send_group_forward_msg' '消息' $fv $fr.retcode $fr.ms $fr.wording
    $fp = Invoke-OneBot 'send_private_forward_msg' @{ user_id = [long]$Target; messages = $nodes }
    $fv2 = if ($fp.retcode -eq 0) { 'PASS' } else { "FAIL($($fp.retcode))" }
    Add-Result 'send_private_forward_msg' '消息' $fv2 $fp.retcode $fp.ms $fp.wording
} else {
    Add-Result 'send_group_forward_msg' '消息' 'NEED-MANUAL' 0 0 'no real self uin/nick resolved'
    Add-Result 'send_private_forward_msg' '消息' 'NEED-MANUAL' 0 0 'no real self uin/nick resolved'
}
if ($nodes -and $fr.retcode -eq 0 -and $fr.data.message_id) {
    $r = Invoke-OneBot 'get_forward_msg' @{ message_id = [int]$fr.data.message_id }
    $v = QueryVerdict 'get_forward_msg' $r
    Add-Result 'get_forward_msg' '消息' $v $r.retcode $r.ms $r.wording
} else {
    Add-Result 'get_forward_msg' '消息' 'NEED-MANUAL' 0 0 'no forward send produced a message_id'
}

# private file url: needs a real file id from a sent private file (get_msg -> segment file)
$privFileId = $null
if ($fp.retcode -eq 0 -and $fp.data.message_id) { }
$lastPriv = Invoke-OneBot 'send_private_msg' @{ user_id = [long]$Target; message = @($msg['file']) }
if ($lastPriv.retcode -eq 0 -and $lastPriv.data.message_id) {
    $gm = Invoke-OneBot 'get_msg' @{ message_id = [int]$lastPriv.data.message_id }
    $fileSeg = Find-Key $gm.data 'file'
    if ($fileSeg -and "$fileSeg" -match '\.') { $privFileId = [string]$fileSeg }
}
if ($privFileId) {
    Call-And-Result 'get_private_file_url' '消息' @{ file_id = $privFileId } | Out-Null
} else {
    Add-Result 'get_private_file_url' '消息' 'NEED-MANUAL' 0 0 'could not harvest a real private file id'
}

# delete_msg (recall the last group text) then verify
if ($null -ne $lastGroupMsgId) {
    $r = Invoke-OneBot 'delete_msg' @{ message_id = [int]$lastGroupMsgId }
    $v = if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }
    Add-Result 'delete_msg' '消息' $v $r.retcode $r.ms $r.wording
} else {
    Add-Result 'delete_msg' '消息' 'NEED-MANUAL' 0 0 'no group text send produced a message_id'
}

# ================= batch B: group management =================
Write-Output "----- B: 群管理 -----"
$origCard = if ($targetMember -and $targetMember.card) { [string]$targetMember.card } else { '' }
$newCard = "验收名片$(Get-Date -Format HHmmss)"
$r = Invoke-OneBot 'set_group_card' @{ group_id = [long]$Group; user_id = [long]$Target; card = $newCard }
Add-Result 'set_group_card' '群管理' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording
if ($r.retcode -eq 0 -and $origCard -ne $newCard) { Invoke-OneBot 'set_group_card' @{ group_id = [long]$Group; user_id = [long]$Target; card = $origCard } | Out-Null }

$origName = $groupName
$newName = "验收群名$(Get-Date -Format HHmmss)"
$r = Invoke-OneBot 'set_group_name' @{ group_id = [long]$Group; group_name = $newName }
Add-Result 'set_group_name' '群管理' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording
if ($r.retcode -eq 0 -and $origName -and $origName -ne $newName) { Invoke-OneBot 'set_group_name' @{ group_id = [long]$Group; group_name = $origName } | Out-Null }

$r = Invoke-OneBot 'set_group_ban' @{ group_id = [long]$Group; user_id = [long]$Target; duration = 120 }
Add-Result 'set_group_ban' '群管理' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording

$r = Invoke-OneBot 'set_group_whole_ban' @{ group_id = [long]$Group; enable = $true }
Add-Result 'set_group_whole_ban[on]' '群管理' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording
if ($r.retcode -eq 0) { Invoke-OneBot 'set_group_whole_ban' @{ group_id = [long]$Group; enable = $false } | Out-Null }

# set_group_admin: one of add/remove (spec: 二选一). Add target as admin, no restore.
$r = Invoke-OneBot 'set_group_admin' @{ group_id = [long]$Group; user_id = [long]$Target; enable = $true }
Add-Result 'set_group_admin' '群管理' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording

Call-And-Result 'get_group_shut_list' '群管理' @{ group_id = [long]$Group } | Out-Null
Call-And-Result 'get_group_honor_info' '群管理' @{ group_id = [long]$Group; type = 'all' } | Out-Null

# ================= batch C: group files =================
Write-Output "----- C: 群文件 -----"
$folderId = $null; $uploadedFileId = $null
$r = Invoke-OneBot 'create_group_file_folder' @{ group_id = [long]$Group; name = "验收目录$(Get-Date -Format HHmmss)"; parent_id = '/' }
Add-Result 'create_group_file_folder' '群文件' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording
$folderId = Find-Key $r.data 'folder_id'
if (-not $folderId) { $folderId = Find-Key $r.data 'id' }

Call-And-Result 'get_group_root_files' '群文件' @{ group_id = [long]$Group } | Out-Null

if ($folderId) {
    Call-And-Result 'get_group_files_by_folder' '群文件' @{ group_id = [long]$Group; folder_id = [string]$folderId } | Out-Null
} else {
    Add-Result 'get_group_files_by_folder' '群文件' 'NEED-MANUAL' 0 0 'no folder_id harvested from root/created folder'
}

$r = Invoke-OneBot 'upload_group_file' @{ group_id = [long]$Group; file = $filePath; name = '验收.txt' }
Add-Result 'upload_group_file' '群文件' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording
$uploadedFileId = Find-Key $r.data 'file_id'

if ($uploadedFileId) {
    Call-And-Result 'get_group_file_url' '消息' @{ group_id = [long]$Group; file_id = [string]$uploadedFileId } | Out-Null
    if ($folderId) {
        Call-And-Result 'move_group_file' '群文件' @{ group_id = [long]$Group; file_id = [string]$uploadedFileId; target_folder_id = [string]$folderId } | Out-Null
    } else {
        Add-Result 'move_group_file' '群文件' 'NEED-MANUAL' 0 0 'no folder_id to move into'
    }
} else {
    Add-Result 'get_group_file_url' '消息' 'NEED-MANUAL' 0 0 'upload_group_file returned no file_id'
    Add-Result 'move_group_file' '群文件' 'NEED-MANUAL' 0 0 'upload_group_file returned no file_id'
}

# ================= batch D: group notice + custom face =================
Write-Output "----- D: 群公告+表情 -----"
$r = Invoke-OneBot '_send_group_notice' @{ group_id = [long]$Group; content = "验收公告 $(Get-Date -Format HHmmss)" }
Add-Result '_send_group_notice' '群公告' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording
Call-And-Result '_get_group_notice' '群公告' @{ group_id = [long]$Group } | Out-Null

# custom face: verify add really uploads (count grows) and move really promotes
# (face lands at index 0), not just retcode 0.
$fr0 = Invoke-OneBot 'fetch_custom_face' @{ count = 1000 }
$countBefore = @($fr0.data).Count
Add-Result 'fetch_custom_face' '表情' (QueryVerdict 'fetch_custom_face' $fr0) $fr0.retcode $fr0.ms $fr0.wording

$faceId = $null
$ra = Invoke-OneBot 'add_custom_face' @{ file = $imgPath; name = '验收表情' }
if ($ra.retcode -eq 0) {
    $fr1 = Invoke-OneBot 'fetch_custom_face' @{ count = 1000 }
    $countAfter = @($fr1.data).Count
    if ($countAfter -gt $countBefore -and $countAfter -gt 0) {
        $faceId = [string]$fr1.data[0].face_id
        Add-Result 'add_custom_face' '表情' 'PASS' $ra.retcode $ra.ms ("count $countBefore -> $countAfter")
    } else {
        Add-Result 'add_custom_face' '表情' 'FAIL(no face added)' $ra.retcode $ra.ms "count stayed $countBefore"
    }
} else {
    Add-Result 'add_custom_face' '表情' "FAIL($($ra.retcode))" $ra.retcode $ra.ms $ra.wording
}

if ($faceId) {
    $r = Invoke-OneBot 'modify_custom_face' @{ face_id = $faceId; name = '验收表情2' }
    Add-Result 'modify_custom_face' '表情' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording

    $rm = Invoke-OneBot 'move_custom_face_to_front' @{ face_id = $faceId }
    if ($rm.retcode -eq 0) {
        $fr2 = Invoke-OneBot 'fetch_custom_face' @{ count = 1000 }
        $firstId = if (@($fr2.data).Count -gt 0) { [string]$fr2.data[0].face_id } else { '' }
        if ($firstId -eq $faceId) { Add-Result 'move_custom_face_to_front' '表情' 'PASS' $rm.retcode $rm.ms 'face is at index 0' }
        else { Add-Result 'move_custom_face_to_front' '表情' 'FAIL(not at front)' $rm.retcode $rm.ms "first=$firstId" }
    } else {
        Add-Result 'move_custom_face_to_front' '表情' "FAIL($($rm.retcode))" $rm.retcode $rm.ms $rm.wording
    }

    $r = Invoke-OneBot 'send_custom_face' @{ face_id = $faceId; group_id = [long]$Group }
    Add-Result 'send_custom_face' '表情' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording
    $r = Invoke-OneBot 'fetch_custom_face_detail' @{ face_id = $faceId }
    Add-Result 'fetch_custom_face_detail' '表情' (QueryVerdict 'fetch_custom_face_detail' $r) $r.retcode $r.ms $r.wording
    $r = Invoke-OneBot 'delete_custom_face' @{ face_id = $faceId }
    Add-Result 'delete_custom_face' '表情' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording
} else {
    foreach ($n in @('modify_custom_face','move_custom_face_to_front','send_custom_face','fetch_custom_face_detail','delete_custom_face')) {
        Add-Result $n '表情' 'NEED-MANUAL' 0 0 'no real face_id harvested (add_custom_face did not add a face)'
    }
}

# ================= batch E: account + friend =================
Write-Output "----- E: 账号好友 -----"
Call-And-Result 'get_friend_list' '账号' @{} | Out-Null
Call-And-Result 'get_group_list' '账号' @{} | Out-Null
Call-And-Result 'get_group_member_list' '账号' @{ group_id = [long]$Group } | Out-Null
Call-And-Result 'get_group_member_info' '账号' @{ group_id = [long]$Group; user_id = [long]$Target } | Out-Null
Call-And-Result 'get_friends_with_category' '好友' @{} | Out-Null

$origRemark = if ($friend -and $friend.remark) { [string]$friend.remark } else { '' }
$newRemark = "验收备注$(Get-Date -Format HHmmss)"
$r = Invoke-OneBot 'set_friend_remark' @{ user_id = [long]$Target; remark = $newRemark }
Add-Result 'set_friend_remark' '好友' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording
if ($r.retcode -eq 0 -and $origRemark -ne $newRemark) { Invoke-OneBot 'set_friend_remark' @{ user_id = [long]$Target; remark = $origRemark } | Out-Null }

Call-And-Result 'send_like' '用户' @{ user_id = [long]$Target; times = 1 } | Out-Null

# set_qq_profile: change nickname then restore (nickname read exists via member list)
$origNick = if ($selfMember -and $selfMember.nickname) { [string]$selfMember.nickname } else { $SelfNick }
$r = Invoke-OneBot 'set_qq_profile' @{ nickname = "验收昵称$(Get-Date -Format HHmmss)" }
Add-Result 'set_qq_profile' '账号' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording
if ($r.retcode -eq 0 -and $origNick) { Invoke-OneBot 'set_qq_profile' @{ nickname = $origNick } | Out-Null }

# set_qq_avatar: changes the real avatar; auto-restore needs the original image -> manual
Add-Result 'set_qq_avatar' '账号' 'NEED-MANUAL' 0 0 'changes real account avatar; restore must be manual (no avatar read action)'

$r = Invoke-OneBot 'set_online_status' @{ status = 10 }
Add-Result 'set_online_status' '账号' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording

$r = Invoke-OneBot 'set_input_status' @{ group_id = [long]$Group; event_type = 1 }
Add-Result 'set_input_status' '账号' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording

$r = Invoke-OneBot 'set_self_longnick' @{ longnick = 'bf验收签名' }
Add-Result 'set_self_longnick' '账号' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording
if ($r.retcode -eq 0) { Invoke-OneBot 'set_self_longnick' @{ longnick = '' } | Out-Null }

# ================= batch F: QZone =================
Write-Output "----- F: QQ空间 -----"
Call-And-Result 'get_cookies' 'QQ空间' @{} | Out-Null
Call-And-Result 'get_qzone_profile' 'QQ空间' @{} | Out-Null
Call-And-Result 'get_qzone_msg_list' 'QQ空间' @{} | Out-Null

$r = Invoke-OneBot 'send_qzone_msg' @{ content = "bf验收说说 $(Get-Date -Format HHmmss)"; ugc_right = 64 }
Add-Result 'send_qzone_msg' 'QQ空间' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording
$tid = Find-Key $r.data 'tid'
if (-not $tid) { $tid = Find-Key $r.data 'cellid' }

$r = Invoke-OneBot 'upload_qzone_image' @{ file = $imgPath }
Add-Result 'upload_qzone_image' 'QQ空间' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording
$richval = Find-Key $r.data 'richval'
if (-not $richval) { $richval = Find-Key $r.data 'pic_id' }

if ($richval) {
    $r = Invoke-OneBot 'send_qzone_msg_full' @{ content = "bf验收带图说说 $(Get-Date -Format HHmmss)"; ugc_right = 64; richvals = @([string]$richval) }
    Add-Result 'send_qzone_msg_full' 'QQ空间' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording
} else {
    Add-Result 'send_qzone_msg_full' 'QQ空间' 'NEED-MANUAL' 0 0 'upload_qzone_image returned no richval'
}

if ($tid -and $SelfUin) {
    Call-And-Result 'get_qzone_msg_detail' 'QQ空间' @{ tid = [string]$tid } | Out-Null
    Call-And-Result 'set_qzone_like' 'QQ空间' @{ target_uin = $SelfUin; tid = [string]$tid; like = $true } | Out-Null
    Call-And-Result 'set_qzone_msg_right' 'QQ空间' @{ tid = [string]$tid; ugc_right = 1 } | Out-Null
    $r = Invoke-OneBot 'comment_qzone' @{ host_uin = $SelfUin; tid = [string]$tid; content = 'bf验收评论' }
    Add-Result 'comment_qzone' 'QQ空间' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording
    # reply needs a real comment_id/comment_uin from the detail response
    $det = (Invoke-OneBot 'get_qzone_msg_detail' @{ tid = [string]$tid }).data
    $cid = Find-Key $det 'comment_id'; if (-not $cid) { $cid = Find-Key $det 'id' }
    $cu  = Find-Key $det 'uin'; if (-not $cu) { $cu = Find-Key $det 'comment_uin' }
    if ($cid -and $cu) {
        $r = Invoke-OneBot 'reply_qzone_comment' @{ host_uin = $SelfUin; tid = [string]$tid; content = 'bf验收回复'; comment_id = [string]$cid; comment_uin = [string]$cu }
        Add-Result 'reply_qzone_comment' 'QQ空间' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording
    } else {
        Add-Result 'reply_qzone_comment' 'QQ空间' 'NEED-MANUAL' 0 0 'no comment_id/comment_uin harvested from detail'
    }
    $r = Invoke-OneBot 'delete_qzone_msg' @{ tid = [string]$tid }
    Add-Result 'delete_qzone_msg' 'QQ空间' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording
} else {
    foreach ($n in @('get_qzone_msg_detail','set_qzone_like','set_qzone_msg_right','comment_qzone','reply_qzone_comment','delete_qzone_msg')) {
        Add-Result $n 'QQ空间' 'NEED-MANUAL' 0 0 'send_qzone_msg returned no tid, or self uin unresolved'
    }
}

# ================= batch H: group info / request queue =================
Write-Output "----- H: 群信息/申请队列 -----"
Call-And-Result 'get_group_info' '群信息' @{ group_id = [long]$Group } | Out-Null
Call-And-Result 'get_group_detail_info' '群信息' @{ group_id = [long]$Group } | Out-Null
Call-And-Result 'get_group_system_msg' '申请队列' @{ status = 'all'; count = 20 } | Out-Null
Call-And-Result 'get_doubt_friends_add_request' '申请队列' @{ count = 20 } | Out-Null

# upload_private_file (group-file category, private direction)
$r = Invoke-OneBot 'upload_private_file' @{ user_id = [long]$Target; file = $filePath; name = '验收.txt' }
Add-Result 'upload_private_file' '群文件' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording

# ================= batch G: inject + dedup (dedup already ran; inject here) =================
Write-Output "----- G: 注入与回归 -----"
if ($SelfUin) {
    $r = Invoke-OneBot 'inject_message' @{ user_id = [long]$SelfUin; group_id = [long]$Group; nickname = $SelfNick; message = @(@{ type='text'; data=@{ text="bf注入 $(Get-Date -Format HHmmss)" } }) }
    Add-Result 'inject_message' '调试' (if ($r.retcode -eq 0) { 'PASS' } else { "FAIL($($r.retcode))" }) $r.retcode $r.ms $r.wording
} else {
    Add-Result 'inject_message' '调试' 'NEED-MANUAL' 0 0 'no real self uin resolved'
}
Test-EventDedup

# ================= identity checks (separate acceptance item) =================
Write-Output "===== 身份信息校验 ====="
$selfNickOut  = if ($selfMember) { [string]$selfMember.nickname } else { '' }
$selfCardOut  = if ($selfMember) { [string]$selfMember.card } else { '' }
$friendNick   = if ($friend) { [string]$friend.nickname } else { '' }
$friendRemark = if ($friend) { [string]$friend.remark } else { '' }
$memberNick   = if ($targetMember) { [string]$targetMember.nickname } else { '' }
$memberCard   = if ($targetMember) { [string]$targetMember.card } else { '' }

function Chk([string]$Tag, [bool]$Ok, [string]$Detail) {
    $v = if ($Ok) { 'PASS' } else { 'FAIL' }
    Write-Output ("[{0}] {1}: {2}" -f $Tag, $v, $Detail)
}
Chk 'NICK-self'   ($selfNickOut -and $selfNickOut.Trim()) ("self nickname='$selfNickOut' card='$selfCardOut'")
Chk 'NICK-friend' ($friendNick -and $friendNick.Trim()) ("friend nickname='$friendNick' remark='$friendRemark'")
Chk 'NICK-member' ($memberNick -and $memberNick.Trim()) ("member nickname='$memberNick' card='$memberCard'")
$groupNameOk = ($groupName -and $groupName.Trim() -and "$groupName" -ne $Group)
Chk 'GROUPNAME'   $groupNameOk "group_name='$groupName'"

# avatar: only surfaced by honor items in the OneBot surface; verify fetchable URLs when present
$honor = (Invoke-OneBot 'get_group_honor_info' @{ group_id = [long]$Group; type = 'all' }).data
$avatars = [System.Collections.Generic.List[string]]::new()
if ($honor) {
    foreach ($listName in @('current_talkative','talkative_list','performer_list','legend_list','strong_newbie_list','emotion_list')) {
        $items = $honor.$listName
        if ($items -is [array]) { foreach ($it in $items) { if ($it.avatar) { $avatars.Add([string]$it.avatar) } } }
        elseif ($items -and $items.avatar) { $avatars.Add([string]$items.avatar) }
    }
}
if ($avatars.Count -gt 0) {
    $okCount = 0
    foreach ($u in $avatars | Select-Object -Unique) {
        try { $resp = Invoke-WebRequest -Uri $u -Method Head -TimeoutSec 10 -UseBasicParsing; if ($resp.StatusCode -eq 200) { $okCount++ } } catch { }
    }
    Chk 'AVATAR' ($okCount -gt 0) ("$okCount/$(@($avatars | Select-Object -Unique).Count) honor avatar URLs fetchable")
} else {
    Chk 'AVATAR' $false 'no avatar URL surfaced by any action (honor lists empty; check message event sender)'
}

# ================= summary =================
Write-Output "===== 汇总 ====="
$pass = @($Results | Where-Object { $_.verdict -eq 'PASS' }).Count
$unimpl = @($Results | Where-Object { $_.verdict -eq 'UNIMPLEMENTED' }).Count
$needManual = @($Results | Where-Object { $_.verdict -eq 'NEED-MANUAL' }).Count
$fail = @($Results | Where-Object { $_.verdict -like 'FAIL*' }).Count
$total = $Results.Count
Write-Output ("SKIP={0} 待测={1}  PASS={2}  UNIMPLEMENTED={3}  NEED-MANUAL={4}  FAIL={5}" -f $Skip.Count, $total, $pass, $unimpl, $needManual, $fail)

Write-Output "--- FAIL / UNIMPLEMENTED ---"
$Results | Where-Object { $_.verdict -like 'FAIL*' -or $_.verdict -eq 'UNIMPLEMENTED' } | ForEach-Object {
    Write-Output ("[{0}] {1}: {2} {3}" -f $_.category, $_.name, $_.verdict, $_.note)
}
Write-Output "--- NEED-MANUAL ---"
$Results | Where-Object { $_.verdict -eq 'NEED-MANUAL' } | ForEach-Object {
    Write-Output ("[{0}] {1}: {2}" -f $_.category, $_.name, $_.note)
}
Write-Output "--- 慢操作 (>5s) ---"
$Results | Where-Object { $_.ms -ge 5000 } | Sort-Object ms -Descending | ForEach-Object {
    Write-Output ("[{0}] {1}: {2}ms" -f $_.category, $_.name, $_.ms)
}
Write-Output "--- Top 10 耗时 ---"
$Results | Where-Object { $_.ms -gt 0 } | Sort-Object ms -Descending | Select-Object -First 10 | ForEach-Object {
    Write-Output ("[{0}] {1}: {2}ms {3}" -f $_.category, $_.name, $_.ms, $_.verdict)
}
