<#
.SYNOPSIS
  Pull the latest Ocenka full (weekly) and core (daily) backups from the server
  `home` to an off-host machine (Windows workstation / external disk).

.DESCRIPTION
  - берёт последние weekly full и daily core из /mnt/ocenka-data/backups/ocenka;
  - на сервере (sudo) упаковывает их в один tar.gz, копирует по scp, проверяет
    SHA256SUMS каждого бэкапа до любых преобразований;
  - с -Encrypt шифрует архив AES-256-CBC/PBKDF2 (OpenSSL из Git for Windows),
    проверяет расшифровку и удаляет открытый текст: на локальном диске остаётся
    только *.tar.gz.enc и его SHA-256. Пароль передаётся через переменную
    окружения OCENKA_OFFHOST_PASSPHRASE или -PassphraseFile (для расписания),
    не печатается и не попадает в аргументы;
  - без -Encrypt оставляет распакованные бэкапы (содержат secrets/env и
    Dex-конфиг!) — используйте только на зашифрованном томе (BitLocker/VeraCrypt);
  - ротация: -KeepArchives (для -Encrypt) или -KeepWeekly/-KeepDaily.
  - -CoreOnly: не тянуть weekly full (который на финальном объёме ~140+ ГБ
    не помещается на D:), а забирать только daily core (метаданные, report DB,
    MinIO/шаблоны, секреты/конфиги, CH schema, ~2 МБ). Архивы складываются в
    отдельный каталог encrypted-core/ с префиксом ocenka-core- и своей
    ротацией; weekly full остаётся на сервере/внешнем носителе.
  - preflight места: перед full проверяется размер latest weekly на сервере и
    свободное место на диске назначения; требуется ~4.2× размера full + 2 ГБ
    (временный tar, распаковка, encrypt/decrypt-проверка). Если места не хватает:
    с -AutoCoreFallback скрипт автоматически переходит на CoreOnly (weekly
    пропускается, архив в encrypted-core/), иначе — понятная ошибка до копирования.
    Для финального full (~146 ГБ) нужен внешний диск >=500–600 ГБ.

.EXAMPLE
  $env:OCENKA_OFFHOST_PASSPHRASE = Read-Host -AsSecureString | ConvertFrom-SecureString -AsPlainText
  .\scripts\backup\pull-offhost.ps1 -Destination 'D:\ocenka-offhost' -Encrypt

