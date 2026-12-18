# Market Data Platform — модель данных, ClickHouse, ETL, scope и sizing

Документ описывает фактические решения Market Data Service (`services/market`).
Все DDL — в `services/market/migrations/clickhouse/*.sql` и
`services/market/migrations/*.sql`; код соответствует описанному ниже.

Статус фактов:

- DDL и логика реализованы, компилируются и покрыты unit-тестами
  (`go test ./services/market/...`).
- Миграции и benchmark на реальном ClickHouse **не запускались** в среде
  агента: порты ClickHouse/PostgreSQL/MinIO (`127.0.0.1:8123/5432/9100`)
  недоступны из песочницы агента. Команды и ожидаемые проверки — в
  `docs/runbooks/MARKET_INGESTION.md` и `docs/performance/MARKET_BENCHMARK.md`.
- Производительность на 160 млн/1 млрд наблюдений **не измерена**; статус
  performance acceptance — `not tested` (см. §15–16).

## 1. Назначение и границы

Market Data Service — единственный владелец рыночных наблюдений и ClickHouse.
PostgreSQL `ocenka_market` хранит только метаданные: источники, партии,
checkpoint'ы, манифесты, агрегаты ошибок, watermark публикации, справочник
территорий (PostGIS), реестр ML-датасетов, outbox/inbox. Полного массива
наблюдений в PostgreSQL нет.

```mermaid
flowchart TB
    A[CSV / JSONL / Parquet, .gz] --> M[market: приём файла]
    M --> R[(S3 raw: scope/source/batch/original.ext)]
    M --> P[streaming parse → normalize → dedupe → geo → quality]
    P --> Q[(S3 quarantine: JSONL)]
    P --> L[(S3 parquet chunks + manifests)]
    P --> S[(ClickHouse ingest_staging)]
    S -->|publish после сверки| H[(listings_history)]
    S -->|publish| C[(listings_current)]
    H --> G[(market_aggregates)]
    H --> API[POST /internal/v1/search, /analytics]
    C --> API
    L --> D[ML-датасеты: Parquet + manifest]
    M --> PG[(PostgreSQL: batches, checkpoints, manifests, watermarks)]
    API --> Consumers[Core / Valuation / Intelligence]
```

## 2. Хранилища и роли

| Хранилище | Содержимое | Роль/доступ |
|---|---|---|
| ClickHouse `market` | `listings_history`, `listings_current`, `market_aggregates`, `ingest_staging`, `observation_registry`, `schema_migrations` | `market_migrator` — DDL; `market_app` (роли `market_importer` + `market_reader`) — INSERT/SELECT, `ALTER DELETE` только на staging |
| PostgreSQL `ocenka_market` | `market_sources`, `import_batches`, `batch_checkpoints`, `manifests`, `import_error_summaries`, `published_watermarks`, `geo_reference` (PostGIS), `market_scope_grants`, `market_datasets`, `outbox`, `inbox` | owner — миграции; runtime — DML без DDL; RLS на tenant-owned таблицах |
| S3 raw | неизменяемые оригиналы с sha256 | только market |
| S3 parquet | нормализованные chunks, манифесты, ML-датасеты | только market |
| S3 quarantine | отклонённые строки (JSONL) | только market |

Правила прав выданы миграцией `0003_roles.sql`: `market_reader` — только SELECT;
`market_importer` — INSERT/SELECT + `ALTER DELETE` на `ingest_staging`; история
append-only (грантов на изменение `listings_history` нет). Профиль
`market_app` ограничивает память/время/threads (infrastructure/clickhouse/users.d).

## 3. Модель данных

Разделяются четыре сущности (ТЗ §4.3.2):

| Сущность | Ключ | Где живёт |
|---|---|---|
| listing (объявление) | `listing_id = sha256(scope, source_code, external_id)` | `listings_current` (одна строка на объявление) |
| observation (снимок) | `observation_id = sha256(scope, source, external_id, observed_at, schema_version, normalization_version)` | `listings_history` (append-only) |
| asset (объект) | Core: `assets.id` | не в market |
| comparable snapshot | Core: `comparable_snapshots` | неизменяемая копия полей наблюдения |

Совпадение адреса/текста не считается идентичностью объекта. Межплощадочная
дедупликация — отдельная задача версионируемых связей с confidence; здесь
наблюдения не уничтожаются.

### 3.1. Стабильная идентичность и коллизии

`observation_id` и `listing_id` вычисляются детерминированно
(`internal/identity/identity.go`), без случайного UUID:

```
observation_id = sha256( "id-v1" | scope_key | source_code | external_id |
                         observed_at(UTC, мс) | schema_version |
                         normalization_version )
listing_id     = sha256( "id-v1" | scope_key | source_code | external_id )
```

`observed_at` — дата наблюдения из источника (дата без времени → 00:00 UTC,
это осознанно влияет на идентичность). Версии схемы и нормализации входят в
хеш: изменение правил создаёт новые наблюдения при явном replay, а не меняет
историю.

Обработка коллизий:

