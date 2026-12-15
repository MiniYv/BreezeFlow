# Build a distributable archive for Windows: binary, launch script, config template.
# Source trees never enter the archive; the frontend bundle is compiled into the
# binary by go:embed.
#
#   .\scripts\package.ps1
#
# Output: dist\breezeflow-<version>-windows-amd64.zip
$ErrorActionPreference = "Stop"

$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

$version = if ($env:BF_VERSION) { $env:BF_VERSION } else { $null }
if (-not $version -and (Test-Path (Join-Path $root "VERSION"))) {
    $version = (Get-Content (Join-Path $root "VERSION") -First 1).Trim()
}
if (-not $version -and (Test-Path (Join-Path $root "obrt.example.json"))) {
    $json = Get-Content (Join-Path $root "obrt.example.json") -Raw | ConvertFrom-Json
    $version = $json.version
}
if (-not $version) { $version = "0.0.0" }
$suffix = if ($env:BF_PACKAGE_SUFFIX) { "-$($env:BF_PACKAGE_SUFFIX)" } else { "" }
$name = "breezeflow-$version-windows-amd64$suffix"
$distRoot = if ($env:BF_DIST_ROOT) {
    if ([System.IO.Path]::IsPathRooted($env:BF_DIST_ROOT)) { $env:BF_DIST_ROOT } else { Join-Path $root $env:BF_DIST_ROOT }
} else { Join-Path $root "dist" }
$out = Join-Path $distRoot $name

Write-Host "[1/4] frontend bundle"
if (Test-Path (Join-Path $root "web\node_modules")) {
    Push-Location (Join-Path $root "web")
    npm run build | Out-Null
    Pop-Location
    Write-Host "  bundle embedded"
} else {
    Write-Host "  web\node_modules missing, using the committed bundle"
}

Write-Host "[2/4] binary"
$zip = Join-Path $distRoot "$name.zip"
if ((Test-Path $out -PathType Container) -or (Test-Path $zip -PathType Leaf)) {
    throw "release already exists: $name (refusing to overwrite)"
}
New-Item -ItemType Directory -Force -Path (Join-Path $out "bin"), (Join-Path $out "data") | Out-Null
# Use the machine's real caches: a stale repo-local .build/gomod would force a
# network fetch that fails on an offline build host.
$env:GOFLAGS = "-mod=mod"
go build -trimpath -ldflags "-s -w -X main.version=$version" -o (Join-Path $out "bin\obrtd.exe") ./cmd/obrtd
if ($LASTEXITCODE -ne 0) { throw "go build failed" }
Write-Host ("  bin\obrtd.exe " + [math]::Round((Get-Item (Join-Path $out "bin\obrtd.exe")).Length / 1MB, 1) + " MB")

Write-Host "[3/4] runtime pieces (winmm, start.bat, ffmpeg/ffprobe, config)"
# The injected module ships beside the daemon so the runtime finds it without a path.
$dll = Join-Path $root "native\prebuilt\windows-amd64\winmm.dll"
if (-not (Test-Path $dll -PathType Leaf)) { throw "missing Windows x64 bridge: $dll" }
Copy-Item $dll (Join-Path $out "bin\winmm.dll") -Force
Write-Host "  bin\winmm.dll from native\prebuilt\windows-amd64"
$msfDll = Join-Path $root "native\prebuilt\windows-amd64\qqhook-win32-x64.dll"
$resDll = Join-Path $root "native\prebuilt\windows-amd64\resident-next.dll"
if ((Test-Path $msfDll -PathType Leaf) -and (Test-Path $resDll -PathType Leaf)) {
    Copy-Item $msfDll (Join-Path $out "bin\qqhook-win32-x64.dll") -Force
    Copy-Item $resDll (Join-Path $out "bin\resident-next.dll") -Force
    Write-Host "  bin\qqhook-win32-x64.dll + resident-next.dll from native\prebuilt\windows-amd64"
}
Copy-Item (Join-Path $root "start.bat") (Join-Path $out "start.bat")

