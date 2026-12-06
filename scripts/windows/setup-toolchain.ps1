# One-time Windows toolchain setup for CoView (Sunshine host + moonlight-qt viewer + MyGo shell).
# Safe to re-run: anything already installed is skipped.
# Run from any PowerShell window:
#   powershell -ExecutionPolicy Bypass -File D:\PersonalD\VibeCoding\Coview\scripts\windows\setup-toolchain.ps1
# Versions mirror the upstream CI files (Sunshine ci-windows.yml, moonlight-qt build-win-mac.yml).

$ErrorActionPreference = 'Stop'
$Root = Resolve-Path (Join-Path $PSScriptRoot '..\..')
$QtVersion = '6.12.1'
$QtDir = 'C:\Qt'
$QtPrefix = "$QtDir\$QtVersion\msvc2022_64"
# Official Qt mirrors, tried in order for every file (China mirrors first, then Qt's own redirector)
$QtMirrors = 'https://mirrors.tuna.tsinghua.edu.cn/qt', 'https://mirrors.ustc.edu.cn/qtproject', 'https://download.qt.io'
$SevenZip = "$env:ProgramFiles\7-Zip\7z.exe"
$Msys = 'C:\msys64'

New-Item -ItemType Directory -Force -Path "$Root\logs" | Out-Null
Start-Transcript -Path "$Root\logs\setup-toolchain.log" -Force | Out-Null

function Update-Path {
    $env:Path = [Environment]::GetEnvironmentVariable('Path', 'Machine') + ';' + [Environment]::GetEnvironmentVariable('Path', 'User')
}

function Get-QtFile([string]$Rel, [string]$OutFile) {
    foreach ($m in $QtMirrors) {
        curl.exe -fL --retry 2 -o $OutFile "$m/$Rel"
        if ($LASTEXITCODE -eq 0) { return }
        Write-Host "     $m failed, trying next mirror" -ForegroundColor Yellow
    }
    throw "Could not download $Rel from any Qt mirror"
}

function Install-Pkg([string]$Id, [string[]]$Extra = @()) {
    winget list -e --id $Id *> $null
    if ($LASTEXITCODE -eq 0) { Write-Host "OK   $Id already installed" -ForegroundColor Green; return }
    Write-Host "==>  Installing $Id" -ForegroundColor Cyan
    winget install -e --id $Id @Extra
    if ($LASTEXITCODE -ne 0) { throw "winget install $Id failed (exit $LASTEXITCODE)" }
}

