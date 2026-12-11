@echo off
setlocal
cd /d "%~dp0"

rem 首次运行进入交互式 setup；以后按保存的配置后台启动。
if exist "rental.config.json" (
  rental.exe start --open
) else (
  rental.exe setup
)

if errorlevel 1 (
  echo.
  echo 启动失败，请把上面的错误截图反馈。
  pause
)
