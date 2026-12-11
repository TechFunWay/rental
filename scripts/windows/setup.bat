@echo off
setlocal
cd /d "%~dp0"
rental.exe setup
if errorlevel 1 pause
