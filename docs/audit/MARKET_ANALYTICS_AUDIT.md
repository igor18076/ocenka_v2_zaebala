# MARKET_ANALYTICS_AUDIT — аудит модуля «Аналитика рынка»

**Дата аудита:** 2026-12-18 (срезы 12:50–12:58 UTC; сервер `home`, `/opt/ocenka`).
**Ветка:** `refactor/six-service-platform`, HEAD `036349b` + незакоммиченные изменения других агентов (в т.ч. WIP `analytics v2`, см. §9).
**Режим:** только чтение. `SELECT`/`SHOW`/read-эндпоинты market; backfill ADS не останавливался, сервисы не перезапускались, данные/схема не менялись. Запись только в `.cache/analytics-audit/**` и этот файл; на сервере — только скрипты `~/oa_*.sh` (без записи данных).
**Полный текст пользовательского ТЗ в контекст аудитора не передан** — использованы ключевые пункты из задания lead (аудит показателей, сегментация, единицы, версии, IQR-аномалии, расширенные показатели, 6 подразделов, производительность/витрины, backfill warnings, тесты). Поэтому «соответствие полному ТЗ» ниже не оценивается; предложения по 6 подразделам и новым показателям — это проект, а не проверка.

Обозначения: **[факт]** — подтверждено запросом/выводом (скрипт из §12), **[код]** — следует из кода с точной ссылкой, **[отчёт]** — взято из существующего документа, **[не проверено]** — не измерялось.

---

## 0. TL;DR

1. Текущий объём на сервере: **CH `listings_history` ≈ 14,71 млн строк** (13,18 GiB, 392 active parts; `count()` без FINAL 14 718 253), PG `ads_versions` **14 557 767**, `ads_listings` **4 813 106**, backfill **6,95 %** плана (14 591 139 / 210 000 000). Замер `ANALYTICS_PERF_20261217` делался на 8,58 млн — объём вырос в ~1,7×, латентности не перемерялись.
2. Витрина `market_aggregates` покрывает **6 404 272 наблюдения = 43,5 %** истории (14 713 124 строк) и только **6 404 690 «уникальных объявлений»** (реально `uniqExact(listing_id)` = 4 817 815 → завышение ~33 %). Причина: `ads.Worker.rebuildAnalytics` во время backfill пересобирает только 2 свежих месяца (`worker.go:929-947`), а старые месяцы остались от прежних сборок; срез 2026-12 покрыт на ~97 %, 2023-07 — на 41 %.
3. **`count`/`median` в `/analytics` и `/analytics/aggregated` считают разные совокупности**: история — все строки, витрина — только строки с `price IS NOT NULL AND price_per_m2 IS NOT NULL` и только покрытые месяцы. UI молча переключается между путями (422 → history), поэтому KPI «прыгают».
4. **Смешение несопоставимых сегментов по умолчанию**: в `market_aggregates` земля — **58,4 %** наблюдений (3 742 989), квартиры — 27,4 %, аренда — 16,0 % (`deal_type=rent` 1 027 947), аренда внутри себя смешивает **сутки и месяц** (квартиры rent: p10 2 499 ₽, p50 3 900 ₽, p90 45 000 ₽, p99 165 450 ₽; 51 772 строки < 15 тыс. и 15 675 ≥ 15 тыс.). Дефолтный экран без фильтров показывает медиану 751 ₽/м² и среднюю 9,8 млн ₽ — это смесь земли, продажи и аренды.
5. **Единицы аренды и новостройки не нормализованы.** `price_metric` (₽ за сутки / ₽ в месяц) есть только в PG (`ads_versions.price_metric`), в CH не сохраняется; `Срок аренды` есть в `attributes` у 77 529 из 93 385 rent-строк за 2026-12 (83 %) и 21 958 из 30 942 за 2023-07 (71 %). `Вид объекта` (`Новостройка` 56 880 / `Вторичка` 32 946 за 2026-12) тоже только в `attributes`. WIP v2 уже вводит `rent_period`/`market_segment`/`price_unit`, но его эвристика `market_segment` даёт ~11 919 ложных «новостроек» на декабрь (см. §9).
6. **`is_active` всегда 1** (14 717 450 из 14 717 450 строк; `normalize.go:262` `IsActive: true`) → фильтр `only_active` — no-op, сегмент «актуальность» сейчас нерабочий. Реальная актуальность есть только в PG (`ads_listings`: actual 2 446 660 / inactive 389 832 / NULL 1 978 296) и не протянута в CH.
7. **Валюта**: сейчас в данных только RUB (1 валюта в витринах и срезах) — латентный риск, но код уже нарушает правило: `/analytics/aggregated` **игнорирует** `filters.currency` (запрос `currency=USD` вернул 6 404 272 RUB-строки, HTTP 200); `districts` из `market_dimensions` **не выбирает доминирующую валюту** и отдаёт `"currency": null`; `series`/`dimensions` без явного фильтра валюты смешивают валюты. `series` с `currency=USD` корректно пуст.
8. **Районы**: `market_dimensions` не хранит регион/город, а `districts` группирует по имени района. В 2026-12: «Ленинский» — 41 город / 38 регионов / 12 951 строка, «Центральный» — 35 городов / 23 региона / 9 547, «Октябрьский» — 27 городов / 27 регионов / 13 353. Первая строка `districts` — **«не указано»** (5 660 176 из 6 404 339 = 88,4 %). `districts`-history вообще считает без `FINAL` и по всей истории (`district_ranges.go:44-74`), вопреки комментарию про `listings_current`.
9. **UI сломан в нескольких местах**: эффект KPI/серий/районов зависит только от `[canRead, tick]` (`AnalyticsScreen.jsx:97`) — смена deal/property/period не перезагружает KPI; `period` шлёт `YYYY-MM-DD`, API отвечает **400** (`parsing time ... as RFC3339`, проверено); селектор валюты — мёртвый state (нигде не отправляется); экспорт игнорирует фильтры; футер читает `quantile_method`/`snapshot_at`/`watermark_at`, которых нет в `/aggregated`; 6 подразделов отсутствуют — сейчас 5 блоков (фильтры, KPI, 3 графика, таблица районов).
10. **Нет покрытия/предупреждений в аналитических ответах.** Прогресс/полнота backfill есть только в `GET /internal/v1/ads/overview` (право `market.ads`, PG-обзор 20,2 с warm / 500 на 30 с cold — `ANALYTICS_PERF`), а не в `/analytics*`. Ни один аналитический ответ не содержит `coverage`, `warnings`, `snapshot_at`/`watermark_at` (кроме `/analytics`), `partial`.
11. **Контракты отстают**: `core.v1.yaml` для `dimensions` перечисляет только `walls, condition, era, rooms` (сервер и e2e уже используют `price_band`, `area_band`, `district`), `scope` там — `object` вместо строки; `metrics` объявлен, но **нигде не читается** (grep по `.Metrics` — только тексты ошибок); `currencies`, `avg_*`, `period` в ответах не описаны полностью. Контрактный тест проверяет только наличие маршрутов, не схемы.
12. **Тестов на аналитику почти нет**: нет Go-юнит-тестов на SQL/фильтры/витрины (только `api_test.go`, `contract_test.go`, `search_test.go`); интеграционный тест проверяет count>0/empty/агрегаты/422; e2e — series, 4 dimensions, districts, export; отдельного Playwright-сценария аналитики нет. Ни один тест не ловит пункты 2–8.

---

## 1. Состояние данных и backfill (замер 2026-12-18 12:50–12:58 UTC)

### 1.1. Объёмы

| Источник | Значение | Примечание |
|---|---:|---|
| PG `ads_versions` | **14 557 767** | +~100 тыс. к моменту следующего запроса; backfill идёт |
| PG `ads_listings` | **4 813 106** | 4,81 млн уникальных объявлений |
| PG `ads_version_extras` | 106 490 | |
| CH `listings_history` (active parts) | **14 713 124** строк, 13,18 GiB, **392 parts** | `system.parts`, 12:50 UTC |
| CH `listings_history` `count()` без FINAL | 14 718 253 | 12:55 UTC; физические дубли ~0,4–1 % (см. §1.4) |
| CH `uniqExact(listing_id)` без FINAL | **4 817 815** | 14 718 253 / 4 817 815 = **3,05** версии на объявление |
| CH `observation_registry` | 14 649 036 | 11 parts |
| CH `listings_current` | 4 834 013 | 12 parts |
| CH `market_aggregates` FINAL | **6 404 272** наблюдения, **6 400 690** listings, 51 месяц, 80 parts | `sum(observations)`; 1 currency, 7 property_type, 3 deal_type, 2 price_kind |
| CH `market_dimensions` FINAL | 24 195 строк, 56 parts; на каждое из 7 измерений ~6,40 млн obs | 44,8 млн obs суммарно по 7 измерениям |
| backfill `expected_rows` | 210 000 000 | `ads_state` |
| backfill `rows_received` (сумма) | 14 591 139 | **6,95 %**; 16 задач: 8 done (Иркутская обл. priority), 1 running (кат. 5 «Земельные участки», все регионы, pages 11 763), 7 pending |
| `ads_state.backfill_upper_id` | 690 992 228 | |
| `ads_state.duplicate_candidates` | 1000 | значение счётчика, не проверялось на полноту |

### 1.2. Покрытие витрины vs история

- **Итого:** `6 404 272 / 14 713 124 = 43,5 %` истории (по снимку `system.parts` 12:50; на 12:55 история 14 718 253 → 43,5 %). Не покрыто ≈ 8,31 млн строк (56,5 %).
- **2026-12:** агрегат 221 246; история FINAL 224 338 (12:52) → 229 074 (12:55) → 232 614 (12:58, backfill пишет). Покрытие ≈ **96–98 %** eligible (в месяце 26 строк без `price_per_m2`).
- **2023-07:** агрегат 255 153; история FINAL 616 140 (eligible 607 552 после вычета 8 588 без ppm) → **42,0 %** eligible.
- **Причина [код]:** `services/market/internal/ads/worker.go:908-911` запускает `rebuildAnalytics` каждые 15 мин; при активном backfill `worker.go:933-946` оставляет только месяцы ≥ первого числа предыдущего месяца (`cutoff`), т.е. 2026-11 и 2026-12. Полная пересборка — только после завершения backfill (или вручную `market rebuild-analytics [YYYY-MM ...]`, `cmd/market/main.go:333-414`; scope только `system`).
- **Следствие:** витринные KPI/серии/срезы систематически недосчитывают старые месяцы, а исторические — считают полнее; UI выбирает путь по наличию «тонких» фильтров (422 → history), поэтому один и тот же показатель меняется от фильтра к фильтру.

### 1.3. Качество/пропуски (два контрольных месяца, `listings_history FINAL`)

| Метрика | 2026-12 (снимок 224 338) | 2023-07 (616 140) |
|---|---:|---:|
| `price IS NULL` | 0 | 412 (0,07 %) |
| `area_m2 IS NULL` | 26 (0,01 %) | 8 558 (1,39 %) |
| `price_per_m2 IS NULL` | 26 | 8 588 |
| `lat/lon IS NULL` | 0 | 0 |
| `district = ''` | 115 235 (51,4 %) | **616 140 (100 %)** |
| `rooms IS NULL` | 67 819 (30,2 %) | **569 021 (92,4 %)** |
| `rooms = 0` (студии) | 15 458 | 3 257 |
| `year_built IS NOT NULL` | **0** | **0** |
| `condition != ''` | 0 (1 значение «не указано») | — |
| `is_active = 1` | 224 338 (100 %) | 616 140 (100 %) |
| источников (`source_code`) | 5 | 5 |
| валют | 1 | 1 |
| `count()` raw vs FINAL | — | 622 475 vs 616 140 (+1,03 % физ. дублей) |

- `year_built` в ADS отсутствует как структурированное поле — это уже зафиксировано в `ADS_DATA_QUALITY_20261216.md` §3 (100 % null, парсинг описаний даёт 3–4 % с шумом). Следствие: измерение `era` в витрине — **одно значение «не указано»** (6 404 339 obs; проверено HTTP-запросом `dimensions/era`).
- `condition` в ADS фактически не заполняется (подтверждено: 1 значение в `market_dimensions`; ранее — `ADS_DATA_QUALITY` §3).
- `walls`: 17 значений; «не указано» — 5 475 221 из 6 404 339 = **85,5 %**; далее Кирпичный 179 545, Монолитно-кирпичный 171 357, Панельный 170 264, Монолитный 158 408.
- `district` в 2026-12: непустой у 109 743 строк, 499 уникальных названий, 129 городов. Коллизии: «Ленинский» — 41 город / 38 регионов / 12 951 строк; «Центральный» — 35 / 23 / 9 547; «Октябрьский» — 27 / 27 / 13 353; «Советский» — 24 / 24 / 8 171. Плюс варианты «р-н Ленинский» и «Ленинский» — разные значения.
- Rooms (2026-12, снимок): 1 — 68 880; NULL — 67 819; 2 — 48 267; 3 — 20 623; 0 — 15 458; 4 — 2 770; 5 — 388; 6 — 109; 7 — 9; 8 — 6; 10 — 6; 9 — 2.

