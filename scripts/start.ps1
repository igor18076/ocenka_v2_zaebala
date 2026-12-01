# Запуск платформы Ocenka одной командой (Windows PowerShell).
#
#   .\scripts\start.ps1
#
# Идемпотентно: повторный запуск не ломает работающий стенд. Шаги:
#   1. .env и конфигурация Dex (только если .env отсутствует);
#   2. инфраструктура (PostgreSQL, RabbitMQ, MinIO, ClickHouse, Dex);
#   3. бакеты S3;
#   4. миграции шести сервисов;
#   5. dev-учётки, организации и лицензии;
#   6. сборка и запуск сервисов с ожиданием healthcheck;
#   7. smoke-проверки через Caddy.
#
# Почему PowerShell, а не Go-раннер задач: в песочнице DSH вложенный процесс Go
# не имеет доступа к named pipe Docker Desktop (permission denied), а прямой
# вызов docker из PowerShell работает. На Linux/macOS используйте `make up`
# (Go-раннер), там такого ограничения нет.

[CmdletBinding()]
param(
    [switch]$NoBuild,
    [int]$WaitTimeout = 600
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

function Step([string]$text) { Write-Host "`n== $text ==" -ForegroundColor Cyan }
function Fail([string]$text) { Write-Host "FAILED: $text" -ForegroundColor Red; exit 1 }

function Read-DotEnv([string]$path) {
    $map = @{}
    if (-not (Test-Path $path)) { return $map }
    foreach ($line in Get-Content $path -Encoding UTF8) {
        if ($line -match '^\s*#' -or $line -notmatch '=') { continue }
        $idx = $line.IndexOf('=')
        $key = $line.Substring(0, $idx).Trim()
        $value = $line.Substring($idx + 1).Trim()
        if ($key) { $map[$key] = $value }
    }
    return $map
}

function Invoke-Checked([string]$what, [scriptblock]$block) {
    & $block
    if ($LASTEXITCODE -ne 0) { Fail "$what (exit $LASTEXITCODE)" }
}

# 1. .env и Dex
Step "1/8 bootstrap: .env и Dex"
if (Test-Path '.env') {
    Write-Host '   .env уже существует — пропускаю'
} else {
    Invoke-Checked 'bootstrap' { go run ./scripts/bootstrap }
}
$envMap = Read-DotEnv (Join-Path $root '.env')
if (-not $envMap.ContainsKey('OIDC_DEV_USER_PASSWORD')) { Fail '.env не содержит OIDC_DEV_USER_PASSWORD' }
# Пробрасываем значения .env дочерним процессам (go run ./scripts/s3init и др.):
# Go-раннер задач делает это сам, а PowerShell-скрипт должен явно.
foreach ($key in $envMap.Keys) { Set-Item -Path "env:$key" -Value $envMap[$key] }

# 1b. Свободный порт публикации: если 8080 занят другим приложением,
# выбираем следующий свободный и обновляем адреса OIDC, чтобы вход работал.
function Test-PortFree([int]$port) {
    try { return -not (Get-NetTCPConnection -LocalPort $port -State Listen -ErrorAction Stop) }
    catch { return $true }
}
function Find-FreePort([int]$from) {
    for ($p = $from; $p -lt $from + 50; $p++) { if (Test-PortFree $p) { return $p } }
    return 0
}
function Set-EnvValue([string]$path, [hashtable]$values) {
    $lines = @(Get-Content $path -Encoding UTF8)
    foreach ($key in $values.Keys) {
        $found = $false
        for ($i = 0; $i -lt $lines.Count; $i++) {
            if ($lines[$i] -match "^$([regex]::Escape($key))=") { $lines[$i] = "$key=$($values[$key])"; $found = $true }
        }
        if (-not $found) { $lines += "$key=$($values[$key])" }
    }
    [System.IO.File]::WriteAllLines((Join-Path $root $path), $lines, (New-Object System.Text.UTF8Encoding($false)))
}

$httpPort = if ($envMap.ContainsKey('OCENKA_HTTP_PORT') -and $envMap['OCENKA_HTTP_PORT']) { [int]$envMap['OCENKA_HTTP_PORT'] } else { 8080 }
$explicitPort = $envMap.ContainsKey('OCENKA_HTTP_PORT') -and $envMap['OCENKA_HTTP_PORT']
# Порт может быть занят нашим же контейнером web (повторный запуск) — это нормально.
$portOwnedByUs = $false
$webId = (& docker compose ps -q web 2>$null | Select-Object -First 1)
if ($webId) {
    $mapped = (& docker port $webId 8080 2>$null) -join ' '
    if ($mapped -match ":$httpPort\b") { $portOwnedByUs = $true }
}
if (-not (Test-PortFree $httpPort) -and -not $portOwnedByUs) {
    if ($explicitPort) {
        Fail "порт $httpPort занят другим приложением. Освободите его или укажите другой OCENKA_HTTP_PORT в .env"
    }
    $newPort = Find-FreePort 8088
    if ($newPort -eq 0) { Fail 'не удалось найти свободный порт для публикации' }
    $newBase = "http://localhost:$newPort"
    Write-Host "   порт $httpPort занят — переключаюсь на $newPort и обновляю .env"
    Set-EnvValue '.env' @{
        OCENKA_HTTP_PORT  = $newPort
        PUBLIC_BASE_URL   = $newBase
        OIDC_ISSUER       = "$newBase/dex"
        OIDC_REDIRECT_URL = "$newBase/api/v1/auth/callback"
    }
    $envMap = Read-DotEnv (Join-Path $root '.env')
    foreach ($key in $envMap.Keys) { Set-Item -Path "env:$key" -Value $envMap[$key] }
    Invoke-Checked 'bootstrap (обновление Dex)' { go run ./scripts/bootstrap }
    Invoke-Checked 'dex restart' { docker compose up -d --force-recreate --wait --wait-timeout 120 dex }
}

# 2. Инфраструктура
Step '2/8 инфраструктура'
Invoke-Checked 'infra up' {
    docker compose up -d --wait --wait-timeout 300 postgres rabbitmq minio clickhouse dex
}

# 3. Сборка образов (нужна до миграций и seed: compose run использует образ)
Step '3/8 сборка образов'
Invoke-Checked 'build images' { docker compose build }

# 4. Бакеты S3
Step '4/8 бакеты S3'
$env:S3_ENDPOINT = if ($envMap.ContainsKey('S3_ENDPOINT_HOST')) { $envMap['S3_ENDPOINT_HOST'] } else { 'http://127.0.0.1:9100' }
Invoke-Checked 's3init' { go run ./scripts/s3init }

# 4. Миграции
Step '5/8 миграции'
$goServices = @('control', 'core', 'market', 'valuation')
foreach ($svc in $goServices) {
    $pwKey = $svc.ToUpper() + '_DB_OWNER_PASSWORD'
    if (-not $envMap.ContainsKey($pwKey)) { Fail "в .env нет $pwKey" }
    $dsn = "postgres://ocenka_${svc}_owner:$($envMap[$pwKey])@postgres:5432/ocenka_$svc`?sslmode=disable"
    Write-Host "   $svc"
    Invoke-Checked "migrate $svc" {
        docker compose run --rm -e "MIGRATE_DB_URL=$dsn" $svc migrate
    }
}
foreach ($svc in @('intelligence', 'report')) {
    $pwKey = $svc.ToUpper() + '_DB_OWNER_PASSWORD'
    if (-not $envMap.ContainsKey($pwKey)) { Fail "в .env нет $pwKey" }
    $url = "postgresql://ocenka_${svc}_owner:$($envMap[$pwKey])@postgres:5432/ocenka_$svc"
    Write-Host "   $svc"
    Invoke-Checked "migrate $svc" {
        docker compose run --rm -e "DATABASE_URL=$url" $svc alembic upgrade head
    }
}

# 5. Dev-учётки и организации
Step '6/8 dev-учётки и организации'
$controlPw = $envMap['CONTROL_DB_OWNER_PASSWORD']
$controlDsn = "postgres://ocenka_control_owner:$controlPw@postgres:5432/ocenka_control?sslmode=disable"
Invoke-Checked 'control seed-demo' {
    docker compose run --rm -e "MIGRATE_DB_URL=$controlDsn" control seed-demo
}

# 6. Сервисы
Step '7/8 запуск сервисов'
$upArgs = @('compose', 'up', '-d', '--wait', '--wait-timeout', "$WaitTimeout")
if ($NoBuild) { Write-Host '   --NoBuild: образы не пересобираются' }
Invoke-Checked 'services up' { docker @upArgs }

# 7. Smoke
Step '8/8 smoke-проверки'
$base = if ($envMap.ContainsKey('PUBLIC_BASE_URL')) { $envMap['PUBLIC_BASE_URL'] } else { 'http://localhost:8080' }
$checks = @(
    @{ Name = 'caddy health'; Url = "$base/healthz"; Want = 200 },
    @{ Name = 'web root'; Url = "$base/"; Want = 200 },
    @{ Name = 'api unauthorized'; Url = "$base/api/v1/me"; Want = 401 },
    @{ Name = 'oidc discovery'; Url = "$base/dex/.well-known/openid-configuration"; Want = 200 }
)
$failed = 0
foreach ($check in $checks) {
    $code = 0
    try {
        $resp = Invoke-WebRequest -Uri $check.Url -UseBasicParsing -MaximumRedirection 0 -TimeoutSec 15 -ErrorAction Stop
        $code = [int]$resp.StatusCode
    } catch {
        if ($_.Exception.Response) { $code = [int]$_.Exception.Response.StatusCode }
        else { Write-Host ("FAIL {0,-20} {1} ({2})" -f $check.Name, $check.Url, $_.Exception.Message); $failed++; continue }
    }
    if ($code -eq $check.Want) {
        Write-Host ("OK   {0,-20} {1} -> {2}" -f $check.Name, $check.Url, $code)
    } else {
        Write-Host ("FAIL {0,-20} {1} -> {2} (want {3})" -f $check.Name, $check.Url, $code, $check.Want)
        $failed++
    }
}
if ($failed -gt 0) { Fail "$failed smoke-проверок не прошли" }

Write-Host ''
Write-Host "Платформа запущена: $base" -ForegroundColor Green
Write-Host "Dev-пользователи: appraiser@ocenka.local, reviewer@ocenka.local, orgadmin@ocenka.local, platform@ocenka.local"
Write-Host "Пароль: $($envMap['OIDC_DEV_USER_PASSWORD'])"
Write-Host 'Остановка: docker compose down   (с удалением данных: docker compose down -v)'
