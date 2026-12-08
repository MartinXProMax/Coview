# The one entry point for building CoView on Windows. Usually run through build.cmd in the repo root:
#   .\build                 CoView.exe (coview\CoView.exe), with voice when its libraries are there
#   .\build test            go vet and go test
#   .\build installer       a release: builds what is missing (Sunshine, Moonlight, voice libraries),
#                           tests, then makes dist\installer\windows-amd64\coview-setup-<version>-amd64.exe
#   .\build zip             the portable folder and zip in dist\
#   .\build setup           installs the toolchain (once per PC; open a new window afterwards)
#   .\build sunshine | moonlight | voice-libs   rebuilds that part on its own
# Steps run in a fixed order whatever order they are given in, and stop at the first failure.
# Each step writes its log in logs\ (named in the table at the end), which Claude can read.
# Options: -SkipTests (installer without the tests), -Proxy http://127.0.0.1:7890 (for every download:
# Go modules, git, curl). Go modules come through goproxy.cn unless GOPROXY is set (see Set-GoProxy).

param(
    [Parameter(Position = 0, ValueFromRemainingArguments = $true)][string[]]$Steps,
    [string]$Proxy,
    [switch]$SkipTests
)

$ErrorActionPreference = 'Stop'
$Root = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
$Logs = Join-Path $Root 'logs'
New-Item -ItemType Directory -Force -Path $Logs | Out-Null

$Order = 'setup', 'sunshine', 'moonlight', 'voice-libs', 'app', 'test', 'zip', 'installer'
$Aliases = @{ 'exe' = 'app'; 'voice' = 'voice-libs'; 'portable' = 'zip'; 'release' = 'installer' }
$SunshineExe = Join-Path $Root 'Sunshine\build\sunshine.exe'
$MoonlightExe = Join-Path $Root 'moonlight-qt\build\deploy-x64-release\Moonlight.exe'
$VoicePc = Join-Path $Root 'dist\voice-libs\lib\pkgconfig\webrtc-audio-processing-1.pc'
$LogOf = @{ 'setup' = 'setup-toolchain'; 'sunshine' = 'build-sunshine'; 'moonlight' = 'build-moonlight'; 'voice-libs' = 'build-voice-libs'
    'app' = 'build-app'; 'test' = 'test'; 'zip' = 'package'; 'installer' = 'build-installer' }

function Show-Usage {
    Write-Host @'
Usage: .\build [step ...] [-SkipTests] [-Proxy <url>]
  -Proxy http://127.0.0.1:7890   send every download (Go modules, GitHub, ...) through this proxy

  (none)      build coview\CoView.exe (with voice once voice-libs is built)
  test        go vet + go test
  installer   release installer; builds Sunshine, Moonlight and the voice libraries first if missing
  zip         portable folder and zip in dist\
  setup       install the toolchain (once per PC)
  sunshine    rebuild the host (Sunshine)
  moonlight   rebuild the viewer (moonlight-qt)
  voice-libs  build the voice C libraries (once; about 20-30 minutes)

Logs: logs\setup-toolchain.log, build-sunshine.log, build-moonlight.log, build-voice-libs.log,
      build-app.log, test.log, package.log, build-installer.log
'@
}

# Runs a native command line through cmd (so stderr does not turn into PowerShell errors), shows its
# output and appends it to $Log. Returns the exit code.
function Invoke-Logged([string]$Log, [string]$Command) {
    "> $Command" | Out-File -Append -Encoding utf8 $Log
    Write-Host "> $Command" -ForegroundColor DarkGray
    $lines = $null
    cmd /c "$Command 2>&1" | Tee-Object -Variable lines | Out-Host
    $code = $LASTEXITCODE
    if ($lines) { $lines | Out-File -Append -Encoding utf8 $Log }
    return $code
}

# Runs one of the step scripts in its own PowerShell, straight on this console (winget and pacman
# may ask something); the script writes its own log. Returns the exit code.
function Invoke-Script([string]$Name, [string[]]$Arguments = @()) {
    $argList = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', ('"' + (Join-Path $PSScriptRoot $Name) + '"')) + $Arguments
    $p = Start-Process powershell -ArgumentList $argList -NoNewWindow -Wait -PassThru
    return $p.ExitCode
}

# Runs a step script that keeps no log of its own, logging all it prints (the tools it runs too).
function Invoke-ScriptLogged([string]$Log, [string]$Name) {
    Push-Location $PSScriptRoot  # a bare file name: no quotes to get through cmd
    try { return Invoke-Logged $Log "powershell -NoProfile -ExecutionPolicy Bypass -File $Name" } finally { Pop-Location }
}

function Update-Path {
    $env:Path = [Environment]::GetEnvironmentVariable('Path', 'Machine') + ';' + [Environment]::GetEnvironmentVariable('Path', 'User')
}

# cgo with the voice libraries when they are built (voice-env.ps1 says which)
function Use-Voice { . (Join-Path $PSScriptRoot 'voice-env.ps1') }