### 1.4. Дубли и исторические версии

- `observation_id` = sha256(`ads:<source>:<avitoid>:<YYYY-MM>`), т.е. **одна версия на объявление в месяц** (`ads/normalize.go:121-125`). PG хранит одну каноническую версию месяца; CH после миграций 0014–0016 схлопывает по `observation_id` (ReplacingMergeTree(ingested_at), `ORDER BY (scope_key, observation_id)`, партиция по месяцу МСК — `0016_history_dedup_month.sql`).
- Физические дубли в `listings_history` остаются до merge/при повторной записи: 2023-07 raw 622 475 vs FINAL 616 140 (+1,0 %); в целом по таблице `count()` 14 718 253 vs 14 713 124 строк в parts (снимки в разные секунды). Запросы **без `FINAL`** (например `DistrictRanges`) могут завышать счётчики на ~1 %.
- Запросы с `FINAL` читают всю таблицу: `ANALYTICS_PERF` §5.1 — 375/375 parts даже для Москвы, bloom-индексы не работают. После 0016 `ORDER BY (scope_key, observation_id)` и партиционирование по месяцу дают только pruning по месяцу, не по региону/типу.
- «История» в API — это все месячные версии; `count` — число наблюдений-версий, а не объявлений. За 2026-12 232 614 наблюдений ≈ ? уникальных объявлений; всего 3,05 версии на listing. Для метрик предложения корректнее считать уникальные listing на месяц (как WIP `analytics_monthly_v2`: `LIMIT 1 BY listing_id` внутри месяца).
- `is_active` не различает снятые/актуальные объявления (см. §5, C-6); «история версий» как жизненный цикл (first/last observed, price cuts) в текущем API отсутствует; WIP v2 вводит `listing_lifecycle`.

### 1.5. Источники (срез 2026-12, до последних доливок)

`ads:cian` 193 722 (84,9 %), `ads:yandex_realty` 17 514 (7,7 %), `ads:avito` 8 526 (3,7 %), `ads:youla` 5 991 (2,6 %), `ads:sob` 2 469 (1,1 %). Домен в 2026-12 — только `real_estate`; категория 22 (авто) в backfill-плане есть (done 91 495 строк для Иркутска), но в real_estate-аналитику не попадает (фильтр `domain`).

### 1.6. Сегменты 2026-12 (FINAL, снимок 224 338 наблюдений)

| property_type | deal_type | count | median price | median ₽/м² |
|---|---|---:|---:|---:|
| apartment | sale | 89 271 | 7 970 000 | 156 000 |
| apartment | rent | 67 447 | 3 900 | 102 |
| house | sale | 19 354 | 7 800 000 | 71 947 |
| land | sale | 12 190 | 1 750 000 | 1 661 |
| house | rent | 12 058 | 9 600 | 141 |
| commercial | rent | 10 394 | 120 000 | 1 000 |
| commercial | sale | 10 292 | 10 500 000 | 92 168 |
| garage | sale | 2 272 | 1 576 565 | 87 382 |
| room | rent | 436 | 15 000 | 933 |
| room | sale | 341 | 1 750 000 | 101 190 |
| garage | rent | 252 | 15 000 | 833 |
| land | rent | 29 | 35 000 | 3 |
| land | unknown (price_kind=demand) | 2 | 1 750 000 | — |

Аренда: квартиры p10 2 499 / p50 3 900 / p90 45 000 / p99 165 450 ₽; 51 772 < 15 тыс. и 15 675 ≥ 15 тыс. — явная бимодальность «сутки/месяц». Дома rent: p50 9 535, p90 35 000, p99 900 000; commercial rent p50 120 000, p90 2 473 834, p99 17 354 400. Земля: 12 221 строка, площадь p5 18 / p50 1 000 / p95 35 000 м²; цена p50 1,8 млн; ₽/м² p50 1 662, p95 **127 524** (хвост из unverified/мелких участков).

Флаги качества 2026-12: `land_area_unit_converted` 12 040; `price_per_m2_anomaly` 5 647 (apartment rent 2 386, commercial sale 1 288, commercial rent 668, house rent 665, house sale 428, apartment sale 161, …); `area_anomaly` 1 004; `missing_rooms` 976; `price_anomaly` 404; `rooms_from_title` 227; `land_area_unit_unverified` 176; `missing_region`/`missing_city` по 68; `missing_area` 26; `area_from_title` 4; `unknown_deal` 2; `invalid_rooms` 2.

Земля: все 12 221 land-строки имеют `area_unit = 'm2_unverified'`, хотя 12 040 из них `land_area_unit_converted` (пересчитаны в м²) — **`area_unit` не отражает факт конвертации** (`normalize.go:180-182` ставит `m2_unverified` безусловно; флаг конвертации — только в `quality_flags`/`attributes.land_area_unit`). 176 unverified остаются с «сырой» площадью (сотки/га), что даёт хвост ₽/м².

---

## 2. Инвентаризация API

Ядро проксирует все маршруты без изменений: `services/core/internal/api/router.go:212-217` (права `market.read`), `:208-210` (`market.ads`); `handlers_bff.go:196-201` → `/internal/v1` + rest. Внутренние маршруты: `services/market/internal/api/api.go:107-112`.

| Endpoint (Core → market) | Handler / SQL | Фильтры | Путь и возврат | Ключевые особенности |
|---|---|---|---|---|
| `POST /api/v1/market/analytics` → `/internal/v1/analytics` | `api/search.go:254` → `chstore/analytics.go:23` | все `searchFilters`: property_type, deal_type, region_code, city, source_code, currency, observed_from/to, as_of, price/area min/max, lat/lon/radius_m, only_active. **Нет** rooms, district, price_kind, rent_period, market_segment | всегда `listings_history FINAL`; `count`, `unique_listings`, `median_price`, `median_price_per_m2`, `p25`, `p75`, `currency`, `currencies`, `quantile_method`, `method`, `watermark_at`, `snapshot_at`, `empty`, `period` | Нет `avg_*`, `months`; `count` — все строки (в т.ч. без цены); квант или — только доминирующая валюта; `exact|approximate` через `quantile_method`; `watermark` из PG `MaxWatermark` |
| `POST …/analytics/aggregated` | `api/analytics_export.go:223` → `chstore/aggregated_analytics.go:67` | только «крупные»: property_type, deal_type, currency(?), observed_from/to, price_kind (недоступен из API). `ValidateAggregateFilters:39-60` → 422 на region_code/city/source_code/only_active/as_of/price/area/geo | `market_aggregates FINAL`; `count`, `unique_listings`, `median_price`, `median_price_per_m2`, `p25`, `p75`, `avg_price`, `avg_price_per_m2`, `currency`, `months`, `method`, `period` | **`filters.currency` игнорируется** (нет условия в SQL); нет watermark/snapshot/quantile_method/empty/currencies; `count` = только price&ppm-not-null |
| `POST …/analytics/series` | `api/analytics_series.go:11` → `chstore/series_analytics.go:35` | те же + fallback на историю при 422; history fallback — полный `BuildFilter` | `months [{month,count,median_price_per_m2}]`, `property_types [{key,count,median_price_per_m2}]`, `method` (`aggregates-v1` или `history-v1`) | Без явной валюты — **не выбирает доминирующую** (смешивает); `count` в history — только строки с ppm; лимит 12 типов; нет `truncated`; нет coverage |
| `POST …/analytics/dimensions` | `api/analytics_dimensions.go:13` → `chstore/dimension_analytics.go:31` | + `dimension` ∈ walls, condition, era, rooms, price_band, area_band, district; те же фильтры; fallback на историю | `dimension`, `items [{key,count,median_price_per_m2,avg_price_per_m2}]`, `method` | `dimensions`-путь: валюта только при явном фильтре; топ-20 (dims) / top-20 history; смешивает типы/сделки; no `truncated` |
| `POST …/analytics/districts` | `api/analytics_export.go:151` → `chstore/district_ranges.go:109` (dims) / `:27` (history) | те же; путь: `ValidateAggregateFilters==nil` → `market_dimensions` (district), иначе history | `items [{district,count,min_price_per_m2,median_price_per_m2,max_price_per_m2}]`, `currency`, `quantile_method`, `algorithm_version` | dims-путь: **нет фильтра валюты и `currency: null`**, включает «не указано», смешивает города; history-путь: **без FINAL**, валюта по `count()` без FINAL, `count` включает строки без ppm; top-100 |
| `POST …/analytics/export` | `api/analytics_export.go:80` | те же; сначала `aggregatedFor`, при ошибке — history | CSV `metric;value`, BOM, `;`, CRLF: count, unique_listings, median_price, median_price_per_m2, p25/p75, avg (только в агрегатном CSV), currency, quantile_method, method, watermark/snapshot, period, currencies (только history) | Если `aggregatedFor` вернул **любую** ошибку (не только 422) — молчаливый fallback на тяжёлую историю (`:88-91`); агрегатный CSV: `snapshot_at=now`, `watermark_at=period.to`, `quantile_method=tdigest`; UI не передаёт фильтры |
| `POST /datasets`, `GET /datasets/{id}`, `GET /datasets` | `api/datasets.go` | `searchFilters` (как analytics, без rooms/district), `cutoff`, `allow_future_observations`, `feature_schema_version` | async Parquet + manifest; `filters` эхом; `rows`, `bytes`, `sha256`, `schema` | Не проверялся рантайм; не наследует ограничения/покрытие; `rows` — сырые строки; отдельный ML-контур |
| `GET …/ads/overview` | `api/ads.go:17` → `ads/overview.go:234` | — (admin `market.ads`, `api.go:125`) | `backfill` (progress, scans, expected/rows), `quality`, `actuality`, `listings`, `categories`, `jobs`, … | Единственный источник покрытия/актуальности; 20,2 с warm / 500 за 30 с cold; PG-обзор |

**Ответы `aggregated`/`series`/`dimensions`/`districts` не содержат** `watermark_at`, `snapshot_at`, `coverage`, `warnings`, `partial`, `built_at` — потребитель не может отличить полные данные от частичных. `period` в aggregated — это границы месяцев (`min(month)..max(month)`), а не фактические min/max `observed_at`.

---

## 3. Инвентаризация показателей

### 3.1. KPI

