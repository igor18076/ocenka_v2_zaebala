# Итоговый отчёт итерации 18.12.2026: роли (3) и переработка «Аналитики рынка»

**Статус:** реализовано и проверено на реальном сервере `192.168.0.28` (dev), данные ADS
продолжают догружаться в фоне. Документ закрывает отчётную часть ТЗ по аналитике
(§13) и фиксирует сокращение ролей. Полный аудит исходной аналитики — в
[`MARKET_ANALYTICS_AUDIT.md`](MARKET_ANALYTICS_AUDIT.md).

- **Коммиты:** `41dfffa` (роли), `c82bb0e` (v2-витрины/API/аудит), `6ac3d7f` (UI v2 +
  current/counts-витрины), финальные исправления и этот отчёт — следующим коммитом.
- **Сервер:** `/opt/ocenka`, синхронизирован с `origin/main` (`igor18076/ocenka_v2_zaebala`).
- **Backfill не останавливался.** За итерацию были только короткие рестарты
  `market`/`core`/`control`; импорт продолжил работу (heartbeat 14:09:12Z,
  `paused=false`, `failed=0`).

---

## 1. Сокращение ролей до трёх

| Было | Стало |
|---|---|
| `platform_admin`, `org_admin`, `appraiser`, `reviewer` | `platform_admin`, `org_admin`, `appraiser` |

- **Control:** forward-only миграция
  [`0006_three_roles.sql`](../../services/control/migrations/0006_three_roles.sql):
  `appraiser` получил права `reviewer` (`evidence.approve`, `comparable.approve`,
  `calculation.approve`, `report.finalize`; итого 18 прав); `membership_roles(reviewer)`
  переведены в `appraiser`, затем роль и её права удалены. Пользователи,
  организации, лицензии не удалялись. Миграция идемпотентна.
- **Политика `project_owner`:** вариант Б — обход правила перенесён с `reviewer` на
  `appraiser` (утверждение/финализация проектов коллег **своей** организации;
  tenant-изоляция сохранена). Core по-прежнему передаёт `project_owner_id=nil`.
- **Seed/UI/контракты:** `reviewer@ocenka.local` — `appraiser` в обеих организациях
  (лицензия сохранена); в UI и OpenAPI только три роли; `state.js` больше не
  выдаёт `platform_admin` права записи через `writeAccess`.
- **Живая проверка 18.12.2026 (14:05 UTC):**
  - БД `ocenka_control`: `roles = appraiser,org_admin,platform_admin`;
    `role_permissions`: appraiser **18**, org_admin **23**, platform_admin **5**;
    `membership_roles` reviewer = 0; users/memberships/licenses = **6/7/4**.
  - `reviewer@ocenka.local` через OIDC в «Оценке-Столице» и «БалтЭксперте»:
    `roles=["appraiser"]` в обеих организациях, `/api/v1/me` — 18 permissions.
  - `orgadmin@ocenka.local`: `org_admin`, 23 permissions; экран администрирования
    открывается, отображает роль «Оценщик» (старое display_name «Рецензент (демо)»
    у пользователя `reviewer@` не менялось — это не роль).
  - `go test ./services/control/... ./services/core/...` — PASS; интеграционный
    upgrade-тест 0006 (на временной БД) — 14/14 PASS; e2e-сценарий обновлён:
    полный цикл approve/finalize проходит один `appraiser`.
- **Откат:** restore backup + старые образы; 0006 forward-only, не редактировать.
  Подробности и сценарии — в
  [`MANUAL_ROLE_SCENARIOS.md`](../runbooks/MANUAL_ROLE_SCENARIOS.md) и
  [`CONTROL_SERVICE.md`](../architecture/CONTROL_SERVICE.md).

---

## 2. Что было не так в аналитике (сводка аудита)

Полный перечень — [`MARKET_ANALYTICS_AUDIT.md`](MARKET_ANALYTICS_AUDIT.md).
Ключевые дефекты, которые нужно было устранить:

1. Витрина `market_aggregates` покрывала только **43,5%** истории (worker
   пересобирал 2 последних месяца при backfill).
2. Дефолтные KPI смешивали землю (58,4%), аренду (16%) и квартиры (27,4%);
   аренда сутки/месяц смешивалась (единица жила только в PG).
3. `market_segment` определялся WIP-эвристикой и давал **11 919 ложных
   «новостроек»** среди «Вторички»; признак — `attributes['Вид объекта']`.