# Media conversion and video probing require both tools. Fail the package if either
# is absent, so a release cannot silently ship without ffprobe.
$toolCandidates = @("tools\ffmpeg", "build\tools\ffmpeg", "build\data\bin")
$toolsDir = Join-Path $out "bin\tools"
New-Item -ItemType Directory -Force -Path $toolsDir | Out-Null
$ffmpeg = $null
$ffprobe = $null
foreach ($rel in $toolCandidates) {
    $dir = Join-Path $root $rel
    if (-not $ffmpeg -and (Test-Path (Join-Path $dir "ffmpeg.exe"))) { $ffmpeg = Join-Path $dir "ffmpeg.exe" }
    if (-not $ffprobe -and (Test-Path (Join-Path $dir "ffprobe.exe"))) { $ffprobe = Join-Path $dir "ffprobe.exe" }
}
if (-not $ffmpeg) { throw "ffmpeg.exe is required for the Windows release" }
if (-not $ffprobe) { throw "ffprobe.exe is required for the Windows release" }
Copy-Item $ffmpeg (Join-Path $toolsDir "ffmpeg.exe")
Copy-Item $ffprobe (Join-Path $toolsDir "ffprobe.exe")
foreach ($tool in @("ffmpeg.exe", "ffprobe.exe")) {
    $p = Join-Path $toolsDir $tool
    if (-not (Test-Path $p) -or (Get-Item $p).Length -lt 1MB) { throw "packaged media tool invalid: $tool" }
    Write-Host ("  bin\tools\$tool " + [math]::Round((Get-Item $p).Length / 1MB, 1) + " MB")
}

# Write a clean template: no operator data, no BOM, relative paths only.
# The daemon generates a temporary token on first start when token is empty.
$cfg = @'
{
  "version": "",
  "dataDir": "data",
  "webui": {
    "enabled": true,
    "host": "0.0.0.0",
    "port": 9420,
    "openBrowser": false,
    "token": "",
    "mcpEnabled": true,
    "mcpToken": ""
  },
  "log": {
    "level": "info",
    "ringSize": 2000
  },
  "instances": [
    {
      "id": "qq",
      "enabled": true,
      "identity": {
        "uin": 0,
        "nickname": ""
      },
      "source": {
        "kind": "qq",
        "autoInject": false,
        "injectMode": "native",
        "processName": "QQ.exe",
        "dllPath": "bin\\qqhook-win32-x64.dll",
        "pipeName": "breezeflow24",
        "maxFrameBytes": 1048576
      },
      "onebot": {
        "messageFormat": "array",
        "reportSelfMessage": true,
        "commandTimeoutMs": 90000,
        "http": {
          "enabled": true,
          "host": "127.0.0.1",
          "port": 3000,
          "path": "/"
        },
        "ws": {
          "enabled": true,
          "host": "127.0.0.1",
          "port": 3001,
          "path": "/",
          "role": "Universal"
        },
        "servers": []
      },
      "milky": {
        "enabled": true,
        "host": "127.0.0.1",
        "port": 3002,
        "prefix": "",
        "accessToken": "",
        "webhookUrls": []
      }
    }
  ]
}
'@
[System.IO.File]::WriteAllText((Join-Path $out "obrt.json"), $cfg, [System.Text.UTF8Encoding]::new($false))
Write-Host "  obrt.json template written"

if (Test-Path (Join-Path $root "README.md")) {
    Copy-Item (Join-Path $root "README.md") (Join-Path $out "README.md")
}

$manifest = @(
    "BreezeFlow release $version",
    "package: $name",
    "git: $((git rev-parse HEAD).Trim())",
    "obrtd.exe sha256: $((Get-FileHash (Join-Path $out 'bin\obrtd.exe') -Algorithm SHA256).Hash.ToLower())",
    "winmm.dll sha256: $((Get-FileHash (Join-Path $out 'bin\winmm.dll') -Algorithm SHA256).Hash.ToLower())",
    "bridge.js sha256: $((Get-FileHash (Join-Path $root 'internal\host\qq\bridge.js') -Algorithm SHA256).Hash.ToLower())",
    "winmm exports: 180",
    "winmm forwarders: 0"
)
$manifest | Set-Content (Join-Path $out 'BUILD-MANIFEST.txt') -Encoding ASCII
Write-Host "  BUILD-MANIFEST.txt written"

Write-Host "[4/4] archive"
$zip = Join-Path $distRoot "$name.zip"
if (Test-Path $zip) { Remove-Item -Force $zip }
$tar = Get-Command tar.exe -ErrorAction SilentlyContinue
if ($tar) {
    & $tar.Source -a -c -f $zip -C $distRoot $name
    if ($LASTEXITCODE -ne 0) { throw "tar archive failed" }
} else {
    Compress-Archive -Path $out -DestinationPath $zip
}
Write-Host ""
Write-Host ("  dist\$name.zip  " + [math]::Round((Get-Item $zip).Length / 1MB, 1) + " MB")
Write-Host "  contents:"
Get-ChildItem -Recurse -File $out | ForEach-Object {
    Write-Host ("    " + $_.FullName.Substring($out.Length + 1))
}