| Показатель | Формула / единица | История `/analytics` | Витрина `/analytics/aggregated` | Дубли / пропуски / аномалии / backfill |
|---|---|---|---|---|
| `count` | число наблюдений-версий, шт. | `count()` по FINAL, **все строки**, включая без цены/площади; валюта не ограничена (но top-level перезаписывается count доминирующей валюты, `analytics.go:130`) | `sum(observations)` — **только строки с `price` и `price_per_m2`**, только покрытые месяцы; доминирующая валюта | Определения разные; 2026-12: 224 338 (hist) vs 221 246 (agg); 2023-07: 616 140 vs 255 153. Покрытие 43,5 % |
| `unique_listings` | уникальные `listing_id`, шт. | `uniqExact(listing_id)` по всем строкам; по доминирующей валюте (`analytics.go:47,104,131`) | `sum(listings)`, где `listings = uniqExact(listing_id)` на группу×месяц (`insert.go:516`) | **Завышено**: агрегат 6 400 690 vs фактические 4 817 815 (+33 %); сумма по месяцам/группам считает один listing многократно; контрактный смысл не определён |
| `median_price` | `quantileIf(0.5)(price, price IS NOT NULL)`; Decimal(18,2), в валюте `currency` | `quantileIf` (approximate) или `quantileExactIf` (exact); доминирующая валюта; при `priced=0` — null | `quantileTDigestMerge(0.5)(median_price)` — слияние t-digest по группам; RUB | Только строки с ценой; валюта одна (RUB); t-digest приблизителен и **недетерминирован**: 3 одинаковых запроса `aggregated` → 844 241,04 / 843 965,92 / 844 467,04 (разброс ±0,06 % при неизменном count); `quantile_method` в ответе нет |
| `median_price_per_m2` | `quantileIf(0.5)(price_per_m2, …)`; ₽/м² (для земли — ₽/м² после конвертации; для аренды — за месяц/сутки, смешано) | то же, доминирующая валюта | `quantileTDigestMerge(0.5)(median_price_per_m2)` | Земля даёт ₽/м² (не ₽/сотка), аренда — ₽/м²/сутки и ₽/м²/мес вместе; всё смешивается при пустых фильтрах (медиана 751,21 ₽/м²) |
| `p25`, `p75` | квантили `price_per_m2` (не `price`), ₽/м² | `quantileIf(0.25/0.75)(price_per_m2, …)` | `quantileTDigestMerge(0.25/0.75)(p25/p75)` | Аналогично; t-digest; для смешанных сегментов не интерпретируемы |
| `avg_price`, `avg_price_per_m2` | `sum(price_sum)/sum(observations)`, `sum(ppm_sum)/sum(observations)`; Float64→Decimal | **нет в ответе** | есть; `price_sum`/`ppm_sum` — Float64, `observations` — только строки с price&ppm | В history экран показывает «—» после fallback; avg смешивает сегменты; `observations` для avg — не все строки с ценой, а только с площадью; точность Float64 |
| `currencies` | map валюта→count наблюдений | есть (`count()` по валютам, все строки) | нет | В aggregated отсутствует; валюта одна (RUB) |
| `currency` | доминирующая валюта (по count) | да; при явном фильтре — он; при отсутствии цен — `""`/`XXX` | да; **при явном `filters.currency` не учитывается** | Проверено HTTP: `aggregated` + `currency=USD` → 200, RUB, count 6 404 272 |
| `period` | `min/max observed_at` (history) vs `min/max month` (agg) | фактические даты/время (UTC) | границы месяцев (`2022-10-01..2026-12-01`) | Разные типы/смыслы; не отражает фактический max `observed_at` |
| `months` | число различных месяцев | нет | `uniqExact(month)` | Только агрегат |
| `quantile_method`, `method` | `exact|approximate`, `clickhouse-*` / `aggregates-v1` | есть | `method=aggregates-v1`; `quantile_method` **нет** | UI читает `s.quantile_method`, `s.snapshot_at`, `s.watermark_at` — у aggregated их нет → «—» |
| `watermark_at`, `snapshot_at` | `PG.MaxWatermark` / `SnapshotIngestedAt` | `watermark_at` из PG, `snapshot_at` = время запроса; фильтр `ingested_at <= snapshot` | **нет** | У series/dimensions/districts воды/снимка нет; витрина и история могут быть согласованы только приблизительно |
| `empty` | пустая выборка | есть; при пустой — все метрики null | нет | |
| `coverage`/`warnings`/`partial`/`built_at` | — | нет | нет | Кроме `/ads/overview`; см. §5 C-10 |

### 3.2. Серии, срезы, районы

| Показатель | Формула / единица | Путь | Проблемы |
|---|---|---|---|
| `series.months[].count` | число наблюдений за месяц (UTC month, `toStartOfMonth(observed_at)`) | agg: `sum(observations)`; hist: `count()` по `price_per_m2 IS NOT NULL` | Смешивает типы/сделки/валюты; count — версии, не объявления; hist-цвет `count` не равен `/analytics.count` (2026-12: 224 312 vs 224 338); нет coverage |
| `series.months[].median_price_per_m2` | `quantileTDigest(0.5)` / merge | agg/hist | Смешивает валюты без фильтра; t-digest; земля+аренда+продажа; limit/truncation не сигнализируются |
| `series.property_types[]` | count + median ppm по `property_type`, top-12 | agg/hist | top-12 без `truncated`; смешение валют; `property_type` 7+ значений; для земли ₽/м² |
| `dimensions.items[].key/count/median_price_per_m2/avg_price_per_m2` | top-20 значений измерения; avg = `sum(ppm_sum)/sum(observations)` | agg (`market_dimensions`) или hist | Без явной валюты — смешение; `walls` 85,5 % «не указано»; `condition`/`era` — 100 % «не указано»; `price_band` — абсолютная цена, смешивает sale/rent (аренда почти вся «до 5 млн»); `area_band` — фиксированные пороги; `district` — коллизии городов; `avg_price_per_m2` Float64; top-20; `price_band`/`area_band`/`district` отсутствуют в enum core-контракта |
| `districts.items[]` | count, min/median/max `price_per_m2` по `district` | dims: `minMerge/maxMerge/quantileTDigestMerge`; hist: `quantileIf` | 88,4 % «не указано»; склейка городов/регионов; min/max==0 → null; count включает строки без ppm (history); **dims не фильтрует валюту** и отдаёт `currency:null`; history — без FINAL; top-100; нет города/региона в ключе; `algorithm_version: district-ranges.v1` |
| `export` | CSV метрик (см. §2) | agg / hist | Не совпадает набор полей agg/hist; UI не передаёт фильтры; `aggregated` errors → history; метаданные частично фиктивны |
| `datasets` | сырые версии Parquet + manifest | history | Не проверялось; нет coverage/caveat; фильтры без rooms/district |

---

## 4. Сегментация, единицы, версии — что есть и чего не хватает

| Ось | Сейчас в данных/API | Чего не хватает для ТЗ |
|---|---|---|
| `deal_type` | `sale`, `rent`, `unknown` (в aggregates: sale 5 376 291, rent 1 027 947, unknown 34) | `rent_long` / `rent_daily`; `unknown` и `demand` не исключены из price-метрик (34 demand-строки в aggregates) |
| Аренда | `price_metric` в PG: «₽ за сутки» 19 776, «₽ в месяц» 15 798, пусто 53 981 в выборке 1 млн; `attributes['Срок аренды']`: «Посуточно» 62 775 / «На длительный срок» 14 202 (2026-12 FINAL) | Нормализованный `rent_period=daily|monthly|unknown`; в CH `price_metric` не хранится; 17 % rent-строк декабря и 29 % июля-2023 без «Срок аренды» → `rent_unknown`; единицы `RUB_PER_DAY`/`RUB_PER_MONTH` |
| `property_type` | 7 значений: land 3 742 989 (58,4 %), apartment 1 752 906 (27,4 %), house 597 176, commercial 157 798, room 79 254, garage 74 144, other 5 (aggregates) | Обязательный выбор сегмента/запрет смешивать типы; отдельные единицы для земли |
| Земля | `area_m2` в м² после конвертации (сотки ×100, га ×10000), `price_per_m2` = ₽/м²; 2026-12: 12 221 land, converted 12 040, unverified 176, `area_unit=m2_unverified` у всех 12 221 | `RUB_PER_SOTKA` (₽/сотка) как основная единица; `area_unit`/`land_area_unit` нормализовать; unverified исключать из unit-price; `area_band` для земли бессмыслен (порог 50/100/200 м²) |
| Гео | `region_code`, `city` — фильтры истории; `region_id/city_id` в aggregates, но `/aggregated` их **не принимает (422)**; `district` — только измерение; в `market_dimensions` нет региона/города | Приём region/city/district в aggregated/series/dimensions; ключ района `(region_id, city_id, district)`; отдельный city/district справочник; `district`-фильтр в search/analytics; карта/bbox (WIP v2 geo) |
| Новостройки/вторичка | `attributes['Вид объекта']`: 149 423 из 232 614 строк (64 %) за 2026-12; значения: Новостройка 56 880, Вторичка 32 946, Дом 29 596, …; `Название ЖК` / `Срок сдачи` — 65 028 / 68 612; `year_built` 0 % | Нормализованный `market_segment=new|secondary|unknown|not_applicable`; приоритет — явный `Вид объекта`, эвристика — только fallback; покрытие старых месяцев низкое (2023-07: `Вид объекта` 8,3 % строк) |
| Период | `observed_from/to` только RFC3339; UI шлёт `YYYY-MM-DD` → 400; month в aggregates — UTC, версия observation_id/партиция — МСК | Принимать `YYYY-MM-DD`; явно зафиксировать таймзону месяца (МСК или UTC); `as_of`; `observed_to` включительно; валидация периода |
| Источник | `source_code` есть в истории; 5 значений; в aggregates его нет; `ValidateAggregateFilters` → 422 | `source_code` в витринах/фильтрах aggregated; разбивка по источникам; warning о доминировании Cian (85 %) |
| Актуальность | `is_active=1` у 100 % (14 717 450); `only_active` — no-op; PG `ads_listings.is_actual`: true 2 446 660 / false 389 832 / NULL 1 978 296; `ads_versions.api_is_actual` есть | `actual_state=actual|inactive|unknown` в CH/витрине; только `actual` — для «текущего рынка»; `unknown` не считать активным; не путать с `is_active` (статус на момент наблюдения) |
| Валюта | RUB — 1 значение в истории/витринах; фильтр `currency` в aggregated игнорируется; districts-dims не выбирает валюту; series/dims смешивают | Все пути: либо явная валюта, либо доминирующая + `currencies`; нельзя смешивать; `comparable=false` при нескольких валютах |
| Rooms | `rooms` есть, 0=студия; 30 % NULL в 2026-12, 92 % в 2023-07; API-фильтра `rooms` нет; в searchSubject тоже | Фильтр `rooms` (включая `0`/«студия»); `rooms` в aggregated/dims (сейчас нет); rooms-срез уже есть в dimensions |
| `price_kind` | `offer` 6 404 238 / `demand` 34; API не принимает `price_kind` (есть только маппинг `deal_type=offer|transaction` → price_kind) | Фильтр `price_kind=offer` по умолчанию; исключать `demand` из ценовых метрик и не смешивать с offer |
| Площадь/единицы | `area_m2` Decimal(14,2), `area_unit='m2'`; земля — `m2_unverified` всегда; `price_per_m2_derived` в ADS `true` (в CH — 1 у всех ADS) | Явные `area_unit`/`area_source_unit`; `area_valid`; отдельные единицы для земли/аренды; `land_area_unit_unverified` в quality |
| Версии | 1 версия/месяц; 3,05 версии/listing; `listings_current` 4 834 013; `listing_lifecycle` пока только WIP | Lifecycle-метрики (first/last observed, price cuts, duration), число версий; не путать версии с объявлениями |
| Аномалии | Грубые пороги `price_anomaly`/`ppm_anomaly`/`area_anomaly` (15–30 % штрафа); `price_per_m2_anomaly` 5 647 в 2026-12, в основном rent; IQR отсутствует | IQR (Q1−1.5·IQR / Q3+1.5·IQR) внутри сопоставимого сегмента, n≥8; `iqr_outlier`, `anomaly_rate`, `outliers_removed`; не удалять строки; не смешивать пороги sale/rent/land (rent ppm<50 массово ложно — `ADS_DATA_QUALITY` §3) |

---

## 5. Найденные проблемы, баги, риски

### 5.1. P0 — корректность данных и контракта

**C-1. Покрытие витрины 43,5 %, нет признака частичности; границы count разные.**
- Факт: `market_aggregates` 6 404 272 obs vs `listings_history` 14 713 124 (43,5 %); 2023-07 255 153/616 140 (41 %); 2026-12 ~96–98 %.
- Код: `ads/worker.go:929-947` — при backfill только месяцы ≥ предыдущего; `chstore/insert.go:535` — в агрегат попадают только `price IS NOT NULL AND price_per_m2 IS NOT NULL`; `chstore/analytics.go:47,112` — history count по всем строкам.
- Риск: пользователь видит разные цифры в зависимости от того, какой путь выбрал UI; «Аналитика рынка» занижает старые периоды на 57 %.
- Fix: (1) единое определение count/priced_count; (2) при неполном покрытии возвращать `coverage.partial=true` и `warnings`; (3) пересобирать все затронутые месяцы после/во время backfill (или помечать месяцы `dirty`); (4) до завершения backfill считать по истории либо явно показывать «данные неполные».

**C-2. Смешение несопоставимых сегментов по умолчанию.**
- Факт: aggregates: land 58,4 %, apartment 27,4 %, rent 16,0 %; `/analytics/aggregated` без фильтров: median_price_per_m2 = 751,21 ₽/м², avg_price = 9 798 490,79 ₽; districts top «не указано» median 697,5 ₽/м². `dimensions` без фильтров смешивает sale/rent/land/коммерцию.
- Код: `aggregated_analytics.go:67-167` не требует comparable-сегмента; UI шлёт `{domain:'real_estate'}` (`AnalyticsScreen.jsx:63`); `dimension_analytics.go:41-79` не проверяет сегмент; `series_analytics.go:42-106`.
- Fix: правило сопоставимости (WIP v2: `comparable` только при `property_type` + `deal_type` ∈ sale/rent_long/rent_daily); иначе `comparable=false`, ценовые метрики `null`, отдавать только counts/разбивки; в UI — обязательный сегмент или явное предупреждение «нельзя сравнивать».

