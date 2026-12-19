param(
  [ValidateSet("x64", "arm64", "all")] [string]$Arch = "all",
  [string]$OutDir = "",
  [switch]$VerifyOnly,
  [switch]$Test
)

$ErrorActionPreference = "Stop"
$msfRoot = $PSScriptRoot
$repoRoot = Split-Path -Parent (Split-Path -Parent $msfRoot)

function Resolve-LlvmBin {
  if ($env:BF_LLVM_BIN -and (Test-Path -LiteralPath (Join-Path $env:BF_LLVM_BIN "clang-cl.exe"))) {
    return $env:BF_LLVM_BIN
  }
  $cmd = Get-Command clang-cl.exe -ErrorAction SilentlyContinue
  if ($cmd) { return (Split-Path -Parent $cmd.Source) }
  if ($env:ProgramFiles) {
    $pf = Join-Path $env:ProgramFiles "LLVM\bin"
    if (Test-Path -LiteralPath (Join-Path $pf "clang-cl.exe")) { return $pf }
  }
  throw "LLVM clang-cl.exe not found; install LLVM or set BF_LLVM_BIN"
}

if ($Test) {
  $llvm = Resolve-LlvmBin
  $clang = Join-Path $llvm "clang-cl.exe"
  $lld = Join-Path $llvm "lld-link.exe"
  $dlltool = Join-Path $llvm "llvm-dlltool.exe"
  $tmpDir = Join-Path ([IO.Path]::GetTempPath()) ("bf-msf-test-" + [Guid]::NewGuid().ToString("N"))
  New-Item -ItemType Directory -Path $tmpDir -Force | Out-Null
  try {
    $k32Lib = Join-Path $tmpDir "k32.lib"
    & $dlltool -m "i386:x86-64" -d (Join-Path $msfRoot "platform\msf_win.def") -l $k32Lib
    if ($LASTEXITCODE -ne 0) { throw "llvm-dlltool failed for msf_win.def" }

    $testFlags = @(
      "/nologo", "/c", "/std:c11", "/O2", "/GS-", "/Gs65536", "/Zl",
      "/D_WIN64", "/DBF_MSF_NO_CRT", "--target=x86_64-pc-windows-msvc",
      "/clang:-ffreestanding", "/clang:-fno-builtin",
      "/I$msfRoot\include", "/I$msfRoot\include\freestanding", "/I$msfRoot\core",
      "/clang:-Wno-unused-function"
    )
    $testSrcs = @(
      "core\crt_mem.c", "core\module_range.c", "core\frame.c", "core\crypto_gate.c",
      "core\json_min.c", "core\mpsc_ring.c", "core\pending_table.c", "core\ipc_server.c",
      "core\trampoline.c", "core\hde64\hde64.c", "core\isa_x64.c", "core\isa_arm64.c",
      "core\msf_dispatch.c", "core\stl_abi.c", "core\discovery.c", "core\ops_legacy.c",
      "core\ops_core.c", "core\recv_hook.c",
      "platform\win_pe.c", "platform\linux_elf.c", "platform\fs_sec_linux.c",
      "tests\test_smoke.c"
    )
    $objs = @()
    foreach ($rel in $testSrcs) {
      $src = Join-Path $msfRoot $rel
      $obj = Join-Path $tmpDir ("t-" + ($rel -replace '[\\/.]', '_') + ".obj")
      $compileArgs = @($testFlags)
      if ($rel -like "*hde64*") { $compileArgs += "/W0" } else { $compileArgs += @("/W3", "/WX") }
      & $clang @compileArgs "/Fo$obj" $src
      if ($LASTEXITCODE -ne 0) { throw "clang-cl test failed: $rel" }
      $objs += $obj
    }
    $exe = Join-Path $tmpDir "bf-msf-smoke.exe"
    & $lld /nologo /machine:x64 /entry:bf_test_win_entry /subsystem:console /nodefaultlib "/out:$exe" @objs $k32Lib
    if ($LASTEXITCODE -ne 0) { throw "lld-link test failed" }
    & $exe
    if ($LASTEXITCODE -ne 0) { throw "bf-msf-smoke.exe failed with exit code $LASTEXITCODE" }
  } finally {
    Remove-Item -LiteralPath $tmpDir -Recurse -Force -ErrorAction SilentlyContinue
  }
  return
}

if ([string]::IsNullOrWhiteSpace($OutDir)) { $OutDir = Join-Path $repoRoot "dist\native\msf" }
if (-not [IO.Path]::IsPathRooted($OutDir)) { $OutDir = Join-Path $repoRoot $OutDir }
New-Item -ItemType Directory -Path $OutDir -Force | Out-Null
$arches = if ($Arch -eq "all") { @("x64", "arm64") } else { @($Arch) }

