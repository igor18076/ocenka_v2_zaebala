# PROGRESS — домашний сервер и ADS-импорт

Обновлено: 2026-12-16 (Asia/Irkutsk). Ветка: `refactor/six-service-platform`.

## Сервер `home` (192.168.0.28)

### Аудит (факты)

- ОС: Ubuntu 26.04.1 LTS (Resolute Raccoon), kernel 7.0.0-48-generic, x86_64.
- CPU: Intel Xeon E5-2680 v4, 14 ядер / 28 потоков.
- RAM: 61 ГиБ, swap 8 ГиБ (файл `/swap.img`).
- Диски: SSD 477 ГБ Kingston SKC400S (`/dev/sda`, LVM), HDD 1.8 ТБ
  ST2000VX008 (`/dev/sdb1`, NTFS, не монтировался и не изменялся).
  Корневой LV расширен 100 → 466 ГиБ (`lvextend` + `resize2fs`).
- SMART: оба диска `PASSED`; температура sda ~33 °C, sdb ~31–32 °C.
- Сеть: `enp9s0` 192.168.0.28/24, шлюз 192.168.0.1. До работ снаружи был
  открыт только SSH:22.
- Установлено: Docker 29.1.3 (docker.io), Compose v2.40.3, Go 1.26.8, make,
  smartmontools, lm-sensors, Netdata v2.13.0, Caddy 2.6.2.
- Docker daemon: json-file, `max-size=10m`, `max-file=3`, `live-restore=true`.
- UFW: default deny incoming; 22, 8080, 19998 разрешены только из
  `192.168.0.0/24`; sshd не менялся.
- `igor` — в группе docker; `NOPASSWD` sudo включён по решению владельца
  (`/etc/sudoers.d/90-ocenka`), пароль в файлы/репозиторий не записан.
- `journald`: SystemMaxUse=500M, SystemMaxFileSize=50M, MaxRetentionSec=14d.

### Проект

- `/opt/ocenka` — публичный репозиторий `igor18076/ocenka_v2_zaebala`
  (ветка `main`). 12 контейнеров healthy (postgres, clickhouse, minio,
  rabbitmq, dex, control, core, market, valuation, intelligence, report, web).
- Web: <http://192.168.0.28:8080>, опубликован только на LAN-IP
  (`OCENKA_BIND_ADDR=192.168.0.28`); UFW — дополнительный слой. Smoke 4/4,
  OIDC-вход проверен, route-sweep 10/10.
- Сборка образов на сервере шла очень медленно (Docker Hub); образы загружены
  с локальной машины (`docker save` → `scp` → `docker load`). Для повторных
  запусков — `OCENKA_SKIP_BUILD=1 make up` (миграции/seed/запуск/smoke есть,
  сборки нет).
- `.env` на сервере — 0600; ADS-токен и dev-пароль только там и в
  `/home/igor/ocenka-secrets.txt`; в Git/логи не попали (проверка по
  `ads_api_requests` — 0 вхождений).

### Мониторинг (Netdata + Caddy)

- Netdata v2.13.0 на `127.0.0.1:19999`; доступ из LAN —
  <http://192.168.0.28:19998> через Caddy basic auth (логин `admin`, пароль в
  `/home/igor/ocenka-secrets.txt`). `19999` снаружи не слушает (UFW + bind).
- Собираются: CPU/load/температура (`coretemp` Package ≈31 °C), RAM/swap, диски
  (место/IOPS/скорость), SMART sda/sdb, сеть, Docker (12 контейнеров, cgroup
  CPU/RAM, health/unhealthy, рестарты через `ocenka-docker-restarts.timer`),
  systemd units, PostgreSQL (роль `netdata_monitor`, 7 БД, connections, размер,
  rollback ratio), HTTP-проверки web `/healthz`, OIDC discovery, `/api/v1/me`
  (401 — норма), Prometheus-scrape `/metrics` сервисов (включая ADS-метрики
  `market_ads_*`).
