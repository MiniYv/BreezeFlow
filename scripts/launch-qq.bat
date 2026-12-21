@echo off
rem launch-qq.bat - thin Windows wrapper around launch-qq.ps1.
rem Usage: launch-qq.bat [-qq <uin>] [-dry-run]
setlocal EnableExtensions
set "PS_ARGS="

:parse
if "%~1"=="" goto run
if /i "%~1"=="-qq" (
  if "%~2"=="" (echo missing value for -qq & exit /b 2)
  set "PS_ARGS=%PS_ARGS% -qq %~2"
  shift & shift & goto parse
)
if /i "%~1"=="--qq" (
  if "%~2"=="" (echo missing value for --qq & exit /b 2)
  set "PS_ARGS=%PS_ARGS% -qq %~2"
  shift & shift & goto parse
)
if /i "%~1"=="-dry-run" (set "PS_ARGS=%PS_ARGS% -dry-run" & shift & goto parse)
if /i "%~1"=="--dry-run" (set "PS_ARGS=%PS_ARGS% -dry-run" & shift & goto parse)
if /i "%~1"=="-WhatIf" (set "PS_ARGS=%PS_ARGS% -WhatIf" & shift & goto parse)
if /i "%~1"=="--whatif" (set "PS_ARGS=%PS_ARGS% -WhatIf" & shift & goto parse)
if /i "%~1"=="-h" goto help
if /i "%~1"=="--help" goto help
echo unknown argument: %~1 >&2
exit /b 2

:run
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0launch-qq.ps1" %PS_ARGS%
exit /b %ERRORLEVEL%

:help
echo Usage: launch-qq.bat [-qq ^<uin^>] [-dry-run]
exit /b 0
