# Analytics v2 API — контракт (18.12.2026)

Новый слой аналитики рынка. Старые `/api/v1/market/analytics*` сохраняются для
совместимости; UI переходит на `/api/v1/market/analytics/v2/*`.
Core проксирует их в market `/internal/v1/analytics/v2/*` (право `market.read`).

Единый запрос (JSON, POST). Все поля фильтров необязательны:

```json
{
  "scope": "system",
  "domain": "real_estate",
  "filters": {
    "property_type": "apartment",
    "deal_type": "sale",
    "market_segment": "",
    "region_code": "",
    "city": "",
    "district": "",
    "source_code": "",
    "currency": "",
    "is_active": "",
    "observed_from": "2025-12-18",
    "observed_to": "2026-12-18",
    "price_min": "",
    "price_max": "",
    "area_min": "",
    "area_max": "",
    "rooms": null,
    "bbox": {"min_lat": 55.5, "min_lon": 37.3, "max_lat": 55.9, "max_lon": 37.9}
  },
  "as_of": "2026-12-18"
}
```

Семантика:
- `deal_type`: `sale` | `rent_long` | `rent_daily` | `` (все). Для `rent` без
  срока аренды цена не участвует в ценовых метриках (только количества).
- `property_type`: `apartment|room|house|land|garage|commercial|…`; пусто — все.
- `market_segment`: `new|secondary|unknown`; применяется к apartment/house/room;
  приоритет — `attributes['Вид объекта']` (`Новостройка`→new, `Вторичка`→secondary);
  только при его отсутствии — эвристика `new` по `Срок сдачи`/`Название ЖК`,
  иначе `unknown`; для остальных типов `not_applicable`. (Аудит показал, что
  эвристика без приоритета «Вид объекта» даёт ~11,9 тыс. ложных new.)
- `is_active`: `active|inactive` (1/0 в данных); пусто — все.
- Даты принимаются `YYYY-MM-DD` и RFC3339; `observed_to` включительно.
- **Сопоставимость цен**: ценовые агрегаты (`price_metrics`/kpi/квантили)
  возвращаются только для одного сопоставимого сегмента:
  задан `property_type` и один из `deal_type` = `sale`/`rent_long`/`rent_daily`
  (либо `deal_type=rent` + ровно один срок — не поддерживается в v2; UI
  выбирает `rent_long`/`rent_daily`). Иначе `comparable=false`,
  `price_metrics=null`, наружу отдаются только количества и разбивка по
  сегментам (каждый сегмент со своей единицей и валютой).
- Единицы `price_unit`:
  - `RUB_PER_M2` — sale: apartment, room, house, commercial, garage, other;
    `unit_price = price / area_m2`;
  - `RUB_PER_SOTKA` — sale: land; `unit_price = price / (area_m2 / 100)`
    (требуется подтверждённая единица площади; `land_area_unit_unverified`
    исключается из unit-price);
  - `RUB_PER_MONTH` — rent_long (цена объекта в месяц);
  - `RUB_PER_DAY` — rent_daily (цена объекта в сутки).
  Валюта не смешивается: группировка/фильтр по `currency`; по умолчанию RUB
  (если в выборке несколько валют — `comparable=false`/валюты раздельно).
- **Дубли**: текущий срез (`latest`) — последняя версия на объявление
  (`listing_id`), одна строка на объявление; месячная динамика — одна
  последняя версия на `listing_id` в месяце; `versions` считается отдельно
  (все наблюдения `observation_id`). IQR (`Q1−1.5·IQR`, `Q3+1.5·IQR`) по
  unit price внутри группы `(region_id, property_type, deal_type,
  market_segment, price_unit, currency)`; группы <8 или IQR=0 не фильтруются.
  Исходные данные не удаляются; исключённые строки считаются в
  `quality`/`anomalies`.

## Эндпоинты

### POST `/api/v1/market/analytics/v2/meta`
Тело `{scope, domain, filters:{region_code?, city?}}`.
Ответ: `{generated_at, currency, regions:[{region_code,count}],
cities:[{city,count}], districts:[{district,count}],
property_types:[{value,label,count}], deal_types:[{value,label,count}],
market_segments:[...], sources:[{source_code,count}], units:[{value,label}],
months:[...], date_min,date_max, backfill:{...}, latest_observed_at,
mart_rebuilt_at, warnings:[...]}`. Списки — для селектов UI.