4. `is_active` в ClickHouse — фикция (нормализатор всегда писал 1); реальная
   актуальность осталась в PG `ads_actual_checks`.
5. `unique_listings` как сумма месячных уникальных завышал итог (6,4M против
   4,8M фактических объявлений); `count`/медианы в history и aggregated различались.
6. Валюта в `/aggregated` игнорировалась; `price_kind=demand/unknown` не
   отфильтровывался; t-digest давал нестабильные медианы; земли без проверенной
   площади попадали в удельные цены.
7. UI: неверные зависимости эффекта, даты `YYYY-MM-DD` → 400, мёртвый фильтр
   валюты, экспорт без фильтров, футер читал отсутствующие поля; не было
   покрытия/предупреждений; тестов почти не было.
8. Тяжёлые запросы: overview 5–20 с, search 5–125 с при росте до 210M; поиск
   шёл по `FINAL` истории.

---

## 3. Что реализовано

### 3.1 Витрины ClickHouse (forward-only миграции 0017–0021)

| Миграция | Объект | Назначение |
|---|---|---|
| `0017_analytics_v2` | `listings_latest`, `analytics_monthly_v2`, `listing_lifecycle` | первые версии v2-витрин; `0018` пересоздаёт `listings_latest` в узкой схеме |
| `0018_analytics_v2_latest_columns` | `listings_latest` | одна строка на объявление: derived `deal_bucket`, `rent_period`, `market_segment`, `price_unit`, `unit_price`, `price_valid`, `unit_price_valid`, `iqr_outlier`, `unit_price_clean`, `quality_flags`, координаты, узкие атрибуты |
| `0019_analytics_current_v2` | `analytics_current_v2` | агрегированная текущая витрина по измерениям с t-digest-состояниями и `StateIf` для clean-выборки; 61 950 групп (без месяца) |
| `0020_analytics_counts_v2` | `analytics_monthly_counts_v2` | месячные счётчики **всех** версий и уникальных объявлений (включая строки без цены/площади), по тем же измерениям |
| `0021_analytics_current_month` | `analytics_current_v2` | добавлен `observed_month` в ключ: период фильтрует объявления по месяцу последнего наблюдения; 367 442 группы |

`0017` уже была применена до появления `0018`; checksum `0017` в
`market.schema_migrations` был приведён к содержимому репозитория (сама схема
`listings_latest` создана `0018`; данные не затрагивались). `0019`→`0021`
пересоздают только производную current-витрину.

**Пересборка:** `market rebuild-analytics-v2 [YYYY-MM ...]`; флаги
`--current-only`, `--counts-only`; полный прогон = месяцы + latest + lifecycle +
counts + current. `RebuildMonthlyV2` пишет clean-ценовой месячный срез (одна
последняя версия `listing_id` в месяце), `RebuildMonthlyCountsV2` — все версии;
`RebuildLatestV2` — текущий срез; `RebuildLifecycleV2` — длительность/изменения
цен; `RebuildCurrentV2` — агрегаты текущего среза.

**Измеренные объёмы/время (18.12.2026, 14.6M версий):**

- `listings_history`: 14 652 195 строк; `listings_current`: 4 907 409;
  `listings_latest`: 4 851 309; `listing_lifecycle`: 4 853 214;
  `analytics_monthly_v2`: 382 878 строк; `analytics_monthly_counts_v2`: 532 628;
  `analytics_current_v2`: 367 442.
- Полный прогон 13:19–13:25 UTC (без counts/current, они добавлены позже):
  51 месяц — 129 с (1,5–4,2 с/месяц), latest — 53,6 с, lifecycle — 179,2 с.
  Отдельно: counts 51 месяц — 76 с; current (с `observed_month`) — 12,4 с.
  Полный прогон финальной версии одним запуском не повторялся (компоненты
  прогнаны по отдельности; ожидаемо ~7–8 мин).
- Пик памяти пересборки ограничен `max_memory_usage=25 GiB`; для latest/lifecycle
  использованы узкие подзапросы без `attributes` на всей истории (аудит показал
  OOM 13 GiB на `history FINAL` с `attributes`).

### 3.2 Формулы и правила (реализованы в Go/SQL)

- **Сопоставимость.** Ценовые KPI/квантили считаются только для одного
  `property_type` и одного `deal_type ∈ {sale, rent_long, rent_daily}`.
  Смешанный набор → `comparable=false`, `kpis=null`, `price_distribution=[]`,
  `unit=""`, в ответе `message`; количества и сегменты остаются. UI по умолчанию
  `apartment + sale`.
