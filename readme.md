# Ocenka — платформа оценки недвижимости (6 сервисов)

B2B SaaS-платформа для оценщиков: проекты и объекты, документы и факты,
рыночные аналоги, воспроизводимый расчёт стоимости, экспертиза, отчёты
DOCX/PDF/XLSX, лицензии и квоты организаций.

Архитектура — ровно шесть прикладных сервисов:

| Сервис | Стек | Порт | Ответственность |
|---|---|---|---|
| `core` | Go | 8081 | внешний API/BFF, проекты, объекты, документы, факты, workflow, задания, аудит, уведомления |
| `control` | Go | 8082 | организации, пользователи, роли, лицензии, подписки, квоты, сессии |
| `market` | Go | 8083 | импорт рынка, ClickHouse, S3/Parquet, поиск, аналитика, ETL |
| `valuation` | Go | 8084 | методики и расчёты (перенесённые формулы), версии, воспроизводимость |
| `intelligence` | Python/FastAPI | 8085 | извлечение документов, база знаний, генерация, валидация, реестр моделей |
| `report` | Python/FastAPI | 8086 | шаблоны, DOCX/PDF/XLSX, артефакты |

Инфраструктура: PostgreSQL 16 + PostGIS, ClickHouse, MinIO (S3), RabbitMQ,
Dex (OIDC), Caddy. Наружу опубликован только Caddy (`http://localhost:8080`).

Подробности: `docs/architecture/TARGET_ARCHITECTURE.md`,
`docs/architecture/SERVICE_BOUNDARIES.md`, `docs/architecture/DATA_OWNERSHIP.md`,
`docs/AGENT_SPEC_v2.md` (ТЗ), `docs/IMPLEMENTATION_STATUS.md` (фактическое состояние).

## Быстрый старт: одна команда

Требования: Docker Desktop (Compose v2), Go 1.26+.

```powershell
# Windows PowerShell
.\scripts\start.ps1
```

```bash
# Linux / macOS
make up
```

Команда делает всё сама и безопасна для повторного запуска: создаёт `.env` и
конфигурацию Dex (если их нет), поднимает PostgreSQL/PostGIS, ClickHouse, MinIO,
RabbitMQ и Dex с ожиданием healthcheck, создаёт бакеты S3, применяет миграции
всех шести сервисов, заводит dev-учётки и организации, собирает и запускает
сервисы, ждёт healthcheck и выполняет smoke-проверки. Повторный запуск не ломает
работающий стенд.

Если порт 8080 занят другим приложением, скрипт автоматически выберет свободный
порт (начиная с 8088), обновит `OCENKA_HTTP_PORT`, `PUBLIC_BASE_URL`,
`OIDC_ISSUER` и `OIDC_REDIRECT_URL` в `.env`, перегенерирует конфигурацию Dex и
напечатает итоговый адрес. Порт можно задать явно: `OCENKA_HTTP_PORT` в `.env`.

