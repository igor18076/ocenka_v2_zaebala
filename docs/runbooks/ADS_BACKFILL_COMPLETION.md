# Runbook: завершение полной выгрузки ADS и финальная пересборка аналитики

Обновлено: 2026-12-16 (после приоритета Иркутской области и дедупликации аналитики).

## 1. Что считается завершением

Полная выгрузка — это **16 задач** в `ads_backfill_scans`:

- приоритетный регион (`ADS_BACKFILL_PRIORITY_REGION`, на сервере
  `Иркутская область`): категории `5,2,4,7,6,3,8,22` — priority 1–8;
- общий проход по всем регионам: те же категории — priority 100–107.

Категория 22 — «Автомобили» (cat1=21 «Транспорт», cat2=22). API по
`category_id=21` и `category_id=22` отдаёт **одинаковые строки** (21 —
родительский раздел, 22 — листовой), поэтому сканируется только 22, чтобы не
дублировать выгрузку. Транспорт нормализуется в `domain='vehicle'`,
`property_type='car'`; поиск и аналитика недвижимости фильтруют
`domain='real_estate'` и с транспортом не смешиваются.

Каждая задача сканирует `startid` от 1 до конца категории/региона и
завершается при `<1000` строк на странице (`status='done'`). Критерии
готовности:

1. `done = 16`, `failed = 0`, `pending = 0`, `running = 0`;
2. нет роста `last_error`, нет 429-шторма (единичные 429 после сбоев/ретраев
   допустимы, но интервал должен оставаться 6 с);
3. витрины `market_aggregates` **и** `market_dimensions` пересобраны за все
   месяцы, где есть версии;
4. проверочный скрипт `scripts/server/ocenka-backfill-verify.sh` выходит с
   кодом 0 (`COMPLETE`);
5. контрольные запросы поиска/аналитики/оценки работают, отчёт формируется.

Важно: `rows_received` может превысить оценку `210 000 000`, потому что
Иркутская область сканируется дважды (приоритетный проход + общий проход), а
транспорт (22) добавляет ещё ориентировочно 8–10 млн строк (оценка по
сэмплам ID-диапазона; точное число станет известно после скана). Повторные
строки идемпотентно обновляются/пропускаются. Критерий полноты — `done=16` и
отсутствие failed, а не точное равенство оценки.

## 2. Мониторинг до завершения

- Админ-панель → «Импорт объявлений» → блок «Полная выгрузка всех объявлений
  (startid)»: регион, категория, текущий ID, страницы/строки, прогресс.
- SQL:
  ```sql
  SELECT category_id, region, priority, status, pages, rows_received, next_start_id
  FROM ads_backfill_scans ORDER BY priority, category_id, region;
  ```
- Проверка полноты и готовности (только чтение):
  ```bash
  cd /opt/ocenka
  ./scripts/server/ocenka-backfill-verify.sh
  ```
  На этапе выгрузки скрипт печатает `IN_PROGRESS` и выходит с кодом 1; после
  завершения и пересборки — `COMPLETE` и код 0.
- Netdata: `market_ads_backfill_progress_percent`, `_active`, `_pages`,
  `_rows_received`, `_categories_done`; алерты stall (30/60 мин),
  disk-guard, backup-status.
- При `failed` задаче: смотреть `last_error`, устранить причину и вернуть
  задачу в работу:
  ```sql
  UPDATE ads_backfill_scans SET status='pending', last_error=''
  WHERE category_id=<id> AND region='<region>';
  ```
  (курсор `next_start_id` не сбрасывать — продолжит с места ошибки).

## 3. Финальная пересборка аналитики

Пока `BackfillActive` (есть pending/running), воркер пересобирает только
текущий и предыдущий месяц. Когда последняя задача становится `done`,
`BackfillActive=false`, и ближайший maintenance (каждые 5 минут, пересборка не
чаще 15 минут) запускает полную пересборку:

- `ADSMonths` — все месяцы из `ads_versions` (до 120);
- `RebuildAggregates` и `RebuildDimensions` по каждому месяцу (таймаут 2 мин
  на месяц; при таймауте/ошибке месяц пропускается до следующего цикла);
- в логе: `ads analytics rebuilt months=<N> aggregate_rows=...`.

На больших месяцах полная пересборка может занять несколько циклов. Проверять:

```bash
docker compose logs --since 30m market | grep 'ads analytics rebuilt'
docker compose logs --since 30m market | grep -E 'rebuild failed|rebuild.*failed' || true
```

Если нужно ускорить старт после завершения — перезапустить market
(`docker compose up -d --force-recreate --wait market`): при старте
выполняется maintenance. Не перезапускать во время активного скана без
необходимости (скан продолжится с курсора).