- Retention: tier0 2 ГиБ/14д, tier1 1 ГиБ/90д, tier2 1 ГиБ/1г; health log 5д.
- Алерты: внешние каналы выключены; `SEND_SYSLOG=YES`, `SEND_CUSTOM=YES`;
  syslog (`local6`) + `/var/backups/ocenka-alerts/alerts.log`; добавлены
  `ocenka_ads_import_paused` и `ocenka_ads_queue_failed` (warn > 0). Самотесты
  доставки пройдены, фактические алерты loaded и CLEAR; активных WARNING/
  CRITICAL на момент проверки нет.
- WARNING `postgres_db_transactions_rollback_ratio` для `ocenka_report`:
  причина — read-only `pending_events()` открывал SQLAlchemy-сессию без
  `commit`, `close()` делал ROLLBACK каждые 0.5 с. Исправлено `session.commit()`
  в `services/report/app/repository.py` (`pending_events` и `message_seen`);
  после рестарта report xact_rollback остановился, алерт CLEAR.
- Netdata Logs без Netdata Cloud SSO недоступен (локальная функция → HTTP 412);
  системные логи — `journalctl`, логи сервисов — `docker compose logs`,
  ошибки импорта — вкладка «Импорт объявлений». Отражено в документации.

### Бэкапы

- `scripts/server/backup.sh` + `ocenka-backup.service/timer` (03:00 МСК =
  00:00 UTC, Persistent=true, enabled). Хранение `/opt/backups/ocenka/{daily,weekly}`,
  root-only 0700/0600, 7 daily + 4 weekly, flock, SHA256SUMS, манифест.
- Последний бэкап: `daily/20261216T143919Z`, **67 МБ**, 15 файлов, SHA OK;
  внутри PostgreSQL `pg_dumpall` (6 БД, 14 ролей), ClickHouse Native
  (listings_history/current, observation_registry, market_aggregates,
  market_dimensions, schema_migrations), MinIO tar (170 записей), секреты
  (`.env`, Dex config) root-only. ClickHouse `ingest_staging` исключён.
- Восстановление PostgreSQL проверено на актуальных данных: временный контейнер
  (`--network none`), 97 таблиц, 96 non-extension таблиц совпали с дампом,
  ADS-таблицы: ads_listings 27 918, ads_versions 24 906, ads_actual_checks
  3 015, ads_price_history 25 147 и др., 14 ролей; контейнер удалён.
- Восстановление ClickHouse проверено: все 5 непустых таблиц загружены в
  `market_restore_test`; Native/FINAL: current 24 906, history 27 870,
  observation_registry 24 906, aggregates 2 736, dimensions 243; тестовая БД
  удалена, production не изменялась. Нюанс: физический count до дампа больше
  Native/FINAL из-за ReplacingMergeTree (описано в SERVER_BACKUP.md).
- MinIO: архив читается, tar распаковывается; полный restore MinIO не
  выполнялся. Off-host копии и шифрования нет (TODO).

## ADS API импорт

Реализовано в Market Service (седьмой сервис не создаётся):

- `services/market/internal/ads`: клиент API, централизованный rate limiter в
  PostgreSQL, историческая/инкрементальная загрузка, проверка актуальности,
  нормализация, запись в PostgreSQL и проекция в ClickHouse.
- Миграции market: `0005_ads.sql` (listings/versions/price history/checks/jobs/
  intervals/cursors/requests/param defs/rate limit/state), `0006_ads_normalization_version.sql`.
  Миграция control `0005_market_ads_permission.sql` (право `market.ads`,
  licenseExempt, роли platform_admin + org_admin).
- Ограничения API: `withphone=0` (все запросы listings), лимит 1000, минимум 5 с
  (по умолчанию 6), 429 увеличивает интервал (до 120 с), сетевые ретраи с
  backoff, пауза при 401/402/403/452/455. TLS не отключается. Токен/user не
  попадают в журнал запросов и ошибки.
- Историческая загрузка: разбиение интервалов по времени (C+1с), при
  необходимости — по источникам/категориям; статус `incomplete`, если полноту
  обеспечить нельзя. Инкрементальные окна с курсором и перекрытием 15 мин.
  Проверка актуальности по источникам 3,4,5,6,10; отсутствие проверки не
  означает снятие.
