# Аудит данных, поиска и алгоритмов Ocenka

**Расширенный поиск, карточка объекта, сходство/аналоги, история, дубли, карта, аналитика и перф-цели**

- **Когда:** 2026-12-18, 23:20–23:45 Irkutsk (15:20–15:45 UTC).
- **Контур:** `D:\all_proj\ocenka12`; HEAD `6922e1a` + незакоммиченные изменения других агентов (рабочее дерево меняется).
- **Сервер:** `home`, `/opt/ocenka`; всё чтение — `SELECT`/`SHOW`/`EXPLAIN` и read-only HTTP. Backfill не останавливался, сервисы не перезапускались, рабочие файлы не менялись.
- **Срез данных:** PG `ads_versions` — **14 748 674**, `ads_listings` — **4 997 929** (15:37 UTC); CH `listings_history` — **14 901 297** строк / 13,48 GiB / 408 active parts (15:23–15:29). Витрины: `listings_latest` — **4 788 808** логических строк (FINAL), `listing_lifecycle` — **4 790 709**, `analytics_current_v2` — 367 442 группы. Backfill: **14 606 139 / 210 000 000 = 6,96 %**, done 8, running 1, pending 7, failed 0, paused=false.
- **Границы:** полный текст нового ТЗ файлом не передан; использованы §7 и §9.2–9.4 в изложении lead и чек-лист из задания. Это аудит **данных/поиска/алгоритмов**, не юридическая и не методическая экспертиза весов.
- **WIP:** в рабочем дереве на 23:33–23:39 уже появились не входящие в HEAD `services/market/internal/objectcard/*`, `api/object_card.go`, `chstore/object_card.go`, `pgstore/object_card.go`, правки core/контракта. Они помечены **[WIP]**, проверены только чтением и прямыми SQL-замерами; как HTTP-функциональность не собирались и не тестировались. Номера строк WIP и контракта могут сдвинуться.
- **Обозначения:** [факт] — получено запросом/выводом, [код] — следует из кода, [замер] — собственный замер, [WIP] — незакоммиченный код, [не проверено] — не измерялось.

---

## 0. Краткое резюме

1. **Текущий поиск — это не «поиск по всей базе»**, а отбор **последних 2 000 уникальных объявлений** (`observed_at DESC`, `candidateLimit=2000`, `searchKeyScanFactor=10`) с последующим скорингом. Для Иркутска это **2 000 из 352 591** текущих объявлений квартир sale (**≈0,57 %**); `truncated=true`, общего `total` в ответе нет. Любая фильтрация/ранжирование после отбора видит только этот хвост.
2. **Цель «поиск p95 < 2 с» сейчас не выполняется.** 5 HTTP-замеров на 14,72 млн PG / 14,90 млн CH: **7 345–9 375 мс**, медиана **8 108 мс** (Иркутск — 8 704/7 345, Москва — 7 400, радиус 3 км — 8 108, цена+площадь — 7 890, страница 2 — 9 375). Отдельный CH key-запрос — **4,68 с**; `EXPLAIN` показывает чтение **408/408 parts и 4 686/4 686 granules**.
3. **Найдены дефекты контракта/API:** явный `sort:["relevance"]` возвращает 400 (хотя это дефолт); `subject.rooms` возвращает 400 (хотя `search.SubjectInput.Rooms` и очередь аналогов его используют); core-контракт `deal_type` всё ещё `offer|transaction`; `only_active` — no-op; `Explanation.components.name` не содержит `rooms`.
4. **По §7.1–7.5 отсутствует большинство фильтров:** есть только тип/сделка/регион/город/источник/валюта/цена/площадь/радиус/даты наблюдения/as_of. Нет района, улицы, адреса, метро, bbox/полигона, цены за м², отклонения цены, истории/снижения, комнат/этажа/этажности/типа дома/стен/года/состояния/ремонта/сегмента/назначения/коммуникаций, дат публикации/обновления/первого наблюдения, автора, фото, актуальности, полноты, дублей, min similarity, аномалий и статуса рассмотрения.
5. **Данные для новых фильтров есть лишь частично.** В CH за 2026-12: district 49,4 %, metro (в `attributes`) 55,9 %, rooms 70,1 %, floor 78,2 %, floors_total 84,0 %, walls 28,5 %, **year_built 0 %**, **condition 0 %**, living/kitchen area 67,9/69,5 %, description 99,2 %. Глобально по 4,79 млн current: rooms known 14,9 %, walls 8,2 %, year/condition — 0. Фото, описание, params/params2 и автор — только в PG `ads_versions.raw` (в CH фото нет, description есть, но `ads_versions.description` у новых строк пуст).
6. **PostGIS для §7.1 фактически не готов:** `geo_reference` содержит **15 синтетических строк** (5 регионов, 10 городов, 0 районов/улиц/метро); наблюдения в PostGIS не хранятся. Реальные справочники и источник геоданных в репозитории отсутствуют — это blocking dependency для района/улицы/метро/полигона.
7. **Сходство `baseline-v2` не соответствует §9.2–9.4:** 5 компонент (geo 0,35, area 0,25, type 0,20, recency 0,20, rooms 0,12), фиксированные веса, без deal_type/этажа/года/состояния/типа дома/полноты/актуальности; отсутствие данных **перераспределяет вес, а не снижает score**. Запрос без subject вообще даёт **0,9996** за «тип + свежесть». Нет обязательных критериев сопоставимости, порога полноты и `min_similarity` до ранжирования.
8. **Карточка должна собираться из PG, а не из CH-истории.** PG-запросы по существующим индексам — **0,07–0,21 мс**; CH-запрос истории по `listing_id` — **4,05–4,09 с**; CH по `scope+observation_id` — **1,25 с** (wall, Docker) / **1,77–2,07 с** (`--time`), CH `listings_latest` по PK — 0,285 с. WIP-карточка уже есть, но её таймауты **800 мс** на CH и **500 мс** на дубли меньше фактического времени этих запросов.
9. **История и актуальность:** 4,79 млн объявлений в lifecycle; 2 357 813 (49,2 %) с ≥2 наблюдениями, 1 106 112 с изменениями цены, 763 784 со снижением. `is_active` в CH всегда 1; в PG `is_actual=true` — 2 621 351, false — 390 022, NULL — 1 978 289. Проверок актуальности всего 8 638 (6 195 true / 2 443 false). Пример: объявление с последним наблюдением **2024-08-08** имеет `is_actual=true` при `last_check_at=NULL` и 0 проверках — «actual» здесь не подтверждение.
10. **Все цены — предложения, не сделки:** за 2026-12 `price_kind=offer` у всех 398 637 строк sale/rent, `demand` — 6; `transaction` нет. Никакого «подтверждения продажи» из исчезновения объявления делать нельзя; в карточке/истории нужен явный `sale_confirmed=false`/«цена предложения» и дисклеймер.
11. **Дубли:** v2 quality на 4,79 млн даёт **0 групп** по строгому критерию (region+city+address_hash+area+price+rooms) при 4,28 млн непустых address_hash; ADS-счётчик ограничен LIMIT 50 000/1000 и тонет в 1000; WIP-эвристика по городу/типу/сделке/площади на Усть-Илимске выполняется **1,68 с** при таймауте 500 мс. Нужны предрасчёт групп и нормализация адреса/гео.
12. **Карта:** существующий `analytics/v2/geo` умеет H3-агрегаты и bbox (live 2,09 с; ранее p95 2,58 с), но без радиуса/полигона/точек и только на current-витрине; поиск bbox/полигон не поддерживает. Это можно переиспользовать для map-режима после расширения фильтров и read-model.
13. **Аналитика v2 для карточки** даёт медианы/квартили/распределение/районы/ликвидность: live meta 2,37 с, overview Усть-Илимск 2,16 с, liquidity 1,90 с, geo 2,09 с; но **overview с area-фильтром — 7,67 с** (fallback на `listings_latest FINAL`), quality — 6,32 с, а витрины отстают от live-данных (~2 ч) и покрывают только текущий срез, не точку `as_of`.
14. **Реалистичность:** на текущем срезе карточка <1 с, сравнение <2 с и map <3 с достижимы после read-model/PG-пути; поиск <2 с и автоподбор <5 с — только после отказа от `FINAL`/history-скана и нового поискового read-model. На **210 млн** (×~14 от текущего объёма) текущая схема с `FINAL`, `ORDER BY (scope_key, observation_id)` и 30-с таймаутом не выдержит p95 <2 с; это надо документировать как архитектурно недостижимое без отдельного поискового индекса/железа.