После пересборки повторно запустить `ocenka-backfill-verify.sh`: должно быть
`COMPLETE`, «Месяцы без агрегатов/срезов» отсутствуют.

Замечание по `market_aggregates`: до фикса дедупликации/во время выгрузки в
таблице могли остаться частичные месяцы; полная пересборка перезаписывает их
через ReplacingMergeTree(rebuilt_at). `market_dimensions` после CH-миграции
0013 также пересобирается за все месяцы.

## 3.1 Автоматическая финализация (таймер, 17.12 02:12 UTC)

Установлен `ocenka-backfill-finalize.timer` (каждые 5 минут) →
`ocenka-backfill-finalize.service` (`Type=oneshot`, root,
`/bin/bash scripts/server/ocenka-backfill-finalize.sh`). Он выполняет
пост-шаги §4–5 автоматически, даже если сессия/оператор отсутствует:

- пока план не завершён (есть pending/running/failed) — тихо выходит 0
  (~1 с; накладных расходов нет);
- когда 16/16 `done`, но `ocenka-backfill-verify.sh` ещё не `COMPLETE`
  (идёт полная пересборка витрин) — пишет `waiting` в
  `state/finalize/finalize.log` и выходит 0 (повтор через 5 минут);
- когда `verify` = `COMPLETE`:
  1. сохраняет `.env` в `state/finalize/env.before-finalize` (0600) и
     выставляет `ADS_INCREMENTAL_INTERVAL_MINUTES=5`, добавляет `22` в
     `ADS_CATEGORIES` (идемпотентно, с поддержкой кавычек);
  2. пересоздаёт market (`docker compose up -d --no-deps market`), ждёт
     `healthy`;
  3. ждёт новый `incremental` job (`created_at >= ENV_APPLIED_AT_EPOCH`)
     со статусом `done` (до 10 минут) — подтверждение возврата инкремента;
  4. повторно запускает `verify` (`verify-after.log`), снимает
     `ocenka-data-quality.sh` (`data-quality.log`), запускает core-бэкап
     (`systemctl start ocenka-backup.service`);
  5. пишет `FINALIZE_STATUS=success` в `state/finalize/finalize.env`.
- При сбое шага — exit 1, таймер повторит; `docker compose up -d --no-deps
  market` вызывается идемпотентно на каждом запуске (закрывает сбой «env
  записан, market ещё не пересоздан» — следующий запуск применит env и
  пересоздаст контейнер только при отличии конфигурации); после `success` —
  мгновенный выход.
- Ручной запуск: `sudo ./scripts/server/ocenka-backfill-finalize.sh`;
  только проверка: `... --dry-run` (ничего не меняет).

Состояние и логи (root, HDD):
`/mnt/ocenka-data/backups/ocenka/state/finalize/` — `finalize.env`,
`finalize.log`, `verify.log`, `verify-after.log`, `data-quality.log`,
`env.before-finalize` (содержит секреты, 0600, не коммитить/не копировать в
открытом виде), `market-up.log`.

Проверено 17.12 02:10–02:12 UTC на сервере:
- таймер включён, следующий запуск 02:15 UTC;
- `--dry-run`: `plan total=16 done=8 active=8 failed=0`, exit 0; SHA-256
  `.env` до/после совпал;
- ручной запуск systemd-юнита: 1 с, `Result=success`, exit 0, `.env` не
  изменён;
- автоматический запуск таймера 02:15:01 UTC: service success (<1 с, no-op),
  `.env` не изменён, state/finalize пуст (до завершения плана), next 02:20;
- mock-прогон полной ветки (16/16 → env → market healthy → incremental done →
  verify → data quality → core backup → success) и повторный запуск
  (идемпотентность) — успешно (локальный harness);
- mock-прогон ветки сбоя/повтора (env уже применён, incremental `running`):
  первый запуск — exit 1 без `FINALIZE_STATUS=success`; после `done` второй
  запуск — success; `compose up` вызывается идемпотентно в обоих — успешно.

