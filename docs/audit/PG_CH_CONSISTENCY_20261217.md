# Ocenka — согласованность PostgreSQL и ClickHouse (ADS)

**Дата:** 2026-12-17 18:22:25 UTC (18.12.2026 02:22 Irkutsk), сервер `home`
**Скрипт:** `scripts/server/ocenka-pg-ch-consistency.sh` (только чтение; root нужен
для чтения `state/orphans/*.csv`), запуск:
`sudo bash /opt/ocenka/scripts/server/ocenka-pg-ch-consistency.sh`
**Результат:** **PASS, exit 0** (18:22:25 UTC). Сервисы не перезапускались,
данные/схема не изменялись.

## 1. Метод

- Источник истины — PostgreSQL: `ads_versions` (каноническая версия месяца),
  `ads_listings`, `ads_version_extras`; ClickHouse `market.listings_history` —
  проекция ADS-версий. `observation_id` детерминирован:
  `ads_` + первые 32 hex `sha256("ads:<source_id>:<avitoid>:<version_month YYYY-MM>")`;
  `listing_id = "ads:<source_id>:<avitoid>"`; `version_month` — месяц
  `observed_at` в Europe/Moscow.
- Сравнивались: общие счётчики; дубли `observation_id` после `FINAL`; дубли
  `(source_id, avitoid, version_month)` в PG; сироты `ads_listings` без версий
  (по `listing_id` и по `source_id+avitoid`), `ads_version_extras` без
  версии/листинга, версии без листинга; домены (`ads_categories.domain` ↔
  CH `domain`), типы (`property_type`), категории PG (в CH `category_id`
  не хранится — сверка через `property_type`).
- **Допуск на активную страницу скана.** Воркер пишет PG-батч, затем проецирует
  его в CH; во время последовательных `count(*)` идут новые вставки. Допуск:
  `TOLERANCE = IN_FLIGHT_PAGES(2)×1000 + ceil(RATE_PER_SEC × |середина(PG)−середина(CH)|)`,
  где `RATE_PER_SEC = count(ads_versions WHERE created_at > now()-120s)/120`.
  В прогоне 18:22:25: rate=106.76 версий/с, окно 2.50 с → **TOLERANCE=2267
  строк** (2 страницы по 1000 + дрейф 267). Структурные проверки и выборки —
  без допуска. Транзиентное расхождение ±страница считается нормой; счётчики
  могут совпасть точно (в этом прогоне совпали).
- **Выборки:** 200 строк PG старше 2 минут → ищем `observation_id` и
  `listing_id` в CH `FINAL`; 200 строк CH с `ingested_at` старше 2 минут
  (детерминированная выборка `cityHash64`) → ищем версию и листинг в PG,
  проверяем hash observation_id и `listing_id`. Дополнительно — 50 новейших
  PG-строк (created <60 с) как in-flight индикатор (не FAIL).
- **Удалённые орфаны:** читаются оба CSV из
  `/mnt/ocenka-data/backups/ocenka/state/orphans/` (13:04 и 17:44 UTC);
  для их `listing_id` проверяется отсутствие строк в CH; если строка в CH
  есть — проверяется, есть ли сейчас версия в PG (законное пересоздание
  бэкфиллом не считается остатком).

## 2. Фактические цифры (18:22:25 UTC)

| Проверка | PostgreSQL | ClickHouse | Diff | Допуск | Статус |
|---|---:|---:|---:|---:|---|
| versions / history FINAL rows | 8 623 982 | 8 623 982 | 0 | 2267 | OK |
| uniq observation_id | — | 8 623 982 | — | — | OK |
| listings / uniq listing_id | 2 392 256 | 2 391 896 | −360 | 2267 | OK |

- `ads_version_extras`=101 513; `ads_price_history`=3 718 460;
  `ads_actual_checks`=5 521.
- CH физически (без FINAL): 8 705 311 строк; `uniqExact(observation_id)`=8 626 969;
  **78 342 лишних физических строк (0.9%)** — обычный ReplacingMergeTree-запас
  до merge; `FINAL` схлопывает, дублей после FINAL 0. Это не расхождение.
- **Дубли и сироты:** PG-дубли `(source_id, avitoid, version_month)` = 0;
  CH-дубли observation_id после FINAL = 0; orphan listings = 0 (по listing_id
  и по source+avitoid); extras без версии = 0 (в т.ч. без версии того же
  месяца = 0); extras без листинга = 0; версий без листинга = 0.
