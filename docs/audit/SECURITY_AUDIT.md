# Аудит безопасности (Stage 2, §11)

Дата: 2026-11-26. Окружение: локальный ПК (Linux-контейнеры в Docker Desktop на
Windows), 12 CPU / 16 ГиБ для контейнеров.

Все результаты ниже — фактические выводы команд, а не оценки.

## 1. Секреты (Gitleaks)

```bash
docker run --rm -v "$PWD:/repo" zricethezav/gitleaks:latest detect \
  --source=/repo --config=/repo/.gitleaks.toml --no-git
# -> no leaks found (13.49 MB)

docker run --rm -v "$PWD:/repo" zricethezav/gitleaks:latest detect \
  --source=/repo --config=/repo/.gitleaks.toml --log-opts=--all
# -> 77 commits scanned, 48.28 MB, no leaks found
```

Найдено и устранено по ходу:

- `contracts/openapi/internal/control.v1.yaml` — пример токена в документации
  (`9xJ8s0dQ2mK5vN1pT4rW7yB3cF6hL0aZ`). Это не действующий секрет, но пример
  заменён на явный плейсхолдер; в истории он остался (историю не переписываем),
  внесён в allowlist с комментарием.
- `apps/web/js/state.js` — ключ localStorage `ocenka.ui.prefs.v1` ложно
  срабатывал как `generic-api-key`; внесён в allowlist.

Конфигурация: `.gitleaks.toml` (allowlist для dev-примеров, тестовых фикстур,
`backups/`, `legacy/`, `node_modules`). В CI — job `gitleaks` (gitleaks-action).

**Действующих секретов не обнаружено; ротация не требуется.**

## 2. Go-зависимости и стандартная библиотека (govulncheck)

Исходный прогон на Go 1.27.1 показал **11 уязвимостей стандартной библиотеки**
(`net/http`, `http2`, `crypto/x509`, `net/textproto`), исправленных в 1.27.2–1.27.4.

Меры:

- Dockerfile'ы всех четырёх Go-сервисов переведены на `golang:1.27.4-alpine`;
- повторный прогон:

```bash
GOTOOLCHAIN=go1.27.4 go run golang.org/x/vuln/cmd/govulncheck@latest ./libs/... ./services/...
# -> No vulnerabilities found.
```

CI закрепляет `GO_VERSION: 1.27.4` и выполняет govulncheck на каждый push.

## 3. Python-зависимости (pip-audit)

Исходно найдено:

| Пакет | Версия | Проблема | Исправлено в |
|---|---|---|---|
| pillow | 11.3.0 | 12 CVE (2026) | 13.0.0 |
| pypdf | 4.3.1 | 7 CVE (2026) | 6.21.4 |
| pytest | 8.3.5 | PYSEC-2026-1845 | 9.0.3 |

Обновлены `requirements.txt` intelligence (`pillow==13.0.0`, `pypdf==6.21.4`,
`pytest==9.1.1`, `pytest-asyncio==1.5.0` — pytest 9 требует 1.x). Report уже был
на `pytest==9.1.1`.

Повторный аудит:

```bash
python -m pip_audit -r services/intelligence/requirements.txt  # No known vulnerabilities found
python -m pip_audit -r services/report/requirements.txt        # No known vulnerabilities found
```

Тесты после обновления: intelligence — **128 passed**, report — **114 passed**.

## 4. Контейнерные образы (Trivy)

```bash
docker run --rm -v /var/run/docker.sock:/var/run/docker.sock aquasec/trivy:latest \
  image --severity CRITICAL --ignore-unfixed ocenka/core:local
# -> 0 vulnerabilities (debian 12.15 + gobinary)
```

В CI job `images` собирает все шесть образов и сканирует их Trivy с
`severity=CRITICAL`, `ignore-unfixed=true`, `exit-code=1`. Локально проверен
`core`; остальные проверяются в CI (или командой из workflow).

## 5. Аутентификация и авторизация

- OIDC: Dex, проверка `issuer`/`audience`, cookie-сессии с ротацией; токены не
  логируются (маскируются).
- Межсервисные вызовы — `Authorization: Bearer INTERNAL_SERVICE_TOKEN` +
  `X-Tenant-Id`; `X-Tenant-Id` из интернета не принимается (Caddy проксирует
  только `/api/*`, `/dex/*`, статику).
- Негативные тесты изоляции: `TestTenantIsolationIDOR`, `TestControlForeignTenantDenied`,
  `TestRLSHidesForeignTenantRows`, E2E-проверки подмены tenant/scope.
- RLS с `FORCE ROW LEVEL SECURITY` на tenant-owned таблицах; приложение
  дополнительно проверяет принадлежность объекта.

## 6. Изоляция и привилегии

- PostgreSQL: отдельные owner/runtime роли на сервис; runtime-роль без DDL.
- ClickHouse: `market_app` (чтение/запись в свои таблицы) и `market_migrator`
  (DDL); права выдаются миграцией `0003_roles`.
- RabbitMQ: отдельный пользователь, vhost `/`, права только на свои очереди.
- MinIO: отдельные бакеты и ключи; публичного доступа нет.
- Прикладные контейнеры не монтируют docker.sock.

## 7. Сетевой периметр

- Публикуется только Caddy (8080). Остальные порты — на `127.0.0.1`
  (dev-профиль) и не публикуются в production-конфигурации.
- Production-профиль (`compose.production.yaml`) добавляет HTTPS/TLS, HSTS,
  безопасные cookie, rate limiting на Caddy, ограничение размера запросов и
  закрытие внутренних портов (см. `docs/runbooks/PRODUCTION_DEPLOYMENT.md`).

## 8. Остаточные риски

1. Trivy в CI сканирует только CRITICAL и только исправимые уязвимости —
   это компромисс по времени сборки; полный отчёт доступен локально.
2. Образ MinIO — `bitnamilegacy/minio` (архивный). Замена на поддерживаемое
   S3-хранилище — отдельная задача (SA/инфраструктурный этап), требует проверки
   S3 API, multipart, presigned URL и миграции объектов.
3. Dev-пароль OIDC (`Ocenka-Dev-…`) и dev-секреты находятся в `.env` (не в git).
   Для production они генерируются заново и не совпадают с dev.
4. Dependency-скан не покрывает транзитивные Python-пакеты образа целиком (только
   прямые из `requirements.txt`); для полного покрытия нужен `pip freeze` в
   образе (зафиксировано как задача).