Мониторинг: watcher (`netdata-ads-backfill-watch.sh`) публикует
`ocenka.ads.finalize_status` (0/1/2) и `ocenka.ads.finalize_failed`; Netdata
alarm `ocenka_ads_backfill_finalize_failed` срабатывает, если таймер не
active или последний запуск сервиса = failed. 17.12 05:00 UTC: 4/4
backfill-алерта CLEAR, health перезагружен. (Заодно исправлен дефект watcher:
экспоненциальная запись `rows_received` ≥1e6 ломала `is_num`; state застыл
на 21:13 UTC, алерты не публиковались ~7,5 ч — см. SERVER_INFRA §5.)
Тест отказа: mock `systemctl` → `finalize_failed=1` → **CRITICAL 1** через
~130 с; после восстановления — **CLEAR 0** (down-delay 5 мин), таймеры active.
Дополнительно (17.12 11:50 UTC): alarm `ocenka_ads_backfill_completion_pending`
(warn >1 ч, crit >2 ч) по gauge `ocenka.ads.completion_pending_seconds` —
сигнализирует, что план 16/16 и `active=0`, но `finalize_status != 2`
(например, зависла пересборка всех витрин/verify-after/incremental/core-бэкап;
`finalize_failed` этот случай не видит). Mock-тесты пройдены; 5/5 алертов CLEAR.
**Риск финальной пересборки (снят 13:19 UTC):** таймаут месяца увеличен
2→10 мин, добавлено логирование длительности; добавлен операторский CLI
`docker compose run --rm --no-deps market rebuild-analytics [YYYY-MM ...]`
(без аргументов — все месяцы из `ads_versions`). Замер: 2022-10 — 0,4 с;
**все 51 месяц — 44,03 с, failed=0**; покрытие `market_aggregates` 51/51,
`market_dimensions` 51/51; verify 13:24 — «агрегаты и срезы пересобраны за все
месяцы». Если после 16/16 фоновая пересборка всё же не успеет — запустить CLI
вручную (после неё повторить verify; finalizer подхватит). Алерт
`completion_pending` (warn 1 ч/crit 2 ч) сигнализирует о зависании.
**PG-тюнинг (12:48 UTC):** `shared_buffers=4GB`, `effective_cache_size=24GB`,
`work_mem=16MB`, `maintenance_work_mem=1GB`, `max_wal_size=4GB`,
`checkpoint_timeout=15min`; postgres пересоздан за 86 с, backfill продолжился,
failed=0; `disk_backlog.sdb` снизился 6,2→~4,5 с (полный бэкап снова поднимает
I/O). **Orphans:** 2 939 экспортированы и удалены 13:22 (orphans 0) после
fresh full+core; PG-миграция 0010 (`ads_versions_listing_idx`) ускорила каскад;
CH checksum 0016 приведён к repo LF; `market migrate` чистый.

Ограничения: финализатор **не** запускает weekly full и off-host pull — они
остаются на штатных таймерах (вс 01:00 UTC / вс 10:00 местного); после
завершения убедиться, что свежий full/off-host есть. Он также не
перегенерирует старые final-отчёты. При постоянной ошибке:
`sudo journalctl -u ocenka-backfill-finalize.service -n 100 --no-pager`,
затем ручной запуск и разбор логов.

## 4. Проверки после завершения

1. `ocenka-backfill-verify.sh` → `COMPLETE` (все 16 задач, витрины за все
   месяцы, переобработка земли v3/v4/v5 завершена: `pending=0`, нет failed,
   дублей `observation_id` в CH истории 0 — проверка после CH 0014–0016;
   0016 дополнительно гарантирует одну строку при смене города/региона
   внутри месяца: партиции по месяцу (МСК), ORDER BY `(scope_key,
   observation_id)`, дедуп по observation_id, bloom-индексы region/city/
   property/deal/source; после инкрементов проверять `dups=0`).
   Если дубли появились — проверить ORDER BY `listings_history` и
   `SearchCandidates`/`GetObservation` (FINAL + latest).
2. `ocenka-data-quality.sh` — итоговый снимок качества/целостности
   (см. `docs/audit/ADS_DATA_QUALITY_20261216.md`): проверить orphan listings,
   `land_area_unit_converted/unverified` (переработка земли v3/v4/v5 должна
   завершиться, pending=0), пропуски `year_built`/`condition`, дубли истории; PG/CH
   сверять после остановки скана (во время выгрузки возможна гонка).
3. Выборочно по категориям/регионам:
   - `SELECT category_id, count(*), min(provider_id::bigint), max(provider_id::bigint) FROM ads_versions GROUP BY 1;`
   - Иркутская область: категории 5/2/4/7/6/3/8/22, число версий;
   - поиск и подбор аналогов по Москве/Иркутску через UI/API;
   - «Аналитика рынка»: все месяцы, медианы, срезы; `series` без фильтров
     должен отдавать все месяцы после пересборки; с city/price — fallback
     `history-v1`.
4. Оценка: демо-проекты/новый проект — поиск, расчёт, черновик, валидация,
   финализация и DOCX/PDF/XLSX; проверить, что новые отчёты получают
   `template_code=valuation_report_v1` и warnings без `template_not_found`.