if (-not $VerifyOnly) {
  $llvm = Resolve-LlvmBin
  $clang = Join-Path $llvm "clang-cl.exe"
  $lld = Join-Path $llvm "lld-link.exe"
  $dlltool = Join-Path $llvm "llvm-dlltool.exe"
  $tmpDir = Join-Path $OutDir ".bf-msf-obj"
  New-Item -ItemType Directory -Path $tmpDir -Force | Out-Null

  $commonCore = @(
    "core\crt_mem.c", "core\module_range.c", "core\frame.c", "core\crypto_gate.c",
    "core\json_min.c", "core\mpsc_ring.c", "core\pending_table.c",
    "core\ipc_server.c", "core\trampoline.c", "core\msf_dispatch.c",
    "core\discovery.c", "core\stl_abi.c", "core\ops_legacy.c",
    "core\ops_core.c", "core\recv_hook.c", "core\lifecycle.c"
  )
  $winPlat = @(
    "platform\entry_win.c", "platform\win_pe.c", "platform\win_os.c",
    "platform\ipc_win.c", "platform\fs_sec_win.c"
  )

  try {
    foreach ($a in $arches) {
      $isArm = ($a -eq "arm64")
      $dtMach = if ($isArm) { "arm64" } else { "i386:x86-64" }
      $target = if ($isArm) { "aarch64-pc-windows-msvc" } else { "x86_64-pc-windows-msvc" }
      $defs = @(
        @{ def = "platform\msf_win.def"; lib = Join-Path $tmpDir "k32-$a.lib" },
        @{ def = "platform\msf_advapi32.def"; lib = Join-Path $tmpDir "adv-$a.lib" },
        @{ def = "platform\msf_bcrypt.def"; lib = Join-Path $tmpDir "bcr-$a.lib" }
      )
      foreach ($d in $defs) {
        & $dlltool -m $dtMach -d (Join-Path $msfRoot $d.def) -l $d.lib
        if ($LASTEXITCODE -ne 0) { throw "llvm-dlltool failed: $($d.def)" }
      }
      $libs = $defs | ForEach-Object { $_.lib }
      $baseFlags = @(
        "/nologo", "/c", "/std:c11", "/O2", "/GS-", "/Gs65536", "/Zl",
        "/D_WIN64", "/DBF_MSF_NO_CRT", "--target=$target",
        "/clang:-ffreestanding", "/clang:-fno-builtin",
        "/I$msfRoot\include", "/I$msfRoot\include\freestanding", "/I$msfRoot\core",
        "/clang:-Wno-unused-function"
      )
      if ($isArm) { $baseFlags += "/D_M_ARM64" }

      $isaFiles = if ($isArm) { @("core\isa_arm64.c") } else { @("core\hde64\hde64.c", "core\isa_x64.c") }
      $bridgeObjs = @()
      foreach ($rel in ($commonCore + $isaFiles + $winPlat)) {
        $src = Join-Path $msfRoot $rel
        if (-not (Test-Path -LiteralPath $src)) { throw "Missing source: $src" }
        $obj = Join-Path $tmpDir ("b-$a-" + ($rel -replace '[\\/.]', '_') + ".obj")
        $compileArgs = @($baseFlags)
        if ($rel -like "*hde64*") { $compileArgs += "/W0" } else { $compileArgs += @("/W3", "/WX") }
        & $clang @compileArgs "/Fo$obj" $src
        if ($LASTEXITCODE -ne 0) { throw "clang-cl failed: $rel ($a)" }
        $bridgeObjs += $obj
      }
      $dllOut = Join-Path $OutDir "bf-msf-bridge-$a.dll"
      & $lld /dll /nologo "/machine:$a" /entry:DllMain /subsystem:windows /nodefaultlib "/out:$dllOut" @bridgeObjs @libs
      if ($LASTEXITCODE -ne 0) { throw "lld-link bridge failed ($a)" }

      $injObjs = @()
      foreach ($rel in @("core\crt_mem.c", "injector\inject_win.c", "platform\fs_sec_win.c")) {
        $src = Join-Path $msfRoot $rel
        $obj = Join-Path $tmpDir ("i-$a-" + ($rel -replace '[\\/.]', '_') + ".obj")
        & $clang @baseFlags /W3 /WX "/Fo$obj" $src
        if ($LASTEXITCODE -ne 0) { throw "clang-cl injector failed: $rel ($a)" }
        $injObjs += $obj
      }
      $exeOut = Join-Path $OutDir "bf-msf-inject-$a.exe"
      & $lld /nologo "/machine:$a" /entry:bf_inject_entry /subsystem:console /nodefaultlib "/out:$exeOut" @injObjs @libs
      if ($LASTEXITCODE -ne 0) { throw "lld-link injector failed ($a)" }

      Remove-Item -LiteralPath ([IO.Path]::ChangeExtension($dllOut, ".lib")), ([IO.Path]::ChangeExtension($dllOut, ".exp")) -Force -ErrorAction SilentlyContinue
      Write-Output "OK:$dllOut"
      Write-Output "OK:$exeOut"
    }
  } finally {
    Remove-Item -LiteralPath $tmpDir -Recurse -Force -ErrorAction SilentlyContinue
  }
}

$artifacts = @()
foreach ($a in $arches) {
  $pairs = @(
    @{ n = "bf-msf-bridge-$a.dll"; k = "bridge" },
    @{ n = "bf-msf-inject-$a.exe"; k = "injector" }
  )
  foreach ($pair in $pairs) {
    $fp = Join-Path $OutDir $pair.n
    if (-not (Test-Path -LiteralPath $fp)) { throw "Missing artifact: $fp" }
    $artifacts += [ordered]@{
      name   = $pair.n
      arch   = $a
      kind   = $pair.k
      size   = (Get-Item -LiteralPath $fp).Length
      sha256 = (Get-FileHash -LiteralPath $fp -Algorithm SHA256).Hash
    }
  }
}
$manifest = [ordered]@{
  schema_version = 1
  platform       = "win32"
  artifacts      = @($artifacts)
}
$manifestPath = Join-Path $OutDir "bf-msf-manifest.json"
$jsonText = ($manifest | ConvertTo-Json -Depth 5) + "`n"
[IO.File]::WriteAllText($manifestPath, $jsonText, [Text.UTF8Encoding]::new($false))
Write-Output "OK:$manifestPath"