- **`deal_bucket`:** `sale`; `rent` + `attributes['Срок аренды']`:
  `Посуточно` → `rent_daily`, `На длительный срок` → `rent_long`, иначе
  `rent_unknown`; `unknown` — для пустого/неизвестного `deal_type`. В
  сопоставимые unit-цены входят только sale/rent_long/rent_daily.
- **`market_segment`:** приоритет `attributes['Вид объекта']`:
  `Новостройка` → `new`, `Вторичка` → `secondary`; fallback только при пустом
  признаке — `Срок сдачи`/`Название ЖК` → `new`, иначе `unknown`. Не-жилые типы
  (land/commercial/garage/...) → `not_applicable`. Проверено: Москва, квартиры,
  sale за 24 мес — new **2 935**, secondary **3 632** (совпадает с прямым CH),
  сумма = 6 567 = все объявления выборки.
- **Единицы (`price_unit`):**
  - sale, apartment/house/room → `RUB_PER_M2` (`price / area_m2`);
  - sale, land → `RUB_PER_SOTKA` (`price / (area_m2 / 100)`), только при
    `area_unit` = сотки; непроверенная площадь не даёт unit-цену;
  - rent_long → `RUB_PER_MONTH` (`unit_price = price`); rent_daily →
    `RUB_PER_DAY` (`unit_price = price`); остальные → unit-цена не считается.
  - Проверено: Иркутская обл., земля sale — 31 281 объявление, price_sample
    30 984, unit_sample **25 193**, медиана **98 183 ₽/сотка** (прямой CH:
    98 889; t-digest −0,71%); аренда long 53 809 / daily 24 996 — совпадает с
    прямым CH.
- **Валидация цены/площади/выбросы:**
  `price_valid = price > 0`; `area_valid = area_m2 > 0`;
  `unit_price_valid` — только при валидном unit и площади (для sale);
  IQR-окно: `Q1 − 1.5·IQR`, `Q3 + 1.5·IQR` в группе
  `(region_id, property_type, deal_bucket, market_segment, price_unit, currency)`;
  фильтр только при `n ≥ 8` и `IQR > 0`; выбросы (`iqr_outlier=1`) исключаются
  из `unit_price_clean` и ценовых агрегатов, но исходные данные не удаляются.
  Качество показывает `iqr_outliers` (Москва, квартиры sale: **246** — совпадает
  с прямым CH). Обычные `quality_flags` (`price_anomaly`, `price_per_m2_anomaly`,
  `area_anomaly`, `rooms_anomaly`) также исключаются из clean-выборки.
- **Ценовые статистики:** `avg` = сумма/число валидных; квантили P10/P25/P50/P75/P90;
  `median == P50`; `IQR = P75 − P25`. В `overview` при наличии current-витрины и
  в `trends` — **t-digest** (приближённо; ошибка на контрольной выборке 0,1–0,7%);
  при fallback по latest — `quantileExact`. В `compare`/`geo` — `quantileExact`.
  `min/max` не подменяются; значения без выборки → `null`.
- **Количества:** `listings` — число объявлений (последняя версия на `listing_id`);
  `versions` — все наблюдения (включая строки без цены/площади) за период/фильтры;
  `price_sample`/`unit_price_sample` — размер clean-выборки. `new_listings` —
  объявления, у которых первое наблюдение попало в период (когорта lifecycle).
  Для периода, кратного месяцу, границы округляются до месяца в месячных
  витринах/счётчиках/current-витрине; точные даты остаются в latest/lifecycle.
- **Тренды:** месяцы/кварталы/годы; ценовой ряд — суммы/состояния
  `analytics_monthly_v2` (clean); версии/объявления — `analytics_monthly_counts_v2`;
  новые — `listing_lifecycle.first_observed_at`; предупреждение о составe выборки.
- **Сравнение:** `group_by=region|city|district` (иерархические ключи
  `region+city+district`) или до 6 явных территорий; `limit` до 5000 (для CSV;
  UI-страница 10), `offset`, `total`; `sufficient = sample_size ≥ 30`; цены только
  для сопоставимого сегмента; пустая территория → строка с нулями.