**C-3. Аренда: сутки и месяц в одной метрике; `price_metric` потерян в CH.**
- Факт: квартиры rent 2026-12 p10 2 499 / p50 3 900 / p90 45 000 / p99 165 450; 51 772 <15k, 15 675 ≥15k; `price_metric` в PG: «₽ за сутки» 19 776 / «₽ в месяц» 15 798 / пусто 53 981 в выборке 1 млн; в CH колонки нет (`normalize.go:289` читает, `Observation()` не переносит; `persisted` только PG `persist.go:236-263`); `attributes['Срок аренды']` есть у 77 529/93 385 (2026-12) и 21 958/30 942 (2023-07).
- Fix: `rent_period` в CH + витринах; `price_unit` (`RUB_PER_DAY`/`RUB_PER_MONTH`); `rent_unknown` не участвует в ценовых метриках; отдельные KPI для daily/monthly; сохранить `price_metric` в normalised-поля; пересчитать историю.

**C-4. Валюта: фильтр aggregated игнорируется; districts-dims и series/dims смешивают.**
- Факт HTTP: `POST /analytics/aggregated {"filters":{"currency":"USD"}}` → HTTP 200, `currency:"RUB"`, `count:6404272`; `series` с USD → 0 месяцев/0 типов (корректно). `districts` → `currency:null`, top «не указано» 5 660 176; `dimension_analytics.go:67-70`, `series_analytics.go:68-71`, `district_ranges.go:128-131` — валюта только при явном фильтре; `aggregated_analytics.go:103-137` — вообще без условия.
- Fix: один общий хелпер «выбор валюты/доминирующая» для всех путей; в aggregated добавить `currency = ?`; в districts-dims и series/dims выбирать доминирующую; `currencies` + `comparable=false` при >1; тест `currency=USD` → empty на всех эндпоинтах.

**C-5. `unique_listings` в aggregates завышен.**
- Факт: `sum(listings)` = 6 400 690 vs `uniqExact(listing_id)` = 4 817 815 (+32,9 %); на 2026-12 `unique_listings` ≈ `count` (6 400 690 из 6 404 272) — очевидно, что это не уникальные за период.
- Код: `insert.go:516` (`uniqExact(listing_id)` в группе×месяц) + `aggregated_analytics.go:127` (`sum(listings)`).
- Fix: хранить `uniqExactState(listing_id)` / `uniqCombinedState` и мержить; либо не отдавать `unique_listings` из витрины до фикса; в ответе различать `listings_in_month` и `unique_listings_period`.

**C-6. `is_active` — фикция; сегмент актуальности не работает.**
- Факт: `is_active=1` у 14 717 450/14 717 450 строк; в 2026-12 и 2023-07 — 100 %; PG `ads_listings.is_actual`: true 2 446 660 / false 389 832 / NULL 1 978 296; `normalize.go:262` `IsActive: true`; `persist.go:172-183` пишет `api_is_actual` только в PG.
- Fix: `actual_state` (`actual|inactive|unknown`) + `last_check_at` в CH/витрине из PG; `only_active`/`is_active` фильтр — только по `actual`; вернуть `unknown` долю; предупреждать «актуальность неизвестна у 41 % объявлений». WIP v2 тоже использует `is_active` как `1/0` — **до исправления его фильтр `is_active=inactive` пуст**.

**C-7. Новостройки/вторичка не нормализованы; эвристика WIP v2 даёт ложные срабатывания.**
- Факт: `attributes['Вид объекта']`: Новостройка 56 880, Вторичка 32 946 (2026-12); WIP `derivedNoCurrencySQL`: `new` если `Срок сдачи` или `Название ЖК` непусты, иначе `secondary`. Проверка 2026-12: явный `Новостройка` 56 880; эвристика покрывает 56 874 из них (recall ~100 %), но **11 919 строк с `Вид объекта=Вторичка` эвристика тоже помечает `new`** (ложные ~21 % new). 2023-07: `Вид объекта` есть только у 51 038 из 616 140 (8,3 %).
- Fix: приоритет `Вид объекта` (Новостройка/Вторичка), fallback на `Срок сдачи`/`Название ЖК` только при пустом `Вид объекта`; иначе `unknown`; не писать `secondary` по отсутствию признака; показывать покрытие `market_segment`.

**C-8. Районы склеивают города; «не указано» — топ-1; dims не фильтрует валюту.**
- Факт: «Ленинский» 41 город/38 регионов; «Центральный» 35/23; «Октябрьский» 27/27; 499 имён на 129 городов (2026-12); `districts` top: «не указано» 5 660 176 (88,4 %), далее «Октябрьский» 205 663, «Свердловский» 118 374; `currency:null`.
- Код: `market_dimensions` не имеет region/city (`0013` ORDER BY: scope, domain, dimension, value, month, currency, property_type, deal_type); `district_ranges.go:109-175`; `insert.go:603`.
- Fix: ключ района `(region_id, city_id, district)`; отдавать `region_code/city/district`; исключать «не указано» из рейтинга (или отдельной строкой с флагом); `currency`; фильтр валюты; не смешивать property_type/deal_type в district-таблице по умолчанию.

**C-9. UI: фильтры не работают, период = 400, валюта мертва, экспорт без фильтров, футер пуст.**
- `AnalyticsScreen.jsx:97` — зависимости `[canRead, tick]`, а `dealType/propertyType/period` не входят; `:135-153` — dimension-эффект зависит от них, а KPI/серии/районы — нет.
- `:66-70, 142-146` — `observed_from: from.toISOString().slice(0,10)`; API ждёт RFC3339 → 400 (`invalid request body: parsing time "2026-01-01" as "2006-01-02T15:04:05Z07:00"`); проверено для `/analytics` и `/analytics/aggregated`.
- `:41,49,224-230` — `currencyFilter` никуда не передаётся; «Сбросить» сбрасывает только локальный state; фильтр бесполезен.
- `:101-106` — export body `{domain:'real_estate'}`, фильтры не передаются.
- `:355-357` — `s.quantile_method`, `s.snapshot_at`, `s.watermark_at` у `/aggregated` отсутствуют → всегда «—».
- `:188-195` — «Наблюдений» = sum(observations) (только price&ppm), «Объявлений» = sum(listings) (не уникальные); `avg_price` только у aggregated; после history-fallback «—».
- Нет 6 подразделов, нет region/city/district/source/newbuild/rent-period/rooms/actuality/аномалий/покрытия.

**C-10. Нет coverage/backfill warnings в аналитике.**
- `handleAggregatedAnalytics` (`analytics_export.go:272-285`), `AnalyticsSeries`, `DimensionAnalytics`, `handleDistrictRanges` (`:205-210`) не возвращают `coverage/warnings/watermark/snapshot/built_at`. `ads/overview` — единственный источник, но он admin (`market.ads`), PG-тяжёлый (20,2 с warm, 500 за 30 с cold — `ANALYTICS_PERF` §4.1/§5.4), и UI аналитики его не вызывает.
- Fix: лёгкий `coverage` (по `ads_state`/`ads_backfill_scans`/`analytics_monthly_v2`/`market_aggregates` `rebuilt_at`) в каждом ответе или `POST /analytics/coverage` с `market.read`; `warnings` с кодами (`partial_coverage`, `backfill_running`, `mixed_segments`, `mixed_currency`, `no_prices`, `low_sample`, `unmapped_districts`, `stale_mart`).

### 5.2. P1 — контракт, качество, неполные метрики

**C-11. Разные наборы полей history/aggregated; `avg_*` только в aggregated; `metrics` игнорируется.**
`search.go:312-327` vs `analytics_export.go:272-285`; `analyticsRequest.Metrics` (`search.go:250`) нигде не читается (grep `.Metrics` — только тексты ошибок). `period`/`currencies`/`empty`/`quantile_method` есть только в одном из путей. Fix: единая схема ответа + `metrics` allowlist или удалить из контракта.

**C-12. t-digest: приблизительность и недетерминизм не отражены.**
3 идентичных `aggregated` вернули median_price 844 241,04 / 843 965,92 / 844 467,04 и median ppm 751,47 / 751,16 / 751,21 (count и avg неизменны). Причина — слияние t-digest state в разном порядке/реплейсах. `quantile_method` в aggregated не отдаётся; UI пишет «метод: —»; `series`/`dimensions`/`districts` не отдают метод вообще (dimensions/districts — только `method`). Fix: вернуть `quantile_method:"tdigest"`, `approx:true`, `sample_size`, `built_at`; для малых выборок — exact; не называть «медианой выборки» без оговорки (UI hint «по выборке»); тест стабильности/допуска.

**C-13. `districts`-history без `FINAL`; `count` включает строки без ppm; комментарий про `listings_current` неверен.**
`district_ranges.go:44-47,63-74` — `FROM market.listings_history` без FINAL; `c=count()` (все строки валюты), `median` — только `price_per_m2 IS NOT NULL`; `min/max` игнорируют NULL; `0→nil` (`:88-93`); нет `district != ''` в dims? — в dims есть `value` без исключения «не указано»; `quantileFn` = quantileIf. Fix: dedup-путь (FINAL или `LIMIT 1 BY observation_id`), countOfPriced, явный `excluded_no_price`; использовать `listings_current` только если нужна «текущая» выборка; описать семантику.

**C-14. `dimensions` и `series` семантика количества/единиц.**
- `series` history `count()` только `price_per_m2 IS NOT NULL` (`series_analytics.go:145`) — не равно `/analytics.count`.
- `price_band` режет абсолютную цену: аренда (медиана 3 900) целиком в «до 5 млн», sale — в других; срез бессмысленен без разделения sale/rent и единиц.
- `area_band` — фиксированные 50/100/200 м²; для земли (p50 1 000 м²) — все «свыше 200».
- `walls`/`condition`/`era` — «не указано» 85,5 %/100 %/100 %; UI не показывает предупреждение.
- `avg_price_per_m2` в history — `sum(price_per_m2)/count()`, где count excludes NULL; в dims — `ppm_sum/observations` (obs = count with ppm in dims), ок; но Float64.
Fix: отдельные единицы/диапазоны на сегмент; срезы по умолчанию в рамках одного `(property_type, deal_type)`; `unknown_share` в ответе; не показывать `era/condition`, пока нет данных (или явно «нет данных»).

**C-15. `limit`/`top-N` без признака усечения.**
`series.property_types` top-12 (`:106`, `:180`), `dimension` top-20 (`:79`, `:166`), `districts` top-100 (`:74`, `:152`). Ни один ответ не содержит `truncated`/`total`. Fix: `truncated`, `total_groups`, `limit`.

**C-16. Даты/таймзона.**
`observed_from/to` — только RFC3339 (`search.go:153-155`); UI шлёт дату → 400. Tier-1: принимать `YYYY-MM-DD` (и RFC3339); `observed_to` включительно (сейчас `observed_at <= to`, но для date-only нужен конец дня). `market_aggregates.month` = UTC-месяц (`insert.go:490-491`), `observation_id` версии — МСК-месяц (`normalize.go:245-246`), партиция `listings_history` — МСК (`0016`); на границе месяца одна версия может попасть в соседний UTC-месяц. Зафиксировать: «месяц аналитики = МСК» или «UTC» и привести все пути; тест на 1-е число 00:30 МСК.

**C-17. Нет фильтров `rooms`, `district`, `price_kind`, `rent_period`, `market_segment`, `only_actual`, `source_codes`.**
`searchFilters` (`search.go:146-164`) и `domain.SearchFilter` (`domain.go`) не содержат rooms/district/price_kind; `BuildFilter` (`chstore/search.go:60-159`) не имеет соответствующих условий. `rooms` есть в `subject` (search) и в dimensions, но не в фильтрах; `ANALYTICS_PERF` §5.4 уже фиксировал 400 на rooms. Fix: добавить в `searchFilters`/`AnalyticsFilter`/`BuildFilter`, в aggregated/dims/series; тесты.

