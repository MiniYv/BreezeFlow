@echo off
setlocal
title BreezeFlow
rem obrtd enables VT colors when the console supports them and falls back safely otherwise.
cd /d "%~dp0"

rem One entry point, same layout as the Linux side: the binary lives in bin\ and
rem the build output is only a fallback for a dev checkout.
set "BIN=%~dp0bin\obrtd.exe"
if not exist "%BIN%" set "BIN=%~dp0build\obrtd.exe"
if not exist "%BIN%" (
  echo obrtd.exe not found in bin\ or build\
  echo build it first: scripts\build
  pause
  exit /b 1
)
rem Config lives in config\obrt.json. No existence gate: on first start the
rem daemon migrates a legacy root obrt.json or generates the config files.
if not exist "%~dp0config" mkdir "%~dp0config"

echo ============================================
echo  BreezeFlow - protocol interop runtime
echo  WebUI: http://127.0.0.1:9420
echo ============================================
echo.

rem Defaults first, operator arguments last so they win.
"%BIN%" -config "%~dp0config\obrt.json" -log-level info %*

pause