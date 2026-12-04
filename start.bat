@echo off
setlocal
title BreezeFlow
rem Windows 10 legacy cmd: keep console output plain ASCII without ANSI escapes.
set "OBRT_PLAIN_CONSOLE=1"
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
if not exist "%~dp0obrt.json" (
  echo config not found at obrt.json
  pause
  exit /b 1
)

echo ============================================
echo  BreezeFlow - protocol interop runtime
echo  WebUI: http://127.0.0.1:9420
echo ============================================
echo.

rem Defaults first, operator arguments last so they win.
"%BIN%" -config "%~dp0obrt.json" -log-level info %*

pause