1. Криптографическая коллизия sha256 (2⁻¹²⁸) не рассматривается как риск.
2. Реальный риск — семантический: два разных снимка за один `observed_at`
   (источник отдаёт только дату) либо переиспользование `external_id`.
   При совпадении `observation_id` и **разном** `payload_sha256` строка
   отклоняется с кодом `observation_identity_conflict` и уходит в quarantine.
   При совпадении payload — это duplicate (логический счётчик не растёт).
   Лечение — повышение `normalization_version`/`schema_version` и явный replay.
3. `observation_id` включает `scope_key`, поэтому реестр идентичностей
   (`observation_registry`) сортируется по `observation_id` — точечный поиск
   «уже публиковали?» идёт по разреженному индексу, а не сканом scope.

### 3.2. Деньги, площади, координаты

- Деньги — `Decimal(18,2)` + `currency FixedString(3)`; отсутствующее значение —
  `NULL`, не `0`. Валюта `XXX` (ISO 4217) означает «не указана». **Курсов валют
  в сервисе нет**: конвертация не выполняется и не выдумывается; агрегаты
  считаются раздельно по валютам, медианы — по доминирующей валюте.
- Площади нормализуются к м² (`м²`, `сотка`=100 м², `га`=10000 м², `sqft`=0.09290304 м²);
  неизвестная единица — ошибка строки, а не догадка.
- Цена за м² — сохранённая либо вычисленная (`price/area`), с флагом
  `price_per_m2_derived` и quality-флагом.
- Координаты валидируются по диапазонам; пара `lon/lat`, перепутанная местами,
  распознаётся эвристикой `LooksSwapped` и исправляется с флагом
  `coordinate_swapped`; невалидные координаты — ошибка строки.
- H3 resolution 9 (`h3_cell UInt64`) — предфильтр радиуса; точное расстояние
  (haversine) проверяется после. Без координат — отдельная стратегия, расстояние
  `NULL` (никаких фиктивных расстояний).

## 4. ClickHouse DDL: решения и обоснования

### 4.1. `listings_history` (наблюдения)

```sql
ENGINE = ReplacingMergeTree(ingested_at)
PARTITION BY toYYYYMM(observed_at)
ORDER BY (scope_key, region_id, city_id, property_type, deal_type,
          observed_at, listing_id, observation_id, payload_sha256)
```

- **Почему ReplacingMergeTree, а не MergeTree.** Повторная публикация того же
  наблюдения (retry после сбоя, replay, повтор файла спустя время) создаёт
  физические дубли. `payload_sha256` включён в ключ сортировки: у идентичных
  дублей ключ совпадает → FINAL схлопывает их в одну строку; у конфликтующих
  payload (тот же `observation_id`, другое содержимое) ключ разный → строки не
  теряются, а конфликт дополнительно отсекается на импорте. Версия
  `ingested_at` выбирает последнюю физическую запись; содержимое идентичных
  дублей одинаково, поэтому выбор версии не влияет на логику.
- **Корректность чтения до merge.** Все serving-запросы к истории используют
  `FINAL` на ограниченном наборе: обязательные фильтры (scope, домен, период,
  география) + `LIMIT` кандидатов. Это задокументированный контракт, а не
  надежда на фоновые merge. Для витрин `market_aggregates` дедупликация
  выполняется через `FINAL` в подзапросе пересборки (месяц+scope).
- **Партиционирование по `toYYYYMM(observed_at)`.** Отсечение по времени
  наблюдения — основной фильтр исторических оценок. Партиции по городам/tenant
  не создаются (тысячи мелких партиций и перекос).
- **ORDER BY** — стартовая гипотеза ТЗ §4.3.2, расширенная `payload_sha256`.
  Порядок проверяется `EXPLAIN indexes=1` и benchmark; менять только с
  измерением (`scripts/market/explain.sql`).
- **Индексы.** `bloom_filter` на `observation_id`/`listing_id`/`h3_cell`,
  `minmax` на `price`, `price_per_m2`, `area_m2`, `observed_at`. Индексы
  добавлены под конкретные фильтры, а не «на всякий случай»; их влияние
  измеряется benchmark'ом.
- **Кодеки.** ZSTD для строк/описаний, LowCardinality для повторяющихся
  измерений (scope, source, типы, регион/город).
- Длинные описания хранятся отдельной колонкой с ZSTD и **не читаются**
  поисковыми запросами (только выдача одного наблюдения).

### 4.2. `listings_current` (последняя версия объявления)

```sql
ENGINE = ReplacingMergeTree(version)   -- version = toUnixTimestamp64Milli(observed_at)
PARTITION BY tuple()
ORDER BY (scope_key, domain, listing_id)
```

Ключ идентичности объявления стабилен; изменяемые характеристики в ключ не
входят. Чтение — `FINAL`/`argMax` на ограниченном наборе (объявление или
небольшая выборка). Одна партиция: `current` — одна строка на объявление,
партиционирование не даёт отсечения и ломало бы схлопывание версий между
партициями. Позднее (более старое) наблюдение вставляется с меньшей версией и
не перетирает более новую. Снятие объявления — наблюдение с `is_active=0`, а не
удаление строки; факт продажи не выдумывается.

### 4.3. `ingest_staging`

`MergeTree`, `PARTITION BY toYYYYMM(observed_at)`,
`ORDER BY (batch_id, chunk_index, observation_id)`. Строки партии пишутся сюда
до публикации; поиск и аналитика читают **только** `listings_history`.
Это и есть механизм видимости без JOIN: неопубликованная партия физически
отсутствует в истории.