**C-18. `aggregated` 422 на region/city/source/only_active/price/area/as_of → fallback на историю.**
`ValidateAggregateFilters:39-60`. UI: для region/city/price-фильтров KPI уходит в историю (2,8–3,2 с на 8,6 млн; на 14,7 млн — хуже); для price/area/as_of — тоже. SLO и UX. Fix: расширить витрину (region/city/district/rooms/source/actuality/новостройки/аренда) и/или гибрид; при 422 возвращать `method/reason` и не молчаливый fallback; кэш.

**C-19. Контракты OpenAPI не соответствуют реализации.**
- `contracts/openapi/core.v1.yaml:921-948`: `dimension` enum `[walls, condition, era, rooms]` — нет `price_band`, `area_band`, `district`; `scope: {type: object}` вместо строки; `filters` — `additionalProperties:true` (нет описания полей).
- `MarketAnalyticsRequest.metrics` enum есть, но не поддерживается/игнорируется; `currencies`, `avg_*` не описаны в `MarketAnalyticsResponse`; `aggregated` ответ не содержит `period` в контракте (сервер отдаёт), не содержит `watermark`; `/analytics` не описан `currencies`.
- `contracts/openapi/internal/market.v1.yaml:945-` — `AnalyticsRequest` / `AnalyticsResponse`; `filters` без схемы; `AggregatedAnalyticsResponse` не включает `period`; `metrics` тот же.
- `contract_test.go:47,64` проверяет только наличие маршрутов/операций, не схемы. Fix: привести контракты, добавить schema-тесты/валидацию примеров из e2e.

**C-20. `only_active`, `as_of`, `price_kind=demand`, `unknown` — тихие искажения.**
`only_active` — no-op (C-6); `as_of` в aggregates → 422 (fallback), в history работает; `price_kind=demand` (34 obs) и `deal_type=unknown` (34) участвуют в count/median; `districts`/`dimensions` не исключают `demand`/`unknown`; `search` не позволяет задать `price_kind` (кроме маппинга deal_type). Fix: по умолчанию price_kind='offer', deal_type ∈ {sale, rent_long, rent_daily}; unknown/demand — только counts; `as_of` поддержать в витрине или явный `comparable=false`.

**C-21. `districts`/`dimensions` не годятся для «сейчас» и для geo-разреза.**
`districts`-history — все версии истории за период (не «сейчас»); dims — только monthly aggregate; фильтр `only_active` не работает; `city`/`region` в dims нет. Fix: отдельный `listings_latest`/`market_districts` mart с `(region, city, district)`, `latest`, `actual_state`, `currency`, `property_type`, `deal_type`, `rent_period`, `market_segment`; range-метрики по last-version; исторические — по monthly.

**C-22. `/ads/overview` — тяжёлый и не пригоден для UI аналитики; backfill-прогресс считается по `rows_received` (не `rows_new`), 6,95 % — оценка.**
`overview.go:491-568`; `expected_rows=210M` — оценка; `CategoriesTotal=len(scans)` теперь включает priority+all-region строки (16); `ProgressPercent` = `sum(rows_received)/expected` (при 210M), `RowsNew` 3,564,118; `ads/overview` PG Seq Scan 27 GB. Fix: лёгкий coverage-эндпоинт по `ads_state`/`ads_backfill_scans` (без 20-с запросов), кэш, отдельный `market.read`-доступ; в warnings — `backfill_progress_percent`, `rows_received`, `expected_rows`, `latest_observed_at`, `coverage`.

### 5.3. P2 — производительность и эксплуатация

- **P-1. `FINAL` → полный скан.** `ANALYTICS_PERF` §5.1: 375/375 parts, 2 871 granules, bloom-индексы выключены; key Москва без FINAL 159 мс vs ~1,2 с; analytics без FINAL 148 мс vs 1,3 с; detail 2000 id FINAL 11,81 млн строк / 5,61 GiB / 7,42 GiB RAM / 3,57 с. На 14,7 млн (×1,7) ожидается хуже; на 210 млн — OOM/таймаут. **Не перемерялось.**
- **P-2. `upper(region_code) = ?`** (`chstore/search.go:94-96`) не использует `idx_region_code` (EXPLAIN: 40/59 parts, 293 granules, 54 мс vs 65,8 мс — `ANALYTICS_PERF` §4.2). Данные уже в upper (`NormalizeRegionCode`). Заменить на `region_code = ?`.
- **P-3. search detail без `observed_at`** — 12-месячный фильтр не отсекает detail. `ANALYTICS_PERF` §5.1/§5.2.
- **P-4. Масштаб 210M (экстраполяция из отчёта, не измерение):** поиск ~90–125 с, аналитика истории ~70 с, series ~60 с, overview ~8 мин; OOM detail ~15 млн строк, аналитика ~58–68 млн, series ~83–86 млн; 30-с таймаут режет поиск на ~52–68 млн. CH 8 GiB→~195 GiB, PG 30 GB→~735 GB; CH volume на `/` (357 GiB free), PG на `/mnt/ocenka-data` (1,7 TiB). Нужно: dedup без FINAL, регион-сегментация/проекции, витрина, перенос CH на HDD, контроль parts/merge.
- **P-5. Нет кэша** для aggregated/series/dimensions/districts; UI делает 4 параллельных запроса (KPI, districts, series, dimensions) на каждое изменение. WIP v2 обещает кэш 30–60 с — проверить инвалидацию по пересборке.
- **P-6. Пересборка витрин**: каждые 15 мин, 10-мин таймаут на месяц; при 210M месяц может не уложиться; `RebuildAggregates`/`RebuildDimensions` делают `FINAL`+`LIMIT 1 BY observation_id` по месяцу; `RebuildDimensions` — 7 ARRAY JOIN значений, тяжелее. `market_aggregates` 80 parts на 262 тыс. строк; `market_dimensions` 56 parts; пересборка добавляет parts, FINAL растёт. Нужен мониторинг parts/merge/строк и план `OPTIMIZE`/партиционирование.
- **P-7. WIP v2 тяжелее:** `RebuildLatestV2` и `RebuildLifecycleV2` — полный `FINAL` по всей истории с `ORDER BY listing_id ... LIMIT 1 BY` / `groupArrayIf` по всем версиям; на 14,7 млн/4,8 млн listing уже может быть минуты/память; на 210M — риск. Требует отдельного бенчмарка и, вероятно, инкрементальной сборки/ограничения окном. `analytics_monthly_v2` считает IQR через window `quantile` по всем строкам месяца — тоже тяжело.
- **P-8. `RebuildAggregates` часы UTC / партиции МСК** — см. C-16; смещение границ месяца.
- **P-9. Экспорт без лимитов/стриминга** — CSV формируется в памяти (`strings.Builder`) по агрегатам (мал) или истории (одна строка метрик); для будущих табличных экспортов нужен поток/датасет.
- **P-10. `ads/overview`** — 20,2 с; фиксировано в `ANALYTICS_PERF` §5.4/§7 п.6. Не трогалось.

### 5.4. P3 — документация/UX/наблюдаемость

- Нет предупреждений об аномалиях/пропусках/`unmapped` в ответах; `quality_flags` не агрегируются в API (только `ads/overview`).
- Нет метрик `market_analytics_*` (cache hit, coverage, partial, query path) — есть только `metrics.QueryDuration`/`Errors` для `analytics` в `analytics_export.go:59-66` и `search.go:296-303`; агрегатные пути не метрятся.
- Нет версии/идентификатора сборки витрины в ответе (только `rebuilt_at` в таблицах, не отдаётся).
- `IMPLEMENTATION_STATUS.md` (строки ~1144–1160) уже фиксирует perf и список неисправленных дефектов — нужно обновить после v2.
- Комментарии в коде расходятся с фактом: `district_ranges.go:41-43` «по listings_current» (используется `listings_history`); `analytics.go:16-19` «quantileExactIf … approximate — резервуарная» (фактически `quantileIf`); `analytics_export.go:86-87` обещает экспорт по витрине — но `aggregatedFor` падает и уходит в историю; `RebuildAggregates` покрытие не проверяет.
- Нет единого словаря кодов: `method` (`aggregates-v1`, `history-v1`, `clickhouse-approximate`, `clickhouse-exact`), `algorithm_version` только у districts; UI показывает `method`/`quantile_method` без расшифровки.

---

## 6. Что уже сделано хорошо (сохранить/развить)

1. **Двухуровневая архитектура**: быстрая месячная витрина + точный history-путь + явный fallback; `ValidateAggregateFilters` честно отдаёт 422 на неподдерживаемые фильтры, а не молча игнорирует (`aggregated_analytics.go:39-60`).
2. **Пустая выборка не выдумывает значения** — `empty=true`, метрики `nil`; есть интеграционный тест (`market_test.go:386-391`); `Analytics` различает count-only (`price` нет) и пустоту.
3. **Попытка не смешивать валюты** в `Analytics` (доминирующая валюта + `currencies`), `Aggregates` (валюта в ключе), `DistrictRanges` (доминирующая) — надо довести до всех путей.
4. **Два метода квантилей** в history (`quantileExactIf`/`quantileIf`) и явный `quantile_method` — хорошая основа, чтобы честно отдавать точность; 0016 сделала `FINAL` дедупликацией по `observation_id`; 0013 исправила ключ `market_dimensions`; 0012 добавила district + min/max + currency.
5. **Земля**: конвертация соток/га в м² с приоритетом `params2`-ключей и ratio-эвристикой; 12 040/12 221 (98,5 %) сконвертировано; флаги `land_area_unit_converted/unverified`; `ADS_DATA_QUALITY` §4 подробно фиксирует дефект и проверки.
6. **Quality flags и quality_score** в нормализации (цены/площади/координаты/земля/rooms), `land_area_unit_unverified`, `price_per_m2_anomaly`; `ads/overview` quality/actuality; `ads_backfill_scans` с region/priority; `ads_state`; `overview.Backfill` с прогрессом и «current category/region».
7. **Версионирование наблюдений** (observation_id/version month), `listings_current`, `observation_registry`, `history-v1`-fallback с `LIMIT 1 BY observation_id`; после 0014–0016 один observation_id = одна строка FINAL.
8. **Существующий подробный benchmark** (`ANALYTICS_PERF_20261217`) с EXPLAIN, `query_log`, оценкой 210M и планом; `scripts/server/ocenka-analytics-benchmark.sh`; `MARKET_BENCHMARK.md`; описание платформы (`MARKET_DATA_PLATFORM.md` §3–§10), `ADS_DATA_QUALITY*`, `PG_CH_CONSISTENCY`, `CAPACITY_FORECAST`.
9. **WIP analytics v2** (не в HEAD, но уже в рабочем дереве) закрывает большую часть пробелов: `deal_bucket` (rent_daily/rent_long), `rent_period`, `market_segment`, `price_unit` (`RUB_PER_M2/SOTKA/MONTH/DAY`), IQR, `listing_lifecycle`, `analytics_monthly_v2`, `listings_latest`, API-контракт `ANALYTICS_V2_API.md` с `coverage`, `warnings`, `comparable`, `quality`, `geo`, `compare`, `trends`, `export`, лимиты; это хорошая база (но см. §9 — есть что поправить до реализации).
10. **Аккуратные границы**: аналитика scope `system` отделена от tenant; RLS/ACL; `search`/`analytics` не принимают scope из интернета (`api_test.go`); `scope` в теле отклоняется.

---

## 7. План исправлений (P0 → P3)

### P0 (без этого новые показатели бессмысленны)

