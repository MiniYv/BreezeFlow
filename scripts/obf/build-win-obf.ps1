# Build one obfuscated Windows DLL variant through the TIGRESS pipeline.
# Usage: pwsh -File scripts\obf\build-win-obf.ps1 -Tag v19 -VirtExtra det_napi_call
# Requires TIGRESS_HOME (Tigress directory) and perl on PATH.
param(
    [Parameter(Mandatory=$true)][string]$Tag,
    [string[]]$VirtExtra = @(),
    [string]$InputFile = "build\obf\stage\win\breeze-v8.c",
    [string]$Env = 'x86_64:Windows:Gcc:4.6',
    # Default pipeline: TIGRESS's bundled Windows+Gcc model (which assumes
    # 8-byte long, like LP64) + widen_long.py afterwards to map long to
    # long long, giving the 8-byte semantics that model assumed on Windows.
    [string]$JsonMachine = '',
    [switch]$NoBaseVirt,
    [switch]$OldModel,
    [switch]$NoNotRewrite,
    [switch]$WrapInit,
    [switch]$SkipBuild
)
$ErrorActionPreference = 'Stop'
# This script lives in scripts/obf, so the repo root is two levels up.
$root = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
Set-Location $root

$stage = 'build\obf\stage\win'
$raw = Join-Path $stage "win.obf-$Tag.c"
$clean = Join-Path $stage "win.obf-$Tag.clean.c"
$crypt = Join-Path $stage "win.obf-$Tag-crypt.c"
$dll = Join-Path $stage "winmm-$Tag.dll"

$flatten = @(
 'logline','bf_run_ctors','bf_is_main_qq','widen_to_utf8','n8_push_slot','n8_push','ring_push_slot','utf8_trim_chunk',
 'ring_push','hex_val','hex_decode','extract_id','send_napi_report','evt_push','evt_take','bf_pre','is_event_cb',
 'capture_event','capture_outgoing','grab_msgservice','capture_registration','det_session_cb','n_js_run','bf_try_extract_uin',
 'bf_goq_offer_handshake','bf_run_global_script','bf_global_is_function','bf_goq_offer_scripts','bf_ensure_cleanup_hook',
 'bf_goq_offer_napi','goq_thread','bf_pin','bf_unpin','bf_take_exc_text','goq_evt_push','goq_native_cb','bf_env_cleanup_cb',
 'bf_flush_microtasks','hb_uv_cb','bf_register_heartbeat','bf_bridge_drain','det_napi_undef','det_napi_str','hook_iat',
 'install_napi_channel','n_js_queue_is_stale','serve_njs_queue','serve_njs_result','serve_events','serve_pipe','pipe_thread',
 'bf_mkdirs','init_thread','det_napi_call','det_napi_get_named','det_create_function','det_define_class'
)
$baseVirt = @('hex_val','hex_decode','hb_uv_cb','ring_push_slot','utf8_trim_chunk','widen_to_utf8')
$tailVirt = @('n_js_clear_exception','n_js_unstick')
if ($NoBaseVirt) { $virt = @($VirtExtra) } else { $virt = @($baseVirt + $VirtExtra + $tailVirt) }
"virt count=$($virt.Count): $($virt -join ',')"

if (-not $env:TIGRESS_HOME) { throw 'TIGRESS_HOME must point at the Tigress directory' }
$tigress = Join-Path $env:TIGRESS_HOME 'tigress.bat'
$inPath = (Resolve-Path $InputFile).Path
$outPath = Join-Path (Get-Location) $raw

# TIGRESS Virtualize chokes on LNot of pointer types; rewrite !x to (x == 0)
# in a generated copy (same basename so postprocess LOC filtering keeps code).
if (-not $NoNotRewrite) {
    $genDir = Join-Path $stage 'gen'
    New-Item -ItemType Directory -Force -Path $genDir | Out-Null
    Copy-Item (Join-Path $stage 'bf_win_stub.h') (Join-Path $genDir 'bf_win_stub.h') -Force
    $genSrc = Join-Path $genDir 'breeze-v8.c'
    python scripts\obf\not_to_eq.py $inPath $genSrc
    if ($LASTEXITCODE -ne 0 -or -not (Test-Path $genSrc)) { throw "not_to_eq failed" }
    $inPath = (Resolve-Path $genSrc).Path
}