### 4.4. `observation_registry`

`ReplacingMergeTree(first_ingested_at)`, `ORDER BY (observation_id)`.
Дешёвая проверка «уже опубликовано?» точечным `IN`-списком (порциями 2000 id)
и обнаружение конфликтов (`payload_sha256`). Дубли реестра схлопываются по
ключу; чтение — `FINAL` на точном наборе id.

### 4.5. `market_aggregates`

`ReplacingMergeTree(rebuilt_at)`, `PARTITION BY toYYYYMM(month)`,
`ORDER BY (scope_key, domain, region_id, city_id, property_type, deal_type, price_kind, currency, month)`.
Состояния агрегатных функций (`quantileExactState`, `count`, `uniqExact`).
Пересборка после публикации — `INSERT … SELECT` из `listings_history FINAL` по
затронутому месяцу и scope; новая сборка перекрывает старую по `rebuilt_at`,
поэтому повторная публикация не удваивает агрегаты. Аналитика по умолчанию
считает по истории (точный путь); витрины — ускоряющий слой.

### 4.6. Роли ClickHouse

`market_reader` — только SELECT; `market_importer` — INSERT/SELECT + `ALTER
DELETE` на staging; миграции — `market_migrator` (DDL + GRANT). Профиль
runtime-пользователя ограничивает `max_memory_usage`, `max_execution_time`,
`max_threads`, `max_result_rows/bytes`. Клиент дополнительно выставляет
`max_execution_time` и таймауты.

## 5. Поток ETL

```
файл → temp-файл (sha256, лимит) → raw S3 (immutable)
     → parse (CSV/jsonl/parquet; encoding/delimiter/columns)
     → normalize (типы, деньги, площадь, координаты, гео, качество)
     → dedupe в chunk + против registry → quarantine/error summary
     → Parquet chunk (ZSTD) + manifest (rows, min/max, sha256, scope)
     → INSERT staging пачками 10–100 тыс. строк (MARKET_CH_INSERT_BATCH_ROWS)
     → checkpoint (PG: chunk, offset, parquet key/sha, min/max)
     → reconcile (read = accepted + rejected + duplicate)
     → publish: staging → history/current/registry + watermark в PG (одна tx)
     → purge staging + пересборка витрин затронутых месяцев
```

Ключевые ограничения памяти и диска:

| Параметр | Env | Назначение |
|---|---|---|
| размер загрузки | `MARKET_MAX_UPLOAD_BYTES` | лимит файла/тела multipart |
| размер строки | `MARKET_MAX_ROW_BYTES` | защита от гигантских строк; превышение = контролируемая ошибка партии |
| распаковка | `MARKET_MAX_DECOMPRESS_BYTES` | лимит распакованного gzip (gzip распаковывается в temp-файл, чтобы поток был seekable) |
| chunk | `MARKET_CHUNK_TARGET_BYTES` | целевой объём Parquet-chunk (128–512 MiB ориентир; в dev меньше) |
| INSERT | `MARKET_CH_INSERT_BATCH_ROWS` | строк на один INSERT |
| очередь | `MARKET_QUEUE_DEPTH` | backpressure: заполненная очередь → 503, а не OOM |
| workers | `MARKET_IMPORT_WORKERS` | паралленые партии |

Файл никогда не читается в RAM целиком: поток → temp-файл → построчный парсер.
Parquet-вход читается `ReaderAt` побатчево (row group за row group). Память
пропорциональна chunk'у и батчу INSERT, а не размеру файла/партии.

## 6. Публикация, видимость и watermark

Публикация — единственная точка, после которой данные видны поиску:

1. Пока идёт обработка, строки лежат в `ingest_staging` (поиск их не читает).
2. Сверка: `rows_read = rows_accepted + rows_rejected + rows_duplicate`;
   staging-счётчики сверяются с принятыми (`count()` vs `uniqExact(observation_id)`);
   дубли между chunk'ами одной партии переносятся в `rows_duplicate`.
3. `INSERT INTO listings_history … SELECT … FROM ingest_staging WHERE batch_id = ?`
   с `insert_deduplication_token = 'publish:<batch_id>'` — повторный publish
   идемпотентен в пределах окна дедупликации ClickHouse.
4. `INSERT` в `observation_registry` и `listings_current`.
5. Проверка фактической записи: `uniqExact(observation_id)` истории по партии
   должна совпасть с принятыми.
6. `FinalizePublish` в PostgreSQL: статус `published`, `published_watermarks`
   (scope_key → watermark_at = max(observed_at) партии), outbox-события
   `market.imported.v1` + `job.progress.v1` — **одной транзакцией**. Это точка
   фиксации.
7. Очистка staging (best-effort) и пересборка витрин затронутых месяцев
   (best-effort: ошибка витрин не отменяет публикацию).

Почему без тяжёлого JOIN: видимость реализована физическим переносом строк, а не
фильтром по множеству `batch_id` на каждом запросе. Альтернатива (колонка
`published_batch`/watermark + фильтр) требовала бы либо JOIN с множеством
опубликованных партий, либо хранения счётчика в каждой строке и его
согласованного обновления; выбранный вариант дешевле на чтении и проще для
reconcile. Цена — staging дублирует данные до публикации (временное место).