- Нормализация: человекочитаемые и кодовые `params`, фолбэк площади/комнат из
  заголовка, категории/тип/сделка/цена/площадь/комнаты/этаж/координаты/цена за
  м², флаги аномалий и quality_score; `phone/person/contactname` удаляются.
  Сохранённые raw переобрабатываются при смене версии нормализации.
- Админ-панель: «Администрирование» → «Импорт объявлений»
  (`apps/web/js/components/import-panel.jsx`), автообновление 10 с, панель
  показателей/статусов/прогресса/графика, запуск/пауза, историческая загрузка,
  источники, качество, актуальность, ошибки с фильтром.
- Аналитика: макро-пересборка агрегатов/срезов scope=system раз в 15 мин;
  «Аналитика рынка» показывает реальные медианы и динамику (проверено под
  appraiser@ocenka.local; аналитические маршруты требуют лицензию, панель
  импорта — нет).
- Право `market.ads` licenseExempt; org_admin имеет его и лицензию не требует.
  Для аналитики нужен пользователь с лицензией (appraiser/reviewer).
  platform_admin с правом `market.ads` должен выбрать активную организацию
  (требование существующего core для tenant-маршрутов).

### Факты проверки на сервере (на 2026-12-16 ~14:45 UTC; значения растут)

- 27 918 объявлений, 24 906 версий, 25 147 записей истории цен, 3 015 проверок.
- 123 запроса к API, все `ok`; минимальный интервал между стартами запросов
  6,20 с (47 интервалов), максимум 202 с (простой очереди).
- Дублей 0: `(source_id, avitoid)` — 0, `(source_id, avitoid, version_month)` — 0,
  история цен — 0. Повторная историческая загрузка того же окна: 3 157
  пропущено, 563 обновлено, 8 новых.
- Покрытие площади 24 892/24 906 (99,94%), комнат 15 315/24 906, цена за м²
  24 892, средний quality_score 99,2. Актуальность: 27 063 actual, 855
  inactive, проверено 3 015, не проверялось 24 903.
- ClickHouse: FINAL 28 308 строк history, 25 026 current (на момент бэкапа);
  поиск 200 (Москва, квартиры, продажа) — 200 записей, 0 дублей в выдаче;
  аналитика: 2 736 агрегатов и 243 среза; медиана ₽/м² по квартирам Москвы
  ~160 тыс.
- Пауза/запуск через BFF: 200, статус меняется paused → running; историческая
  загрузка через BFF: 201, прогресс в панели.
- Gitleaks/секреты: токен и email не встречаются в `ads_api_requests`
  (0 совпадений), в отслеживаемых файлах репозитория — 0.

### Тесты

- `go build ./libs/... ./services/...` — успешно.
- `go test ./services/market/... ./services/core/... ./services/control/...` — успешно;
  полный `go test ./libs/... ./services/...` — успешно.
- report: `pytest` (в контейнере `ocenka/report:local`, код смонтирован) —
  **119 passed, 1 warning in 12.49s**.
- Browser: админ-панель импорта (orgadmin) — 200 overview и отрисовка;
  аналитика (appraiser, лицензированный) — все 4 API 200; route-sweep 10/10.

## Что ещё не проверено / осталось

- Перезагрузка сервера: автозапуск Docker/контейнеров/Netdata/Caddy/бэкап-таймера
  и возобновление ADS-импорта (проверка планируется после завершения работ
  server-ops).
- Тест паузы импорта при неверном ADS-токене (планируется; код и алерт готовы).
- Drill восстановления MinIO и полного ClickHouse на реальном стеке (выборочно
  проверено; см. SERVER_BACKUP.md).
- ClickHouse хранит несколько наблюдений одного объявления за месяц при
  обновлении raw поставщиком (PG — одна версия); для поиска возможны повторы
  наблюдений; план — стабилизировать ключ или дедупликация в поиске.
- Netdata Logs без Cloud SSO; Docker logging driver оставлен json-file.
- TLS для web/Netdata (сейчас HTTP в LAN, Netdata basic auth по HTTP).
- Off-host копии бэкапов, шифрование, RPO 24 ч.
- Дальнейшее развитие оценки: качество/достаточность данных, ML-модели,
  расширение исторической загрузки на длинные периоды.