5. Инфраструктура: `disk-guard`, weekly full backup (RPO ADS ≤7 дней),
   свободное место на HDD; при PG >~1,2–1,4 ТБ — второй носитель/off-host.
6. Обновить `PROGRESS.md`, `TODO.md`, `docs/IMPLEMENTATION_STATUS.md`,
   `docs/audit/REAL_DATA_VALUATION_20261216.md`,
   `docs/audit/ADS_DATA_QUALITY_20261216.md`, сделать финальный отчёт.

## 5. Остаточные ограничения (на момент 18:20 UTC 2026-12-16)

- **Скоростной режим (20:23 UTC):** на сервере `ADS_INCREMENTAL_INTERVAL_MINUTES=1440`
  (инкремент раз в сутки; checkfeed включён), чтобы отдать слоты rate limiter
  полной выгрузке. После завершения backfill вернуть `ADS_INCREMENTAL_INTERVAL_MINUTES=5`
  (или 15), перезапустить market и проверить, что инкремент снова идёт
  (`ads_api_requests` method=listings). Это делает автофинализатор (§3.1):
  ставит 5, добавляет 22 в `ADS_CATEGORIES`, пересоздаёт market и ждёт
  завершения нового incremental job.
- Транспорт включён последней категорией (22, domain=vehicle); 21 — тот же
  набор строк (родитель), отдельно не сканируется. Транспорт не участвует в
  оценке недвижимости, но сохраняется в PG/ClickHouse для полноты данных;
  при ненужности можно убрать 22 из `ADS_BACKFILL_CATEGORY_ORDER` и удалить
  pending-задачи 22 (или оставить как есть).
- ClickHouse хранит все версии; аналитика дедуплицирует по observation_id,
  поиск — по observation_id и listing_id (в выдаче свежая версия объявления;
  история — через `HistoryForListing`).
- Земля: переработка v3/v4/v5 **завершена 20:17:48 UTC** (`pending=0`,
  verify OK): 198 377 из 198 840 converted (99,77%), 177 unverified (0,09%),
  294 без площади, 8 area_out_of_range; медианы: 1 030 м² / 1 000 000 ₽ /
  820–833 ₽/м². По мере общего прохода (01:52 UTC 17.12): земли 540 726,
  converted 539 977 (99,86%), unverified 184, area_null 579,
  area_out_of_range 14; медианы 1 300 м² / 600 000 ₽ / 371 ₽/м². Остался
  только ручной разбор unverified/out-of-range и мелких «м²»-ошибок
  источника (например, «(1 м²)»); актуальные цифры — §4.1
  ADS_DATA_QUALITY_20261216.md.
- `year_built` в ADS 100% null, `condition` отсутствует; год — из описания/
  документов; 2 981 осиротевших listings (без версий) не удалялись.
- B9: технически закрыт DOCX-шаблоном v2 (`0005_valuation_template_v2`,
  `templates/valuation_report_v1/v2.docx`, `requires_review`); новые
  черновики используют его, warnings — `template_requires_review`; старые
  final-отчёты остаются на `system.neutral`. Остаётся методическая/
  юридическая проверка и утверждение шаблона владельцем; ЭП нет. Детали —
  `docs/runbooks/REPORT_TEMPLATES.md`.
- TLS: web HTTP 8080 + HTTPS 8443, Netdata HTTP 19998 + HTTPS 19997 (внутренние
  CA, LAN-only, `SESSION_COOKIE_SECURE=false`); off-host/WAL/PITR нет, второй
  носитель нужен до подхода PG к ~1,2–1,4 ТБ.
- После завершения выгрузки полный rebuild CH/агрегатов и сверка полноты
  выполняются автоматически: воркер пересобирает витрины, затем
  `ocenka-backfill-finalize.timer` (§3.1) ждёт `verify=COMPLETE`, возвращает
  инкремент, проверяет incremental, снимает data quality и делает core-бэкап;
  остаётся проконтролировать свежий weekly full/off-host и финальный отчёт.

**Query hardening (13:56 UTC):** тяжёлые сканы worker'а (`renormalizeBatch`,
`updateBackfillUpper`) блокировали backfill на 6,8 млн строк; теперь
`updateBackfillUpper` использует `MAX(provider_id::numeric)` + частичный
индекс `ads_versions_provider_num_idx` (миграция 0011; 0,128 мс),
`renormalizeBatch` — селективные `UNION ALL` + 60 с timeout. При 210 млн строк
это критично; при зависании смотреть `pg_stat_activity` и алерт stall.
**PG-тюнинг:** `shared_buffers=4GB`, `effective_cache_size=24GB`, `work_mem=16MB`,
`maintenance_work_mem=1GB`, `max_wal_size=4GB`, `checkpoint_timeout=15min`.