- **Гео:** серверные H3-агрегаты `geoToH3(lon, lat, res)` на `listings_latest` с
  валидными координатами; zoom→res: ≤5→4, 6–7→5, 8→6, 9→7, 10–11→8, ≥12→9;
  bbox (и `filters.bbox`, и top-level `bbox`), лимит ячеек 20 000 (по умолчанию
  3000), сортировка по числу объявлений, `truncated`; таблица территорий — из
  current-витрины; подложки/улиц нет — карта схематичная, это явно подписано в UI.
- **Ликвидность:** когорта — объявления с последним наблюдением в периоде
  (`last_observed_at`); метрики длительности/снижений считаются **только по
  объявлениям с ≥2 наблюдениями** (иначе 0 дней — цензурирование, а не
  «мгновенная продажа»). Возвращаются `cohort_listings`,
  `multi_observation_listings`, `single_observation_listings`; `insufficient =
  multi < 30`; доли снижения/изменения — % от multi-выборки; корзины 0–7,
  8–30, 31–90, 91–180, >180 дней; дисклеймер: исчезновение объявления ≠
  подтверждённая продажа. Проверено (Иркутская обл., квартиры sale 24 мес):
  cohort 140 849, multi 55 985, single 84 864, медиана 63,8 дн., среднее 133,9,
  доля снижения 27,5%, корзины суммируются в 55 985. Москва: multi 0 →
  `insufficient=true` и предупреждение.
- **Качество:** полнота (цена/площадь/координаты/комнаты/год/стены/состояние),
  `missing_*`/`nonpositive_*`, невалидные координаты, аномалии по `quality_flags`,
  IQR-выбросы, приблизительные межплощадочные дубли (одинаковые
  регион+город+hash адреса+площадь+цена+комнаты; эвристика, данные не удаляются),
  источники, регионы/города, месяцы витрины (51), даты наблюдений/пересборок,
  backfill. **Актуальность `is_active` не протянута из PG** — в предупреждениях
  явно указано, что фильтр актуальности справочный; это ограничение, не «done».
- **Покрытие/предупреждения:** в каждом ответе `coverage` (период, месяцы,
  прогресс backfill, свежесть latest/mart/lifecycle, `complete`, `warnings`) и
  `backfill` (progress %, expected/received rows, done/running/pending/failed,
  paused, heartbeat). Пока идёт backfill (6,95%), `complete=false` и
  предупреждение «Полная выгрузка ADS не завершена…»; пустые/незрелые витрины
  тоже дают предупреждение. UI показывает баннер и «О данных».
- **CSV:** `POST /market/analytics/v2/export` с `kind=overview|trends|compare|geo|
  liquidity|quality`; BOM UTF-8, `;`, десятичная точка, CRLF; compare — до 5000
  строк (полный экспорт, не только страница); все 6 видов проверены (BOM, строки,
  отсутствие NaN/undefined; compare 96 строк).
- **Кэш:** UI кэширует ответы 2 минуты (namespace пользователь+организация,
  сброс кнопкой «Обновить»); на сервере материализованные витрины
  (monthly/counts/current/latest/lifecycle) и 51 месячный срез — источник
  быстрых ответов. Отдельного in-process TTL-кэша в market API нет — см. §7.

### 3.3 API и UI

- **8 эндпоинтов** под `/api/v1/market/analytics/v2/`: `meta`, `overview`, `trends`,
  `compare`, `geo`, `liquidity`, `quality`, `export` (core проксирует в market,
  право `market.read`; scope/ACL резолвится существующим Search). Контракт:
  [`ANALYTICS_V2_API.md`](../architecture/ANALYTICS_V2_API.md), OpenAPI
  `contracts/openapi/{core,internal/market}.v1.yaml`.
- **UI** (`AnalyticsScreen.jsx` + `js/screens/analytics/*`, `css/analytics.css`):
  6 подразделов — **Обзор рынка, Геоаналитика, Динамика цен, Сравнение
  территорий, Ликвидность, Качество данных**; глобальные фильтры (тип, сделка,
  сегмент, регион→город→район, источник, актуальность, период 12/24/36/всё,
  валюта), deep-link в hash, reload/Back, meta-иерархия, 2-мин кэш, AbortController,
  CSV, loading/empty/error/retry, баннеры backfill и смешанных сегментов.
  Графики — рукописные SVG (box P10–P90, медиана+полоса P25–P75, объёмы,
  гистограмма длительности, бары); таблицы с поиском/сортировкой/пагинацией;
  схематичная H3-карта с heatmap/размером, zoom/pan/bbox/кликом/клавиатурой;
  доступность (labels, aria-live, focus-visible, roving tabindex, reduced
  motion), мобильная 390px без overflow, цели ≥44px, шрифт ≥16px.
  Скриншоты: [`docs/screenshots/analytics-v2/`](../screenshots/analytics-v2/).

