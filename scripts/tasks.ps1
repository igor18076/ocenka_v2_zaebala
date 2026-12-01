$ErrorActionPreference = 'Stop'
# Обёртка над кросс-платформенным раннером задач (scripts/tasks).
# Примеры:
#   .\scripts\tasks.ps1 bootstrap
#   .\scripts\tasks.ps1 up
#   .\scripts\tasks.ps1 migrate
#   .\scripts\tasks.ps1 smoke
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root
$goenv = Join-Path $root 'scripts\dev\goenv.ps1'
if (Test-Path $goenv) {
    Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass -Force -ErrorAction SilentlyContinue
    . $goenv | Out-Null
}
if ($args.Count -ge 1 -and $args[0] -eq 'up') {
    & (Join-Path $PSScriptRoot 'start.ps1')
    exit $LASTEXITCODE
}
& go run ./scripts/tasks @args
exit $LASTEXITCODE
