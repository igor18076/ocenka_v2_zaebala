$ErrorActionPreference = 'Stop'
# Единые переменные окружения Go внутри рабочей папки.
# Использование:  . .\scripts\dev\goenv.ps1   (точка перед путём обязательна)
$root = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$cache = Join-Path $root '.cache'
foreach ($d in @('go-build', 'gomod', 'gopath', 'tmp')) {
    New-Item -ItemType Directory -Force -Path (Join-Path $cache $d) | Out-Null
}
$env:GOCACHE = Join-Path $cache 'go-build'
$env:GOMODCACHE = Join-Path $cache 'gomod'
$env:GOPATH = Join-Path $cache 'gopath'
$env:GOTMPDIR = Join-Path $cache 'tmp'
$env:GOFLAGS = ''
Write-Host "Go env: GOCACHE=$env:GOCACHE GOMODCACHE=$env:GOMODCACHE GOPATH=$env:GOPATH"