| # | Задача | Файлы/точки | Критерий приёмки |
|---|---|---|---|
| P0-1 | Зафиксировать контракт сопоставимости: price-метрики только при `property_type` + `deal_type ∈ {sale, rent_long, rent_daily}` (или явный `comparable=true`); иначе counts/разбивки, `comparable=false` | `domain`, `chstore/aggregated_analytics.go`, `series_analytics.go`, `dimension_analytics.go`, `district_ranges.go`; WIP v2 | тест: без deal_type/type `median_*=null`, `comparable=false`; с сегментом — числа; warning `mixed_segments` |
| P0-2 | Единый `currency`-хелпер; `aggregated` учитывает `filters.currency`; districts/series/dims — доминирующая/явная; `currencies` + `comparable=false` | `analytics.go:84-95`, `aggregated_analytics.go:103-137`, `series_analytics.go:68-71`, `dimension_analytics.go:67-70`, `district_ranges.go:128-131,171-173` | `currency=USD` → пусто на всех endpoints; `country` districts currency != null; тест |
| P0-3 | `rent_period` (daily/long/unknown) и `price_unit`; сохранить `price_metric` в CH; аренда без периода не участвует в price-метриках | `ads/normalize.go:289` → `Observation()`; `0017` уже вводит поля; `v2DerivedSQL`; backfill/renorm | 2026-12: `rent_daily`/`rent_long`/`rent_unknown` counts; 83 % Dec / 71 % Jul-2023 покрытие; медианы раздельны (daily ~3–5 тыс., monthly ~30–60 тыс.) |
| P0-4 | `market_segment`: `Вид объекта` приоритетно, fallback `Срок сдачи`/`Название ЖК`; `unknown` при отсутствии; не `secondary` по умолчанию | `analytics_v2_rebuild.go` `derivedNoCurrencySQL` | на 2026-12: `new` ≈ 56 880, `secondary` ≈ 32 946, ложных «secondary→new» нет; покрытие `market_segment != unknown` ≥ 60 % Dec, честный unknown для старых |
| P0-5 | `actual_state` из PG (`api_is_actual`/`is_actual`/`last_check_at`) вместо hard-coded `is_active`; `only_active` = actual; `unknown` не считать активным | `normalize.go:262`, `persist.go:172-183`, `0017` `is_active`; `BuildFilter:127-129`; WIP v2 | 2026-12: active/inactive/unknown counts; `only_active=true` реально сужает; тест |
| P0-6 | Единое определение `count/priced_count/unique_listings`; `uniqExactState(listing_id)`; в aggregated не отдавать завышенный unique | `analytics.go:45-131`, `insert.go:500-539`, `aggregated_analytics.go:124-165` | `unique_listings ≤ count`, совпадает с `uniqExact(listing_id)` по выборке; тест на 2 месяца |
| P0-7 | Coverage + warnings в каждом аналитическом ответе; не считать витрину полной при недособранных месяцах; лёгкий `/analytics/coverage` | новый handler (или `analytics/v2/quality`), `ads_state`, `market_aggregates.rebuilt_at`, coverage-таблица | UI видит «данные неполные: 43,5 % / backfill 6,95 %»; 2026-12 partial=false, 2023-07 partial=true |
| P0-8 | UI: зависимости эффектов, date-only → RFC3339/`YYYY-MM-DD` на сервере, currency в запрос, экспорт с фильтрами, футер из реальных полей | `AnalyticsScreen.jsx:55-97,101-125,135-153,224-231,355-357`; `search.go`/`analytics_export.go` date parse | смена deal/property/period обновляет KPI/серии/районы; период 200; валюта влияет; CSV содержит фильтры |
| P0-9 | Районы: ключ `(region_id, city_id, district)`, исключить/пометить «не указано», currency, dedup | `0017` (district есть), `district_ranges.go`, `dimension_analytics.go`, `market_dimensions` | «Ленинский» не склеивает 41 город; top-1 не «не указано»; currency=RUB |
| P0-10 | Пересобрать витрины после backfill (или все затронутые месяцы) + пометить coverage; не запускать полную пересборку в пик backfill без замеров | `worker.go`, CLI; WIP v2 CLI | `sum(observations)` ≈ eligible history ±1 %; тест/скрипт сверки |

### P1 (функциональность и контракт)

1. **Единая схема ответа** `meta`: `method`, `quantile_method`, `approx`, `sample_size`, `currency`, `currencies`, `comparable`, `watermark_at`, `snapshot_at`, `built_at`, `coverage`, `warnings`, `period` — для всех `/analytics*`; backward-compatible поля сохранить. Обновить `contracts/openapi/core.v1.yaml` (+ `internal/market.v1.yaml`): enum dimensions, scope string, metrics, новые поля; добавить schema-тест.
2. **Расширить `searchFilters`/`AnalyticsFilter`/`BuildFilter`**: `rooms` (0=студия), `district` (+ `city`+`region` для однозначности), `price_kind='offer'` (default), `rent_period`, `market_segment`, `only_actual`, `source_codes[]`, `observed_from/to` (date|RFC3339), `as_of`; пробросить в aggregated/series/dims/export.
3. **`aggregated`/`series`/`dimensions` по region/city/district** (использовать `region_id/city_id` из geo-справочника; в WIP v2 `region_code/city/district` уже в `analytics_monthly_v2`).
4. **Расширенные показатели**: `p10/p90`, `min/max`, `stddev`, `IQR`, `anomaly_rate`, `trimmed_mean`; `new_listings`, `price_changes`, `price_cuts`, `duration` (v2 lifecycle); `rent_yield` (осторожно, при наличии sale+rent в одном сегменте); `newbuild_share`, `source_share`, `coverage_pct`; `sample_size`/`sufficient` (n≥N, напр. ≥8/≥20).
5. **IQR-аномалии**: флаг `iqr_outlier` на уровне строки/витрины, пороги Q1−1.5·IQR / Q3+1.5·IQR внутри `(region_id, property_type, deal_type/rent_period, market_segment, price_unit, currency)` (v2 уже так); n≥8; IQR=0 → не фильтровать; строки не удалять; возвращать `outliers_removed`, `anomaly_rate`, `iqr_bounds`; не смешивать sale/rent/land; отчётность по `quality_flags` отдельно.
6. **Отдельные витрины**: `market_aggregates_coverage` (scope, month, eligible_rows, covered_rows, rebuilt_at, status); `market_quality` (missing/anomaly/IQR/land unverified по сегментам); `market_districts` (region, city, district, last-version, actual_state, currency, property_type, deal_type, rent_period, market_segment); `market_sources`/`by_source`.
7. **`series`/`dimensions`/`districts` — `truncated`, `total_groups`, limit в ответе; сортировка/фильтр `exclude_unspecified`; `unknown_share` для каждого измерения; не показывать `era/condition`, пока нет данных, а возвращать `data_available:false`.**
8. **`districts` history**: `FINAL`/dedup, `countOfPriced`, явный `unit`, `currency`, `city`; убрать неверный комментарий; либо перевести полностью на `market_districts`/v2.
9. **`export`**: единый формат для agg/hist; `quantile_method`, `coverage`, `built_at`, `filters`, `unit`, `currency`; не терять ошибки `aggregatedFor`; опционально стриминг/Parquet через `datasets`.
10. **`/ads/overview`**: вынести лёгкий `backfill`/`coverage` (см. P0-7); кэш 30–60 с; тяжёлые `by_source`/`quality`/`by_category` — в фоновые счётчики (уже в `ANALYTICS_PERF` §7 п.6).
11. **`datasets`**: включить `coverage`, `algorithm_version`, `filters`, `unit` в manifest; наследовать ограничения; проверить экспорт на реальных данных.
12. **UI**: 6 подразделов (см. §8.3), глобальная панель сегмента, URL-state, покрытие/предупреждения, сравнение, явные единицы/валюта/метод, «недостаточно данных» (n<порог), скрытие бессмысленных срезов (`era/condition`), мобильные/пустые состояния; e2e/Playwright.

### P2 (производительность/ёмкость)

1. Dedup без `FINAL`: проекции/`AggregatingMergeTree`/`ReplacingMergeTree`-витрина по `observation_id`, `argMax`/`LIMIT 1 BY`; key-запрос без FINAL (Go уже дедуплицирует); detail — только 50 строк страницы; `candidateLimit` 2000→500–1000.
2. `region_code = ?` вместо `upper()`; `observed_at` в detail; региональная сегментация/сортировка/партиции или проекции; проверить на 20/50/100/210M.
3. Пересборка/кэш: TTL кэш 30–60 с по нормализованному ключу; инвалидация по `rebuilt_at`; асинхронные тяжёлые запросы/202+job при превышении SLO; 422/503 с понятной ошибкой вместо обрыва 30-с контекста.
4. WIP v2: замерить `RebuildMonthlyV2`/`Latest`/`Lifecycle` на 14,7M (и на 50M+); ограничить окно lifecycle; incremental latest/lifecycle; не запускать полный FINAL-пересчёт в пик backfill.
5. CH data volume на `/mnt/ocenka-data`; контроль parts/merge/RAM; алерты p95/память/parts; пересчитать ёмкость 210M (CH ~195 GiB, PG ~735 GB, бэкапы).
6. SLO: поиск p95 ≤2 с, аналитика ≤5 с — на 8,6M уже ×1,9–2,6 (поиск); зафиксировать SLO аналитики и перемерить после v2.

### P3 (после стабилизации)

- Расширенные метрики и деривативы (yield, индексы, сезонность, дельта MoM/YoY), сравнение территорий, geo-H3 визуализация, lifecycle/liquidity (v2), ML-датасеты с версией правил.
- Аномалии: гибрид IQR + пороги по типу; отчёт по источникам; алерты; «качество данных» как отдельный экран.
- Документация: обновить `MARKET_DATA_PLATFORM.md` §10, `ANALYTICS_PERF` после нового замера, `IMPLEMENTATION_STATUS`; ADR по единицам/сегментам и timezone.

---

## 8. Предлагаемая схема данных, витрин и API

### 8.1. Нормализация/CH

Добавить в `listings_history` (ALTER ADD COLUMN, затем пересборка/перепроекция; либо поля в v2-витрине, но для истории фильтров нужны в CH):

| Поле | Тип | Значение |
|---|---|---|
| `rent_period` | LowCardinality(String) | `daily`, `monthly`, `unknown`; для не-аренды `""` |
| `market_segment` | LowCardinality(String) | `new`, `secondary`, `unknown`, `not_applicable` |
| `price_metric_raw` | LowCardinality(String) | исходный `price_metric` (₽, ₽ за сутки, ₽ в месяц, …) |
| `price_unit` | LowCardinality(String) | `RUB_PER_M2`, `RUB_PER_SOTKA`, `RUB_PER_DAY`, `RUB_PER_MONTH` |
| `actual_state` | LowCardinality(String) | `actual`, `inactive`, `unknown` (из `ads_versions.api_is_actual`/`ads_listings.is_actual`, `last_check_at`) |
| `area_unit` | LowCardinality(String) | фактическая нормализованная единица: `m2`; `area_source_unit` (`sotka|ha|m2|unknown`) отдельно |
| `normalization_version` | UInt16 | реальная версия правил (сейчас в `Observation()` пишется 1 — `normalize.go:148`) |
| `data_quality_flags` | Array(String) | уже `quality_flags`; не путать с IQR-флагом витрины |

- `area_unit` для земли после конвертации = `m2` (сейчас `m2_unverified`), unverified — по флагу.
- `rent_period`/`market_segment` вычисляются в нормализаторе при импорте (а не только в SQL витрины), чтобы фильтры истории и витрины совпадали; для уже загруженных данных — перерасчёт/renorm или expression в витрине + пометка `derived` (v2 делает в SQL).
- `price_metric` в ADS `price_metric` = «₽ за сутки»/«₽ в месяц»/«₽»; `attributes['Срок аренды']` — второй источник; приоритет `price_metric`, fallback `Срок аренды`, иначе `unknown` (не угадывать). Для старых месяцев покрытие меньше (71 % против 83 %).
- `market_segment`: `Вид объекта` (Новостройка/Вторичка) — приоритет; fallback `Срок сдачи` (→new) и `Название ЖК`; при отсутствии — `unknown`; для не-apartment/house/room — `not_applicable`.

### 8.2. Витрины (с учётом WIP v2 `0017_analytics_v2.sql`)

WIP уже создаёт: `market.listings_latest`, `market.analytics_monthly_v2`, `market.listing_lifecycle`; это правильное направление. Что добавить/поправить:

1. `analytics_monthly_v2`:
   - хранить также **counts всех строк** (`total_listings`, `total_observations`, `priced`, `area_valid`, `coords_valid`, `rooms_known`, `land_unverified`) отдельно от clean-агрегатов; иначе `overview`/`quality` будут вынуждены сканировать историю (сейчас в v2 `listings` = count clean rows, `WHERE unit_price_valid=1 AND iqr_outlier=0`).
   - `listings` в v2 — это clean listings после IQR; `totals.listings` должен явно называться `clean_listings`, а не все.
   - `uniqExactState(listing_id)` для `unique_listings` за период или отдельный mart; сейчас в v2 нет поля unique, а старое `unique_listings` завышено.
   - `source_code` уже в ключе — хорошо; `is_active` заменить на `actual_state` (иначе C-6).
   - `build`/`rebuilt_at`: уже есть; отдавать в API.
   - IQR-разбивка: хранить `iqr_outliers` count и `iqr_q1/q3` (или `anomaly_rate`) в отдельной `market_quality_v2`, чтобы UI показывал, сколько исключено.
   - `p10/p25/p50/p75/p90`, `avg`, `median` уже есть — хорошо; добавить `min/max`, `stddev` при необходимости.