.EXAMPLE
  # только core (лёгкая ежедневная off-host защита метаданных/секретов/шаблонов)
  .\scripts\backup\pull-offhost.ps1 -Destination 'D:\ocenka-offhost' -CoreOnly -Encrypt `
    -KeepArchives 14 -PassphraseFile 'C:\Users\igor1\.ocenka\offhost-passphrase.txt'

.EXAMPLE
  .\scripts\backup\pull-offhost.ps1 -Destination 'E:\ocenka-offhost' -KeepWeekly 2 -KeepDaily 7

.EXAMPLE
  # для Task Scheduler: пароль читается из файла (ACL: только пользователь)
  powershell -ExecutionPolicy Bypass -File .\scripts\backup\pull-offhost.ps1 -Destination 'D:\ocenka-offhost' -Encrypt -PassphraseFile 'C:\Users\igor1\.ocenka\offhost-passphrase.txt'
#>
[CmdletBinding()]
param(
    [string]$Destination = 'D:\ocenka-offhost',
    [string]$Remote = 'home',
    [switch]$Encrypt,
    [switch]$CoreOnly,
    [switch]$AutoCoreFallback,
    [double]$MinFreeFactor = 4.2,
    [double]$MinFreeMarginGB = 2,
    [int]$KeepArchives = 5,
    [int]$KeepWeekly = 2,
    [int]$KeepDaily = 7,
    [string]$OpenSSL = '',
    [string]$PassphraseFile = ''
)

$ErrorActionPreference = 'Stop'
$BackupRoot = '/mnt/ocenka-data/backups/ocenka'

function Invoke-Native {
    param([string]$File, [string[]]$Arguments, [string]$What)
    & $File @Arguments
    if ($LASTEXITCODE -ne 0) { throw "$What failed (exit $LASTEXITCODE)" }
}

function Get-RemoteLatest([string]$Kind) {
    $out = & ssh -o BatchMode=yes $Remote "sudo find $BackupRoot/$Kind -maxdepth 1 -mindepth 1 -type d | sort | tail -1"
    if ($LASTEXITCODE -ne 0 -or -not $out) { throw "cannot resolve latest $Kind backup on $Remote" }
    $path = ($out | Select-Object -Last 1).Trim()
    return [System.IO.Path]::GetFileName($path)
}

function Test-Sha256Sums([string]$Dir) {
    $sums = Join-Path $Dir 'SHA256SUMS'
    if (-not (Test-Path -LiteralPath $sums)) { throw "SHA256SUMS not found: $sums" }
    $checked = 0
    $bad = 0
    foreach ($line in Get-Content -LiteralPath $sums) {
        if ($line -notmatch '^([0-9a-fA-F]{64})\s+\*?(.+)$') { continue }
        $expected = $Matches[1].ToLowerInvariant()
        $rel = ($Matches[2].Trim() -replace '^\./', '') -replace '/', '\'
        $file = Join-Path $Dir $rel
        if (-not (Test-Path -LiteralPath $file)) { throw "SHA256SUMS references missing file: $rel" }
        $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath $file).Hash.ToLowerInvariant()
        $checked++
        if ($actual -ne $expected) { $bad++; Write-Warning "SHA256 mismatch: $rel" }
    }
    if ($checked -eq 0) { throw "SHA256SUMS empty: $sums" }
    if ($bad -gt 0) { throw "SHA256 verification failed: $bad of $checked files" }
    Write-Host "  verify $(Split-Path $Dir -Leaf): $checked files OK"
}

function Resolve-OpenSSL {
    if ($OpenSSL) {
        if (-not (Test-Path -LiteralPath $OpenSSL)) { throw "OpenSSL not found: $OpenSSL" }
        return $OpenSSL
    }
    $candidates = @(
        'C:\Program Files\Git\usr\bin\openssl.exe',
        'C:\Program Files\Git\mingw64\bin\openssl.exe'
    )
    foreach ($c in $candidates) { if (Test-Path -LiteralPath $c) { return $c } }
    $cmd = Get-Command openssl -ErrorAction SilentlyContinue
    if ($cmd) { return $cmd.Source }
    throw 'OpenSSL не найден (нужен для -Encrypt). Укажите -OpenSSL или установите Git for Windows.'
}

if ($CoreOnly -and -not $Encrypt) {
    throw '-CoreOnly поддерживается только с -Encrypt: core содержит secrets/env и Dex-конфиг.'
}

$clearPassphrase = $false
if ($Encrypt -and -not $env:OCENKA_OFFHOST_PASSPHRASE) {
    if ($PassphraseFile) {
        if (-not (Test-Path -LiteralPath $PassphraseFile)) { throw "PassphraseFile не найден: $PassphraseFile" }
        $env:OCENKA_OFFHOST_PASSPHRASE = (Get-Content -LiteralPath $PassphraseFile -Raw).Trim()
        $clearPassphrase = $true
    } else {
        throw 'Для -Encrypt задайте OCENKA_OFFHOST_PASSPHRASE или -PassphraseFile (пароль не передавайте в аргументах).'
    }
}
$openssl = if ($Encrypt) { Resolve-OpenSSL } else { '' }
$stamp = (Get-Date).ToUniversalTime().ToString('yyyyMMddTHHmmssZ')
$destRoot = [System.IO.Path]::GetFullPath($Destination)
New-Item -ItemType Directory -Path $destRoot -Force | Out-Null
$tmpRoot = Join-Path $destRoot ".tmp-$stamp"
New-Item -ItemType Directory -Path $tmpRoot -Force | Out-Null
$remoteTar = "/tmp/ocenka-offhost-$stamp.tar.gz"
$localTar = Join-Path $tmpRoot 'ocenka-backup.tar.gz'
$keepLocalPlain = $false

Write-Host "Off-host backup pull: $Remote -> $destRoot"
try {
    $weekly = ''
    $daily = Get-RemoteLatest 'daily'
    if (-not $CoreOnly) {
        $weekly = Get-RemoteLatest 'weekly'
        $sizeOut = & ssh -o BatchMode=yes $Remote "sudo du -sb '$BackupRoot/weekly/$weekly' | cut -f1"
        if ($LASTEXITCODE -ne 0 -or -not $sizeOut) { throw "cannot stat weekly backup $weekly on $Remote" }
        $fullBytes = [int64](($sizeOut | Select-Object -Last 1).Trim())
        $requiredBytes = [int64]($fullBytes * $MinFreeFactor + $MinFreeMarginGB * 1GB)
        $freeBytes = [int64]::MaxValue
        try {
            $driveLetter = [System.IO.Path]::GetPathRoot($destRoot).TrimEnd('\').TrimEnd(':')
            $drive = Get-PSDrive -Name $driveLetter -ErrorAction Stop
            $freeBytes = [int64]$drive.Free
        } catch {
            Write-Warning "не удалось определить свободное место для $destRoot; preflight пропущен"
        }
        Write-Host ("  preflight: weekly={0} size={1:N1} GB, required~{2:N1} GB (x{3}+{4} GB), free={5:N1} GB" -f $weekly, ($fullBytes/1GB), ($requiredBytes/1GB), $MinFreeFactor, $MinFreeMarginGB, ($freeBytes/1GB))
        if ($freeBytes -lt $requiredBytes) {
            if ($AutoCoreFallback) {
                Write-Warning ("not enough free space for full off-host ({0:N1} GB free < {1:N1} GB required); falling back to CoreOnly" -f ($freeBytes/1GB), ($requiredBytes/1GB))
                $CoreOnly = $true
                $weekly = ''
            } else {
                throw ("Not enough free space on {0}: free {1:N1} GB, required ~{2:N1} GB for weekly {3} ({4:N1} GB); use an external disk >=500-600 GB or -CoreOnly / -AutoCoreFallback" -f $destRoot, ($freeBytes/1GB), ($requiredBytes/1GB), $weekly, ($fullBytes/1GB))
            }
        }
    }
    Write-Host "  latest weekly=$(if ($weekly) { $weekly } else { '(CoreOnly: skipped)' }) daily=$daily"

    Write-Host '  packing on server (sudo tar)...'
    $tarItems = @()
    if ($weekly) { $tarItems += "weekly/$weekly" }
    $tarItems += "daily/$daily"
    Invoke-Native -File 'ssh' -Arguments @('-o', 'BatchMode=yes', $Remote,
        "sudo tar -czf $remoteTar -C $BackupRoot $($tarItems -join ' ') && sudo chmod 0644 $remoteTar") -What 'remote tar'
    try {
        Write-Host '  copying archive...'
        Invoke-Native -File 'scp' -Arguments @('-q', '-o', 'BatchMode=yes', "${Remote}:$remoteTar", $localTar) -What 'scp'
    } finally {
        & ssh -o BatchMode=yes $Remote "sudo rm -f $remoteTar" 2>$null | Out-Null
    }

    Write-Host '  extracting and verifying SHA256SUMS (plaintext temporary)...'
    Invoke-Native -File 'tar.exe' -Arguments @('-xzf', $localTar, '-C', $tmpRoot) -What 'tar extract'
    $dDir = Join-Path (Join-Path $tmpRoot 'daily') $daily
    Test-Sha256Sums $dDir
    if ($weekly) {
        $wDir = Join-Path (Join-Path $tmpRoot 'weekly') $weekly
        Test-Sha256Sums $wDir
    }

    if ($Encrypt) {
        Write-Host '  encrypting (AES-256-CBC/PBKDF2)...'
        $encPath = Join-Path $tmpRoot 'ocenka-backup.tar.gz.enc'
        $decPath = Join-Path $tmpRoot 'ocenka-backup.verify.tar.gz'
        Invoke-Native -File $openssl -Arguments @('enc', '-aes-256-cbc', '-pbkdf2', '-iter', '200000', '-salt',
            '-in', $localTar, '-out', $encPath, '-pass', 'env:OCENKA_OFFHOST_PASSPHRASE') -What 'openssl encrypt'
        Invoke-Native -File $openssl -Arguments @('enc', '-d', '-aes-256-cbc', '-pbkdf2', '-iter', '200000',
            '-in', $encPath, '-out', $decPath, '-pass', 'env:OCENKA_OFFHOST_PASSPHRASE') -What 'openssl decrypt verify'
        $h1 = (Get-FileHash -Algorithm SHA256 -LiteralPath $localTar).Hash
        $h2 = (Get-FileHash -Algorithm SHA256 -LiteralPath $decPath).Hash
        if ($h1 -ne $h2) { throw 'Encrypted archive decryption verification failed' }
        Remove-Item -LiteralPath $decPath -Force

        $encDirName = if ($CoreOnly) { 'encrypted-core' } else { 'encrypted' }
        $archivePrefix = if ($CoreOnly) { 'ocenka-core' } else { 'ocenka-backup' }
        $modeText = if ($CoreOnly) { 'core-only (daily only; no weekly full)' } else { 'weekly full + daily core' }
        $verifText = if ($weekly) {
            'SHA256SUMS ok for weekly and daily before encryption; decrypt roundtrip hash ok'
        } else {
            'SHA256SUMS ok for daily (CoreOnly) before encryption; decrypt roundtrip hash ok'
        }
        $encDir = Join-Path $destRoot $encDirName
        New-Item -ItemType Directory -Path $encDir -Force | Out-Null
        $finalEnc = Join-Path $encDir "$archivePrefix-$stamp.tar.gz.enc"
        Move-Item -LiteralPath $encPath -Destination $finalEnc -Force
        $encHash = (Get-FileHash -Algorithm SHA256 -LiteralPath $finalEnc).Hash.ToLowerInvariant()
        Set-Content -LiteralPath "$finalEnc.sha256" -Value "$encHash  $(Split-Path $finalEnc -Leaf)" -Encoding ASCII
        $info = @(
            "timestamp_utc=$stamp",
            "remote=$Remote",
            "mode=$modeText",
            "weekly=$weekly",
            "daily=$daily",
            "archive=$(Split-Path $finalEnc -Leaf)",
            "sha256=$encHash",
            "encryption=AES-256-CBC/PBKDF2-200000 (OpenSSL)",
            "verification=$verifText",
            "decrypt=openssl enc -d -aes-256-cbc -pbkdf2 -iter 200000 -in <file>.enc -out backup.tar.gz",
            "extract=tar -xzf backup.tar.gz",
            "warning=passphrase is not stored here; keep it separately from this archive"
        )
        Set-Content -LiteralPath "$finalEnc.info.txt" -Value $info -Encoding UTF8
        Write-Host "  stored encrypted archive: $finalEnc"
        Write-Host "  sha256=$encHash"

        $old = Get-ChildItem -LiteralPath $encDir -Filter "$archivePrefix-*.tar.gz.enc" -File | Sort-Object Name -Descending
        if ($old.Count -gt $KeepArchives) {
            $old | Select-Object -Skip $KeepArchives | ForEach-Object {
                Remove-Item -LiteralPath $_.FullName -Force
                Remove-Item -LiteralPath ($_.FullName + '.sha256') -Force -ErrorAction SilentlyContinue
                Remove-Item -LiteralPath ($_.FullName + '.info.txt') -Force -ErrorAction SilentlyContinue
                Write-Host "  pruned $($_.Name)"
            }
        }
        Remove-Item -LiteralPath $localTar -Force
    } else {
        Write-Warning 'Plaintext mode: backup contains secrets/env and Dex config. Use BitLocker/VeraCrypt or -Encrypt.'
        $plainRoot = Join-Path $destRoot 'plain'
        $wDest = Join-Path (Join-Path $plainRoot 'weekly') $weekly
        $dDest = Join-Path (Join-Path $plainRoot 'daily') $daily
        New-Item -ItemType Directory -Path (Split-Path $wDest -Parent) -Force | Out-Null
        New-Item -ItemType Directory -Path (Split-Path $dDest -Parent) -Force | Out-Null
        if (Test-Path -LiteralPath $wDest) { Remove-Item -LiteralPath $wDest -Recurse -Force }
        if (Test-Path -LiteralPath $dDest) { Remove-Item -LiteralPath $dDest -Recurse -Force }
        Move-Item -LiteralPath $wDir -Destination $wDest
        Move-Item -LiteralPath $dDir -Destination $dDest
        $info = @(
            "timestamp_utc=$stamp",
            "remote=$Remote",
            "weekly=$weekly",
            "daily=$daily",
            "verification=SHA256SUMS ok for weekly and daily",
            "warning=plaintext; contains secrets/env and Dex config; keep on encrypted volume"
        )
        Set-Content -LiteralPath (Join-Path $plainRoot 'PULL-INFO.txt') -Value $info -Encoding UTF8
        Write-Host "  stored plaintext: $(Join-Path $plainRoot 'weekly')/$weekly, $(Join-Path $plainRoot 'daily')/$daily"
        $oldW = Get-ChildItem -LiteralPath (Join-Path $plainRoot 'weekly') -Directory -ErrorAction SilentlyContinue | Sort-Object Name -Descending
        if ($oldW.Count -gt $KeepWeekly) { $oldW | Select-Object -Skip $KeepWeekly | ForEach-Object { Remove-Item -LiteralPath $_.FullName -Recurse -Force; Write-Host "  pruned weekly $($_.Name)" } }
        $oldD = Get-ChildItem -LiteralPath (Join-Path $plainRoot 'daily') -Directory -ErrorAction SilentlyContinue | Sort-Object Name -Descending
        if ($oldD.Count -gt $KeepDaily) { $oldD | Select-Object -Skip $KeepDaily | ForEach-Object { Remove-Item -LiteralPath $_.FullName -Recurse -Force; Write-Host "  pruned daily $($_.Name)" } }
        Remove-Item -LiteralPath $localTar -Force
    }
    Write-Host 'DONE.'
} finally {
    if ($clearPassphrase) { Remove-Item Env:\OCENKA_OFFHOST_PASSPHRASE -ErrorAction SilentlyContinue }
    Remove-Item -LiteralPath $tmpRoot -Recurse -Force -ErrorAction SilentlyContinue
}
