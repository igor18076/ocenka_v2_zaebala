<#
.SYNOPSIS
  Импорт сгенерированных файлов и benchmark Market API.

.DESCRIPTION
  Импортирует все файлы каталога через POST /internal/v1/imports (multipart),
  ждёт status=published, затем запускает services/market/cmd/bench и сохраняет
  машиночитаемый JSON.

  Требуется поднятый market (serve) и env: INTERNAL_SERVICE_TOKEN.
  Tenant передаётся явно: benchmark не угадывает tenant.

.EXAMPLE
  $env:INTERNAL_SERVICE_TOKEN = '...'
  .\scripts\market\benchmark.ps1 -Tenant 11111111-1111-1111-1111-111111111111 `
      -ImportDir .cache/market-gen/scale-100000-seed-42 -Iterations 50 -Scale 100k
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)][string]$Tenant,
    [string]$ImportDir = '.cache/market-gen/scale-100000-seed-42',
    [string]$BaseUrl = 'http://127.0.0.1:8083',
    [int]$Iterations = 50,
    [int]$Warmup = 5,
    [string]$Scale = '100k',
    [string]$Out = 'docs/performance/market-benchmark-results-100k.json',
    [string]$Token = $env:INTERNAL_SERVICE_TOKEN,
    [switch]$SkipImport
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
Push-Location $root
try {
    if (-not $Token) { throw 'INTERNAL_SERVICE_TOKEN is not set (pass -Token or env)' }
    $cache = Join-Path $root '.cache'
    $env:GOCACHE = Join-Path $cache 'go-build'
    $env:GOMODCACHE = Join-Path $cache 'gomod'
    $env:GOPATH = Join-Path $cache 'gopath'
    $env:GOTMPDIR = Join-Path $cache 'tmp'
    $env:GOFLAGS = ''

    $headers = @{
        Authorization    = "Bearer $Token"
        'X-Tenant-Id'    = $Tenant
        'X-Permissions'  = 'market.import,market.read'
        'X-Caller-Service' = 'core'
    }

    if (-not $SkipImport) {
        $dir = Resolve-Path $ImportDir
        $files = Get-ChildItem $dir -File | Where-Object { $_.Extension -in @('.csv', '.jsonl', '.parquet') }
        if ($files.Count -eq 0) { throw "no data files in $dir" }
        Write-Host "importing $($files.Count) files from $dir"
        foreach ($f in $files) {
            $idem = [guid]::NewGuid().ToString()
            $form = @{
                source_code = 'bench-' + ($dir.Path | Split-Path -Leaf)
                domain      = 'real_estate'
                scope       = 'tenant'
                file        = Get-Item $f.FullName
            }
            $resp = Invoke-RestMethod -Method Post -Uri "$BaseUrl/internal/v1/imports" `
                -Headers ($headers + @{ 'X-Idempotency-Key' = $idem }) -Form $form -TimeoutSec 600
            $batchId = $resp.id
            if (-not $batchId) { $batchId = $resp.batch_id }
            Write-Host "  $($f.Name) -> batch $batchId"
            $deadline = (Get-Date).AddMinutes(30)
            while ((Get-Date) -lt $deadline) {
                $b = Invoke-RestMethod -Method Get -Uri "$BaseUrl/internal/v1/imports/$batchId" -Headers $headers
                if ($b.status -in @('published', 'failed', 'cancelled')) {
                    if ($b.status -ne 'published') { throw "batch $batchId finished as $($b.status): $($b.error_code) $($b.error_detail)" }
                    Write-Host ("    published: read={0} accepted={1} rejected={2} duplicate={3}" -f $b.rows_read, $b.rows_accepted, $b.rows_rejected, $b.rows_duplicate)
                    break
                }
                Start-Sleep -Milliseconds 500
            }
        }
    }

    Write-Host "running benchmark ($Iterations iterations, $Scale)"
    & go run ./services/market/cmd/bench -base-url $BaseUrl -token $Token -tenant $Tenant `
        -iterations $Iterations -warmup $Warmup -scale $Scale -out $Out
    if ($LASTEXITCODE -ne 0) { throw "benchmark failed with exit code $LASTEXITCODE" }
    Write-Host "results: $Out"
    Write-Host "Do not treat these numbers as performance acceptance for 160M unless the dataset was 160M."
} finally {
    Pop-Location
}