### POST `/api/v1/market/analytics/v2/overview`
Ответ:
```json
{
  "algorithm_version": "analytics-v2.0",
  "generated_at": "2026-12-18T…Z",
  "latest_rebuilt_at": "…", "mart_rebuilt_at": "…",
  "comparable": true, "unit": "RUB_PER_M2", "unit_label": "₽/м²",
  "currency": "RUB",
  "totals": {"listings": 123, "versions": 456, "price_sample": 100,
             "unit_price_sample": 100, "priced": 110, "area_valid": 120},
  "kpis": {"avg_price": null, "median_price": null, "p10_price": null,
           "p25_price": null, "p50_price": null, "p75_price": null, "p90_price": null,
           "avg_unit_price": null, "median_unit_price": null,
           "p10_unit_price": null, "p25_unit_price": null, "p50_unit_price": null,
           "p75_unit_price": null, "p90_unit_price": null},
  "segments": [{"property_type": "apartment", "deal_type": "sale",
                "price_unit": "RUB_PER_M2", "listings": 120, "median_price": null,
                "median_unit_price": null, "sample_size": 100}],
  "top_territories": [{"region_code": "МОСКВА", "label": "МОСКВА",
                       "listings": 50, "median_unit_price": null,
                       "median_price": null, "sample_size": 40,
                       "sufficient": true}],
  "price_distribution": [{"key": "P10", "value": null}, "... P25/P50/P75/P90"],
  "coverage": {"period_from": "…", "period_to": "…", "months": 51,
               "backfill_progress_percent": 6.9, "latest_observed_at": "…",
               "complete": false, "warnings": ["…"]},
  "message": null
}
```
`kpis`/`price_metrics` = null при `comparable=false`; `segments` и counts
заполнены всегда. Все ценовые показатели — **цены предложения**, не сделок.

### POST `/api/v1/market/analytics/v2/trends`
Доп. поле `"granularity": "month|quarter|year"` (по умолчанию month).
Ответ: `{comparable, unit, currency, granularity,
series:[{start:"YYYY-MM-DD", label:"2026-12", versions, listings,
price_sample, new_listings, median_price, avg_price, p10_price…p90_price,
median_unit_price, avg_unit_price, p10_unit_price…p90_unit_price}],
coverage:{…}, warnings:[…], message}`.
`period`/`observed_from/to` ограничивают месяцы. При `comparable=false`
ценовые поля null, но versions/listings/new_listings считаются.

### POST `/api/v1/market/analytics/v2/compare`
Доп. поля: `"group_by":"region|city|district"` (по умолчанию `region`),
`"limit":10`, либо `"territories":[{"label":"Москва","region_code":"МОСКВА",
"city":"Москва","district":""}, …]` (до 6, приоритетнее group_by).
Ответ: `{comparable, unit, currency, rows:[{key,label,region_code,city,
district,listings,median_price,median_unit_price,avg_price,avg_unit_price,
p25_price,p75_price,p25_unit_price,p75_unit_price,sample_size,sufficient}],
warnings:[…]}`. Все территории считаются с одинаковыми фильтрами/периодом.

### POST `/api/v1/market/analytics/v2/geo`
Доп. поля: `"zoom": 7` (5…12), `"bbox":{min_lat,min_lon,max_lat,max_lon}`,
`"limit": 5000`.
Ответ: `{comparable, unit, currency, zoom, resolution, cells:[{key,
lat, lon, listings, median_unit_price, median_price, p25_unit_price,
p75_unit_price, sample_size, sufficient}], territories:[{region_code, city,
district, listings, median_unit_price, median_price, sample_size}],
total_cells, truncated, warnings}`. Агрегация — серверная по H3-ячейкам
`geoToH3(lon,lat,resolution)` (res зависит от zoom; не отдельные точки).
Без bbox возвращаются ячейки в пределах фильтров (лимит).

### POST `/api/v1/market/analytics/v2/liquidity`
Ответ: `{listings, avg_duration_days, median_duration_days,
p25_duration_days, p75_duration_days, price_changed_listings,
price_changed_share, price_cut_listings, price_cut_share, avg_cut_pct,
median_cut_pct, duration_buckets:[{key,count}], insufficient:false,
warnings:[…], disclaimer:"Наблюдение за объявлением; исчезновение не равно
подтверждённой продаже."}`. Когорта — по `first_observed_at` в периоде
фильтра; фильтры по типу/сделке/сегменту/гео/источнику применяются.
`insufficient=true` при <30 объявлениях.