---

## 1. Существующий поиск и покрытие §7

### 1.1. Как устроен поиск сейчас

| Этап | Код | Что происходит | Наблюдение |
|---|---|---|---|
| HTTP | `services/market/internal/api/search.go:127-236` | Строгий JSON (allowlist), `searchRequest`/`searchFilters`/`searchSubject`; `decodeJSON` до 1 MiB | `subject.rooms`, `bbox`, `district`, `rooms`, `price_per_m2`, `min_similarity` отсутствуют в DTO |
| Нормализация | `services/market/internal/search/search.go:310-428` | allowlist типов/сделок/сортировок, лимит ≤200, проверка диапазонов | `deal_type=offer/transaction` трактуется как `price_kind`; `relevance` в `allowedSorts` отсутствует |
| Scope | `search.go:257-308` | visible scopes из ACL/лицензий; `system` — только platform.admin | `scope` фиксируется в `hashFilters` |
| Кандидаты | `services/market/internal/chstore/search.go:264-376` | Шаг 1: `listings_history FINAL ... ORDER BY observed_at DESC, observation_id DESC LIMIT 2000×10`; шаг 2: детали по ≤2000 id, `FINAL ... LIMIT 1 BY observation_id` | Ключевой и detail-запросы заново выполняются на каждой странице |
| Ранжирование | `services/market/internal/search/search.go:495-612` | `ScoreObservation` для каждого кандидата; `baseline-v2` | Кандидаты отобраны по свежести, а не по сходству |
| Сортировка/курсор | `search.go:648-764` | relevance / observed_at asc·desc / price_per_m2 asc·desc; keyset по score/observed/price/obs_id | `relevance` нельзя передать явно; page 2 так же дорога, как page 1 |
| Ответ | `api/search.go:226-235` | `items`, `next_cursor`, `watermark_at`, `snapshot_at`, `algorithm_version`, `truncated`, `candidates`, `limit` | **Нет `total`**, `candidates` — это размер ограниченного набора ≤2000, а не число найденных |

**Фильтры, которые реально есть** (`search.Filters` — `search.go:129-147`, `SearchFilter` — `domain/domain.go:322-341`): `property_type`, `deal_type`, `region_code`, `city`, `source_code`, `currency`, `observed_from`, `observed_to`, `as_of`, `price_min`, `price_max`, `area_min`, `area_max`, `lat`, `lon`, `radius_m`, `only_active`. Итого 14 полей (плюс `as_of`/`allow_future_observations` в запросе). `BuildFilter` — `chstore/search.go:60-159`.

**Курсор:** `Cursor` (`search.go:55-64`) содержит `filter hash`, `snapshot`, `sort`, `score`, `observed_ms`, `price_per_m2`, `obs_id`; `snapshot` фиксируется по `ingested_at <= snapshot`; `dropBeforeCursor` работает по массиву уже отобранных top-2000. Если `truncated=true`, страницы за пределами 2000 недостижимы; total отсутствует.

**Ограничения:** `MARKET_SEARCH_CANDIDATES` по умолчанию 2000 (100…20000) — `services/market/internal/config/config.go:108`; `searchKeyScanFactor=10` — `chstore/search.go:278-279`; `limit` ≤200 — `search.go:320-326`; `truncated = len(out) >= candidateLimit || keysScanned >= keyLimit` — `chstore/search.go:374`. При ровно 2000 кандидатах `truncated=true` даже если других нет (мелкая неточность).

