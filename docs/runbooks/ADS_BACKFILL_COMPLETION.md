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

## 4. Проверки после завершения

1. `ocenka-backfill-verify.sh` → `COMPLETE` (все 16 задач, витрины за все
   месяцы, переобработка земли v3/v4/v5 завершена: `pending=0`, нет failed,
   дублей `observation_id` в CH истории 0 — проверка после CH 0014/0015).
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
  (`ads_api_requests` method=listings).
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
  820–833 ₽/м². Остался только ручной разбор 177/8 и мелких «м²»-ошибок
  источника (например, «(1 м²)»).
- `year_built` в ADS 100% null, `condition` отсутствует; год — из описания/
  документов; 3 002 осиротевших listings (без версий) не удалялись.
- B9: `valuation_report_v1` зарегистрирован (встроенный нейтральный
  рендерер, `requires_review`), warnings отдаются в core `GET /reports` и UI;
  нужен собственный методический шаблон и перегенерация старых final-отчётов.
- TLS: web HTTP 8080 + HTTPS 8443, Netdata HTTP 19998 + HTTPS 19997 (внутренние
  CA, LAN-only, `SESSION_COOKIE_SECURE=false`); off-host/WAL/PITR нет, второй
  носитель нужен до подхода PG к ~1,2–1,4 ТБ.
- После завершения выгрузки полный rebuild CH/агрегатов и сверка полноты ещё
  не выполнялись — это следующие шаги.
