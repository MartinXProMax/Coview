# Builds the C libraries CoView's voice chat links in, once, into dist\voice-libs:
#   abseil-cpp 20230125.1 and webrtc-audio-processing 1.3 (echo cancelling, noise suppression,
#   gain, speech detection), static, with MSYS2 UCRT64's gcc. Opus comes from MSYS2 itself.
# Needs the toolchain (.\build setup) first. Safe to re-run: what is built already is skipped.
#   .\build voice-libs     (.\build installer runs it when the libraries are missing)
# From then on .\build, .\build test and .\build installer build CoView with voice (voice-env.ps1).

$ErrorActionPreference = 'Stop'
$Root = Resolve-Path (Join-Path $PSScriptRoot '..\..')
$Msys = 'C:\msys64'
$Prefix = Join-Path $Root 'dist\voice-libs'
$Work = Join-Path $Root 'dist\voice-libs-build'
$Log = Join-Path $Root 'logs\build-voice-libs.log'

New-Item -ItemType Directory -Force -Path "$Root\logs", $Work | Out-Null
if (Test-Path "$Prefix\lib\pkgconfig\webrtc-audio-processing-1.pc") {
    Write-Host "OK   voice libraries already in $Prefix" -ForegroundColor Green
    return
}
Remove-Item $Log -ErrorAction SilentlyContinue
$env:MSYSTEM = 'UCRT64'
$env:CHERE_INVOKING = '1'
$bash = "$Msys\usr\bin\bash.exe"
# D:/x/y: what MSYS2's bash and its native cmake, meson and pkg-config all take
$p = $Prefix -replace '\\', '/'
$w = $Work -replace '\\', '/'
$l = $Log -replace '\\', '/'
# bash writes the log itself (tee): a PowerShell transcript misses what native programs print
$pkgs = 'cmake ninja meson pkgconf opus gcc' -split ' ' | ForEach-Object { "mingw-w64-ucrt-x86_64-$_" }
& $bash -lc "set -o pipefail; pacman -S --needed --noconfirm $($pkgs -join ' ') git curl tar xz 2>&1 | tee -a '$l'"
if ($LASTEXITCODE -ne 0) { throw "pacman failed (exit $LASTEXITCODE), see logs\build-voice-libs.log" }

$script = @"
set -euo pipefail
cd '$w'
export PKG_CONFIG_PATH='$p/lib/pkgconfig'

if [ ! -f '$p/lib/pkgconfig/absl_base.pc' ]; then
  echo '==>  abseil-cpp'
  rm -rf absl absl-build
  git clone -q --depth 1 -b 20230125.1 https://github.com/abseil/abseil-cpp.git absl
  cmake -S absl -B absl-build -G Ninja -DCMAKE_BUILD_TYPE=Release -DCMAKE_INSTALL_PREFIX='$p' \
    -DCMAKE_CXX_STANDARD=17 -DABSL_PROPAGATE_CXX_STD=ON -DBUILD_SHARED_LIBS=OFF -DABSL_BUILD_TESTING=OFF
  cmake --build absl-build
  cmake --install absl-build
fi

echo '==>  webrtc-audio-processing 1.3'
rm -rf apm apm-build
mkdir apm
curl -fsSL https://freedesktop.org/software/pulseaudio/webrtc-audio-processing/webrtc-audio-processing-1.3.tar.xz | tar xJ -C apm --strip-components=1
# Two headers use int64_t without including it (Debian's file_wrapper- and task_queue_base-include-stdint patches)
sed -i '1i #include <stdint.h>' apm/webrtc/rtc_base/system/file_wrapper.h apm/webrtc/api/task_queue/task_queue_base.h
# It undefines __STRICT_ANSI__ on Windows but builds as strict C++17, so GCC 14 and later's <limits>
# (std::numeric_limits<__float128>, with 1.0Q literals) does not compile without GNU literals; and
# newer GCCs' headers no longer bring in <cstdint> along the way, which the 1.3 sources count on
meson setup apm-build apm --prefix='$p' --libdir=lib --buildtype=release --default-library=static \
  -Dcpp_args='-fext-numeric-literals -include cstdint'
ninja -C apm-build install
echo 'OK   done'
"@
$sh = Join-Path $Work 'build.sh'
[IO.File]::WriteAllText($sh, ($script -replace "`r`n", "`n"))
& $bash -lc "set -o pipefail; bash '$w/build.sh' 2>&1 | tee -a '$l'"
if ($LASTEXITCODE -ne 0) { throw "building the voice libraries failed (exit $LASTEXITCODE), see logs\build-voice-libs.log" }
Write-Host "Done: $Prefix" -ForegroundColor Green