**Проверенный пример (2026-12-18 15:26 UTC):** запрос «Иркутская область, apartment, sale, limit 20» вернул `candidates=2000`, `truncated=true`. В `listings_latest` на этот момент было **352 591** текущих квартир sale по Иркутской области. То есть ранжирование увидело ≈0,57 % рынка; топ-1 — свежий объект с **score 0,9996** (только `type` + `recency`). Для Москвы `candidates=2000`, но текущих записей в `listings_latest` только 6 638 (Москва ещё не выгружена backfill'ом, есть только инкремент).

### 1.2. Соответствие фильтрам §7

Обозначения: ✅ есть в текущем API, ⚠️ частично/обходимо, ❌ нет. «Покрытие» — доля непустых значений в `listings_history FINAL` за 2026-12 (398 643 строки, если не указано иное); глобальные цифры — из `/analytics/v2/quality` на 4 788 808 current.

#### §7.1. География

| Требование | Сейчас | Данные и покрытие | Что нужно |
|---|---|---|---|
| Регион | ✅ `region_code`; `upper(region_code)=?` | CH `region_code`; 102 региона в current | Убрать `upper()`, перейти на `region_id` из справочника; не смешивать с `city` без parent |
| Город | ✅ `city` (текст) | CH `city`; 20 785 значений; `city_id = CRC32(название)` — не уникален | `city_id` в паре с `region_id`, валидация иерархии; иначе «Киров»/«Ленинский» смешиваются |
| Район | ❌ | CH `district`; 49,4 % (196 878); варианты «Октябрьский» и «р-н Октябрьский»; `analytics/v2` имеет текстовый `district` | Нормализованный `district_id`, иерархия region→city→district, фильтр в search; предупреждение о пропусках |
| Улица / адрес | ❌ | CH `address` 95,0 % (378 754), PG `address`; отдельного `street` нет; индекса по адресу нет | Нормализованные `street`, `house`, `address_norm`; справочник улиц; trigram/ngram или PostGIS; поиск по адресу |
| Метро | ❌ | Отдельной колонки в CH нет; только `attributes['metro']` (55,9 %, 222 696) + PG `metro`; ID станции нет | Справочник станций/линий, `metro_station_id`, радиус до станции; нормализация названий |
| Радиус относительно объекта | ⚠️ `lat/lon/radius_m` + `subject`; H3 + bbox | `geo.Disk` (H3 res 9), bbox; **точного haversine-фильтра после отбора нет**; при `radius_m=0` — только одна H3-ячейка; при радиусе >≈3,36 км (`k=9`, 271 ячейка >256) H3 не применяется, остаётся bbox | Точный `greatCircleDistance <= radius_m` (CH) или `ST_DWithin` (PostGIS), затем bbox/H3 как prefilter; `distance_m` в фильтр/сортировку |
| Произвольная область (bbox/полигон) | ❌ в search; bbox есть только в `analytics/v2/geo` | CH `lat/lon`; полигона нет; PostGIS-геометрии только синтетические | Bbox + polygon; PostGIS `ST_Contains` по `listing_geo`/словарю; H3-покрытие + точная проверка |
| Расстояние до объекта | ⚠️ вычисляется в `ScoreObservation` (`DistanceM`), не фильтр/сортировка | haversine `geo.DistanceM` (`geo/geo.go:157`) | `distance_min/max`, сортировка `distance_asc`; показывать «вне радиуса» |
| Корректная иерархия, одноимённые районы/города | ❌ | `city_id` = CRC32 только названия (`pgstore/geo.go:36-50`); фильтр только `city`/`region_code`; `district` не фильтруется; в данных: «Октябрьский» и «р-н Октябрьский», «Иркутский район» как city | Реальные geo-id (region/city/district/street/metro) + parent constraints; запрет district без region/city; `EXPLAIN`-тесты на одноимённые |

**Факт-аномалия:** в замере `msk_price_area` (region_code=МОСКВА) в топ попал объект с `address=Подольск...`, `region_code=МОСКВА`, `city=Москва` (координаты ~55,45/37,54). Это показывает, что текущие текстовые `region_code/city` из ADS не гарантируют корректную иерархию и требуют геопроверки/справочника.

#### §7.2. Цена

| Требование | Сейчас | Данные | Что нужно |
|---|---|---|---|
| min/max стоимость | ✅ `price_min/max` | CH `price` Decimal(18,2); PG `price` | Оставить; цена — предложение, не сделка |
| min/max цена за м² | ❌ (только сортировка `price_per_m2_*`) | CH `price_per_m2`; latest `unit_price` (для земли ₽/сотка, аренда ₽/мес·сутки) | `unit_price_min/max` с учётом `price_unit`; не смешивать единицы; `price_per_m2_min/max` для sale-квартир |
| Отклонение от заданной стоимости | ❌ | Целевая цена — параметр запроса; данных не требует | `price_target` + `deviation_pct`/abs; считать от `price` или `unit_price`; валидировать единицу |
| Наличие истории изменения цены | ❌ | `listing_lifecycle.price_changes` (1 106 112 объявлений), `ads_price_history` | `has_price_changes`/`price_changes_min`; денормализовать в search read-model |
| Наличие снижения цены | ❌ | `price_cuts` 763 784, `max_cut_pct`; `ads_price_history` | `has_price_cut`, `min_cut_pct`, `cut_period`; только для одной валюты/единицы |

#### §7.3. Характеристики (набор зависит от категории)

| Требование | Сейчас | Данные и покрытие | Что нужно |
|---|---|---|---|
| Категория | ✅ `property_type` | CH; 7 типов + other | Оставить; для недвижимости отделить `parking` от `garage` при необходимости |
| Тип сделки | ✅ `deal_type` (sale/rent/unknown) | CH; `rent_period` отсутствует в history, есть в v2 | `rent_long/rent_daily/rent_unknown`, `price_kind=offer/transaction/demand`; не смешивать единицы |
| Общая площадь | ✅ `area_min/max` | CH `area_m2`; global area_valid 99,4 % | Оставить; `area_unit`/невалидная площадь — фильтр `area_valid` |
| Жилая площадь | ❌ | `attributes['Жилая площадь']` 67,9 % (270 852); `roles["living_area"]` вычисляется, но не пишется в колонку | Числовая `living_area_m2` из `params`/params2; фильтр и объяснение |
| Площадь кухни | ❌ | `attributes['Площадь кухни']` 69,5 % (276 986); роль `kitchen_area` есть, колонки нет | `kitchen_area_m2`; фильтр; для студий/комнат не требовать |
| Площадь участка | ❌ отдельно | Для land `area_m2` — общая (часто пересчитанная из соток; `area_unit` неточен); у house — `Площадь участка` в `attributes`/params2 | `land_area_m2`; для house — `plot_area_m2`; не путать с общей площадью дома |
| Комнаты | ❌ в фильтре; `subject.rooms` есть только в очереди/Go, но не в HTTP | CH `rooms`; 2026-12 — 70,1 %; глобально 14,9 % | Фильтр `rooms[]`, `subject.rooms` в HTTP/контракт; студии `rooms=0`; предупреждать о пропусках |
| Этаж | ❌ | CH `floor`; 78,2 % (2026-12), глобальное покрытие не выводится quality | `floor_min/max`, `floor_ratio` (этаж/этажность), `is_first/last`; не путать с `floor=0` |
| Этажность | ❌ | CH `floors_total`; 84,0 % (2026-12) | `floors_total_min/max`; для дома/участка не требовать |
| Тип дома | ❌ | `wall_material` (роль `house_type`) — 28,5 % в 2026-12; это «Тип дома»/«Материал стен»; отдельного `building_type` нет | Нормализовать `house_type` и `wall_material` раздельно; справочник значений; фильтр только там, где поле есть |
| Материал стен | ❌ | `wall_material`; `Материал стен` у house в `params`; 8,2 % глобально `walls_known` | `wall_material` + `wall_group` (кирпич/панель/монолит/дерево/…); не заполнять предположениями |
| Год постройки | ❌ | CH `year_built` пуст **0 %**; встречается в `params2` («Год постройки»), но не нормализуется; `quality.year_built_known=0` | Извлекать из `params2`/описания только с уверенностью; хранить `year_source`; фильтр с предупреждением «данных мало» |
| Состояние | ❌ | CH `condition` пуст **0 %**; `quality.condition_known=0`; `Состояние` местами в params | Нормализовать; иначе фильтр скрывать/показывать «нет данных» |
| Ремонт | ❌ | В `params2` (`О квартире.Ремонт`, `О доме.Ремонт`), не в колонках; `attributes` хранит «О квартире» строкой map | `repair` (косметический/требует ремонта/…); парсить вложенный params2; не путать с condition |
| Новостройка/вторичка | ❌ в search; есть `market_segment` в v2 | `attributes['Вид объекта']` 64,8 % (258 195); v2 `market_segment` new/secondary/unknown/not_applicable | Добавить `market_segment` в search-read-model; фильтр; не применять к land/garage |
| Назначение (коммерция/земля) | ❌ | `Вид объекта` (коммерция), `Категория земель` (земля), `Класс здания`; только attrs | `purpose_code`/`land_category`; набор фильтров по категории |
| Коммуникации | ❌ | Явной колонки нет; фрагменты в `params2` (`В доме: газ`, …) и описании; покрытие не измерялось | Не обещать до инвентаризации/парсинга; `communications` array с источником; иначе только текстовый поиск |
| Зависимость набора фильтров от категории | ❌ | Один плоский `SearchFilter` | Схема `category_params` + серверная валидация применимости (не принимать kitchen_area для land и т. п.) |

#### §7.4. Время

| Требование | Сейчас | Данные | Что нужно |
|---|---|---|---|
| Дата публикации | ❌ | CH `published_at` — 97,3 % за 2026-12 (387 804); это `source_created_at` ADS | `published_from/to`; хранить `published_at` в read-model; не путать с датой импорта |
| Дата обновления | ❌ | PG `source_updated_at` (sample 100 %); CH не хранит; `observed_at` — дата версии/краула | Добавить `source_updated_at` в Observation/CH/read-model; отдельно `observed_at` |
| Дата первого наблюдения | ❌ | `listing_lifecycle.first_observed_at`; min(obs); `ads_listings.first_seen_at` — это дата импорта (2026-12-16), не наблюдения | `first_observed_from/to` из lifecycle/min(history); не использовать `first_seen_at` |
| Дата последнего наблюдения | ⚠️ `observed_from/to` фильтрует наблюдения, но не `last_observed_at` | `listings_latest.observed_at` / lifecycle.last_observed_at | `last_observed_from/to`; `last_observed_at` в search item |
| Произвольный период | ✅ `observed_from/to` (только RFC3339) | CH `observed_at` | Принимать `YYYY-MM-DD` (как v2); явно определить закрытый интервал; `observed_from` ограничивать при необходимости |
| Дата оценки, историческая методика | ✅ `as_of` + `allow_future_observations=false`; снимок по `ingested_at` | CH `observed_at`/`ingested_at`; v2 `as_of` лишь ограничивает `observed_to` у current-витрины | Для v2-аналитики карточки не обещать point-in-time; для search — версионный read-model, исключать версии после `as_of`; отдавать `as_of`/`snapshot_at` в ответе |

#### §7.5. Дополнительные фильтры

| Требование | Сейчас | Данные | Что нужно |
|---|---|---|---|
| Источник | ✅ `source_code` | CH `source_code` (`ads:avito`, `ads:cian`, …) | Оставить; справочник кодов; не смешивать с `ads_sources.code` без префикса |
| Актуальность | ⚠️ `only_active` → `is_active=1`, но `is_active` всегда 1 (`normalize.go:262`) | PG `ads_listings.is_actual` (2,62 млн true / 0,39 млн false / 1,98 млн NULL), `ads_actual_checks` (8 638 проверок) | `actual_status=confirmed_active/confirmed_inactive/api_flag_active/api_flag_inactive/unknown`; свежесть проверки; **не** выдавать `only_active` за подтверждённую актуальность |
| Тип автора | ❌ | PG `person_type_id` / `raw.person_type`; sample 100 %; значения «Частное лицо», «Агентство», «Частное лицо (фильтр)» | `author_type=private|agency|other`; нормализовать; добавить в read-model |
| Наличие фото | ❌ | В CH фото нет; PG `raw.images[].imgurl`: sample Avito 4 983/5 000, Cian 4 986/5 000, avg 11,2/17,5 | `has_photo`, `photo_count`, `main_photo`; ETL from PG raw; фото-ссылки не в CH |
| Наличие координат | ⚠️ только через geo-фильтр; нет `has_coords` | CH `lat/lon`; глобально 4 788 638/4 788 808 valid; 1 без координат | `has_coords`, `coords_valid`; фильтр |
| Корректная площадь | ❌ | `quality_flags` (`area_anomaly`, `missing_area`, `land_area_unit_unverified`); area_valid 4 760 214 | `area_valid=true/false`, `quality_flags` filter; не отбрасывать молча, показывать причину |
| Полнота характеристик | ❌ | `quality_score` и `quality_flags`; отдельного completeness ratio нет | `completeness` 0..1 по категории + `missing_fields`; фильтр `completeness_min` |
| Наличие потенциальных дублей | ❌ | v2 quality — только count (0 групп); WIP card — эвристика; ADS — ограниченный счётчик | Предрасчёт `duplicate_group_id`/`has_duplicates`; фильтр и карточка; хранить сигналы/уверенность |
| Минимальная степень сходства | ❌ | Score считается только для top-2000 | `min_similarity` после обязательных фильтров; не отбрасывать до score; порог + объяснение; для auto-selection — gate |
| Аномальные значения | ❌ | `quality_flags` (`price_anomaly`, `price_per_m2_anomaly`, `area_anomaly`, …); latest `iqr_outlier` (588 014) | `anomalies/include/exclude/only`, `iqr_outlier`; по умолчанию не скрывать, а помечать |
| Статус рассмотрения аналога | ❌ в market | `core.comparable_snapshots.status` (proposed/selected/approved/rejected/not_used/excluded; `0009_valuation_workflow.sql:14-18`) | Статус — **core-owned**; не дублировать в market. BFF для проекта обогащает выдачу статусом по `observation_id`/`listing_id`; для глобального поиска не применим |

#### §7.6. Поведение поиска

- **Серверная фильтрация/пагинация/сортировка** — есть, но сортировка ограничена 4 режимами + relevance; пагинация по top-2000; никаких фасетов.
- **Количество найденных** — отсутствует; `candidates` ≤ 2000 — не количество. Нужен `total`/`total_exact` или честный `total_lower_bound` + `total_is_exact=false`.
- **Быстрый сброс/сохранение фильтров** — UI поиска ещё нет; `AnalyticsScreen.jsx` хранит состояние в hash-query и умеет AbortController/кэш 2 мин (`apps/web/js/screens/AnalyticsScreen.jsx:32-60, 257-311, 358`), но поиск этим не пользуется. Сохранённых наборов нет.
- **Автозаполнение из объекта оценки** — есть только в core-очереди (`services/core/internal/store/payloads.go:27-100`): kind/area/region/city/lat/lon/rooms/floor/floors_total/year/walls/condition; UI-модалка `ProjectComparables.jsx:326-408` отправляет только `as_of`, `radius_m`, `limit`, а `filters` не заполняет. `asset.Region` часто человекочитаемый («Иркутская область») и в market не применяется: `isRegionCode` отвергает кириллицу/пробелы (`queue/comparables.go:316-334`) — регион не фильтруется.
- **Сохранение состояния при переходе между вкладками** — нет для поиска; паттерн hash-state/2-мин кэш можно переиспользовать из аналитики v2.
- **Пустые результаты** — API вернёт `items:[]`, `candidates:0`; но нет фасетов/подсказок, и причина пустоты (узкий радиус/период/неизвестный город) не объясняется.
- **Отмена устаревших запросов** — `apps/web/js/api.js` поддерживает `signal`/AbortController; analytics v2 отменяет; для нового поиска это надо внедрить явно.
- **Не грузить большие выборки целиком** — сейчас ограничение `limit` 200 и candidate 2000; это правильно по памяти, но ограничивает полноту; новый read-model должен сохранять bounded response + `total`/фасеты.

### 1.3. Дефекты API/контракта, подтверждённые в замерах

| Дефект | Доказательство | Последствие | Исправление |
|---|---|---|---|
| Явный `sort:["relevance"]` → 400 | `allowedSorts` не содержит relevance (`search.go:160-163`), при этом дефолт — relevance (`:415-418`); HTTP-замер: `400 invalid_request "unsupported sort \"relevance\""` | Клиент не может явно задать дефолтную сортировку; контракт/код расходятся | Добавить `relevance` в allowlist и enum; для subject-less запроса явно документировать сортировку |
| `subject.rooms` → 400 | `Search.SubjectInput` содержит `Rooms` (`search.go:118-125`), очередь использует (`queue/comparables.go:128-157`), но `searchSubject` (`api/search.go:138-144`) и контракт (`market.v1.yaml:1120-1129`) — без `rooms`; HTTP: `400 invalid_json "unknown field rooms"` | REST-поиск не умеет ранжировать по комнатности, хотя auto-selection умеет; разные результаты у API и очереди | Добавить `rooms` в `searchSubject`, контракт, `buildSubject`; включить в `hashFilters` |
| Core-контракт `deal_type` = `offer|transaction` | `core.v1.yaml:2539-2556`; market `deal_type` — `sale|rent` либо `price_kind` | Core Swagger не описывает sale/rent и новые поля | Разделить `deal_type` и `price_kind`; синхронизировать core/market; обновить `MarketObservation` |
| `only_active` — no-op | `normalize.go:262` (`IsActive: true`), `chstore/search.go:127-129`; v2 quality warning: «is_active не подтверждает снятие…» | Фильтр создаёт ложное ощущение актуальности | Перевести на `actual_status` из PG/проверок; deprecated `only_active` с предупреждением |
| Нет `total` | `api/search.go:226-235`; `candidates` ограничен 2000 | Нельзя показать «найдено N», нельзя строить фасеты | Read-model count/агрегаты; `total`, `total_exact`, `facets` |
| Гео-радиус не точный | `BuildFilter` добавляет H3+bbox (`chstore/search.go:130-157`), но после `Rank` нет фильтра по `DistanceM`; `geo.Disk` при превышении 256 ячеек возвращает `ok=false` (`geo/geo.go:85-112`) | В выдачу могут попасть объекты вне радиуса; при >≈3,36 км радиус фактически = bbox | `greatCircleDistance`/`ST_DWithin` как обязательный postfilter; тест на границе; для радиуса 0 — явная семантика |
| `upper(region_code)=?` | `chstore/search.go:94-96`; EXPLAIN не использует bloom; старый benchmark: 66→54 мс при замене | Не работает skip-index; лишний скан/CPU | Хранить код в верхнем регистре, сравнивать equality/по `region_id` |
| `Explanation` контракт отстаёт | enum `components.name` = `[distance, area, type, recency]` (`market.v1.yaml:1071-1090`), хотя код добавляет `rooms` и `rooms_mode`; в `Explanation` нет `rooms_mode` | Валидаторы/клиенты не видят rooms; схема не соответствует ответу | Обновить схему; versioned explanation |
| `weights` показывает недоступный вес | В примере без rooms `weights` содержит `rooms:0.12`, хотя `components` без rooms и сумма весов 1,0 (`search.go:588-604`) | Пользователь/аналитик думает, что rooms учтён; сумма весов ≠1 | Отдавать `effective_weights`/`weights` только по участвующим компонентам; `unavailable` списком |
| Поля observation неполны | `observationDTO` (`api/search.go:18-54`) не содержит `title`, `description`, `attributes`, `photos`, `size`; `GetObservation` читает attributes+description (`chstore/search.go:389-397`), но DTO их выбрасывает | «Карточка» по observation_id не отдаёт описание/параметры; фото нигде | Новый DTO карточки (WIP) + контракт; не расширять старый Observation без версии |
| Поиск не возвращает источник для фото/автора | `searchColumns` (`chstore/search.go:161-168`) не содержит photos/person; их нет в CH | В таблице/карточке фото придётся добирать батчем из PG | Batch-карточки WIP + `main_photo`; для фильтра — колонки в read-model |
| `observed_from/to` только RFC3339 | Go `*time.Time`; `market.v1.yaml:1109-1110`; v2 принимает `YYYY-MM-DD` (`api/analytics_v2.go:74-96`) | UI с датой `YYYY-MM-DD` получит 400 (подтверждено в прошлом аудите аналитики) | Принимать оба формата; документировать |
| `status` аналогов и market | Core: 6 статусов (`0009…:14-18`); market поиск о них не знает | Нельзя фильтровать «уже рассмотренные» в общем поиске | Core BFF join по `observation_id`/`listing_id`; market не менять |

### 1.4. Что реально есть в CH и PG

**`market.listings_history`** (14,90 млн строк, 408 parts, `ReplacingMergeTree(ingested_at)`, `PARTITION BY toYYYYMM(observed_at,'Europe/Moscow')`, `ORDER BY (scope_key, observation_id)`; `services/market/migrations/clickhouse/0016_history_dedup_month.sql`, фактические колонки — `out_ch_schema.txt`):

- Есть: `observation_id`, `listing_id`, `source_code`, `source_url`, `observed_at`, `published_at`, `ingested_at`, `region_id/region_code/city_id/city/district/address`, `lat/lon/h3_cell`, `property_type/deal_type/price_kind`, `price/currency/price_per_m2`, `area_m2/area_unit`, `rooms/floor/floors_total/year_built/wall_material/condition`, `attributes Map(String,String)`, `quality_score/quality_flags`, `is_active` (всегда 1), `description`.
- Нет: `title`, `images`, `metro`, `person_type`, `author_type`, `source_updated_at`, `rent_period`, `market_segment`, `first/last_observed`, `price_changes/cuts`, `has_photo`, `photo_count`, `street`, отдельного `living/kitchen/plot_area`.
- `attributes` содержит ключи params (в т. ч. «Жилая площадь», «Площадь кухни», «Тип дома», «Вид объекта», «Срок аренды», «Сдача») и верхнеуровневые ключи `params2` («О доме», «О квартире», …). Вложенные map-значения в CH оказались строковым представлением `map[...]`, а не JSON — для разбора карточки удобнее PG `raw.params2`.
- `description` в CH — 940 байт для примера (538 символов), дублируется в `attributes['description']`; это утяжеляет `attributes` (в search detail `attributes` не читается, но в карточке — да).

**`market.listings_latest`** (логически 4,79 млн; физически 12,36 млн строк; пересобирается `latestV2SQL`, `analytics_v2_rebuild.go:80-190`): `scope_key, domain, listing_id, observation_id, observed_at, ingested_at, source_code, region_id, region_code, city_id, city, district, address_hash, lat, lon, property_type, deal_type, rent_period, deal_bucket, market_segment, price, currency, area_m2, rooms, year_built, wall_material, condition, quality_flags, is_active, price_unit, unit_price, price_valid, unit_price_valid, iqr_outlier, unit_price_clean, rebuilt_at`. **Нет:** address, floor, floors_total, title/description, attributes, photos, author, metro, published_at, source_updated_at, first_observed_at, price_changes/cuts, actuality.

**`market.listing_lifecycle`** (4 790 709; rebuild 13:22): `listing_id, first_observed_at, last_observed_at, observations, first_price, last_price, min_price, max_price, price_changes, price_cuts, max_cut_pct, rooms, last_area_m2, last_is_active, last_observation_id`. Это готовый источник для «история/снижение/первое наблюдение» после денормализации в search-read-model.

**PG ADS** (`ads_versions` 14,75 млн, ~46 ГБ с TOAST, 14,1 млн по reltuples; `ads_listings` 4,998 млн; `ads_price_history` ~6,7 млн; `ads_version_extras` 133 726; `ads_actual_checks` 8 638):

- `ads_versions`: `title`, `description` (для новых строк **пусто**, см. ниже), `url`, `region, city, district, address, metro`, `lat, lon`, `person_type_id`, `api_is_actual`, `raw`, `normalized`, `quality_score`, `quality_flags`, `source_created_at`, `source_updated_at`, `price_metric`, `area_m2`, `floor`, `floors_total`, `year_built`, `category_id`, `cat1_id/cat2_id`.
- `raw` (JSONB): `images[]`, `params`, `params2`, `description`, `title`, `url`, `coords {lat,lng}`, `time`, `time_source_created`, `time_source_updated`, `person_type`, `phone_protected`, `phone_region`, `count_ads_same_phone`, `is_actual`, `param_*`, …; `raw.images[]` — только `{"imgurl": "..."}` (проверено 4 источника).
- `ads_listings`: `first_seen_at/last_seen_at` (время импорта), `last_check_at`, `is_actual`, `current_version_id`, `current_price`, `current_area_m2`, current geo/type/deal; индексы `ads_listings_source_id_avitoid_key`, `ads_listings_city_idx (current_city,current_property_type,current_deal_type,current_area_m2)`.
- `ads_actual_checks`: `source_id, avitoid, provider_id, is_actual, checked_at, api_time, url, listing_id, raw`; индексы `(source_id, avitoid, checked_at)` (unique), `(listing_id, checked_at DESC)`, `(checked_at DESC)`.
- `ads_price_history`: `(listing_id, observed_at DESC, price)` index; `version_id`, `price`, `price_per_m2`, `currency`, `observed_at`; строки добавляются только при изменении `price`/`price_per_m2` (`persist.go:158-167`).
- `ads_version_extras`: архивные версии, не попавшие в каноническую `ads_versions` (внутримесячные дубли/проигравшие tie-break), 133 726 строк; в карточку попадает только счётчик, но полная история версий может включать extras.

**Покрытие полей (2026-12, CH FINAL, 398 643 строки):**

| Поле | Есть | % | Поле | Есть | % |
|---|---:|---:|---|---:|---:|
| district ≠ '' | 196 878 | 49,4 % | rooms IS NOT NULL | 279 373 | 70,1 % |
| address ≠ '' | 378 754 | 95,0 % | floor IS NOT NULL | 311 921 | 78,2 % |
| metro в attributes | 222 696 | 55,9 % | floors_total IS NOT NULL | 334 970 | 84,0 % |
| coords IS NOT NULL | 398 643 | 100 % | year_built IS NOT NULL | **0** | **0 %** |
| area_m2 IS NOT NULL | 398 608 | 99,99 % | wall_material ≠ '' | 113 691 | 28,5 % |
| description ≠ '' | 395 605 | 99,2 % | condition ≠ '' | **0** | **0 %** |
| published_at IS NOT NULL | 387 804 | 97,3 % | attributes['Вид объекта'] ≠ '' | 258 195 | 64,8 % |
| attributes['Жилая площадь'] ≠ '' | 270 852 | 67,9 % | attributes['Площадь кухни'] ≠ '' | 276 986 | 69,5 % |

**Глобально по current (4 788 808, quality v2):** rooms_known 712 438 (14,9 %), year_built_known 0, walls_known 390 823 (8,2 %), condition_known 0, coords_valid 4 788 638, priced 4 782 734, area_valid 4 760 214, potential_duplicates 0, iqr_outliers 588 014, price_anomaly 44 065, price_per_m2_anomaly 46 293, area_anomaly 4 686. Эти цифры — важный аргумент: **фильтры по году/состоянию/стенам нельзя делать обязательными** для всей базы; нужен `unknown` и предупреждение.

**Фото/описание — фактические примеры:**
- `ads_versions.description` пуст у 3 727/5 000 Avito и 663/5 000 Cian (sample 2026-12), при этом `raw->>'description'` непуст в 5 000/5 000 у обоих. Следовательно, карточка обязана брать описание из `raw`, а не из колонки `description`.
- Изображения: Avito 4 983/5 000 (avg 11,2, max 41), Cian 4 986/5 000 (avg 17,5, max 51); значения `raw.images[]` — массив объектов с единственным ключом `imgurl`.
- `person_type_id` заполнен 100 % в sample; `raw.person_type` — «Частное лицо» / «Агентство», у Cian также «Частное лицо (фильтр)»; нужна нормализация.
- `source_created_at`/`source_updated_at` в sample 100 %; `published_at` в CH 97,3 % за 2026-12.
- `is_actual`/actual: CH `is_active` всегда 1, `normalize.go:262`; PG — см. §4.

---

## 2. Оценка сходства и объяснимость

### 2.1. Текущая формула `baseline-v2`

Код: `services/market/internal/search/search.go:33-50, 495-612`; `domain.Explanation` — `services/market/internal/domain/domain.go:359-386`; тесты — `services/market/internal/search/search_test.go`; очередь аналогов — `services/market/internal/queue/comparables.go:100-300`.

```
S = Σ_i (w_i · c_i) / Σ_i w_i        по компонентам, которые удалось вычислить
score = S ∈ [0,1]                     (в ответе/снимке; не 0..100)
```

| Компонент | Вес | Значение c | Когда добавляется | Деталь в explanation |
|---|---:|---|---|---|
| `distance` | 0,35 | `1 / (1 + (d/R)²)`; R = max(subject.radius_m, 250 м) | есть координаты subject и кандидата | `distance … m, radius … m`, `distance_m` |
| `area` | 0,25 | `1 / (1 + |Δ|/subject_area)` | есть положительная площадь у обоих | `|Δ| … m², subject=…` |
| `rooms` | 0,12 | `1 / (1 + |Δ|)` (0 = студия) | есть rooms у обоих | `subject=…, candidate=…` |
| `type` | 0,20 | 1 — тот же `property_type`; 0,6 — та же группа (`apartment/house/room`, `land`, `commercial`, `garage/parking`); 0 — иначе | subject type не пуст/не unknown и candidate type не пуст | `same property type` / `same property group` / `different property type` |
| `recency` | 0,20 | `exp(-age_days / 180)`; `age = ref - observed_at`, `age>=0` | **всегда** | `X days before reference date` |

- `ref` = `as_of` (если задан), иначе `snapshot_at` (`Rank`, `search.go:495-505`). Это **дата наблюдения версии**, а не дата публикации.
- Веса жёсткие, не зависят от категории, сделки, методики. `sum(weights)=1,12` при rooms; при отсутствии компонентов знаменатель уменьшается. `weights` в explanation всегда содержит все пять ключей, включая rooms, даже если rooms не участвовал.
- Нет обязательных критериев сопоставимости: кандидат другого deal_type/ценовой единицы может получить высокий score, если прошёл фильтр (фильтр deal_type не задан по умолчанию в REST; core-очередь ставит sale).
- Нет `min_similarity`-фильтра: score считается уже по top-2000, отобрать «только ≥X» до ранжирования нельзя.
- `type` наследуется из `filters.property_type`, если `subject.property_type` не задан (`search.go:484-486`); поэтому запрос только с фильтром типа получает type=1.
- `recency` — всегда присутствующий компонент. Если других данных нет, score = recency (при type=1 и свежести ≈0,9996).

**Пример 1 — гео-поиск с subject (Москва, 3 км, 60 м², 2 комнаты не передаются через HTTP):**
`HTTP 8 108 мс; candidates=231; top score=0,9532`.
- distance 1 110,19 м / 3 000 м → c=0,8795, вклад 0,3078;
- area 60 vs 60,3 → |Δ|=0,3 (0,5 %) → c=0,9950, вклад 0,2488;
- type 1 → 0,2;
- recency 3,1 дня → 0,9829 → 0,1966;
- сумма компонентов 0,9532; **rooms отсутствует**, `RoomsMode=""`, но `weights.rooms=0,12` в ответе.
Таким образом, без комнатности ранжирование считает объект почти идентичным, хотя `subject.rooms` через REST передать нельзя (400).

**Пример 2 — только фильтры (Иркутск, apartment sale):**
`HTTP 7 345 мс; top score=0,9996`. В `components` только `type` (1,0) и `recency` (0,9993); geo/area/roomsMode=unavailable. Score = (0,2·1 + 0,2·0,9993) / 0,4 ≈ 0,9996. **Объект, у которого нет ни площади, ни координат, ни комнат, получает 99,96 % «сходства»** — это прямое нарушение §9.3 «не завышать сходство при отсутствии данных» и §9.2 «полнота характеристик».

### 2.2. Соответствие §9.2–9.4

| Критерий §9.2 | Текущее состояние | Чего не хватает |
|---|---|---|
| Гео-близость | ✅ distance в score, но без точного радиуса-фильтра | Расстояние как фильтр; иерархия; для больших радиусов/полигонов |
| Категория | ✅ type 1/0,6/0 | Жёсткий gate: не сравнивать разные категории; категорийные группы |
| Тип сделки | ❌ только filter | В score/gate: sale vs rent, rent_long/daily, цена за единицу; запрет смешивать |
| Площадь | ✅ относительное | Жилая/кухня/участок; веса по категории; аномалии |
| Комнаты | ✅ при наличии | В HTTP; для студий; отсутствие rooms сейчас просто выпадает |
| Этаж | ❌ | Относительный этаж (floor/floors_total), первый/последний, лифт при наличии |
| Этажность | ❌ | Компонент; не путать с этажом |
| Тип здания/дома | ❌ (поле wall_material есть, score нет) | Отдельные `house_type`/`wall_material`; частичная совместимость |
| Год постройки | ❌ (в CH 0 %) | Компонент + `year_source`; при отсутствии — не завышать; сначала данные |
| Состояние | ❌ (в CH 0 %) | Шкала/категории + ремонт; unknown |
| Дата публикации | ❌ (recency по observed_at) | Возраст от published_at/updated_at; `as_of` учитывать |
| Полнота характеристик | ❌ | `coverage`/`completeness`; штраф/потолок при пропусках |
| Актуальность | ❌ | Gate для auto-selection; status confirmed/api/unknown |
| Доп. параметры категории | ❌ | `category_params` (ЖК/новостройка, тип аренды, категория земли, коммуникации, назначение) |
| Веса зависят от категории/методики | ❌ фиксированные | Профили весов по категории, конфиг/версия; настраиваемость |
| Обязательные критерии сопоставимости | ❌ | Gate: категория, сделка, валюта/единица; гео/период — с fallback |
| Формула Σw·s/Σw | ✅ есть, но **неполная** (missing перераспределяет вес) | Считать missing как 0/штраф, а не удалять вес; минимум coverage; иначе score завышается |
| Для каждого аналога таблица объяснения | ⚠️ данные components есть, UI не рисует таблицу | UI-таблица: гео, площадь (абс./относ.), комнаты, тип дома, год, состояние, давность, полнота; что снизило score |
| Score=100S | ❌ сейчас 0..1 | Оставить 0..1 в API для совместимости, отдавать `score_pct`; или versioned переход; не ломать `numeric(6,4)` и старые снимки |
| Высокая степень ≠ пригодность | ❌ | Отделить `similarity` от `suitability`/gate; auto-selection только при прохождении gate и coverage |

**Что уже есть для объяснимости:** `ScoreComponent {name, weight, value, contribution, detail, distance_m}` и `Explanation {algorithm_version, score, weights, components, geo_mode, area_mode, rooms_mode}` (`domain.go:359-378`, `search.go:588-611`); сохраняется в core `score_explanation jsonb` (`services/core/internal/store/results.go:360-386`), входит в `comparable_snapshots.snapshot` (как часть candidate payload). Это хороший фундамент; нужно расширить поля и исправить отображение/семантику.

**Что уже есть в тестах:** `search_test.go` проверяет детерминизм, порядок near/area, отсутствие координат, сортировки, курсор, allowlist, rooms-матч, сохранение 4 компонентов без rooms. Нет тестов на: отсутствие данных/завышение score, категорийные веса, gate, min_similarity, полноту, UI-таблицу, равенство весов; нет интеграционных тестов `BuildFilter` против CH (в репозитории только unit-тесты search).

### 2.3. Предложение для новой модели (обсуждаемое, не «утверждённая методика»)

1. **Версия:** `AlgorithmVersion = "baseline-v3"` или `"similarity-v1"`; старые снимки не пересчитывать (`AlgorithmVersion` уже есть; core хранит `algorithm_version` в explanation). В `Explanation` добавить `weights_profile/version`, `coverage`, `missing[]`, `gates[]`, `penalties[]`, `score_scale:"0..1"` и `score_pct` (0..100).
2. **Формула:** сохранить `S = Σ w_i s_i / Σ w_i`, но:
   - вес missing-компонента **не удалять**: `s_i=0`, `available=false`; или `S = coverage_weight * weighted_avg_available` с потолком;
   - `coverage = Σ w_i·I(available) / Σ w_i`; при `coverage < min_coverage` (например 0,5; настроить) auto-selection кандидат не выбирает, а в UI пишет «недостаточно данных»;
   - для обязательных полей — отдельный `gate`: category, deal_type, currency/price_unit; несовпадение → `comparable=false` (не только низкий score);
   - `score` не равен «пригодности»: `suitability = gate_pass && coverage>=…`; в UI различать «похож» и «можно использовать как аналог».
3. **Веса по категориям** — примерный черновик (не утверждён; требует калибровки методистом/оценщиками):
   - apartment: geo 0,20; area 0,20; rooms 0,12; floor 0,06; floors_total 0,04; house_type 0,08; year 0,06; condition 0,06; recency 0,08; completeness 0,05; deal/gate 0,05.
   - house: geo 0,18; area дома 0,18; plot_area 0,10; rooms 0,08; floors 0,06; house_type 0,08; year 0,08; condition 0,08; recency 0,06; completeness 0,05; deal 0,05.
   - land: geo 0,25; area 0,30; land_category 0,15; purpose 0,10; recency 0,10; completeness 0,10.
   - commercial: geo 0,20; area 0,20; purpose/type 0,15; floor 0,08; building_type 0,08; year 0,05; condition 0,08; recency 0,08; completeness 0,08.
   - room: geo 0,20; area 0,22; rooms/room-type 0,15; floor 0,08; house_type 0,10; condition 0,05; recency 0,10; completeness 0,10.
   - garage: geo 0,25; area 0,25; type 0,15; floor 0,05; recency 0,15; completeness 0,15.
   Это только каркас: веса должны быть конфигурируемыми (файл/таблица профилей), с `methodology_version`; обязательные критерии и пороги — отдельно.
4. **Шкалы частных критериев (предложение):**
   - geo: как сейчас `1/(1+(d/R)²)`, но R — из профиля/fallback, и считать distance относительно фактического радиуса; при geo unavailable — 0 + coverage, не удалять;
   - area: `1/(1+|Δ|/subject_area)`; для земли — от `land_area_m2`; для дома — отдельно дом/участок;
   - rooms: `1/(1+|Δ|)`, студия=0; при неизвестных — 0 + missing;
   - floor: `1/(1+|Δэтаж|/5)` или 1/0,7/0,4 для совпадения/соседнего/иного; учитывать `floors_total` и первый/последний;
   - house_type / wall_material: 1 exact, 0,5 same group (кирпич/панель/монолит/дерево/…), 0 otherwise, unknown 0;
   - year: `1/(1+|Δлет|/15)`; неизвестно → 0 + missing (сейчас 0 % — фильтр не обещать);
   - condition/repair: порядковая шкала (например, «новый/хороший/удовлетворительный/требует ремонта»), unknown 0;
   - recency: `exp(-age/полупериод)` от `published_at` (если нет — observed_at), полупериод по категории/сделке; для `as_of` — возраст на дату оценки, не на now;
   - completeness: доля доступных обязательных/желательных полей категории; `score` получает `coverage`.
5. **Объяснение (§9.4):** для каждого компонента отдавать:
   `{code, label, group, weight, score, contribution, available, raw: {subject, candidate, delta, unit}, detail, penalty, is_gate}`; отдельно `missing[]` и `gates[]`.
   UI: таблица «География / Площадь / Комнаты / Тип дома / Год / Состояние / Дата / Полнота» + колонка «вклад» + «что снизило»; **не** выводить `weights` как «объяснение». Текущий UI (`ProjectComparables.jsx:128-145`, `util.js:303-318`) берёт `Object.keys(explanation).slice(0,6)` и показывает `algorithm_version`, `score`, `weights` строкой — таблицы компонент нет.
6. **Высокая степень ≠ пригодность:** в auto-selection — gate + coverage + `min_similarity`; в UI — отдельные бейджи «похожесть 87 %» и «пригодность: да/нет (причина)»; `comparables/search` должен возвращать `suitability_reason`.
7. **Fallback §9.5:** явные шаги расширения с логом: например `radius 1→3→5 км`, `area ±15→30 %`, `period 12→24→36 мес`, `optional criteria off`; каждый шаг — новый запрос/кандидат, в ответе `attempts:[{step, filters, found, expanded[]}]`; не смешивать категории и не расширять обязательные gate. Сейчас fallback нет вообще; auto-selection делает один поиск.

**Решение по шкале:** не менять `score` 0..1 в БД и существующих снимках; добавить `score_pct`/`display` в API и UI. Если методист требует 0..100 как канон — новая версия API (`/search/v2`, `similarity-v2`), миграция `numeric(6,4)` → `numeric(5,2)`/отдельное поле, пересчёт только новых снимков; старые пометить версией.

### 2.4. Как score используется в core и что сохраняется

1. Core `SearchComparables` (`services/core/internal/store/comparables.go:245-340`) создаёт job `comparables.search`, проверяет asset/area, передаёт `comparablesSearchPayload` (`payloads.go:27-100`): `asset` (kind, area, region, city, lat/lon, rooms, floor, floors_total, year_built, wall_material, condition, valuation_date), `filters` (price_min/max, area_min/max, deal_type, property_type, radius_m, limit), `allow_future_observations=false`. Регион применяется только если `isRegionCode`; человекочитаемый регион asset — нет.
2. Market queue consumer (`queue/comparables.go:100-235`): строит `search.Request` с `SubjectInput` (lat/lon/area/kind/rooms/radius), фильтр `deal_type` по умолчанию sale, property type через `marketPropertyType`, region/city, price/area; `as_of = valuation_date + 1 день` (включая день оценки); вызывает `Search`.
3. `candidateFromHit` (`queue/comparables.go:261-300`) кладёт в `comparables.found.v1`: `observation_id, listing_id, source, source_url, observed_at, price, currency, price_kind, deal_type, area_m2, price_per_m2, address, distance_m, score, explanation, rooms, floor, floors_total, year_built, wall_material, condition, quality_score, quality_flags`. **Нет** `title`, `description`, `photos`, `region/city/district`, `lat/lon`, `published_at`, `first/last_observed`, истории, дублей.
4. Core `ApplyComparablesFound` (`store/results.go:331-411`): пишет `comparable_snapshots` (`proposed`, `rank`, `score`, `score_explanation`, `observation_id`, `source`, `source_url`, `observed_at`, `snapshot=candidate`, `search_id`); `ON CONFLICT (project_id, observation_id) DO NOTHING`; уведомляет; approved snapshot неизменяем (`0004_invariants.sql`, `0009_valuation_workflow.sql:20-32`). `score numeric(6,4)` ограничен 0..1 (`0001_init.sql:255`); статусов 6 (`0009…:14-18`), контракт `Comparable.status` синхронизирован WIP.
5. `/api/v1/projects/{id}/comparables/search` (`handlers_pipeline.go:34-73`) принимает `as_of`, `radius_m`, `limit`, `filters` (map); UI-модалка (`ProjectComparables.jsx:326-408`) шлёт только `as_of/radius/limit`; фильтры по типу/цене/площади/ rooms/floor и т. п. не выведены. `asset.Region` как name не фильтрует регион.
6. **UI объяснения:** `score_explanation` — объект `Explanation`; `ProjectComparables.jsx:128-145` + `util.js:303-318` показывают первые 6 ключей верхнего уровня, а не `components`; пользователь не видит таблицу §9.4. `U.fmtScore` (`util.js:250-254`) показывает 0..1 (например 0,953), не 100-S.

**Вывод:** фундамент объяснимости (JSONB + immutable snapshot) есть; для §9.2–9.4 нужны новая версия формулы, категорийные веса/гейты, полнота, поля новых критериев и нормальный UI-рендер компонент. Старые снимки должны остаться с `baseline-v2`; смешивать версии в одном сравнении нельзя.

<!-- APPEND-ANCHOR -->

