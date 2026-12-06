# One-PC test: starts two CoView instances with separate identities.
# Their data (identity, Sunshine/Moonlight logs) goes to Coview\testdata\A and \B, where Claude can read it.
# In A: create a room. In B: join 127.0.0.1 with A's passcode.
#   powershell -ExecutionPolicy Bypass -File D:\PersonalD\VibeCoding\Coview\scripts\windows\test-two-instances.ps1

$Root = Resolve-Path (Join-Path $PSScriptRoot '..\..')
foreach ($name in 'A', 'B') {
    Start-Process "$Root\coview\CoView.exe" -ArgumentList "--data `"$Root\testdata\$name`""
}