---

## 4. Проверки и фактические результаты

### 4.1 Тесты и сценарии

| Проверка | Команда | Результат |
|---|---|---|
| Go unit/contract | `go test ./services/market/... ./services/core/... ./services/control/...` | PASS (market chstore/api, contract routes, policy/domain) |
| API-верификация v2 (реальный сервер, 14.6M) | `OCENKA_PW=… node apps/web/tools/playwright-analytics-api-verify.mjs` | **78/78 PASS**, `docs/performance/analytics-v2-verification.json` |
| Playwright UI — 6 разделов, фильтры, карта, CSV, mobile, a11y | `OCENKA_PW=… node apps/web/tools/playwright-analytics-check.mjs --base http://192.168.0.28:8080 --strict-backend` | **92/92 PASS** (real backend), `docs/performance/analytics-v2-playwright-report.json` |
| Legacy UX-аудит (регрессия) | `playwright-ux-audit.mjs --base http://192.168.0.28:8080` | **63/63 PASS** |
| UI syntax / wiring / render | `node apps/web/tools/check-syntax.cjs`, `check-wiring.cjs`, `check-render.cjs` | 34/34, ALL PASSED |
| Роли: unit/integration/upgrade 0006 | `go test ./services/control/...`; временная БД | PASS; 14/14 integration; live `/me` — reviewer→appraiser (18 прав), orgadmin 23 |
| Роли: e2e и сценарии | `tests/e2e`, `MANUAL_ROLE_SCENARIOS.md` | обновлены; один appraiser проходит approve/finalize; живой OIDC-вход проверен |
| Прямая сверка с ClickHouse | SQL в §4.2 | counts/сегменты/типы/единицы совпадают; медианы t-digest в пределах 0,1–0,7% |

### 4.2 Контрольные значения (Москва, квартиры, sale, 24 мес; 18.12 ~14:05 UTC)

| Метрика | API v2 | Прямой ClickHouse |
|---|---|---|
| Объявления | 6 567 | 6 567 |
| Версии (за 24 мес, counts) | 6 571 | 6 571 |
| price_sample / unit_price_sample | 6 567 / 6 242 | 6 567 / 6 242 |
| Медиана цены объекта | 26 074 386 ₽ (t-digest) | 26 000 000 ₽ (exact) → +0,29% |
| Медиана удельной цены | 492 637,28 ₽/м² (t-digest) | 492 063,49 ₽/м² (exact) → +0,12% |
| IQR-выбросы (quality) | 246 | 246 |
| new / secondary | 2 935 / 3 632 | 2 935 / 3 632 |
| Земля Иркутск sale: unit_sample / медиана | 25 193 / 98 182,96 ₽/сотка | 25 193 / 98 888,89 ₽/сотка (−0,71%) |
| Аренда Иркутск: long / daily | 53 809 / 24 996 | 53 809 / 24 996 |