# proxy.golang.org is often out of reach from mainland China. Unless GOPROXY was set (go env -w, or
# the environment), Go modules come through goproxy.cn, then proxy.golang.org; go.sum pins every
# module's hash, so a mirror cannot hand over different code.
function Set-GoProxy {
    if ($env:GOPROXY -or -not (Get-Command go -ErrorAction SilentlyContinue)) { return }
    if ((& go env GOPROXY) -eq 'https://proxy.golang.org,direct') {
        $env:GOPROXY = 'https://goproxy.cn|https://proxy.golang.org|direct'
        Write-Host "Go modules: $env:GOPROXY" -ForegroundColor DarkGray
    }
}

# --- which steps: what was asked, plus what it needs that is missing ---
if (-not $Steps) { $Steps = @('app') }
$want = @{}
foreach ($s in $Steps) {
    $s = $s.ToLowerInvariant()
    if ($s -in 'help', '/?') { Show-Usage; exit 0 }
    if ($Aliases.ContainsKey($s)) { $s = $Aliases[$s] }
    if ($s -notin $Order) { Write-Host "Unknown step: $s" -ForegroundColor Red; Show-Usage; exit 1 }
    $want[$s] = $true
}
if ($want['installer'] -or $want['zip']) {
    if (-not (Test-Path $SunshineExe)) { $want['sunshine'] = $true }
    if (-not (Test-Path $MoonlightExe)) { $want['moonlight'] = $true }
    if (-not (Test-Path $VoicePc)) { $want['voice-libs'] = $true }
}
if ($want['installer'] -and -not $SkipTests) { $want['test'] = $true }
if ($want['zip']) { $want['app'] = $true }
$plan = $Order | Where-Object { $want[$_] }
if (-not $want['setup'] -and -not (Get-Command go -ErrorAction SilentlyContinue)) {
    throw 'Go is not installed: run .\build setup first, then open a new PowerShell window'
}

if ($Proxy) { $env:HTTPS_PROXY = $Proxy; $env:HTTP_PROXY = $Proxy } # go, git and curl (MSYS2's too) honor these
Set-GoProxy
Write-Host ("Steps: " + ($plan -join ', ')) -ForegroundColor Cyan
$results = @()
$failed = $false
foreach ($step in $plan) {
    $log = Join-Path $Logs "$($LogOf[$step]).log"
    Write-Host "`n==== $step ====" -ForegroundColor Cyan
    $started = Get-Date
    $code = 0
    try {
        switch ($step) {
            'setup' {
                $code = Invoke-Script 'setup-toolchain.ps1'
                Update-Path # Go and the rest, for the steps after this one
                Set-GoProxy
            }
            'sunshine' {
                $a = @(); if ($Proxy) { $a = @('-Proxy', $Proxy) }
                $code = Invoke-Script 'build-sunshine.ps1' $a
            }
            'moonlight' { $code = Invoke-Script 'build-moonlight.ps1' }
            'voice-libs' { $code = Invoke-Script 'build-voice-libs.ps1' }
            'app' {
                Remove-Item $log -ErrorAction SilentlyContinue
                Use-Voice
                Push-Location (Join-Path $Root 'coview')
                try { $code = Invoke-Logged $log 'go build -ldflags=-H=windowsgui -o CoView.exe .' } finally { Pop-Location }
                if ($code -eq 0) { Write-Host "Built coview\CoView.exe (voice: $(if ($env:CGO_ENABLED -eq '1') { 'on' } else { 'off' }))" -ForegroundColor Green }
            }
            'test' {
                Remove-Item $log -ErrorAction SilentlyContinue
                Use-Voice
                Push-Location (Join-Path $Root 'coview')
                try {
                    $code = Invoke-Logged $log 'go vet ./...'
                    if ($code -eq 0) { $code = Invoke-Logged $log 'go test -count=1 ./...' }
                    if ($code -eq 0 -and $env:CGO_ENABLED -eq '1') {
                        # the build without voice (no cgo) has to keep compiling too
                        $env:CGO_ENABLED = '0'
                        try { $code = Invoke-Logged $log 'go vet ./...' } finally { $env:CGO_ENABLED = '1' }
                    }
                } finally { Pop-Location }
            }
            'zip' { Remove-Item $log -ErrorAction SilentlyContinue; $code = Invoke-ScriptLogged $log 'package.ps1' }
            'installer' { Remove-Item $log -ErrorAction SilentlyContinue; $code = Invoke-ScriptLogged $log 'build-installer.ps1' }
        }
    } catch {
        Write-Host $_ -ForegroundColor Red
        $code = 1
    }
    $results += [pscustomobject]@{ Step = $step; Result = $(if ($code -eq 0) { 'ok' } else { "FAILED ($code)" })
        Minutes = [math]::Round(((Get-Date) - $started).TotalMinutes, 1); Log = "logs\$($LogOf[$step]).log" }
    if ($code -ne 0) { $failed = $true; break }
}

Write-Host ''
$results | Format-Table -AutoSize | Out-Host
if ($failed) {
    Write-Host "Stopped at '$($results[-1].Step)'. See $($results[-1].Log)" -ForegroundColor Red
    exit 1
}
if ($want['installer']) {
    $setup = Get-ChildItem (Join-Path $Root 'dist\installer\windows-amd64\coview-setup-*.exe') -ErrorAction SilentlyContinue | Sort-Object LastWriteTime | Select-Object -Last 1
    if ($setup) { Write-Host "Installer: $($setup.FullName)" -ForegroundColor Green }
}