2. `market_dimensions` (старая) / `market_dimensions_v2`: добавить `region_id`, `city_id`, `district` (или отдельная `market_districts`: `(scope, region_id, city_id, district, property_type, deal_type, rent_period, market_segment, currency, month)`), `p25/p75` и counts; исключить/помечать «не указано».
3. `market_aggregates_coverage` (или view): `(scope_key, month, eligible_rows, covered_rows, rebuilt_at, status)`; плюс `ads_state`: `backfill_expected_rows`, `rows_received`, `running`, `latest_observed_at`. API coverage = min(mart coverage, backfill state).
4. `market_quality` / v2 `quality`: missing/anomaly/IQR/land unverified/duplicate candidates по сегментам; — v2 `quality` endpoint уже перечисляет поля; сделать его по витрине, не по `FINAL` истории.
5. `market_districts` (last-version): для «диапазонов по районам» и geo; ключ города+района; отдельно от истории.
6. `market_sources`: `source_code` × month × segment (или `source_code` в monthly ключе — уже есть).
7. Для `listing_lifecycle`/`listings_latest`: отдельный бенчмарк/инкремент; `listings_latest` — не по всем 14,7M `FINAL` каждый раз; `listing_lifecycle` — ограничить горизонтом (напр. 24–36 мес) или строить инкрементально.

### 8.3. API (v2 — развить существующий WIP-контракт)

WIP `docs/architecture/ANALYTICS_V2_API.md` уже вводит `meta/overview/trends/compare/geo/liquidity/quality/export` и `comparable`, `coverage`, `warnings`, `unit`, `sample_size`, `sufficient` — сохранить этот каркас. Дополнить:

- **Единый конверт** (для v2 и, по возможности, backward-compatible для v1):
```json
{
  "algorithm_version": "analytics-v2.0",
  "generated_at": "…Z",
  "scope": "system",
  "comparable": true,
  "segment": {"property_type":"apartment","deal_type":"sale","market_segment":"secondary","rent_period":""},
  "unit": "RUB_PER_M2",
  "currency": "RUB",
  "coverage": {"partial": true, "covered_pct": 43.5, "months_total": 51, "months_complete": 2,
               "backfill": {"running": true, "progress_percent": 6.95, "rows_received": 14591139,
                            "expected_rows": 210000000, "current_category": "land"},
               "latest_observed_at": "…", "mart_rebuilt_at": "…", "built_at": "…"},
  "warnings": [{"code": "backfill_running","severity":"warning","message":"…"}],
  "totals": {"listings": 0, "versions": 0, "priced": 0, "clean_priced": 0, "excluded_iqr": 0},
  "kpis": {"…": null},
  "breakdowns": {"property_type": [], "deal_type": [], "market_segment": [], "sources": []}
}
```
- **Новые/уточнённые фильтры**: `deal_type` → `sale|rent_long|rent_daily` (WIP), `property_type`, `market_segment`, `region_code`, `city`, `district`, `source_code`, `currency`, `is_active` (→ `actual_state`), `observed_from/to` (date|RFC3339), `price_min/max`, `area_min/max`, `rooms` (число или массив; 0=студия), `price_kind` (`offer` default), `bbox`, `as_of`. В v2 уже есть большинство; добавить `rooms` (в v2-контракте сейчас только `rooms: null`) и `price_kind`; `actual_state` вместо `is_active`.
- **Warnings**: коды `backfill_running`, `partial_coverage`, `mixed_currency`, `mixed_segments`, `low_sample`, `unmapped_districts`, `unknown_segment_share`, `stale_mart`, `data_gap`.
- **Новые endpoints (сверх WIP)**: 
  - `POST /analytics/v2/coverage` (лёгкий, `market.read`) — по месяцам/сегментам, прогресс, `rows_received`; для баннера в UI.
  - `POST /analytics/v2/quality` уже есть — вернуть `iqr_outliers`, `iqr_q1/q3`, `missing_*`, `land_unverified`, `actual_unknown`.
  - `POST /analytics/v2/segments` (или `meta`) — фасеты с counts/coverage по выбранным фильтрам; WIP `meta` уже есть.
  - `POST /analytics/v2/export` уже есть; добавить `kind:"trends"` и метаданные фильтров/покрытия/единиц.
  - В старом v1 до миграции UI: исправить currency/date/UI-баги; не расширять старые ответы новыми полями, кроме `coverage/warnings` (без ломки).
- **Версии**: `algorithm_version`/`mart_version`; `method` (history/aggregates/v2), `quantile_method` (`tdigest|exact`), `approx:true`.
- **Совместимость**: v1 оставить; UI переводить после готовности v2; контракт `core.v1.yaml` дописать для v2 и поправить enum `dimensions`.

### 8.4. Шесть подразделов UI (проект)

1. **Обзор рынка** — KPI выбранного сегмента (count, priced, unique, median, avg, p10/p25/p75/p90, unit price), динамика за период, coverage/backfill-баннер, предупреждение о несопоставимости, доли сегментов.
2. **Динамика** — месячный ряд (versions, listings, median/avg, p25–p75, MoM, индекс), переключатель granularity (month/quarter/year), период; только внутри comparable-сегмента.
3. **Сегменты** — разбивка по `property_type`, `deal_type` (sale/rent_long/rent_daily), `market_segment` (new/secondary/unknown), `rooms`, `walls`, `era` (с «нет данных»), `price_band`/`area_band` (в единицах сегмента), источники; доля «не указано».
4. **География** — регион → город → район; рейтинг/таблица диапазонов (min/median/max, n, `sufficient`), исключая «не указано»; карта H3; сравнение до 6 территорий (v2 `compare`/`geo`).
5. **Качество данных и аномалии** — missing price/area/coords/rooms/district/year_built/walls/condition; флаги; IQR-границы/доля выбросов; земля unverified; дубли; актуальность (actual/inactive/unknown); покрытие по месяцам и backfill-прогресс.
6. **Сравнение и выгрузка** — сравнение сегментов/территорий, методология (формулы, единицы, валюта, версия правил, `quantile_method`, `built_at`), экспорт CSV/Parquet с текущими фильтрами, датасеты.

Глобальная панель: deal_type (sale / rent_long / rent_daily), property_type, region/city/district, market_segment (new/secondary), period, source, currency, actuality; состояние в URL; «Сбросить».

---

## 9. Параллельная работа над analytics v2 (на 12:57 UTC, не в HEAD)

В рабочем дереве уже есть незакоммиченные файлы другого агента (я их **не менял**):
- `docs/architecture/ANALYTICS_V2_API.md` — контракт v2 (meta/overview/trends/compare/geo/liquidity/quality/export; `comparable`, `unit`, `coverage`, `warnings`, `sample_size`, `sufficient`).
- `services/market/migrations/clickhouse/0017_analytics_v2.sql` — `analytics_monthly_v2`, `listings_latest`, `listing_lifecycle`; `deal_bucket`, `rent_period`, `market_segment`, `price_unit`, `unit_price`, `price_valid`, `unit_price_valid`, `iqr_outlier`, `unit_price_clean`.
- `services/market/internal/chstore/analytics_v2_rebuild.go` — `RebuildLatestV2`, `RebuildMonthlyV2`, `RebuildLifecycleV2`; SQL-эвристики.
- `services/market/cmd/market/main.go` — добавлен `rebuild-analytics-v2 [YYYY-MM ...]`.
- Изменены `apps/web/js/...`, `services/core/...`, `tests/e2e/...` — вне зоны аудита; не проверял.

**Оценка дизайна v2 (по коду и данным; сам код не исполнялся и в БД, судя по `show tables`, ещё не применён — не проверено):**
- Направление правильное: `rent_period`, `deal_bucket`, `price_unit` (`RUB_PER_SOTKA`/`RUB_PER_DAY`/`RUB_PER_MONTH`), IQR внутри сегмента, `n≥8`, `comparable`, coverage, quality, lifecycle, geo/compare/trends. Закрывает C-2/C-3/C-8/C-10/C-12/C-14/C-18 частично.
- **Поправить до реализации:**
  1. `market_segment`: эвристика `Срок сдачи OR Название ЖК → new` даёт ~11 919 ложных new среди `Вид объекта=Вторичка` (2026-12); 56 874 из 56 880 настоящих new она ловит. Нужен приоритет `Вид объекта` и `unknown` при отсутствии; иначе — искажение «новостроек» на ~20 %.
  2. `is_active` в `0017`/SQL остаётся `is_active` из `listings_history` (всегда 1); `is_active: inactive` в v2-контракте будет пуст. Нужен `actual_state` из PG.
  3. `market_segment`/`rent_period` считаются в SQL витрины по `attributes`; `price_metric` в CH нет. Для старых месяцев покрытие ниже (2023-07: `Срок аренды` 21 958/30 942, `Вид объекта` 51 038/616 140). Нужно возвращать `unknown_share` и не строить на этом тренды без оговорки; лучше — нормализовать при импорте.
  4. `analytics_monthly_v2` содержит только clean rows; `listings` = count clean после IQR. Нужны отдельные counts всех строк (total/priced/area_valid/…) в той же витрине, иначе `overview`/`quality` пойдут в тяжёлую историю; в v2-контракте `totals.listings` и `kpis` надо явно разделить.
  5. Нет `unique_listings_state`; `unique_listings` остаётся проблемой v1 (C-5) — добавить `uniqExactState(listing_id)` в monthly.
  6. `RebuildLatestV2`/`RebuildLifecycleV2` — полный `FINAL`/sort/`groupArrayIf` по всей истории; на 14,7M/4,8M и тем более 210M — риск времени/памяти; нужен бенчмарк и инкремент/окно.
  7. `analytics_monthly_v2` IQR — оконный `quantile` по всем строкам месяца (PARTITION BY region_id, property_type, deal_bucket, market_segment, price_unit, currency) — на 210M тяжело; проверить.
  8. В API v2 добавить `rooms`, `price_kind` в фильтры; в `0017`/SQL `price_valid` уже исключает `price_anomaly`/`price_out_of_range`, но `demand`/`unknown` не исключены — добавить `price_kind=offer` и `deal_type` валидацию.
  9. WIP-код содержит много «черновых» SQL-дублей (`q` переписывается, `_ = q`, `latestV2SQL`, `lifecycleV2SQL`) — перед релизом оставить один путь и покрыть тестами.
  10. `0017` не учитывает время: `month` = UTC-месяц (`RebuildMonthlyV2`), партиция/версия — МСК; зафиксировать.

**Координация:** аудит не конфликтует с v2; предлагаемые здесь поля совпадают с WIP (`rent_period`, `market_segment`, `price_unit`, IQR, coverage). При реализации v2 — использовать §5 как чек-лист приёмки и §9 как ревью-замечания.

---

## 10. Тесты: что есть и что добавить

### 10.1. Существующее покрытие

| Уровень | Что есть | Чего нет |
|---|---|---|
| Go unit | `api_test.go` — decode/scope; `contract_test.go` — маршрут↔контракт; `search_test.go` — score/курсор/allowlist; `normalize_test.go` (ADS) — земля/цены/флаги; `backfill_test.go`, `persist_checks_test.go` | **Нет** тестов `chstore.Analytics`, `AggregatedAnalytics`, `Series`, `Dimensions`, `DistrictRanges`, `RebuildAggregates/Dimensions`, `ValidateAggregateFilters`; нет тестов на валюту/дату/единицы/дубли/unknown |
| Integration | `tests/integration/market_test.go:368-391` — `/analytics` count>0, median, unique, empty; `:517-535` — `aggregated` `method=aggregates-v1`, count>0, 422 на price_min | Нет: currency filter, region/city, districts, dimensions, series, export, units, duplicates, coverage, rooms, date-only, as_of, only_active, unique listing |
| E2E (Go, `tests/e2e/cmd/e2e/main.go`) | series (2), dimensions walls/era/price_band/area_band (4), series property_type/rent (2), export CSV, districts (1) — на сиде | Нет: реальные данные/единицы, region/city/district, валюта, период, rooms, покрытие, v2; проверки только «200 + >0» |
| Playwright | отдельного сценария аналитики нет (`.codex-run/onboarding.spec.js`, `tests/e2e/ui_smoke.md`, `apps/web/tools/playwright-ux-audit.mjs` — UX-аудит без аналитических проверок) | 6 подразделов, фильтры/period/currency/export, покрытие/предупреждения, пустые состояния, мобильные |
| Data checks | `scripts/server/ocenka-data-quality.sh`, `ocenka-backfill-verify.sh`, `PG_CH_CONSISTENCY_20261217.md` | Нет инвариантов «агрегат=история по сегменту» и покрытия в CI |

