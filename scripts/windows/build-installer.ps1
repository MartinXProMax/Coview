# Make the CoView installer: dist\installer\windows-amd64\coview-setup-<version>-amd64.exe
#   .\build installer     (builds Sunshine, Moonlight and the voice libraries first if missing, and tests)
# Run on its own, it needs those built already. The first run downloads MyGo's build tool and NSIS,
# which makes the installer. Settings: coview\mygo.json, coview\installer.nsh.

$ErrorActionPreference = 'Stop'
$Root = Resolve-Path (Join-Path $PSScriptRoot '..\..')
$App = Join-Path $Root 'coview'
$Licenses = Join-Path $Root 'dist\licenses'

# Voice chat needs cgo and its C libraries (build-voice-libs.ps1); mygo builds without cgo unless
# told, and the Go modules listed for their licenses depend on it too. A release always has voice.
. (Join-Path $PSScriptRoot 'voice-env.ps1')
if ($env:CGO_ENABLED -ne '1') { throw 'No voice libraries in dist\voice-libs: run .\build voice-libs (or .\build installer, which does)' }

Write-Host '[1/3] Stage Sunshine and Moonlight in dist\CoView'
& (Join-Path $PSScriptRoot 'package.ps1') -NoZip

Write-Host '[2/3] Icon and license notices'
Push-Location $App
try {
    go run ./winres (Join-Path $Root 'dist\icon.png')  # also rewrites rsrc_windows_amd64.syso, unchanged
    if ($LASTEXITCODE -ne 0) { throw 'drawing the icon failed' }
    # Downloads MyGo first if this PC has not built CoView before (go list -m would give no folder then)
    $MyGo = (go mod download -json github.com/egoist/mygo) -join "`n" | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0 -or -not $MyGo.Dir) { throw 'downloading MyGo failed' }
    $MyGoVersion = $MyGo.Version
    # The Go modules CoView.exe is built from (std packages print empty lines), for their license files
    $GoModules = go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}|{{.Dir}}{{end}}{{end}}' . | Where-Object { $_ } | Sort-Object -Unique
    if ($LASTEXITCODE -ne 0) { throw 'listing the Go modules failed' }
    $GoRoot = go env GOROOT
} finally { Pop-Location }
if (Test-Path $Licenses) { Remove-Item -Recurse -Force $Licenses }
New-Item -ItemType Directory -Force -Path $Licenses | Out-Null
Copy-Item "$PSScriptRoot\installer-notice.txt" "$Licenses\README.txt"
Copy-Item "$Root\LICENSE" "$Licenses\CoView-LICENSE.txt"
Copy-Item "$Root\Sunshine\LICENSE" "$Licenses\Sunshine-LICENSE.txt"
Copy-Item "$Root\moonlight-qt\LICENSE" "$Licenses\Moonlight-LICENSE.txt"
Copy-Item "$PSScriptRoot\licenses\*" $Licenses
# The C libraries voice chat is built from (build-voice-libs.ps1), when this build has it
$VoiceBuild = Join-Path $Root 'dist\voice-libs-build'
if (Test-Path (Join-Path $Root 'dist\voice-libs\lib\pkgconfig\webrtc-audio-processing-1.pc')) {
    Copy-Item "$VoiceBuild\apm\COPYING" "$Licenses\webrtc-audio-processing-LICENSE.txt"
    Copy-Item "$VoiceBuild\apm\webrtc\PATENTS" "$Licenses\webrtc-audio-processing-PATENTS.txt"
    Copy-Item "$VoiceBuild\absl\LICENSE" "$Licenses\abseil-cpp-LICENSE.txt"
    Copy-Item 'C:\msys64\ucrt64\share\licenses\opus\COPYING' "$Licenses\opus-LICENSE.txt"
}
$GoLicenses = New-Item -ItemType Directory -Force -Path (Join-Path $Licenses 'go')
Copy-Item (Join-Path $GoRoot 'LICENSE') "$GoLicenses\Go-LICENSE.txt"
foreach ($m in $GoModules) {
    $path, $dir = $m -split '\|', 2
    $files = Get-ChildItem -LiteralPath $dir -File | Where-Object Name -Match '^(UNLICENSE|LICEN[CS]E|COPYING|NOTICE)'
    if (-not $files) { throw "no license file in the Go module $path" }
    foreach ($f in $files) { Copy-Item $f.FullName (Join-Path $GoLicenses (($path -replace '/', '_') + '-' + $f.Name + '.txt')) }
}

Write-Host "[3/3] mygo build ${MyGoVersion}: compile CoView.exe and make the installer"
# The key that signs updates (mygo keygen), in .update-keys, which git ignores. Without it the installer is
# still made, but no update files: installed copies could not update to this version.
$Key = Join-Path $Root '.update-keys\mygo-update.key'
if (Test-Path $Key) {
    $env:MYGO_UPDATER_PRIVATE_KEY = (Get-Content -Raw $Key).Trim()
} else {
    Write-Warning "No $Key, so no update files: installed copies cannot update to this build"
}
# The app's own .syso (the icon for plain go builds) would replace all of MyGo's resources, the version
# information included, which the installed app reads its name, version and identifier from. MyGo draws
# the icon from dist\icon.png instead.
$Syso = Join-Path $App 'rsrc_windows_amd64.syso'
Move-Item $Syso "$Syso.off" -Force
Push-Location $App
try {
    go run "github.com/egoist/mygo/cmd/mygo@$MyGoVersion" build -platform windows/amd64
    if ($LASTEXITCODE -ne 0) { throw 'mygo build failed' }
} finally {
    Pop-Location
    Move-Item "$Syso.off" $Syso -Force
}
$Setup = Get-ChildItem (Join-Path $Root 'dist\installer\windows-amd64\coview-setup-*.exe') | Sort-Object LastWriteTime | Select-Object -Last 1
Write-Host "Done: $($Setup.FullName) ($('{0:N0} MB' -f ($Setup.Length / 1MB)))" -ForegroundColor Green
# What a release uploads to GitHub (see the README): the installer, the signed update and its manifest
Get-ChildItem (Join-Path (Split-Path $Setup.FullName) '*') -File -Include *.tar.gz, *.delta, update-*.json |
    ForEach-Object { Write-Host "  update file: $($_.Name)" }
