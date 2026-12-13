@echo off
setlocal
cd /d "%~dp0"
if not exist "bin\relaypanel.exe" (
  echo Missing bin\relaypanel.exe. See README.md for build instructions.
  pause
  exit /b 1
)
powershell -NoProfile -Command "$ErrorActionPreference='Stop'; if (-not $env:RELAY_ADMIN_PASSWORD) { $secret=Read-Host 'Choose admin password for this session (12+ characters)' -AsSecureString; $env:RELAY_ADMIN_PASSWORD=[System.Net.NetworkCredential]::new('', $secret).Password }; if ($env:RELAY_ADMIN_PASSWORD.Length -lt 12) { throw 'Password must have at least 12 characters' }; Write-Host 'Open http://127.0.0.1:8787 and sign in as admin. Keep this window open.'; & '.\bin\relaypanel.exe'; exit $LASTEXITCODE"
pause
