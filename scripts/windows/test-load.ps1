# One-PC load test: one sharer and N viewers, each a separate CoView instance
# (testdata\L0 shares, L1..LN watch). While it runs, nvidia-smi writes GPU load, encoder sessions
# and encode fps to logs\load-gpu.csv every 2 s; each viewer's frame rate and drops are in
# testdata\L<n>\viewer\stdout.log ("COVIEW: stats" lines). Claude reads both.
#   powershell -ExecutionPolicy Bypass -File D:\PersonalD\VibeCoding\Coview\scripts\windows\test-load.ps1 [-Viewers 4]

param([int]$Viewers = 4)
$Root = Resolve-Path (Join-Path $PSScriptRoot '..\..')
New-Item -ItemType Directory -Force -Path "$Root\logs" | Out-Null

foreach ($i in 0..$Viewers) {
    Start-Process "$Root\coview\CoView.exe" -ArgumentList "--data `"$Root\testdata\L$i`""
}
Write-Host "L0: create a room, then share a game or a video window."
Write-Host "L1..L${Viewers}: join 127.0.0.1 with L0's passcode (turn their volume down)."

$smi = Get-Command nvidia-smi -ErrorAction SilentlyContinue
if ($smi) {
    $query = 'timestamp,utilization.gpu,utilization.encoder,utilization.decoder,encoder.stats.sessionCount,encoder.stats.averageFps,encoder.stats.averageLatency'
    $logger = Start-Process $smi.Source -NoNewWindow -PassThru -ArgumentList "--query-gpu=$query", '--format=csv', '-l', '2', '-f', "`"$Root\logs\load-gpu.csv`""
    Write-Host 'Logging GPU load to logs\load-gpu.csv every 2 s.' -ForegroundColor Green
} else {
    Write-Host 'nvidia-smi not found, so no GPU log: watch Task Manager > Performance > GPU instead.' -ForegroundColor Yellow
}

Read-Host 'Let everyone watch for a few minutes, then press Enter here to stop logging'
if ($logger) { Stop-Process -Id $logger.Id -ErrorAction SilentlyContinue }
Write-Host 'Done. Close the CoView windows; logs are in logs\load-gpu.csv and testdata\L*.' -ForegroundColor Green
