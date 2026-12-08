# Turns on cgo with MSYS2 UCRT64's gcc and the libraries build-voice-libs.ps1 made, so CoView builds
# with voice chat; without them it still builds, without voice. build.ps1 and build-installer.ps1
# use it; dot-source it to run go by hand with voice:
#   . .\scripts\windows\voice-env.ps1
#   cd coview; go test ./...

$VoiceRoot = Resolve-Path (Join-Path $PSScriptRoot '..\..')
$VoiceLibs = Join-Path $VoiceRoot 'dist\voice-libs'
if (Test-Path "$VoiceLibs\lib\pkgconfig\webrtc-audio-processing-1.pc") {
    $env:CGO_ENABLED = '1'
    $env:CC = 'C:\msys64\ucrt64\bin\gcc.exe'
    $env:CXX = 'C:\msys64\ucrt64\bin\g++.exe'
    $env:PKG_CONFIG = 'C:\msys64\ucrt64\bin\pkg-config.exe'
    $env:PKG_CONFIG_PATH = "$VoiceLibs\lib\pkgconfig;C:\msys64\ucrt64\lib\pkgconfig"
    if (($env:Path -split ';') -notcontains 'C:\msys64\ucrt64\bin') { $env:Path = "C:\msys64\ucrt64\bin;$env:Path" }
    Write-Host "Voice: on (cgo, $VoiceLibs)" -ForegroundColor Green
} else {
    $env:CGO_ENABLED = '0'
    Write-Warning "No $VoiceLibs, so this CoView has no voice chat: run build-voice-libs.ps1 once"
}
