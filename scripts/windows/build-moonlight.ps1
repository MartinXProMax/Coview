# Build moonlight-qt (viewer side) on Windows with MSVC + Qt, using the repo's own CI script.
# Output: moonlight-qt\build\deploy-x64-release\Moonlight.exe
# Log (readable by Claude): logs\build-moonlight.log
#   powershell -ExecutionPolicy Bypass -File D:\PersonalD\VibeCoding\Coview\scripts\windows\build-moonlight.ps1

$ErrorActionPreference = 'Stop'
$Root = Resolve-Path (Join-Path $PSScriptRoot '..\..')
$QtBin = 'C:\Qt\6.12.1\msvc2022_64\bin'
New-Item -ItemType Directory -Force -Path "$Root\logs" | Out-Null

if (-not (Test-Path "$QtBin\qmake.exe")) { throw "Qt not found at $QtBin. Run setup-toolchain.ps1 first." }
$env:Path = "$QtBin;$env:ProgramFiles\7-Zip;$env:Path"

Push-Location "$Root\moonlight-qt"
try {
    cmd /c "scripts\build-arch.bat Release x64 2>&1" | Tee-Object -FilePath "$Root\logs\build-moonlight.log"
    $code = $LASTEXITCODE
} finally {
    Pop-Location
}
if ($code -eq 0) { Write-Host 'moonlight-qt build OK: moonlight-qt\build\deploy-x64-release\Moonlight.exe' -ForegroundColor Green }
else { Write-Host "moonlight-qt build FAILED (exit $code). Log: logs\build-moonlight.log" -ForegroundColor Red }
exit $code