- **Домены:** `real_estate` 8 535 637 ↔ 8 535 637 (diff 0);
  `vehicle` 91 332 ↔ 91 332 (diff 0). Итого 8 626 969 на момент разреза
  (запрос выполнен позже count-пары; разница с 8 623 982 — рост за секунды).
- **Типы (domain+property_type), все diff=0:** apartment 1 756 390;
  commercial 158 588; garage 102 496; house 597 652; land 5 827 554;
  other 126; room 92 831; vehicle/car 91 332.
- **Категории PG** (CH не хранит category_id; сверка по property_type):
  2 Квартиры 1 756 390; 3 Комнаты 92 831; 4 Дома/дачи/коттеджи 597 652;
  5 Земельные участки 5 828 549 (запрос чуть позже); 6 Гаражи/машиноместа
  102 496; 7 Коммерческая 158 588; 8 Зарубежная 126; 22 Автомобили 91 332.
- **Выборки:** PG→CH — 200/200 observation_id найдены, listing_id совпали,
  missing=0, mismatch=0; CH→PG — 200/200 версий и листингов найдены,
  obs-hash mismatch=0, malformed=0. In-flight: 50 новейших PG-строк (created
  <60 с) в CH ещё отсутствовали (0/50) — активная страница скана; settled-
  выборка 200/200 и итоговые счётчики при этом совпали.
- **Удалённые орфаны:** CSV 13:04 — 2 939 строк, CSV 17:44 — 2 442; всего
  5 381 уникальный `listing_id`. В CH найдено 29 физических/FINAL строк по
  **3 listing_id** (источник 6/youla: `5a8a91fbec9855c996739b22`,
  `5b37413585e9d24d2f35cd9f`, `64097f110f561a47b5227a85`); все 3 уже имеют
  версии в PG — это законно пересозданные бэкфиллом объявления, а не остатки
  удалённых. Ключей без версии в PG — 0. Текущих orphans в PG — 0.

## 3. Search / analytics и удалённые/дубли

- Код чтения: поиск и аналитика читают `market.listings_history FINAL`
  (`chstore/search.go`, `chstore/analytics.go`, `chstore/analytics*.go`;
  `marketing_aggregates`/`dimensions` пересобираются из `FINAL`). Дублей после
  FINAL нет; удалённых орфанов в истории нет (кроме 3 пересозданных).
- **Search (live):** `POST /internal/v1/search` для `vehicle`/`system`, limit 10
  → HTTP 200 (5.18 с при параллельной нагрузке), 10 items, дублей
  `observation_id` в странице 0; первый item `ads:1:7692930751`.
- **Истории удалённых листингов:** `GET /internal/v1/listings/{id}/history`
  для `ads:3:10009877962078465`, `ads:6:103991606833408512`,
  `ads:3:103991606833408512` → HTTP 200, `items: []` (0 строк) — удалённые
  записи не видны.
- **Найденная проблема (не исправлялась):** `POST /internal/v1/analytics` для
  `vehicle`/`system` трижды вернул **HTTP 500** `internal error` за ~2.6 с
  (18:10:24, 18:12:53, 18:12:56 UTC). В `system.query_log` ClickHouse:
  `DB::NetException: I/O error: Broken pipe, while writing to socket` на
  запросе аналитики; одновременно другой запрос аналитики получал 200
  (~3.07 с), а в логах в том же окне были 500 у `/analytics/districts` и
  `/ads/overview` — похоже на транзиентную проблему соединения/нагрузки
  (не на расхождение данных). Требует отдельного разбора; выводы аналитики
  в этом прогоне не проверены из-за 500.

## 4. Вывод и ограничения

**Итог: PASS.** На 18:22:25 UTC структурных расхождений нет: счётчики
совпали, дубли/сироты = 0, разрезы по доменам/типам совпали, выборки 200+200
прошли, остатков удалённых орфанов в CH нет. Транзиентная разница listings
−360 и in-flight 50 строк объясняются активной страницей скана и допуском
2267; физические дубли CH (78 342) схлопываются `FINAL`.

**Ограничения:** counts — не атомарный снимок (допуск по скорости/окну);
полного ID-level anti-join по всем 8.6 млн строк нет (выборки + разрезы);
CH не хранит `category_id` (сверка по типам); `ads_version_extras` и
`ads_price_history` в CH не проецируются; витрины `market_aggregates`/
`market_dimensions` и `/analytics` не проверялись на удалённые/дубли
(аналитика endpoints возвращала 500, см. §3); удалённые орфаны проверены по
двум CSV-экспортам, а не по истории удалений. Данные не исправлялись.