Watermark — не «время импорта», а максимальный `observed_at` опубликованных
данных по scope. Keyset-курсор поиска фиксирует дополнительный снимок
`ingested_at <= snapshot_at`, чтобы страницы не менялись при параллельном
импорте.

## 7. Дедупликация и идемпотентность

Уровни:

1. **Файл.** Уникальный `(tenant_id, idempotency_key)`; повтор файла с тем же
   SHA-256 возвращает существующую партию (`idempotent_replay`), данные не
   переобрабатываются.
2. **Строка в chunk.** `observation_id` → payload; точный дубль = duplicate,
   разный payload = конфликт → quarantine.
3. **Против опубликованного.** `observation_registry` по точному списку id
   (порции 2000) → duplicate/conflict.
4. **Между chunk'ами партии.** На publish: `staging_count - uniqExact` переносится
   в `rows_duplicate`; логический счётчик не растёт.
5. **Повтор после окна дедупликации ClickHouse.** Физические дубли возможны, но
   логика их схлопывает: `ReplacingMergeTree` с `payload_sha256` в ключе +
   `FINAL` на ограниченном наборе; `count(DISTINCT observation_id)`/`uniqExact`
   там, где нужен точный логический счётчик.

Гарантия — at-least-once с идемпотентной записью; exactly-once не заявляется.
`insert_deduplication_token` — дополнительная защита в пределах окна (100 блоков
на партицию), а не основной механизм.

## 8. Scope, ACL и изоляция

| Scope | `scope_key` | Кто видит |
|---|---|---|
| system | `system` | все арендаторы (общий рынок) |
| tenant | `tenant:<uuid>` | только этот арендатор |
| licensed | `licensed:<uuid>` | арендаторы с явным грантом в `market_scope_grants` |

- Tenant/scope в запросах берутся **только** из проверенного контекста
  (`authz.InternalAuth`: Bearer + `X-Tenant-Id`, `X-Permissions`). Любое поле
  `tenant_id`/`scope_key`/`tenant` в теле или query отклоняется с 422
  `scope_injection_rejected` (тест `internal/api/api_test.go`).
- Импорт: `scope` — только `tenant` (по умолчанию) или `system`, причём
  `system` требует `platform.admin`. Файл не может задать scope.
- ACL лицензированных scope — явная таблица; поиск строит список видимых
  `scope_key` и передаёт его параметром в ClickHouse. Одинаковый фильтр
  применяется к поиску, аналитике, истории объявления, выдаче наблюдения,
  Parquet-экспорту и ML-датасетам.
- PostgreSQL RLS (`FORCE ROW LEVEL SECURITY`) на `market_sources`,
  `import_batches`, `batch_checkpoints`, `manifests`,
  `import_error_summaries`, `market_scope_grants`, `market_datasets`:
  контекст `app.tenant_id` задаётся транзакционно (`pgdb.Tenant`).
- S3-ключи: `scope/source/batch_id/...`, presigned URL ≤ 5 минут.

## 9. Поиск и ранжирование

Каскад (`internal/search`, `internal/chstore/search.go`):

1. **Обязательные фильтры**: видимые scope, домен, `ingested_at <= snapshot`,
   `observed_at <= as_of` (по умолчанию — дата оценки/сейчас; `allow_future_observations`
   — только явный флаг, фиксируется в запросе).
2. **Характеристики**: тип объекта/сделки/цены, регион/город, источник, валюта,
   диапазоны цены/площади.
3. **География**: H3-ячейки (если радиус разумен, ≤ 256 ячеек) + bbox
   предфильтр; точное расстояние haversine — после.
4. **Bounded candidates** (18.12.2026, `workflow-v1`): путь `history` **без
   FINAL**: key-scan `ORDER BY observed_at DESC, ingested_at DESC
   LIMIT candidateLimit×10` (2000×10), дедупликация по observation_id/listing_id
   в Go; detail — последняя версия observation_id (`LIMIT 1 BY`) + повторный
   WHERE. Причины и замеры: FINAL 5.66 с → без FINAL 0.45 с. Расширенные
   фильтры, сортировки, `total`/`total_is_lower_bound`, карта H3 и таблица
   весов — в [ANALOG_SEARCH.md](ANALOG_SEARCH.md).
5. **Детерминированный категорийно-зависимый score** (`workflow-v1`):
   `score = Σ weight_i·value_i` (веса профиля категории, Σ=1), критерии geo,
   area, rooms, type, floor, year, building, condition, recency, completeness;
   отсутствие данных → value=0, available=false (вес не перераспределяется,
   чтобы missing не ранжировался выше known mismatch), `coverage`/`missing` в
   explanation. `baseline-v2` с перераспределением веса заменён.
6. **Keyset-пагинация**: курсор = base64url(JSON{cursor version 2, filter hash
   (включая subject/веса), snapshot, sort mode, last values, observation_id}).
   Чужой набор фильтров → 400. Глубокий OFFSET не используется. Сортировки:
   relevance/score_desc, observed_at asc/desc, price asc/desc, price_per_m2
   asc/desc, area asc/desc, distance_asc.