### 10.2. Матрица новых тестов (обязательно к P0/P1)

**Go unit (новый `chstore/analytics_test.go` или table-driven):**
1. `ValidateAggregateFilters`: каждый фильтр (region, city, source, only_active, as_of, price, area, geo) → 422; поддерживаемые — ok.
2. `BuildFilter`: дата-only парсится; `observed_from/to` включительно; `rooms` (0/1/2, массив), `district`, `price_kind`, `only_active`, `region_code` без `upper`; SQL-условия и args.
3. `Analytics`: доминирующая валюта; `currency=USD` → empty; count/unique/median/p25/p75; exact vs approximate; `empty`; нет цены → нули/null; `count` vs `priced_count`.
4. `AggregatedAnalytics`: currency filter учитывается; `comparable`; `currency=USD` → empty; `unique_listings` ≤ count; `sum(observations)` сходится с history для одного месяца/сегмента (мок-БД/интеграция).
5. `Series`/`DimensionAnalytics`: доминирующая валюта; `rent_daily`/`rent_long` раздельно; unknown; `truncated`; топ-N.
6. `DistrictRanges`: city+district ключ; «не указано»; валюта; min/median/max; countOfPriced.
7. `RebuildAggregates/Dimensions`: исключение no-price/no-area; год/месяц; дедупликация `LIMIT 1 BY observation_id`; coverage-счётчик.
8. `normalize`: `rent_period` из `price_metric`/`Срок аренды`; `market_segment` из `Вид объекта`/`Срок сдачи`/`Название ЖК`; приоритеты; `unknown`; `area_unit`.
9. `iqr`: Q1/Q3/n≥8/IQR=0; границы; не удаляет строки; `outlier_rate`.

**Integration (`tests/integration/market_test.go`):**
- Параметрический тест «одни и те же фильтры → history и aggregated совпадают по count/priced/median в пределах t-digest допуска» на сиде для: (apartment,sale), (apartment,rent_long), (apartment,rent_daily), (land,sale), (house,sale), city/region, rooms, source, only_active, as_of.
- `currency=USD` → пусто на `/analytics`, `/aggregated`, `/series`, `/dimensions`, `/districts`; `currency=RUB` — данные.
- `observed_from: "YYYY-MM-DD"` → 200; `observed_to` включительно.
- `aggregated` принимает region/city/district/rooms/source/only_actual (после расширения); `comparable=false` без сегмента.
- Районы: два города с «Ленинский» не склеиваются; строка «не указано» отсутствует/помечена.
- Земля: `price_unit=RUB_PER_SOTKA`, `unit_price`; unverified исключён из unit-метрик, но count виден; `area_unit` корректен.
- Аренда: daily/monthly медианы и counts; `rent_unknown` не в price-метриках.
- Новостройки: `new`/`secondary`/`unknown` counts; secondary с `Название ЖК` не попадает в new.
- Актуальность: actual/inactive/unknown; `only_active` реально сужает.
- покрытие: `coverage.partial=true` при недособранных месяцах; `warnings`; `watermark/snapshot/built_at`.
- export: CSV содержит фильтры/единицы/покрытие; agg и history форматы совместимы; ошибки aggregated не маскируются.
- datasets: манифест содержит filters/coverage/unit; rows соответствуют.
- `v2`: `/analytics/v2/meta|overview|trends|compare|geo|liquidity|quality|export` — smoke + единицы/comparable/coverage; geo H3 не отдаёт отдельные точки.

**E2E/Playwright:**
- 6 подразделов; смена deal_type/property_type/period/currency/region обновляет KPI; период 200; экспорт с фильтрами; баннер «backfill 6,95 % / данные неполные»; «недостаточно данных» при малом n; скрытие/заглушка `era`/`condition`; mobile/desktop; URL-state.
- Регресс: `tests/e2e/cmd/e2e/main.go` — обновить ожидания rent (сейчас rent-empty на сиде; на реальных данных не пусто) и dimensions enum.

**Perf/данные:**
- Прогон `scripts/server/ocenka-analytics-benchmark.sh --runs 3` на 14,7M и на 50/100/210M после v2; SLO; память; parts; coverage.
- Скрипт сверки: `sum(observations)` по агрегату vs `count` history по (month, segment) ± допуск; `uniqExact(listing_id)` vs mart; `sum(quality flags)`.

---

## 11. Ограничения аудита / что не проверено

- **210 млн не загружены** (6,95 %); все оценки масштабирования — экстраполяция из `ANALYTICS_PERF` (×24,3–24,5) или из текущего объёма ×1,7; не измерение.
- Латентности на 14,7 млн **не перемерялись** (бенчмарк — на 8,58 млн 17.12); текущие цифры могут быть хуже.
- Полные `FINAL`-сканы выполнены только по двум месяцам (2026-12, 2023-07) и для `is_active`/`uniqExact(listing_id)` (без FINAL); всесезонный профиль качества не строился. Часть месячных чисел росла во время запросов (backfill пишет) — указаны времена/снимки.
- `ads/overview` не вызывался (тяжёлый, 20 с); его факты — из `ANALYTICS_PERF`. HTTP-путь `/analytics` (history) не вызывался, кроме date-only 400; `/analytics/export` и `/datasets` рантайм не проверялись; публичный путь Caddy/Core, RLS/tenant-scope, multi-tenant — не проверялись.
- PG `price_metric` — выборка 1 млн и 250 тыс. строк (не полная таблица); `is_actual` — полный `ads_listings` на момент запроса; `ads_versions` по deal_type/price_metric полный group by не выполнялся (таймаут).
- `Вид объекта`/`Срок аренды` считались через `unhex`-ключи; корректность прямых Cyrillic-литералов в SSH-скриптах не использовалась (столкнулся с искажением кодировки при передаче — обошёл `unhex`). Значения проверены на 2026-12; по 2023-07 — только наличие ключей.
- WIP analytics v2 (`0017`, `analytics_v2_rebuild.go`, `ANALYTICS_V2_API.md`) **не применялся и не исполнялся**; ревью — статическое + проверка эвристик на данных. Его таблицы в `show tables` не проверены (команда не выполнилась из-за шелл-квотинга).
- Полный текст ТЗ не предоставлен; 6 подразделов/перечень расширенных показателей — проект по ключевым пунктам задания. Сроки/ETA не оценивались.
- Не проверялись: `ads/overview` UI, `AdminScreen` (параллельные изменения), `imports`, `geo/reference`, `search` UI, `AppsWeb` beyond AnalyticsScreen.

---

## 12. Воспроизведение и артефакты

**Локальные скрипты** (`.cache/analytics-audit/`, не в git): `04_state.sh`, `05_months.sh`, `06_quality.sh`, `07_segments.sh`, `11_http.sh`, `12_active.sh`, `13_misc.sh`, `15_attr.sh`, `18_utf.sh`, `19_v2check.sh` и др. На сервере — копии `~/oa_01.sh`…`~/oa_20.sh` (только `SELECT`/read HTTP).

```bash
# с локальной машины (D:\all_proj\ocenka12)
Get-Content -Raw .cache/analytics-audit/04_state.sh | ssh home 'cat > ~/oa_04.sh'
ssh home 'bash ~/oa_04.sh </dev/null'
```

Типовые запросы (все — read-only; настройки ограничивают нагрузку):
```sql
-- объёмы/покрытие (CH через migrator; market_app не видит system.parts)
SELECT table, count() parts, sum(rows), formatReadableSize(sum(bytes_on_disk))
FROM system.parts WHERE active AND database='market' GROUP BY table ORDER BY rows DESC;

SELECT month, sum(observations) obs, sum(listings) lst
FROM market.market_aggregates FINAL GROUP BY month ORDER BY month;

-- качество месяца (пример: 2026-12)
SELECT count(), countIf(price IS NULL), countIf(area_m2 IS NULL),
       countIf(price_per_m2 IS NULL), countIf(district=''), countIf(rooms IS NULL),
       countIf(year_built IS NOT NULL), countIf(is_active=1)
FROM market.listings_history FINAL
WHERE observed_at >= '2026-12-01 00:00:00' AND observed_at < '2027-01-01 00:00:00'
SETTINGS max_threads=4, max_execution_time=40, max_memory_usage=4000000000;

-- версии/уникальные (без FINAL, 14,7 млн)
SELECT count(), uniqExact(listing_id) FROM market.listings_history;
```

```bash
# HTTP-проверки (токен из /opt/ocenka/.env; заголовки: Bearer, X-Tenant-Id, X-Actor-Id, X-Permissions: market.read, ...)
curl -s -X POST http://127.0.0.1:8083/internal/v1/analytics/aggregated \
  -H "Authorization: Bearer $INTERNAL_SERVICE_TOKEN" -H "X-Tenant-Id: 11111111-1111-4111-8111-111111111111" \
  -H "X-Actor-Id: 11111111-1111-4111-8111-111111111111" -H "X-Permissions: market.read" -H "X-Roles: admin" \
  -H 'Content-Type: application/json' -d '{"domain":"real_estate"}'
# ожидаемо: 200, method=aggregates-v1, count=6404272 (на 12:52 UTC), currency=RUB, period=2022-10-01..2026-12-01
```

**Ключевые файлы для реализации**

| Область | Файлы |
|---|---|
| API/фильтры | `services/market/internal/api/search.go`, `analytics_export.go`, `analytics_series.go`, `analytics_dimensions.go`, `analytics_filters.go`, `datasets.go`, `services/market/internal/search/search.go:311-428,785-801` |
| SQL/витрины | `services/market/internal/chstore/analytics.go`, `aggregated_analytics.go`, `series_analytics.go`, `dimension_analytics.go`, `district_ranges.go`, `search.go:60-159`, `insert.go:489-616`, `analytics_v2_rebuild.go` (WIP) |
| Миграции | `services/market/migrations/clickhouse/0001,0002,0007-0016`, `0017_analytics_v2.sql` (WIP); `postgres/0005-0009` (ADS/backfill) |
| ADS/нормализация | `services/market/internal/ads/normalize.go` (262, 289, 300-318, 373-460, 521-560), `persist.go:172-183,236-263`, `overview.go:482-569`, `worker.go:908-975` |
| CLI/rebuild | `services/market/cmd/market/main.go:333-414`, `+ runRebuildAnalyticsV2` (WIP) |
| Core/BFF | `services/core/internal/api/router.go:208-217`, `handlers_bff.go:196-201` |
| Контракты | `contracts/openapi/core.v1.yaml:853-1030,2324-2360`, `contracts/openapi/internal/market.v1.yaml:264-410,945-1000` |
| UI | `apps/web/js/screens/AnalyticsScreen.jsx` (55-97, 101-125, 135-153, 188-231, 275-357) |
| Отчёты | `docs/performance/ANALYTICS_PERF_20261217.md`, `docs/architecture/MARKET_DATA_PLATFORM.md` §10, `docs/audit/ADS_DATA_QUALITY_20261216.md`, `docs/audit/PG_CH_CONSISTENCY_20261217.md`, `docs/audit/CAPACITY_FORECAST_20261217.md`, `docs/IMPLEMENTATION_STATUS.md` ~1144-1160 |
| Тесты | `tests/integration/market_test.go:368-391,517-535`, `tests/e2e/cmd/e2e/main.go:254-291,434-461`, `services/market/internal/api/contract_test.go`, `api_test.go`, `search/search_test.go` |

**Что делегировать параллельно (после этого аудита):**
- **Backend-данные**: миграции/нормализация `rent_period`, `market_segment`, `actual_state`, `area_unit`, coverage; пересборка витрин; сверка агрегат↔история.
- **Backend-API**: v2-эндпоинты/фильтры/конверт/контракты; v1-фиксы currency/date/coverage; `/analytics/coverage`.
- **UI**: `AnalyticsScreen.jsx` → 6 подразделов + глобальный сегмент + фиксы дефектов C-9 + покрытие/предупреждения.
- **QA**: unit/integration/e2e/Playwright по §10; data-invariant скрипт; perf-прогон на 14,7M/50M/210M.
- **Отдельно**: ревью/доработка WIP v2 по §9; `ads/overview` перф (P-10); dedup/FINAL (P-1) — после стабилизации данных.

---

*Документ подготовлен по read-only данным 2026-12-18; все числа — на указанные моменты UTC и могут меняться, пока идёт backfill. Файлы в рабочем дереве других агентов не изменялись.*
