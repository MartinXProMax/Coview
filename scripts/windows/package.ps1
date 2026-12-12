# Make the portable CoView folder and a zip to send to a friend. Output: dist\CoView\ and dist\CoView-<time>.zip
#   .\build zip     (builds CoView.exe, and Sunshine, Moonlight and the voice libraries if missing, first)
# CoView.exe comes from coview\CoView.exe. -NoZip only stages Sunshine and Moonlight in dist\CoView,
# which build-installer.ps1 takes them from; it needs no CoView.exe.
param([switch]$NoZip)

$ErrorActionPreference = 'Stop'
$Root = Resolve-Path (Join-Path $PSScriptRoot '..\..')
$Out = Join-Path $Root 'dist\CoView'
$Zip = Join-Path $Root ('dist\CoView-{0}.zip' -f (Get-Date -Format 'yyyyMMdd-HHmm'))
$Strip = 'C:\msys64\ucrt64\bin\strip.exe'
$Sunshine = "$Root\Sunshine\build\sunshine.exe"
$Viewer = "$Root\moonlight-qt\build\deploy-x64-release"

$need = @($Sunshine, "$Viewer\Moonlight.exe")
if (-not $NoZip) { $need += "$Root\coview\CoView.exe" }
foreach ($f in $need) {
    if (-not (Test-Path $f)) { throw "Missing $f - build it first (.\build zip builds what is missing)" }
}

Write-Host '[1/4] Clean dist\CoView'
if (Test-Path $Out) { Remove-Item -Recurse -Force $Out }
New-Item -ItemType Directory -Force -Path "$Out\host\assets", "$Out\viewer" | Out-Null
if (-not $NoZip) {
    Copy-Item "$Root\coview\CoView.exe" $Out
    Copy-Item -LiteralPath "$PSScriptRoot\licenses\Sound-Effects-CREDITS.txt" -Destination $Out
}
Copy-Item "$PSScriptRoot\package-readme.txt" "$Out\README.txt"

# Sunshine links everything statically (it imports only Windows DLLs); stripping drops ~400 MB of debug info.
Write-Host '[2/4] Host: strip sunshine.exe and copy assets'
if (Test-Path $Strip) {
    & $Strip -s -o "$Out\host\sunshine.exe" $Sunshine
    if ($LASTEXITCODE -ne 0) { throw 'strip failed' }
} else {
    Write-Host "  $Strip not found, copying unstripped (large)" -ForegroundColor Yellow
    Copy-Item $Sunshine "$Out\host"
}
# build\assets\shaders is a junction into the source tree; copy the real folder instead.
Get-ChildItem "$Root\Sunshine\build\assets\*" -Exclude shaders | Copy-Item -Destination "$Out\host\assets" -Recurse
Copy-Item "$Root\Sunshine\src_assets\windows\assets\shaders" "$Out\host\assets" -Recurse

# The windeployqt folder already carries Qt, FFmpeg, SDL and the VC++ runtime DLLs.
Write-Host '[3/4] Viewer: copy the Moonlight folder'
Copy-Item "$Viewer\*" "$Out\viewer" -Recurse
Remove-Item "$Out\viewer\*.ini", "$Out\viewer\*.log" -ErrorAction SilentlyContinue  # settings/logs from local runs

if ($NoZip) { return }
Write-Host '[4/4] Zip (takes a minute)'
Compress-Archive -Path $Out -DestinationPath $Zip -CompressionLevel Optimal

$mb = { param($p) '{0:N0} MB' -f ((Get-ChildItem $p -Recurse -File | Measure-Object Length -Sum).Sum / 1MB) }
Write-Host "Done: $Out ($(& $mb $Out))" -ForegroundColor Green
Write-Host "      $Zip ($('{0:N0} MB' -f ((Get-Item $Zip).Length / 1MB)))" -ForegroundColor Green