Allowlist: неизвестные поля тела отклоняются строгим декодированием; фильтры и
сортировки проверяются по списку; значения передаются параметрами ClickHouse
(никакой конкатенации пользовательских значений в SQL).

## 10. Аналитика

`POST /internal/v1/analytics`: count (все наблюдения выборки), unique_listings
(отдельно от наблюдений), медиана/квантили цены и цены за м², период,
разбивка по валютам, метод квантилей.

- `exact` → `quantileExactIf`, `approximate` → `quantileIf`; метод возвращается.
- Валюты не смешиваются: медианы по доминирующей валюте (или явно заданной),
  `currencies` — счётчики по каждой.
- На пустой выборке: `empty:true`, числовые поля `null` (значения не выдумываются).
- Считается по `listings_history FINAL` с теми же фильтрами/снимком, что поиск.

## 11. PostGIS

`geo_reference` — иерархия `country|region|city|district` с
`geom geometry(MultiPolygon,4326)`, `centroid geometry(Point,4326)`, GiST-индексы.
Наблюдения в PostGIS не копируются.

- Геообогащение при импорте: код/название региона и города из in-memory индекса;
  если не найдено, а координаты есть — обратное геокодирование
  `ST_Contains(geom, point)` (кэш по сетке ~100 м), иначе ближайший центроид в
  пределах 100 км.
- Пространственный запрос `GET /internal/v1/geo/reference?lat&lon&radius_m` —
  `ST_DWithin` по справочным геометриям.
- Справочник синтетический (`is_synthetic=true`, коды `SYN-*`) и **не является**
  официальным реестром: он нужен, чтобы PostGIS-операции работали в dev/E2E до
  подключения официального справочника. Загрузка: `market geo-import` или
  `market migrate` при `MARKET_GEO_SEED=true`.

## 12. S3: ключи, манифесты, retention

```
raw:        <scope>/<source>/<batch_id>/original.<ext>
parquet:    <scope>/<source>/<batch_id>/chunk-000123.parquet
manifest:   <scope>/<source>/<batch_id>/manifest.json
quarantine: <scope>/<batch_id>/quarantine.jsonl
datasets:   datasets/<scope>/<domain>/<dataset_id>/{dataset.parquet,manifest.json}
```

- Оригиналы неизменяемы, checksum/size фиксируются в PG (`manifests`).
- Parquet — типизированная схема (`internal/parquetx`): деньги в минорных
  единицах int64 + ISO-валюта, площади в санти-м², время unix-мс, отсутствующие
  значения через `has_*`-флаги. Сжатие ZSTD. Измерено на синтетике 100 тыс.
  строк: ~46 байт/строка (см. §15).
- ML-датасет: обязательный `cutoff` (наблюдения позже cutoff исключены), схема
  признаков и `temporal_split` в манифесте; модель не обучается.
- Retention настраивается отдельно по правам источника; сервис не удаляет
  оригиналы автоматически.

## 13. Отказы и восстановление

| Точка сбоя | Последствие | Восстановление |
|---|---|---|
| падение во время parse/normalize | staging/chunk'и не опубликованы; партия `running` с истёкшим lease | `POST /imports/{id}/resume`: аренда lease новым epoch, продолжение с последнего checkpoint (byte offset для csv/jsonl, row index для parquet, decompressed offset для gzip) |
| падение между Parquet и checkpoint | chunk перезаписывается при resume (тот же ключ), staging-chunk удаляется перед повторной вставкой | повторная обработка chunk'а идемпотентна |
| падение между publish в ClickHouse и watermark в PG | данные в истории есть, партия не published | повторный resume: `insert_deduplication_token` + registry/`FINAL` не дают удвоить логический счётчик; `FinalizePublish` фиксирует watermark |
| конкурирующие worker'ы | lease + fencing epoch: устаревший worker не может записать checkpoint/прогресс (`ErrLeaseLost`) | новый worker продолжает; `market_lease_lost_total` |
| отмена | `cancel_requested`, worker завершает на границе chunk'а; история не удаляется | resume разрешён для `cancelled` |
| потеря ClickHouse | история/current/registry потеряны | restore из backup + replay Parquet-манифестов (`market replay <batch_id> <tenant_id>`) + сверка watermark |
| «зависшая» партия `running` | lease истекает, `checkpoint_lag` растёт | lease перехватывается новым worker'ом (owner/expiry), либо `resume` |

## 14. Наблюдаемость

`/healthz`, `/readyz` (PostgreSQL + ClickHouse + S3), `/metrics` (Prometheus):

- `market_rows_total{outcome}`, `market_bytes_total{kind,direction}`,
- `market_rejects_total{code}`, `market_duplicates_total`,
- `market_import_duration_seconds`, `market_import_rows_per_second`,
- `market_checkpoint_lag_seconds`, `market_active_parts`,
- `market_query_duration_seconds{op}`, `market_query_rows_read_total{op}`,
- `market_errors_total{op}`, `market_import_queue_depth`, `market_lease_lost_total`,
  `market_publish_total{scope_kind,result}`.

JSON-логи (`slog`) с `service`, `request_id`; graceful shutdown; подкоманды
`serve`/`migrate`/`healthcheck`/`geo-import`/`replay`.

## 15. Sizing для 160 млн и 1 млрд наблюдений

