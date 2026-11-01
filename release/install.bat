@echo off
rem Installs or upgrades Traffic Studio in the XACT installation this folder
rem was unpacked into (see installation-guide.md). Safe to run again.
rem Options: -xact DIR when XACT is installed elsewhere.
setlocal
cd /d "%~dp0"
traffic-studio.exe setup %*
set "RESULT=%ERRORLEVEL%"
rem Keep the window open when started by double-clicking.
echo %CMDCMDLINE% | find /i "/c" >nul && pause
exit /b %RESULT%