### POST `/api/v1/market/analytics/v2/quality`
Ответ: `{listings, priced, area_valid, coords_valid, rooms_known,
year_built_known, walls_known, condition_known, missing_price, missing_area,
missing_coords, missing_rooms, missing_year_built, missing_walls,
missing_condition, invalid_coords, nonpositive_price, nonpositive_area,
anomalies:{price_anomaly, price_per_m2_anomaly, area_anomaly, rooms_anomaly,
iqr_outliers}, potential_duplicates, sources:[{source_code,count}],
regions_covered, cities_covered, months_with_data, months_total,
first_observed_at, last_observed_at, latest_ingested_at,
mart_rebuilt_at, latest_rebuilt_at, backfill:{progress_percent,
expected_rows, done_tasks, total_tasks, running, pending, failed,
latest_observed_at}, warnings:[…]}`.

### POST `/api/v1/market/analytics/v2/export`
Тело: `{"kind":"overview|trends|compare|geo|liquidity|quality", ...то же тело, что у соответствующего endpoint}`.
Ответ: `text/csv; charset=utf-8` (BOM, `;`, decimal point), с колонками
метрик/строк и метаданными (generated_at, фильтры, единица, валюта).

## Кэш/производительность
- **Клиентский кэш:** UI кэширует ответы 2 минуты (namespace
  пользователь+организация, сброс кнопкой «Обновить»), отменяет устаревшие
  запросы AbortController'ом.
- **Серверный TTL-кэш:** в market API **не реализован** (был в плане; см.
  рекомендации отчёта `docs/audit/ANALYTICS_REWORK_REPORT_20261218.md`).
  Быстрота достигнута материализованными витринами и заменой тяжёлых сканов:
  `market.listings_latest` (текущий срез), `market.analytics_current_v2`
  (агрегаты current по измерениям и месяцу последнего наблюдения — для
  overview/meta/compare-территорий/geo-территорий),
  `market.analytics_monthly_v2` (clean-цены/квантили по месяцам),
  `market.analytics_monthly_counts_v2` (все версии/уникальные объявления),
  `market.listing_lifecycle` (длительность/новые/снижения).
- **Пересборка:** `market rebuild-analytics-v2 [YYYY-MM …]`;
  `--current-only` (12 с), `--counts-only` (76 с на 51 месяц), полный прогон —
  месяцы + latest (54 с) + lifecycle (179 с) + counts + current.
- Ответы содержат `coverage` (freshness, backfill progress, warnings) и
  `backfill`; UI показывает актуальность и предупреждения о незавершённом
  backfill.

## Уточнения реализации (18.12.2026)

- **Ответы:** `overview` — `comparable, unit, unit_label, currency, totals
  {listings, versions, priced, area_valid, price_sample, unit_price_sample},
  kpis {avg/median/P10..P90/IQR для price и unit_price}, segments,
  top_territories, price_distribution, coverage, message`.
  `quality` отдаёт поля **плоско** (`price_anomaly`, `price_per_m2_anomaly`,
  `area_anomaly`, `rooms_anomaly`, `iqr_outliers`, `potential_duplicates`,
  `duplicate_groups`, ...), а не вложенный объект `anomalies`; добавлены
  `duplicate_groups`, `cohort_listings`, `single_observation_listings` и др.
- **Ликвидность:** `listings` = число объявлений с ≥2 наблюдениями (выборка
  длительности); `cohort_listings` = все с последним наблюдением в периоде;
  `single_observation_listings` = исключённые цензурированные; `insufficient =
  listings < 30`; доли — в процентах 0–100.
- **Периоды:** `observed_from/to` для current-витрины, counts и monthly-мартов
  округляются до месяца (включительно); точные даты — в `listings_latest`/
  `listing_lifecycle` (quality/liquidity/fallback overview).
- **Meta:** справочники глобальные по scope/domain; `cities` сужаются
  `region_code`, `districts` — `region_code`+`city`; остальные фильтры на
  справочник не влияют.
- **BBox:** принимается и в `filters.bbox`, и top-level `bbox`; валидируется.
- **Лимиты:** `compare.limit` до 5000 (для CSV; UI 10); `geo.limit` до 20000
  (по умолчанию 3000); `geo` zoom→resolution 4…9.
- **Квантили:** current/trends/geo-территории — t-digest (приближённо);
  compare/geo-ячейки — `quantileExact`; IQR-флаги — exact-порог в rebuild.
  Ошибка t-digest на контрольной выборке 0,1–0,7%.
- **Ограничения:** `is_active` не подтверждает снятие (PG-актуальность не
  протянута); `rent_unknown`/`unknown` — только в counts/segments; дубли —
  эвристика; 210M не тестировались. Полный перечень — отчёт итерации.