Исходные допущения ТЗ §4.3.6 (не измерения): 2 KiB на наблюдение, сжатие 4:1,
одна копия данных, без реплик и версий.

| Величина | 160 млн | 1 млрд |
|---|---|---|
| Логический объём (2 KiB/строка) | 327.68 GB (305.2 GiB) | 2.048 TB (1.86 TiB) |
| После сжатия 4:1 (одна копия) | 81.92 GB (76.3 GiB) | 512 GB (476.8 GiB) |
| Merge headroom ×1.5–2 (пик диска) | 123–164 GB | 768 GB–1.0 TB |
| Реплики ×2 (HA) | 164–328 GB | 1.0–2.0 TB |
| Raw-оригиналы (CSV ~293 B/строка, измерено на синтетике) | ~46.9 GB | ~293 GB |
| Parquet-архив (~46 B/строка, измерено ZSTD) | ~7.4 GB | ~46 GB |
| Quarantine (2% строк × ~1 КБ) | ~3.2 GB | ~20 GB |
| Резервные копии (1 полная копия) | +82 GB | +512 GB |

Итог для 160 млн: **ориентир 300–500 GB** суммарно под ClickHouse (с merge
headroom и одной репликой), плюс raw/parquet/backup. Для 1 млрд: **2–3 TB**.
Это проектная оценка на допущениях ТЗ, а не гарантия; фактические bytes/row
измеряются запросом:

```sql
SELECT table,
       sum(rows) AS rows,
       formatReadableSize(sum(bytes_on_disk)) AS on_disk,
       round(sum(bytes_on_disk) / nullIf(sum(rows), 0), 1) AS bytes_per_row
FROM system.parts
WHERE database = 'market' AND active
GROUP BY table ORDER BY sum(bytes_on_disk) DESC;
```

Стартовый ориентир выделенного узла (ТЗ): 16 CPU, 64 GiB RAM, 1 TB NVMe;
single-node, HA/шардирование — отдельный этап. Данные — синтетические
(`GEN-*`/`SYN-*`) и не эквивалентны production.

Проверка на 160 млн/1 млрд: `docs/performance/MARKET_BENCHMARK.md`, статус —
`not tested` (нет выделенного стенда). Генератор 100 тыс. запущен, замеры ниже.

**Фактические замеры генератора (2026-11-25, локальная машина, не prod):**

| Масштаб | Формат | Файлов | Объём | Время | Speed |
|---|---|---|---|---|---|
| 100 000 наблюдений (+5% дублей), seed 42 | CSV windows-1251, `;` | 10 + 10 repeat | 30 803 058 B (293 B/строка) | 1.4 s | ~71 тыс. строк/с |
| 100 000 наблюдений (+5% дублей), seed 43 | Parquet ZSTD | 10 | 4 805 661 B (45.7 B/строка) | 0.7 s | ~143 тыс. строк/с |

Это скорость генерации синтетики на ноутбуке через один процесс; она не
характеризует ETL-импорт (parse → normalize → Parquet → ClickHouse).

### Измеренные bytes/row (2026-11-26, dev, 13.72 млн строк)

```text
таблица               строк         на диске   байт/строка
observation_registry  13 720 099    2.54 GiB   199
listings_current      13 240 022    2.29 GiB   186
listings_history      13 720 099    1.98 GiB   155
market_aggregates         11 995   58.09 MiB   5 078 (физ., с дублями пересборок)
market_dimensions            844    2.03 MiB   2 528 (6 срезов × месяцы × типы)
```

Партиций истории: 191 (5 регионов × 39 месяцев), активных партов — 594.

Пересчёт по измерениям (без реплик, с merge headroom ×1.5–2):

| Величина | 160 млн | 1 млрд |
|---|---|---|
| История (156 Б/строка) | 25 GB | 156 GB |
| Реестр наблюдений (199 Б) | 32 GB | 199 GB |
| `listings_current` (185 Б ≈ по объявлениям) | ~30 GB | ~185 GB |
| Витрина+срезы (регионы × месяцы × combos; 6 срезов) | ~0.7–1.2 GB | ~4–7 GB |
| **Итого ClickHouse** | **~90 GB** (с headroom 135–180 GB) | **~540 GB** (с headroom 0.8–1.1 TB) |
| Raw-оригиналы в S3 (293 Б/строка) | ~47 GB | ~293 GB |
| Parquet-архив (46 Б/строка) | ~7.4 GB | ~46 GB |

Рабочая память запросов (измерено): поиск аналогов — **max 214 МиБ** на 13.7M
строк (двухфазный отбор), аналитика по истории — единицы ГиБ (на 13.7M ~9 с,
поэтому дашборды идут через витрину), по витрине — десятки МБ. Для 160M одной
ноды 64 GiB достаточно при условии, что поиск остаётся двухфазным, а дашборды
идут через витрину.

### Пересчёт 160M по измеренным 13.72M

| Таблица | 160M | 1B |
|---|---|---|
| История (155 Б/строка) | ~25 GB | ~155 GB |
| Реестр (199 Б) | ~32 GB | ~199 GB |
| `listings_current` (186 Б) | ~30 GB | ~186 GB |
| Витрина + срезы | ~8 GB | ~50 GB |
| **Итого ClickHouse** | **~95 GB** (с headroom 140–190 GB) | **~590 GB** (с headroom 0.9–1.2 TB) |