$targs = @(
    "--Environment=$Env",
    "--Transform=InitEntropy", "--Functions=main", "--InitEntropyKinds=vars",
    "--Transform=InitOpaque", "--Functions=main", "--InitOpaqueStructs=list,array,env",
    "--Transform=Flatten", "--Functions=$($flatten -join ',')",
    "--Transform=Virtualize", "--Functions=$($virt -join ',')",
    "--out=$outPath", $inPath
)
$t0 = Get-Date
if ($JsonMachine) {
    # Direct cilly call with a custom machine model (bypasses tigress.bat).
    $cilly = Join-Path $env:TIGRESS_HOME 'Cygwin-x86_64\cilly'
    $env:OCAMLFIND_CONF = Join-Path $env:TIGRESS_HOME 'Cygwin-x86_64\findlib.conf'
    $perl = (Get-Command perl.exe).Source
    $jm = (Resolve-Path $JsonMachine).Path
    $cargs = @($cilly, '--dont-compile', "--jsonmachine=$jm", '--doTigress') + $targs
    $proc = Start-Process -FilePath $perl -ArgumentList $cargs -NoNewWindow -PassThru -RedirectStandardOutput "$raw.out" -RedirectStandardError "$raw.err"
} else {
    $proc = Start-Process -FilePath 'cmd.exe' -ArgumentList (@('/c', "`"$tigress`"") + $targs) -NoNewWindow -PassThru -RedirectStandardOutput "$raw.out" -RedirectStandardError "$raw.err"
}
if (-not $proc.WaitForExit(300000)) { $proc.Kill(); throw "tigress timeout" }
"tigress exit=$($proc.ExitCode) elapsed=$([int]((Get-Date)-$t0).TotalSeconds)s raw=$((Get-Item $raw -ErrorAction SilentlyContinue).Length)"
if ($proc.ExitCode -ne 0 -or -not (Test-Path $raw) -or (Get-Item $raw).Length -eq 0) {
    Get-Content "$raw.err" -ErrorAction SilentlyContinue | Select-Object -Last 5
    throw "tigress failed"
}
if ($SkipBuild) { return }

python build\obf\postprocess.py $raw native\qqhook\breeze-v8.c win $clean
if ($LASTEXITCODE -ne 0) { throw "postprocess failed" }
if (-not (Test-Path $clean) -or (Get-Item $clean).Length -eq 0) { throw "postprocess empty" }

# A virtualized init_thread cannot call bf_tigress_init from inside its own
# VM (the bytecode tables are not filled yet); move the call to a plain wrapper.
if ($WrapInit) {
    $wrap = Join-Path $stage "win.obf-$Tag.wrap.c"
    python scripts\obf\init_wrap.py $clean $wrap
    if ($LASTEXITCODE -ne 0 -or -not (Test-Path $wrap)) { throw "init_wrap failed" }
    $clean = $wrap
}

# TIGRESS's Windows+Gcc machine model assumes LP64 (sizeof(long)==8) while the
# clang/zig Windows target is LLP64. Widen long to long long so generated VM
# state, casts and bytecode literals stay 64-bit; otherwise pointer formals are
# truncated to 32 bits and virtualized functions crash.
$wide = Join-Path $stage "win.obf-$Tag.wide.c"
python scripts\obf\widen_long.py $clean $wide
if ($LASTEXITCODE -ne 0 -or -not (Test-Path $wide)) { throw "widen_long failed" }

python .work\strcrypt_final.py $wide $crypt
if ($LASTEXITCODE -ne 0) { throw "strcrypt failed" }
if (-not (Test-Path $crypt) -or (Get-Item $crypt).Length -eq 0) { throw "strcrypt empty" }

# string scan on the crypted source: forbidden plaintext literals must be gone
$forbidden = 'breezeflow24','napi_call_function','BF_GOQ_SO','BF_V8_DIR','QQNT.dll','CreateRemoteThread','VirtualProtect'
$hits = @()
foreach ($f in $forbidden) {
    $n = (Select-String -Path $crypt -Pattern ([regex]::Escape($f)) -SimpleMatch -AllMatches -ErrorAction SilentlyContinue | Measure-Object).Count
    if ($n -gt 0) { $hits += "$f=$n" }
}
"string scan: $(if($hits.Count){$hits -join ' '}else{'clean'})"

pwsh -File scripts\build-winmm.ps1 -Source $crypt -Out "build\obf\stage\win\winmm-$Tag.dll" | Select-Object -Last 3
if ($LASTEXITCODE -ne 0) { throw "build-winmm failed" }
"built $dll $((Get-Item $dll).Length) bytes"

