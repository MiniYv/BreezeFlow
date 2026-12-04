param(
    [Parameter(Position = 0)]
    [string]$Target = 'all'
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

$env:GOCACHE = Join-Path $root '.build\gocache'
$env:GOMODCACHE = Join-Path $root '.build\gomod'
$env:GOFLAGS = '-mod=mod'
if (-not $env:GOPROXY) { $env:GOPROXY = 'https://goproxy.cn,direct' }
$env:TMP = Join-Path $root '.build\tmp'
$env:TEMP = $env:TMP
New-Item -ItemType Directory -Force -Path $env:GOCACHE, $env:GOMODCACHE, $env:TMP | Out-Null

function Invoke-Step([string]$name, [scriptblock]$body) {
    Write-Host "==> $name" -ForegroundColor Cyan
    & $body
    if ($LASTEXITCODE -ne 0) {
        Write-Host "FAILED: $name (exit $LASTEXITCODE)" -ForegroundColor Red
        exit $LASTEXITCODE
    }
    Write-Host "ok: $name" -ForegroundColor Green
}

$steps = @{
    'build'             = { go build -o BreezeFlow.exe ./cmd/obrtd }
    'vet'               = { go vet ./... }
    'test'              = { go test ./... }
    'check-arch'        = { go run ./scripts/check_arch.go . }
    'check-layout'      = { go run ./scripts/check_layout.go . }
    'check-sdk-isolation' = { go run ./scripts/check_sdk.go . }
    'e2e-fake'          = { go test ./internal/manager -run TestEndToEnd -v -count=1 }
    'test-ui-headless'  = { go test ./internal/uiapi -v -count=1 }
    'soak'              = { go test ./internal/manager -run TestSoak -timeout 180s -count=1 }
    'race'              = { go test -race ./... }
    'clean'             = { go clean }
}

if ($Target -eq 'all') {
    foreach ($t in 'build', 'vet', 'test', 'check-arch', 'check-layout', 'check-sdk-isolation', 'e2e-fake', 'test-ui-headless') {
        Invoke-Step $t $steps[$t]
    }
    Write-Host 'ALL GATES GREEN' -ForegroundColor Green
    exit 0
}

if (-not $steps.ContainsKey($Target)) {
    Write-Host "unknown target: $Target" -ForegroundColor Red
    Write-Host ("known: " + (($steps.Keys | Sort-Object) -join ', '))
    exit 2
}
Invoke-Step $Target $steps[$Target]
