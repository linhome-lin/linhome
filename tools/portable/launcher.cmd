@echo off
rem Linhome portable launcher: run launcher.ps1 beside this file with Windows
rem PowerShell 5.1. All paths resolve from this file's own folder, so the
rem portable directory can be copied or renamed and still work.
setlocal
set "LINHOME_LAUNCHER_PS1=%~dp0launcher.ps1"
if not exist "%LINHOME_LAUNCHER_PS1%" (
  echo linhome-portable: ERROR: launcher.ps1 is missing next to %~nx0 1>&2
  exit /b 4
)
powershell.exe -NoProfile -ExecutionPolicy Bypass -File "%LINHOME_LAUNCHER_PS1%" %*
exit /b %errorlevel%