try {
    # 1. Plain tools
    Install-Pkg 'Git.Git'
    Install-Pkg 'MSYS2.MSYS2'
    Install-Pkg 'OpenJS.NodeJS.LTS'   # native Node is required; the MSYS2 node cannot build Sunshine's web UI
    Install-Pkg 'GoLang.Go'           # for the MyGo shell
    Install-Pkg '7zip.7zip'           # moonlight-qt build script zips its symbols

    # 2. Visual Studio 2026 with the C++ workload (moonlight-qt needs MSVC, not MinGW)
    $vswhere = "${env:ProgramFiles(x86)}\Microsoft Visual Studio\Installer\vswhere.exe"
    $vc = if (Test-Path $vswhere) { & $vswhere -latest -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath } else { $null }
    if ($vc) {
        Write-Host "OK   Visual Studio C++ tools at $vc" -ForegroundColor Green
    } else {
        Write-Host 'Note: if Visual Studio is already installed without C++, open Visual Studio Installer and add "Desktop development with C++" instead.' -ForegroundColor Yellow
        Install-Pkg 'Microsoft.VisualStudio.Community' @('--override', '--passive --wait --add Microsoft.VisualStudio.Workload.NativeDesktop --includeRecommended')
    }
    Update-Path

    # 3. MSYS2 UCRT64 packages for Sunshine (same list as Sunshine CI, minus docs/installer tools)
    $env:MSYSTEM = 'UCRT64'
    $bash = "$Msys\usr\bin\bash.exe"
    # First -Syu may update pacman itself and stop early, so run it twice.
    & $bash -lc 'pacman -Syu --noconfirm'
    & $bash -lc 'pacman -Syu --noconfirm'
    $pkgs = 'git boost cmake cppwinrt curl-winssl gcc miniupnpc nlohmann-json onevpl openssl opus toolchain qt6-static MinHook' -split ' ' |
        ForEach-Object { if ($_ -eq 'git') { $_ } else { "mingw-w64-ucrt-x86_64-$_" } }
    & $bash -lc "pacman -S --needed --noconfirm $($pkgs -join ' ')"
    if ($LASTEXITCODE -ne 0) { throw "pacman failed (exit $LASTEXITCODE)" }

    # 4. Qt (MSVC build) for moonlight-qt, straight from Qt's official repository (no Qt account, git or Python needed).
    #    Installs the same base package aqtinstall/CI would: qtbase, qtdeclarative, qtsvg, qttools, qttranslations...
    if (Test-Path "$QtPrefix\bin\qt.conf") {
        Write-Host "OK   Qt $QtVersion already in $QtPrefix" -ForegroundColor Green
    } else {
        Write-Host "==>  Installing Qt $QtVersion (MSVC x64) to $QtPrefix (large download)" -ForegroundColor Cyan
        $v = $QtVersion -replace '\.', ''
        $rel = "online/qtsdkrepository/windows_x86/desktop/qt6_$v/qt6_${v}_msvc2022_64"
        $pkgName = "qt.qt6.$v.win64_msvc2022_64"
        $tmp = "$env:TEMP\qt-download"
        New-Item -ItemType Directory -Force -Path $tmp | Out-Null
        Get-QtFile "$rel/Updates.xml" "$tmp\Updates.xml"
        $pkg = ([xml](Get-Content -Raw "$tmp\Updates.xml")).SelectSingleNode("/Updates/PackageUpdate[Name='$pkgName']")
        if (-not $pkg) { throw "$pkgName not found in Qt's Updates.xml" }
        $pkgVer = $pkg.SelectSingleNode('Version').InnerText
        foreach ($a in ($pkg.SelectSingleNode('DownloadableArchives').InnerText -split ',\s*')) {
            $f = "$pkgVer$a"
            Get-QtFile "$rel/$pkgName/$f" "$tmp\$f"
            Get-QtFile "$rel/$pkgName/$f.sha1" "$tmp\$f.sha1"
            if ((Get-FileHash -Algorithm SHA1 "$tmp\$f").Hash -ne (Get-Content -Raw "$tmp\$f.sha1").Trim()) { throw "Qt checksum mismatch: $a" }
            & $SevenZip x -y "-o$QtPrefix" "$tmp\$f" | Out-Null
            if ($LASTEXITCODE -ne 0) { throw "Qt extract failed: $a" }
        }
        # Written last, so a half-finished install is retried on the next run
        Set-Content -Path "$QtPrefix\bin\qt.conf" -Value "[Paths]`r`nPrefix=.."
        Remove-Item -Recurse -Force $tmp
    }
    # jom = parallel nmake; moonlight-qt's build script looks for it in C:\Qt\Tools\jom
    $jom = "$QtDir\Tools\jom"
    if (-not (Test-Path "$jom\jom.exe")) {
        New-Item -ItemType Directory -Force -Path $jom | Out-Null
        Get-QtFile 'official_releases/jom/jom.zip' "$env:TEMP\jom.zip"
        Expand-Archive "$env:TEMP\jom.zip" -DestinationPath $jom -Force
        Remove-Item "$env:TEMP\jom.zip"
    }

    # 5. moonlight-qt prebuilt Windows deps (FFmpeg, SDL, etc.)
    $ml = "$Root\moonlight-qt"
    if (-not (Test-Path "$ml\libs\windows\lib\x64")) {
        & powershell -ExecutionPolicy Bypass -File "$ml\setup-deps.ps1"
        if ($LASTEXITCODE -ne 0) { throw "moonlight-qt setup-deps.ps1 failed (exit $LASTEXITCODE)" }
    }

    Write-Host "`nAll done. Open a NEW PowerShell window before building so PATH changes apply." -ForegroundColor Green
} finally {
    Stop-Transcript | Out-Null
}
