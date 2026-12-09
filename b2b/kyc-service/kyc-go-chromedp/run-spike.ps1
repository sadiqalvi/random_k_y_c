# Loads .env.local and runs the chromedp spike (Windows PowerShell).
# Usage:  ./run-spike.ps1        (headless)
#         $env:HEADLESS="false"; ./run-spike.ps1   (watch it)
$ErrorActionPreference = "Stop"
if (Test-Path ".env.local") {
  Get-Content ".env.local" | ForEach-Object {
    if ($_ -match '^\s*#' -or $_ -notmatch '=') { return }
    $k, $v = $_ -split '=', 2
    [Environment]::SetEnvironmentVariable($k.Trim(), $v.Trim())
  }
}
go run ./cmd/spike
