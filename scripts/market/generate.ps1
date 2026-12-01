<#
.SYNOPSIS
  Генерация синтетического рынка для Market Data Service.

.DESCRIPTION
  Обёртка над services/market/cmd/gen. Потоковая запись, фиксированный seed,
  память не зависит от SCALE. Большие масштабы (>10 млн) требуют -AllowLarge и
  явного разрешения владельца ресурсов.

.EXAMPLE
  .\scripts\market\generate.ps1 -Scale 100000 -Seed 42 -Format csv -Batches 10
  .\scripts\market\generate.ps1 -Scale 100000 -Seed 43 -Format parquet -Out D:\data\gen
#>
[CmdletBinding()]
param(
    [ValidateSet(100000, 1000000, 10000000, 160000000, 1000000000)]
    [int64]$Scale = 100000,
    [int64]$Seed = 42,
    [ValidateSet('csv', 'jsonl', 'parquet')]
    [string]$Format = 'csv',
    [int]$Concurrency = 4,
    [int]$Batches = 10,
    [string]$Encoding = 'windows-1251',
    [string]$Delimiter = ';',
    [int]$RepeatBatches = 1,
    [string]$Out = '.cache/market-gen',
    [switch]$AllowLarge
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

    if ($Scale -gt 10000000 -and -not $AllowLarge) {
        throw "Scale $Scale > 10M: pass -AllowLarge after checking free disk/CPU and getting approval."
    }

    $args = @(
        'run', './services/market/cmd/gen',
        '-scale', "$Scale",
        '-seed', "$Seed",
        '-format', $Format,
        '-concurrency', "$Concurrency",
        '-batches', "$Batches",
        '-repeat-batches', "$RepeatBatches",
        '-out', $Out,
        '-encoding', $Encoding,
        '-delimiter', $Delimiter
    )
    if ($AllowLarge) { $args += '-allow-large' }

    Write-Host "generating $Scale observations (seed=$Seed, format=$Format, concurrency=$Concurrency)"
    & go @args
    if ($LASTEXITCODE -ne 0) { throw "generator failed with exit code $LASTEXITCODE" }

    $dir = Join-Path $Out "scale-$Scale-seed-$Seed"
    $files = Get-ChildItem $dir -File | Where-Object { $_.Extension -in @('.csv', '.jsonl', '.parquet') }
    $bytes = ($files | Measure-Object Length -Sum).Sum
    Write-Host ("done: {0} files, {1:N0} bytes -> {2}" -f $files.Count, $bytes, $dir)
    Write-Host "note: synthetic data (GEN-*/SYN-*), not equivalent to production."
} finally {
    Pop-Location
}
