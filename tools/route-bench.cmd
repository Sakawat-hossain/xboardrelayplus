@echo off
REM Windows wrapper - runs route-bench.sh under Git Bash so it works from cmd.exe.
REM   route-bench.cmd --samples 100 host:port host:port
setlocal

set "BASH=%ProgramFiles%\Git\bin\bash.exe"
if not exist "%BASH%" set "BASH=%ProgramFiles(x86)%\Git\bin\bash.exe"
if not exist "%BASH%" set "BASH=%LOCALAPPDATA%\Programs\Git\bin\bash.exe"

if not exist "%BASH%" (
  echo Git Bash was not found.
  echo Install Git for Windows: https://git-scm.com/download/win
  exit /b 1
)

"%BASH%" "%~dp0route-bench.sh" %*
exit /b %ERRORLEVEL%