Откройте напечатанный адрес (по умолчанию <http://localhost:8080>). Вход через Dex:

| Пользователь | Роль | Организация |
|---|---|---|
| `appraiser@ocenka.local` | appraiser | Оценка-Столица |
| `reviewer@ocenka.local` | appraiser (учётка сохранена; бывшая роль reviewer объединена с appraiser) | БалтЭксперт / Оценка-Столица |
| `orgadmin@ocenka.local` | org_admin | Оценка-Столица |
| `appraiser2@ocenka.local` | appraiser | БалтЭксперт |
| `platform@ocenka.local` | platform_admin | Платформа Ocenka |

Ролей три: `platform_admin`, `org_admin`, `appraiser`. `reviewer` удалён
миграцией `0006_three_roles`; права рецензента перенесены оценщику, учётки,
членства и лицензии сохранены. Сценарии — в
[`docs/runbooks/MANUAL_ROLE_SCENARIOS.md`](docs/runbooks/MANUAL_ROLE_SCENARIOS.md).

Пароль всех dev-пользователей печатает запуск (значение
`OIDC_DEV_USER_PASSWORD` в `.env`).

Отдельные шаги по-прежнему доступны: `make bootstrap`, `make up-infra`,
`make migrate`, `make seed-demo`, `make smoke`; на Windows —
`.\scripts\tasks.ps1 <command>`. Команда `make up` / `.\scripts\tasks.ps1 up`
запускает полный сценарий выше.

## Сквозной сценарий (E2E)

```bash
make ui-check     # frontend в Chrome headless: вход, экраны, проект (нужен puppeteer-core)
make test-e2e     # вход через OIDC, проект, документ, факты, импорт рынка,
                  # аналоги, расчёт, черновик, намеренно неверное число,
                  # исправление, DOCX/PDF/XLSX, изоляция организаций
```

Фактический результат последнего прогона — `tests/e2e/last-run.json`
(50 проверок). Пароль dev-пользователей берётся из `.env`
(`OIDC_DEV_USER_PASSWORD`).

## Проверки

```bash
make lint              # gofmt, go vet, py_compile
make test              # unit-тесты (Go)
make test-integration  # реальные PostgreSQL/ClickHouse/MinIO/RabbitMQ (compose.test.yaml)
make test-e2e          # сквозной сценарий раздела 12.1 ТЗ через API
make smoke             # живость и базовые проверки
make ui-check          # браузерные проверки (Chrome headless, puppeteer)

# тесты Python-сервисов (в контейнере; токен снят, иначе эндпоинты требуют Bearer)
docker compose run --rm --no-deps -v "$PWD:/work" -w /work/services/report \
  --entrypoint pytest report -q                                  # 119 passed
docker compose run --rm --no-deps -v "$PWD:/work" -w /work/services/intelligence \
  --entrypoint sh intelligence -c "unset INTERNAL_SERVICE_TOKEN; pytest -q"  # 128 passed
```

## Импорт объявлений ADS API

В Market Service встроен фоновый импорт из [ads-api.ru](https://ads-api.ru)
(отдельный седьмой сервис не создаётся). Задаётся в `.env`:

```env
ADS_ENABLED=true
ADS_API_USER=<email учётной записи ads-api.ru>
ADS_API_TOKEN=<токен; только .env, не в git>
ADS_MIN_INTERVAL_SECONDS=6   # минимум 5 по условиям API
ADS_CATEGORIES=2,3,4,5,6,7,8  # после завершения backfill автофинализатор добавит 22
```

Воркер сам загружает исторические и инкрементальные интервалы, проверяет
актуальность, нормализует данные, пишет их в PostgreSQL (`ads_*`) и проецирует
в ClickHouse (`scope=system`) для поиска/аналитики/оценки. Ограничения API
(один запрос в ≥5 с, ≤1000 записей на ответ, `withphone=0`) соблюдаются
централизованным PostgreSQL rate limiter; подробности и ограничения —
[`docs/architecture/ADS_IMPORT.md`](docs/architecture/ADS_IMPORT.md).

Для полной истории включён `ADS_BACKFILL_ENABLED=true`: воркер сканирует все
версии недвижимости и транспорта по возрастанию внутреннего `id` через
`startid` (категории 2–8 и 22; 21 — тот же набор строк, не сканируется),
в свободных слотах лимитера, уступая инкрементальной загрузке и checkfeed.
По разведке API это ≈199 млн строк недвижимости + ≈8–10 млн транспорта,
ETA — недели; прогресс виден в панели импорта, состояние хранится в
`ads_backfill_scans` и переживает рестарт. Приоритет задаётся
`ADS_BACKFILL_PRIORITY_REGION` и `ADS_BACKFILL_CATEGORY_ORDER`: на сервере
сначала Иркутская область (земля → квартиры → остальное → транспорт:
`5,2,4,7,6,3,8,22`), затем все регионы в том же порядке; прогресс all-region
категорий сохраняется между проходами. Дополнительные версии
API за тот же месяц сохраняются в `ads_version_extras`; для экономии места
новые строки не дублируют `description`/`normalized` JSONB (сырьё и
описание — в `raw`). На сервере PostgreSQL вынесен на отдельный HDD
(`POSTGRES_DATA_DIR`).

**Статус 17.12 14:00 UTC:** иркутский проход завершён 8/8 (2 490 951 версия;
транспорт 91 334, CH `vehicle`), идёт общий проход по регионам — земля
running (3 950 стр., 4 076 874 земельных версий); всего 6 876 291 версия;
ClickHouse rows=obs, дублей 0; инкремент с категорией 22 проверен live;
**агрегаты/срезы 51/51**, **orphans 0**, PG-тюнинг, FK-индекс 0010 и
provider-индекс 0011 (тяжёлые сканы worker'а устранены) применены;
full restore 125256Z — PASSED 1 173 с; ETA земли ~1,5–2 суток, общая —
~4–8 недель. После 16/16 и `verify=COMPLETE`
таймер `ocenka-backfill-finalize.timer` автоматически вернёт
`ADS_INCREMENTAL_INTERVAL_MINUTES=5`, добавит 22 в `ADS_CATEGORIES`,
пересоздаст market, проверит incremental/verify/data quality и сделает
core-бэкап. Детали и ETA — [`PROGRESS.md`](PROGRESS.md),
[`docs/audit/FINAL_REPORT.md`](docs/audit/FINAL_REPORT.md),
[`docs/runbooks/ADS_BACKFILL_COMPLETION.md`](docs/runbooks/ADS_BACKFILL_COMPLETION.md).

Администрирование: «Администрирование» → вкладка «Импорт объявлений»
(`orgadmin@ocenka.local`; право `market.ads`). Там же запуск/пауза, историческая
загрузка по категориям/региону/периоду, статистика источников, качества,
актуальности и ошибок. Метрики Prometheus: `market_ads_*` на `/metrics` market.

## Рынок данных (Market)

```bash
# генератор (потоковый, фиксированный seed; большие прогоны — только явно)
make market-generate SCALE=100000 SEED=42 CONCURRENCY=4

# импорт CSV/JSONL/Parquet через API (202 + polling статуса партии)
# см. docs/runbooks/MARKET_INGESTION.md

make market-benchmark SCALE=100000 QUERIES=200
make market-replay-test
```

Целевые SLO для 160 млн наблюдений — `docs/performance/MARKET_BENCHMARK.md`.
Полномасштабная приёмка на 160 млн требует выделенного стенда; на dev-машине
статус таких измерений — `not tested`, а не «passed».

## Эксплуатация

```bash
make backup                          # PostgreSQL + DDL ClickHouse + листинг S3
make restore-test BACKUP=backups/... # восстановление в отдельном окружении
make down                            # остановка (volumes сохраняются)
make logs core                       # логи сервиса
```

Runbooks: `docs/runbooks/` (backup/restore, DLQ/retry, обновления, IdP, LLM,
инциденты, импорт рынка).

## Текущее состояние и ограничения

Фактическое состояние, матрица AC01–AC30 и известные блокеры —
[`docs/IMPLEMENTATION_STATUS.md`](docs/IMPLEMENTATION_STATUS.md). Кратко:

- шесть сервисов, инфраструктура, сквозной E2E (95 проверок) и unit-тесты — работают;
- integration-тесты зелёные (`go test -tags=integration ./tests/integration/...`, свежая БД — 27–45 с);
- фронтенд проверяется в браузере: `make ui-check` — 36 проверок, 0 провалено;
- паритет с legacy: **58 перенесено и проверено / 0 частично / 16 заменено осознанно / 0 не перенесено**;
- сервер `home`: web — <http://192.168.0.28:8080> и
  <https://192.168.0.28:8443> (Caddy `tls internal`, CA
  `/home/igor/ocenka-web-ca.crt`; HTTP сохранён); Netdata —
  <http://192.168.0.28:19998> и <https://192.168.0.28:19997> (CA
  `/home/igor/ocenka-netdata-ca.crt`); оба CA самоподписанные, только LAN;
- рынок: на сервере `home` работает импорт ADS API (реальные объявления ads-api.ru,
  `ads:*`; см. [`docs/architecture/ADS_IMPORT.md`](docs/architecture/ADS_IMPORT.md));
  идёт полная выгрузка истории (~199 млн версий недвижимости + ~8–10 млн
  транспорта, ETA — недели, PostgreSQL на HDD); иркутский проход завершён
  (8/8, 2 490 951 версия), идёт общий проход (земля; 6,88 млн версий на
  14:00 UTC, 3 950 стр., ID 589,3 млн); синтетические строки dev-БД удалены по требованию владельца,
  поиск и аналитика проверены на реальных данных; исторические замеры на
  160 млн — в `docs/performance/MARKET_BENCHMARK.md`;
- качество данных ADS: единицы площади земли приведены к м² (v3–v5; на
  14:00 UTC земля 4 076 874; DQ 13:22: converted 3 909 237, unverified 5 508,
  out 98, pending 0; медианы 1 300 м² / 600 000 ₽ / 371 ₽/м²; осиротевших
  listings **0** — 2 939 экспортированы и удалены); дубли
  observation_id в CH устранены (0014–0016;
  rows=obs, дублей 0, включая смену города/региона; 0016 — партиции по месяцу
  МСК и ORDER BY `(scope_key, observation_id)`); снимок качества —
  [`docs/audit/ADS_DATA_QUALITY_20261216.md`](docs/audit/ADS_DATA_QUALITY_20261216.md);
- B9/отчёты: зарегистрирован DOCX-шаблон `valuation_report_v1` v2
  (`0005_valuation_template_v2`, `requires_review`): титульный лист, общие
  сведения, методические основания, `{{REPORT_BODY}}`, подписи; новые
  черновики получают `template_requires_review`; старые final не
  пересобирались; методическая проверка/утверждение — за владельцем;
  [`docs/runbooks/REPORT_TEMPLATES.md`](docs/runbooks/REPORT_TEMPLATES.md);
- бэкапы: tiered-схема (core daily + full weekly) на HDD; **17.12 12:52–13:12**
  сняты fresh full `20261217T125256Z` (dump 3 735 673 981 Б, 12 мин 33 с;
  6,7 млн версий) и core `20261217T130634Z` (5 мин 41 с); core restore —
  PASSED 7 с; **full restore 125256Z — PASSED 1 173 с** (6,53 млн версий,
  2 939 orphans как в снимке до очистки); шифрованная off-host
  копия (`D:\ocenka-offhost`, AES-256): `ocenka-backup-20261217T132219Z`
  (3 683 807 840 Б, sha256 `b8dacabe…`, 59+59 файлов OK; preflight weekly
  3,5 ГБ → required 16,6 ГБ) и **ежедневная core-only** (`Ocenka Offhost Core`,
  10:05; ~1,2 МБ, восстановление проверено); `scripts/backup/pull-offhost.ps1`,
  [`docs/runbooks/SERVER_BACKUP.md`](docs/runbooks/SERVER_BACKUP.md);
  preflight требует ~4,2× full + 2 ГБ; при нехватке weekly wrapper
  (`-AutoCoreFallback`) уходит в CoreOnly; на финальном объёме full ~146 ГБ
  требует ~615 ГБ — нужен внешний диск >=500–600 ГБ (или server weekly full +
  daily core-only off-host);
- миграция SQLite/localStorage (AC16) выполнена как импорт legacy-данных с dry-run
  (`docs/runbooks/LEGACY_IMPORT.md`); localStorage и `analytics_properties` требуют решения владельца данных;
- приёмка SLO на 160 млн наблюдений — `blocked`: сценарий и пороги готовы
  (`docs/runbooks/AC29_160M_ACCEPTANCE.md`), прогона на стенде не было.

## Структура репозитория

```text
apps/web/                 # frontend (статика, React через vendored Babel)
services/{core,control,market,valuation,intelligence,report}/
contracts/{openapi,events,schemas}/
infrastructure/{caddy,postgres,rabbitmq,storage,identity,clickhouse}/
libs/go/                  # общие технические библиотеки (не бизнес-логика)
legacy/                   # исходный монолит (Strangler Fig, не в runtime)
scripts/                  # bootstrap, задачи, backup, тесты рынка
tests/{integration,e2e,fixtures}/
docs/{audit,architecture,adr,runbooks,performance,guides,screenshots}/
```

## Безопасность

- Секреты только в `.env` (в git не попадает); `.env.example` без реальных значений.
- OIDC Authorization Code + PKCE, HttpOnly cookie, серверные сессии с отзывом.
- Tenant isolation: `tenant_id NOT NULL` + RLS + проверка принадлежности объекта.
- Внутренние API и БД не публикуются наружу; Caddy проксирует только `/api/*` и `/dex/*`.
- LLM/OCR по умолчанию выключены; документы не отправляются внешним провайдерам.

## Лицензия и данные

Демонстрационные данные (dev-seed, фикстуры) — синтетические. На сервере
`home` рыночные объявления загружаются из внешнего ADS API и помечаются
источником `ads:<source>`; персональные контактные данные из API не
сохраняются. Реальные документы клиентов в тестах не используются. Отчёт,
сгенерированный системой, не считается юридически подтверждённой оценкой и
требует экспертной проверки методики.

## 17.12.2026 — новые отчёты и проверки

- [UX_AUDIT_20261217.md](docs/audit/UX_AUDIT_20261217.md) — Web Interface Guidelines/UX-аудит;
  Playwright: `npm run ui:playwright -- --base http://192.168.0.28:8080` (нужен `OCENKA_PW`;
  `playwright-core` в devDependencies) — 63/63 PASS после исправлений.
- [CAPACITY_FORECAST_20261217.md](docs/audit/CAPACITY_FORECAST_20261217.md) — прогноз дисков
  до 210M: SAFE=1, HDD 52.08%, `/` 75.79% (узкое место; очистка/расширение до 220–240M);
  [DISK_CAPACITY_WARNINGS.md](docs/runbooks/DISK_CAPACITY_WARNINGS.md) — ранние алерты
  (70/80% и forecast), 6 Netdata alarms, hourly capacity timer.
- [PG_CH_CONSISTENCY_20261217.md](docs/audit/PG_CH_CONSISTENCY_20261217.md) — PASS
  (versions diff 0, listings −360 в допуске, дубли/сироты 0).
- [ANALYTICS_PERF_20261217.md](docs/performance/ANALYTICS_PERF_20261217.md) — замер на 8,6 млн
  версий: поиск 4 950/5 121 мс (SLO не выполняется), витрина 0,10–0,39 с, ads/overview 20,2 с;
  узкое место — `FINAL` в ClickHouse; рекомендации P0/P1.
- Orphan fix: `UpsertChecks` больше не создаёт listings для неизвестных checkfeed-объявлений;
  `scripts/server/ocenka-cleanup-orphans.sh`, проверка в `ocenka-backfill-verify.sh`.

## 18.12.2026 — три роли и Аналитика рынка v2

- **Роли:** `platform_admin`, `org_admin`, `appraiser`; `reviewer` объединён с
  `appraiser` миграцией
  [`0006_three_roles.sql`](services/control/migrations/0006_three_roles.sql).
  `reviewer@ocenka.local` — `appraiser` в обеих организациях, лицензии и
  членства сохранены; сценарии — в
  [`MANUAL_ROLE_SCENARIOS.md`](docs/runbooks/MANUAL_ROLE_SCENARIOS.md).
- **Аналитика:** 6 подразделов UI, 8 эндпоинтов
  `/api/v1/market/analytics/v2/*`, витрины `analytics_monthly_v2`,
  `analytics_monthly_counts_v2`, `analytics_current_v2`, `listing_lifecycle`,
  `listings_latest`; CSV по всем разделам; предупреждения о неполном backfill
  и смешанных сегментах.
- **Отчёт итерации:** [`ANALYTICS_REWORK_REPORT_20261218.md`](docs/audit/ANALYTICS_REWORK_REPORT_20261218.md)
  (аудит, формулы, тесты, производительность до/после, ограничения).
- **Проверки:** Playwright UI — **92/92**, API-верификация — **78/78**,
  legacy UX — **63/63**; Go unit/contract — PASS. Артефакты:
  [`analytics-v2-playwright-report.json`](docs/performance/analytics-v2-playwright-report.json),
  [`analytics-v2-verification.json`](docs/performance/analytics-v2-verification.json),
  [`docs/screenshots/analytics-v2/`](docs/screenshots/analytics-v2/).
- **Backfill не остановлен:** на 14:09 UTC 14 652 465 версий, 6,948% плана,
  running=1, failed=0, heartbeat 14:09:12Z. 210M не загружены.

## 18–19.12.2026 — переработка процесса оценки и подбора аналогов

- **Аудит:** [VALUATION_WORKFLOW_AUDIT.md](docs/audit/VALUATION_WORKFLOW_AUDIT.md)
  + приложения `docs/audit/workflow/`, 38 baseline-скриншотов
  `docs/screenshots/workflow-audit/`.
- **Итоговый отчёт по 22 пунктам:**
  [VALUATION_WORKFLOW_REWORK_REPORT_20261219.md](docs/audit/VALUATION_WORKFLOW_REWORK_REPORT_20261219.md)
  (16 выполнено, 6 частично, 0 не проверено целиком; доказательства, замеры,
  ограничения). Руководство:
  [VALUATION_WORKFLOW_USER_GUIDE.md](docs/guides/VALUATION_WORKFLOW_USER_GUIDE.md).
- **Что изменилось:** 9 целевых вкладок + постоянная шапка; готовность
  (`POST readiness` + valuation `validate`), независимые требования методик,
  «Завершить подбор», массовые действия, формы cost/income/combined с НЦС,
  сравнение (19 строк), расширенный поиск (54 поля DTO), объяснимый score
  `workflow-v1`, H3-карта, полная карточка объекта (галерея/история/дубли),
  stale-флаги и исправленные 409/422. Архитектура:
  [ANALOG_SEARCH.md](docs/architecture/ANALOG_SEARCH.md),
  [CORE_SERVICE.md](docs/architecture/CORE_SERVICE.md) §18,
  [VALUATION_METHODS.md](docs/architecture/VALUATION_METHODS.md).
- **Проверки:** Playwright search **109/109**, compare **154/154**, methods
  **33/33**, card **224/224**, legacy UX **63/63**; check-syntax 46/46,
  check-render/wiring PASSED; Go core/valuation/market/control **27 ok / 0 FAIL**;
  P0 smoke — 2 100 000 (7 шагов), cost — 34 200 000 (6), income — 7 776 000 (3).
- **Деплой/данные:** задеплоен `e29e951` (12/12 healthy; backfill на 16:12 UTC —
  14 832 515 версий, ≈7,06 %, failed=0; 3 smoke-проекта ARCHIVED, пользовательский
  проект r13 — 5 approved/45 proposed/0 расчётов не изменён). 210M, реальные
  PostGIS-справочники, аналитика v2 в карточке/сравнении и живые UI-мутации —
  в ограничениях отчёта. 13 скриншотов: `docs/screenshots/workflow-rework/`.
