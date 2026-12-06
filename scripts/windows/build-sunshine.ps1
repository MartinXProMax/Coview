# Build Sunshine (host side) on Windows with MSYS2 UCRT64. Output: Sunshine\build\sunshine.exe
# Log (readable by Claude): logs\build-sunshine.log
#   powershell -ExecutionPolicy Bypass -File D:\PersonalD\VibeCoding\Coview\scripts\windows\build-sunshine.ps1 [-Proxy http://127.0.0.1:7890]
# The first configure downloads deps from GitHub (CPM packages, FFmpeg build-deps); pass -Proxy if GitHub is slow.

param([string]$Proxy)
$ErrorActionPreference = 'Stop'
# Tray is off: CoView owns the UI, and the static-Qt tray needs extra MSYS2 packages (libtiff etc.).
if ($Proxy) { $env:http_proxy = $Proxy; $env:https_proxy = $Proxy }  # git and cmake inside MSYS2 honor these
$Root = Resolve-Path (Join-Path $PSScriptRoot '..\..')
New-Item -ItemType Directory -Force -Path "$Root\logs" | Out-Null

$env:MSYSTEM = 'UCRT64'
$env:CHERE_INVOKING = '1'        # keep bash in the current directory
$env:MSYS2_PATH_TYPE = 'inherit' # lets cmake find the native Windows npm

Push-Location "$Root\Sunshine"
try {
    & C:\msys64\usr\bin\bash.exe -lc 'set -o pipefail; { cmake -B build -G Ninja -S . -DCMAKE_BUILD_TYPE=RelWithDebInfo -DBUILD_DOCS=OFF -DBUILD_TESTS=OFF -DSUNSHINE_ENABLE_TRAY=OFF && ninja -C build; } 2>&1 | tee ../logs/build-sunshine.log'
    $code = $LASTEXITCODE
} finally {
    Pop-Location
}
if ($code -eq 0) { Write-Host 'Sunshine build OK: Sunshine\build\sunshine.exe' -ForegroundColor Green }
else { Write-Host "Sunshine build FAILED (exit $code). Log: logs\build-sunshine.log" -ForegroundColor Red }
exit $code
