@echo off
rem Builds CoView on Windows: .\build [step ...]   (.\build help lists the steps; see scripts\windows\build.ps1)
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0scripts\windows\build.ps1" %*
exit /b %ERRORLEVEL%