**Что это значит для AC30:** сценарий 1B описан и оценён по фактическим
bytes/row; прогона на 1B не было — AC30 остаётся «выполнено частично».

## 16. Ограничения и непроверенное

1. **ClickHouse-миграции, импорт и benchmark не запускались** в среде агента:
   инфраструктура (порты 5432/8123/9100) недоступна из песочницы. Статус —
   `not tested`, не «passed».
2. Производительность 160 млн/1 млрд не измерена; SLO §4.3.6 — цели испытаний.
3. `FINAL` на широком фильтре (весь регион за 3 года) может быть дорогим —
   требуется EXPLAIN/benchmark; при дефиците предусмотрены: сузить обязательные
   фильтры, использовать витрины, перейти на `argMax` по `observation_id`.
4. Дедупликация против реестра — `IN`-список по 2000 id на chunk; стоимость на
   160 млн не измерена. Альтернатива при дефиците: отдельная dedup-таблица с
   партиционированием по хешу id и батчевые anti-join'ы.
5. CSV resume для файлов с BOM может смещаться на 3 байта (offset считается по
   декодированному потоку); в этом случае партия безопасно перезапускается.
6. Parquet-вход: вложенные структуры разворачиваются в плоские имена; decimal
   logical type поддерживается, произвольные экзотические логические типы могут
   не разобраться (строка уйдёт в quarantine как невалидная).
7. Курсов валют нет: кросс-валютная аналитика не выполняется (только разбивка).
8. ML-модель не обучается и не заявляется; датасет — только Parquet + манифест.
9. In-process очередь экспорта датасетов не переживает рестарт: строка остаётся
   в `running`, повторный запрос создаёт новый экспорт (реестр версий).
10. `system`-scope импорт требует `platform.admin`; отдельного «лицензированного
    импорта» нет — лицензированный scope выдаётся ACL и наполняется system-импортом.

## 17. Ссылки

- DDL ClickHouse: `services/market/migrations/clickhouse/0001_listings.sql`,
  `0002_staging_aggregates.sql`, `0003_roles.sql`.
- DDL PostgreSQL: `services/market/migrations/0001_init.sql`.
- Идентичность: `services/market/internal/identity/identity.go`.
- Нормализация: `services/market/internal/normalize/`.
- ETL: `services/market/internal/ingest/`, ClickHouse-доступ:
  `services/market/internal/chstore/`.
- Поиск: `services/market/internal/search/`.
- OpenAPI: `contracts/openapi/internal/market.v1.yaml`.
- Runbook: `docs/runbooks/MARKET_INGESTION.md`.
- Benchmark: `docs/performance/MARKET_BENCHMARK.md`.
## 15.1. План 1 млрд наблюдений (AC30)

Сценарий описан, но **не выполнялся**: на dev 12 ядер / 16 ГБ RAM и 43.5M строк.
Ниже — sizing по фактическим измерениям и план шардирования.

### Sizing по измеренным bytes/row (43.5M, 2026-11-26)

| Таблица | Б/строка | 160M | 1B |
|---|---|---|---|
| `listings_history` | 155 | 25 GB | **155 GB** |
| `observation_registry` | 199 | 32 GB | **199 GB** |
| `listings_current` | 186 | 30 GB | **186 GB** |
| `market_aggregates` | ~18 КБ/строка × регионы×месяцы | 8 GB | **~50 GB** |
| `market_dimensions` | ~3.2 КБ/строка × 7 срезов | 10 GB | **~60 GB** |
| **Итого ClickHouse** | | **~105 GB** | **~650 GB** |
| Raw-оригиналы S3 (293 Б/строка) | | 47 GB | **293 GB** |
| Parquet-архив (46 Б/строка) | | 7.4 GB | **46 GB** |

С merge headroom ×1.5–2 для 1B нужно **1.0–1.3 TB NVMe** под ClickHouse и
~350 GB под S3-архив.

### Время импорта

Измерено: **~8.3 тыс. строк/с** на dev (4 воркера, 12 ядер) при 43.5M.
1B при такой скорости — **~33 часа**, что неприемлемо. На стенде 32 vCPU
с NVMe ожидается 30–60 тыс. строк/с (дедупликация и вставки масштабируются
линейно до ~8 воркеров; узкое место — ClickHouse merge), т.е. **5–9 часов**
плюс генерация/загрузка 293 GB raw. Это оценка, не измерение.

### Шардирование

1. **По региону**: `region_code` — ключ шарда (160 регионов → 6–10 шардов по
   ~100–160M строк). История уже партиционирована по `region_code`, поэтому
   шард = набор регионов, а запросы с региональным фильтром идут в один шард.
2. **Реестр** шардируется так же (уникальность `observation_id` в пределах шарда;
   идентификатор включает скоуп и источник, коллизий между регионами нет).
3. **Витрины** — реплицируются на каждый шард (агрегаты малы) или считаются
   локально и объединяются на чтении.
4. **Очередь**: RabbitMQ с партиционированием по `tenant/region` (или отдельные
   очереди импорта на шард), backpressure уже реализован.
5. **S3**: `scope/source/batch/...` — без изменений; Parquet-манифесты остаются
   источником истины для replay на новый шард.

