@echo off
rem Starts Traffic Studio with the settings in .env (see installation-guide.md).
rem Start XACT first. Arguments are passed on, so "start.bat backup -o DIR"
rem runs a backup with the same settings.
setlocal
cd /d "%~dp0"
if not exist .env (
    echo .env not found; run install.bat first
    exit /b 1
)
set "TRAFFIC_ENV_FILE=%~dp0.env"
traffic-studio.exe %*