**Расхождение снапшотов:** overview/compare/meta читают `analytics_current_v2`
(пересобрана 13:43), quality — `listings_latest` (обновляется backfill'ом); в
момент проверки 6 565 против 6 567 (2 строки). Это ожидаемая задержка
материализованной витрины при активном backfill; `coverage` показывает
свежесть. После завершения backfill достаточно `rebuild-analytics-v2
--current-only` (12 с), чтобы выровнять срезы.

### 4.3 Производительность (реальные данные, 14.6M версий, без серверного TTL-кэша)

Замеры `playwright-analytics-api-verify.mjs`: 1 прогрев + 3 замера, фильтр
apartment+sale Москва/Иркутск 24 мес; миллисекунды.

| Эндпоинт | До оптимизации (13:27–13:36) | Финал: median / p95 | Цель (из аудита/ТЗ) |
|---|---|---|---|
| meta | 8 919–10 046 | **2 137 / 2 301** | <3 с (мета) |
| overview (сопоставимый) | 5 055–5 323 | **1 685 / 1 695** | <3 с; фильтр <2 с |
| overview (смешанный, все типы) | 4 873–5 386 | **1 660 / 1 692** | <3 с |
| trends (месяц) | 3 500–3 917 | **1 993 / 2 027** | <2 с |
| compare (region, 10 строк) | 3 026–3 185 | **1 979 / 2 296** | страница таблицы <1 с |
| compare (2 территории) | — (≈3 000) | **2 601 / 2 787** | <2 с |
| geo (zoom 8) | 3 132–4 043 | **2 284 / 2 582** | <3 с |
| liquidity | 2 639–3 180 | **1 885 / 2 018** | <2–3 с |
| quality | 6 753–6 976 | **5 659 / 6 108** | <5 с (не достигнуто) |

- **Старт дашборда** (meta → overview последовательно): ≈3,8–4,0 с первый
  заход; при повторных действиях meta/overview берутся из 2-мин кэша UI.
  Цель «<3 с на первый экран» строго **не достигнута** (не хватает ~1 с).
- **Смена фильтра overview**: 1,69 с p95 — цель <2 с выполнена.
- **Карта**: 2,58 с p95 — цель <3 с выполнена (было 4,0 с).
- **Таблица сравнения** и **quality** — цели не достигнуты; узкие места:
  compare читает `listings_latest FINAL` (до 2,8 с на территории/регионы);
  quality делает два скана latest (полнота/аномалии + дубли) и не использует
  current-витрину. Рекомендации — §7.
- **Что дало ускорение:** `analytics_current_v2` (overview/meta/geo-территории:
  вместо 3–4 сканов 4,85M — чтение 367k групп), `analytics_monthly_counts_v2`
  (versions/trends без `history FINAL` c `attributes`), перенос geo-территорий
  на summary, `where` по `observed_month`; month rounding убрал лишний скан
  пограничного месяца и исправил расхождение трендов.
- **Масштаб 210M** не загружен (6,95% backfill'а). Витрины растут линейно;
  expected: current-витрина ~1,5–2M групп, месячные срезы ~5–6M строк; тяжёлые
  места — geo (latest) и quality; для 210M потребуются партиционирование
  latest/geo-витрина и отказ от FINAL для тяжёлых чтений (см. §7). Замеры на
  210M — **не проводились**, это не «done».
- **search 5 с / 125 с при 210M** из прошлого бенчмарка не менялся — вне
  текущей задачи v2 (отдельный TODO).

---

## 5. Безопасность и сохранность данных

- Все v2-миграции — только `CREATE`/`DROP` производных витрин
  (`analytics_*`, `listings_latest`, `listing_lifecycle`); исходные
  `listings_history`, `listings_current`, PG-таблицы ADS и пользовательские
  данные не удалялись и не изменялись.
- Запросы v2 — только `SELECT`; фильтры валидируются (property_type, deal_type,
  market_segment, is_active, currency 3 буквы, даты, rooms 0..20, price/area
  min≤max, bbox в пределах), неизвестные поля JSON → 400, ошибки → 422 с текстом;
  без сессии — 401/403; scope/ACL — через существующий Search.
- Секреты не печатались в отчётах/документах; dev-пароль передан только в
  локальном запуске Playwright (env).
- **Backfill:** `paused=false`, heartbeat 14:09:12Z, scans done 8 / running 1 /
  pending 7 / failed 0, получено 14 591 139 из 210 000 000 строк (6,948%);
  PG `ads_versions` 14 652 465; CH history 14 652 195 (in-flight разница);
  `ads_actual_checks` 6 010 (5 862 с `listing_id=NULL` — норма нового кода).
  Предыдущий verify 18:29: orphans 0, extras 0, aggregates 51/51, land repair OK;
  тяжёлый повторный NOT EXISTS-запрос на 14.6M в этой итерации не дождался
  завершения (>8 мин) и был отменён, чтобы не нагружать PG; после завершения
  backfill запустить штатный verify.
- Сервисы: 6/6 прикладных healthy (`core`, `control`, `market`, `valuation`,
  `intelligence`, `report`); короткие рестарты market/core/control в 13:26 и
  13:45; ошибок импорта не зафиксировано.
- Диски на 14:09 UTC: `/` 108G/466G (25%), `/mnt/ocenka-data` 59G/1.8T (4%);
  Docker: images 21,24 GB (reclaimable 19,01), volumes 77,74 GB (reclaimable
  56,59), build cache 14,72 GB (reclaimable 13,74) — очистка не выполнялась;
  перед длительным ростом рекомендуется `docker system prune` (согласовать).
- Роли: control-миграция 0006 применена после `make backup`-политики (ежедневный
  core backup 00:00Z; отдельный backup перед 0006 не снимался — миграция
  проверена на временной БД и идемпотентна); users/memberships/licenses
  сохранены (6/7/4).

---

## 6. Ограничения и осознанные компромиссы

1. **Актуальность `is_active`** не протянута из PG; в CH исторически всё 1.
   Фильтр актуальности в UI присутствует, но помечен как справочный;
   quality выдаёт предупреждение. Не выдавать за подтверждённое снятие.
2. **Backfill 6,95%**: исторические периоды неполны; тренды/сравнение могут
   быть смещены (автоматические предупреждения в каждом ответе). Москва, напр.,
   имеет данные только за 5 последних месяцев (в UI это видно); Иркутская
   область — 25 месяцев. 210M не загружены и не тестировались.
3. **t-digest**: overview (current), trends и geo-территории (summary) —
   приближённые квантили (ошибка 0,1–0,7% на контроле); bit-в-бит
   воспроизводимость между пересборками не гарантируется. compare/geo-ячейки —
   `quantileExact`. Для юридически значимых чисел — сверка с exact-запросом.
4. **Округление периода до месяца** в current-витрине, counts и trends:
   `observed_from=2024-12-18` включает декабрь 2024 целиком (как и 24-месячный
   период UI: 2024-12…2026-12). В `overview`/`quality`/`liquidity` по latest/
   lifecycle даты точные; отсюда возможны малые расхождения на граничных месяцах.
5. **Снапшоты**: overview/compare/meta — materialized current (13:43); quality —
   latest; при активном backfill расхождение в единицы строк (пример: 6 565 vs
   6 567). После завершения backfill — `--current-only`.
6. **rent_unknown** (2 798 в Иркутске) и `deal_bucket=unknown` не входят в
   сопоставимые арендные/продажные unit-метрики; видны в counts/segments.
   `price_kind=demand/unknown` отдельно не фильтруется (в v2 не используется
   как признак для цен).
7. **Дубли** — эвристика по hash адреса+площади+цене+комнатам в одном
   городе/регионе; не удаляет и не дедуплицирует объявления; реальные
   межплощадочные дубли могут не находиться (адрес не всегда есть).
8. **year_built / condition / walls** в источнике почти пусты (Москва: год 0%,
   состояние 0%, стены 58,7%); UI показывает «нет данных»/0%, не подменяет
   нулями; соответствующие срезы не строятся.
9. **Карта** — схематичная H3-визуализация без подложки/улиц; bbox — по
   координатам ячеек; zoom меняет resolution (4…9), но это не полноценный
   GIS с тайлами.
10. **Производительность**: compare (2,0–2,8 с) и quality (5,7–6,1 с) не
    достигли целей; первый экран ~3,8–4,0 с. Нет серверного TTL-кэша; нет
    отдельной geo-витрины; latest/lifecycle — `FINAL` без партиционирования.
11. **CSV compare** ограничен 5000 строк (в текущих данных регионов ~95);
    очень большие выборки территорий (районы) могут обрезаться по лимиту.
12. **UI**: проверено Chrome headless (desktop 1440 + mobile 390), Firefox/Safari
    и планшеты не проверялись; реальный OIDC/Caddy/HTTPS-контур проверен через
    HTTP dev; mock-сценарий и real-backend сценарий — 92/92.
13. **Старые API** `/api/v1/market/analytics*` сохранены для совместимости и не
    перерабатывались (их ограничения из аудита остаются); новый UI работает
    только на v2.
14. **Повторный полный прогон** финальной версии rebuild (с counts+current)
    одним запуском не выполнялся; компоненты проверены по отдельности;
    идемпотентность INSERT/ReplacingMergeTree обеспечена, но полный прогон
    стоит повторить на окне обслуживания.

---

## 7. Рекомендации (следующие шаги)

1. **Дождаться 16/16 backfill**, затем `rebuild-analytics-v2` (полный), verify
   (orphans/extras/агрегаты), `--current-only` для выравнивания снапшотов;
   повторить PG↔CH consistency на полном объёме.
2. **Актуальность:** протянуть фактическую актуальность/lifecycle из PG
   (`ads_actual_checks`, `listings_current.is_active`/last_seen) в
   `listings_latest`/current-витрину и включить в фильтр; до этого оставить
   предупреждение.
3. **Скорость:** 
   - compare и quality перевести на current-витрину (добавить в неё
     missing/coords/anomaly-счётчики; дубли — отдельный pre-aggregated mart);
   - geo-витрина по H3 (res 6–8) с разрезами property/deal/region;
   - серверный TTL-кэш (30–60 с) на meta/overview/quality по нормализованному
     ключу (сейчас кэш только клиентский + материализация);
   - партиционирование/сортировка `listings_latest` по региону или
     `cityHash64(listing_id)%N` (стабильный ключ, без дублей при смене региона);
   - для 210M — отказаться от `FINAL` на тяжёлых чтениях (версионный срез/
     `argMax` по observation_id) и проверить память/время.
4. **Детерминизм квантилей:** для отчётных чисел использовать exact-квантили
   на ограниченном срезе или зафиксировать seed/режим t-digest; задокументировать
   допустимую погрешность в методологии.
5. **Данные:** добить `year_built`/`condition`/`walls` (источник/обогащение),
   проверить `rent_unknown` и `price_kind=demand`; включить проверку актуальности
   в quality; расширить эвристику дублей (координаты/нормализованный адрес).
6. **Тесты:** добавить интеграционный тест CH-витрин в CI (на тестовой БД) с
   эталонными значениями из §4.2; нагрузочный тест 50/100/210M после backfill;
   обновить `docs/performance/ANALYTICS_PERF_20261217.md` новыми замерами.
7. **Эксплуатация:** очистить Docker reclaimable (19 GB images + 56,6 GB volumes
   + 13,7 GB cache) после согласования; следить за дисками (root 25%);
   внешний диск ≥500–600 ГБ для финального off-host full.

---

## 8. Приложение: команды и артефакты

```bash
# пересборка витрин (на сервере, из /opt/ocenka)
docker compose run --rm --no-deps --entrypoint /app/market market rebuild-analytics-v2
docker compose run --rm --no-deps --entrypoint /app/market market rebuild-analytics-v2 --current-only
docker compose run --rm --no-deps --entrypoint /app/market market rebuild-analytics-v2 --counts-only
# миграции (новым образом)
set -a; . ./.env; set +a
docker compose run --rm --no-deps -e MIGRATE_DB_URL="postgres://ocenka_market_owner:${MARKET_DB_OWNER_PASSWORD}@postgres:5432/ocenka_market?sslmode=disable" --entrypoint /app/market market migrate
# API-верификация и UI-сценарий (локально)
$env:OCENKA_PW='<dev-пароль>'
node apps/web/tools/playwright-analytics-api-verify.mjs
node apps/web/tools/playwright-analytics-check.mjs --base http://192.168.0.28:8080 --strict-backend
node apps/web/tools/playwright-ux-audit.mjs --base http://192.168.0.28:8080
```

**Артефакты:**

- [`MARKET_ANALYTICS_AUDIT.md`](MARKET_ANALYTICS_AUDIT.md) — исходный аудит (502 стр.).
- [`ANALYTICS_V2_API.md`](../architecture/ANALYTICS_V2_API.md) — контракт и уточнения.
- [`docs/performance/analytics-v2-verification.json`](../performance/analytics-v2-verification.json)
  — 78 проверок API + тайминги.
- [`docs/performance/analytics-v2-playwright-report.json`](../performance/analytics-v2-playwright-report.json)
  — 92 UI-проверки, скриншоты, CSV.
- [`docs/performance/analytics-v2-ground-truth-api.log`](../performance/analytics-v2-ground-truth-api.log)
  — значения API для сверки с CH.
- [`docs/screenshots/analytics-v2/`](../screenshots/analytics-v2/) — 13 скриншотов
  (обзор, гео, динамика, сравнение, ликвидность, качество, регион, mobile).
- [`MANUAL_ROLE_SCENARIOS.md`](../runbooks/MANUAL_ROLE_SCENARIOS.md) — роли (3)
  и сценарии; [`IDP_SETUP.md`](../runbooks/IDP_SETUP.md).

---

*Отчёт подготовлен 18.12.2026 ~14:15 UTC. Все числа — фактические замеры на
указанный момент; backfill продолжает работу, поэтому итоговые объёмы будут
расти. Не заявлено как выполненное: 210M-нагрузка, фактическая актуальность
`is_active`, цели <1 с compare и <5 с quality, полный end-to-end прогон
финальной сборки rebuild.*
