@echo off
setlocal
cd /d "%~dp0"

rem ============================================================
rem  租房管理 · Windows 启动脚本
rem ============================================================
rem  双击本文件即可启动，不要直接双击 rental.exe（那个是后台服务，
rem  双击后窗口一闪而过，看起来像没反应）。
rem
rem  启动后浏览器会自动打开 http://localhost:8910
rem  首次使用先注册，第一个注册的账号就是管理员。
rem  数据存在本目录的 data\ 下，备份这个目录即可迁移。
rem
rem  本文件用 GBK 编码保存（中文 Windows 默认代码页），不要转成 UTF-8，
rem  否则命令行里显示的中文会变成乱码。
rem ============================================================

set "PORT=8910"
set "URL=http://localhost:%PORT%"

echo.
echo   租房管理正在启动，请稍候...
echo   访问地址: %URL%
echo   关闭本窗口即可停止服务。
echo.

rem 延迟 2 秒再开浏览器：等后端把端口监听起来，否则会看到「无法访问」。
start "" /b cmd /c "timeout /t 2 /nobreak >nul & start "" "%URL%" 2>nul"

rental.exe -port %PORT% -data-dir .\data

echo.
echo   服务已停止。如果上面有红色报错，请把窗口内容截图反馈。
pause