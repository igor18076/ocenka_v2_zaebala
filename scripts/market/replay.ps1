<#
.SYNOPSIS
  Повторное проигрывание партии из Parquet-манифестов в ClickHouse.

.DESCRIPTION
  Используется для восстановления после потери ClickHouse или переезда:
  читает chunk-*.parquet из S3 (bucket parquet), вставляет в staging,
  публикует и пересобирает витрины. observation_id стабилен, повтор безопасен.
  Требуется доступ к PostgreSQL/ClickHouse/S3 (env как у serve).

.EXAMPLE
  .\scripts\market\replay.ps1 -BatchId 2222... -TenantId 1111...
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)][string]$BatchId,
    [Parameter(Mandatory = $true)][string]$TenantId
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
Push-Location $root
try {
    $cache = Join-Path $root '.cache'
    foreach ($d in @('go-build', 'gomod', 'gopath', 'tmp')) {
        New-Item -ItemType Directory -Force -Path (Join-Path $cache $d) | Out-Null
    }
    $env:GOCACHE = Join-Path $cache 'go-build'
    $env:GOMODCACHE = Join-Path $cache 'gomod'
    $env:GOPATH = Join-Path $cache 'gopath'
    $env:GOTMPDIR = Join-Path $cache 'tmp'
    $env:GOFLAGS = ''

    Write-Host "replaying batch $BatchId for tenant $TenantId from Parquet manifests"
    & go run ./services/market/cmd/market replay $BatchId $TenantId
    if ($LASTEXITCODE -ne 0) { throw "replay failed with exit code $LASTEXITCODE" }
    Write-Host "replay finished; verify: uniqExact(observation_id) per batch equals import_batches.rows_accepted"
} finally {
    Pop-Location
}