### Что нужно проверить на стенде (критерии)

- импорт 1B без потерь: `published` = числу партий, `import_queue` пуст;
- поиск p95 ≤ 2 с при региональном фильтре (сегментация ~1M на регион);
- аналитика по витрине p95 ≤ 5 с;
- активные парты ≤ 10 000, merge не отстаёт;
- отсутствие OOM при `max_memory_usage` 8–16 ГиБ на шард.

### Восстановление и стоимость

- **RTO**: replay 1B из Parquet-манифестов при 30–60 тыс. строк/с — **5–9 часов**
  (тот же порядок, что первичный импорт); при потере S3-архива восстановление
  невозможно — архив обязателен и должен реплицироваться в другой регион.
- **Хранение**: ClickHouse 1.0–1.3 TB NVMe (с headroom), S3 ~340 GB, полный
  бэкап PostgreSQL (метаданные, watermarks, манифесты) — единицы ГБ.
- **Парты**: 160 региональных партиций × месяцы внутри региона; при лимите
  `parts_to_throw_insert` 300 нужно ≥ 4 шарда и контроль merge.
- **Стоимость**: по текущим тарифам 1.5 TB NVMe + 350 GB S3 + 32 vCPU —
  ориентировочно 400–700 €/мес (оценка, зависит от провайдера).

**Статус AC30: «выполнено частично»** — sizing, план шардирования и RTO
готовы, прогона 1B не было.
### 1B на шардах: конкретика

| Параметр | Значение |
|---|---|
| Шардов | **8** (по 125M строк) |
| Регионов на шард | ~20 (160 регионов / 8) |
| История на шард | ~19.4 GB (125M × 155 Б) |
| Реестр на шард | ~24.9 GB (125M × 199 Б) |
| current на шард | ~23.3 GB |
| Витрины | реплицируются целиком (~110 GB на кластер) |
| Парты на шард | 20 региональных партиций × месяцы; при 39 месяцах — 780, с merge-контролем |
| Replay 1B | параллельно по шардам: 125M / 30 тыс/с ≈ 1.2 ч + загрузка S3 (~2–3 ч при 100 MB/s) |

Такой кластер: 8 × (16 vCPU / 64 GiB / 1 TB NVMe) ≈ 8 узлов — это уже
production-масштаб, а не стенд для приёмки. Для **приёмки 160M** достаточно
одной ноды (§ «Топология» в `STAND_160M.md`): SLO проверяется на объёме,
а шардирование проверяется отдельно на 1B при внедрении.

## Аналитика рынка v2 (18.12.2026)

Поверх `listings_history/current` добавлены производные витрины (миграции
`services/market/migrations/clickhouse/0017..0021`):

| Витрина | Ключ/зерно | Назначение |
|---|---|---|
| `market.listings_latest` | `(scope_key, domain, listing_id)` | текущий срез: одна последняя версия объявления; derived deal/rent/segment/unit/price_unit/IQR, узкие колонки |
| `market.analytics_monthly_v2` | `(scope_key, domain, month, ...измерения)` | clean-цены/квантили P10–P90 по месяцам (одна последняя версия `listing_id` в месяце; IQR и quality_flags исключены) |
| `market.analytics_monthly_counts_v2` | `(scope_key, domain, month, ...измерения)` | все версии и уникальные объявления по месяцам (включая строки без цены/площади) |
| `market.analytics_current_v2` | `(scope_key, domain, observed_month, ...измерения)` | агрегированный текущий срез: counts, суммы, t-digest-состояния; для overview/meta/geo-территорий |
| `market.listing_lifecycle` | `(scope_key, domain, listing_id)` | first/last наблюдение, длительность, изменения/снижения цены, first/last price, rooms, last_area, last_is_active |

**Пересборка:** `market rebuild-analytics-v2 [YYYY-MM ...]` (все месяцы +
latest + lifecycle + counts + current); флаги `--current-only`, `--counts-only`.
Порядок: месяцы (clean + counts) → latest → lifecycle → current. Витрины —
`ReplacingMergeTree(rebuilt_at)`, только INSERT; исходная история не меняется.
Ограничение памяти пересборки — 25 GiB (`max_memory_usage`), тяжёлые чтения
истории — без `attributes` на всей истории (см. аудит).

**Потоки чтения:** overview/meta/geo-территории — `analytics_current_v2`
(fallback на `listings_latest` при price/area/rooms/bbox-фильтрах); trends —
`analytics_monthly_v2` + `analytics_monthly_counts_v2` + `listing_lifecycle`;
compare/geo-ячейки/quality/liquidity — `listings_latest`/`listing_lifecycle`
(`FINAL`). Период для current/counts/monthly округляется до месяца.

**Факты 18.12.2026:** 14,65M версий; latest 4 851 309; lifecycle 4 853 214;
monthly 382 878; counts 532 628; current 367 442. Полный прогон без
counts/current — 6 мин (месяцы 129 с, latest 54 с, lifecycle 179 с); counts
76 с; current 12 с. Отчёт, формулы, ограничения и perf:
[`../audit/ANALYTICS_REWORK_REPORT_20261218.md`](../audit/ANALYTICS_REWORK_REPORT_20261218.md).
