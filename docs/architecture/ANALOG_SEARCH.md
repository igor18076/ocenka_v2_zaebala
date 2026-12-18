# Расширенный поиск аналогов, объяснимый score и карта (18.12.2026)

Документ фиксирует модель `workflow-v1`, DTO, фильтры, сортировки, пагинацию,
карту и замеры. Код: `services/market/internal/search/**`,
`services/market/internal/chstore/search.go`, `services/market/internal/domain/domain.go`
(search-типы), `services/market/internal/api/search.go`,
`services/market/internal/api/analog_search.go`.
Контракт: `contracts/openapi/internal/market.v1.yaml` (`SearchRequest`,
`SearchFilters`, `SearchResponse`, `SearchMapRequest`, `SearchMapResponse`,
`Explanation`, `MapCell`, `MapBounds`).

Внешние маршруты (через core): `POST /api/v1/market/search`,
`POST /api/v1/market/search/map`. Внутренние: `/internal/v1/search`,
`/internal/v1/search/map` (право `market.read`, tenant/scope — только из
проверенного контекста). Строгий JSON-декодер: любое неизвестное поле → 400;
поля `tenant_id`/`scope_key` и т.п. → 422 (scope injection).

## 1. Путь исполнения: `history` без `FINAL`

Главная статья расходов прежнего поиска — `FINAL` на `listings_history`
(14.7M строк, 408 партов): он сливает все версии до фильтрации.

| Операция (Москва, apartment, sale, все 14.7M) | с FINAL | без FINAL |
|---|---:|---:|
| key query (`ORDER BY observed_at DESC LIMIT 20000`) | 5.66 с | **0.45 с** |
| detail 2000 id | 4.59 с | **0.70–0.90 с** |
| count (`uniqExact(listing_id)`) | 1.33 с | **0.40 с** |

(Замеры 18.12.2026, read-only `clickhouse-client`, `docker compose exec`;
Иркутск: key 4.94 → 0.40 с; с `observed_from` 24 мес: 4.76 → 0.34 с.)

Поэтому `SearchCandidates` работает без `FINAL`:

1. **Ключи.** `SELECT observation_id, listing_id, observed_at, ingested_at
   FROM market.listings_history WHERE <фильтры>
   ORDER BY observed_at DESC, ingested_at DESC, observation_id DESC
   LIMIT candidateLimit × 10` (по умолчанию 2000 × 10 = 20000).
   Первое вхождение `observation_id` — самая свежая версия (max ingested_at),
   первое вхождение `listing_id` — самая свежая версия объявления; остальные
   пропускаются. Ключи читаются **до конца** (не обрываемся на candidateLimit):
   если получено меньше `keyLimit` строк (`KeysExhaustive`), то
   `KeyListings = uniq(listing_id)` — точное число найденных объявлений, и
   отдельный count-запрос не нужен.
2. **Детали.** Последняя версия каждого `observation_id`:
   `SELECT <searchColumns>[, attributes] FROM listings_history
   WHERE observation_id IN (…) AND scope_key IN (…)
   ORDER BY observation_id, ingested_at DESC, observed_at DESC
   LIMIT 1 BY observation_id`; затем **внешний `WHERE`** с теми же предикатами
   `BuildFilter` — повторная проверка выбранной последней строки. Так старая
   строка, случайно прошедшая фильтр, не вернёт объект, чья актуальная версия
   фильтру уже не соответствует (перезагрузки меняют цену/площадь; в срезе
   «Москва, квартиры, sale» 803 observation_id имеют дубли, 779 — разные
   payload). `attributes` читаются только если фильтр их использует
   (`metro`, `area_living_*`, `area_kitchen_*`, `market_segment`): это
   экономит ~0.2–0.3 с на 2000 строк.
3. **Ранжирование в Go** по bounded-набору ≤2000 кандидатов, сортировка,
   keyset-курсор.

### Отличие от FINAL-семантики

- Raw-строки повторно загруженных наблюдений участвуют в отборе ключей;
  detail возвращает последнюю версию и внешний WHERE её проверяет.
- На уникальные объявления влияние в пределах 0.03%: Москва, apartment, sale —
  raw `uniqExact(listing_id)` = 8004, FINAL = 8002; Иркутск — 352935 = 352935.
- `total` считается по raw-строкам (`uniqExact(listing_id)` / `KeyListings`) —
  «объявление найдено, если хотя бы одна его строка проходит фильтры». Для
  FINAL-семантики расхождение долей процента (см. выше).
- `is_active` в текущем срезе = 1 у **всех** строк истории, поэтому
  `only_active=true` — no-op (условие оставлено для совместимости контракта).
  «Актуальность» через `is_active` в этих данных недостоверна.
- `last_observed_at`/`first_observed_at` и `price_changes/price_cuts`
  берутся из текущей витрины `listing_lifecycle` (пересобирается из всей
  истории): это **не time-travel** — при `as_of`/периоде это не «на дату
  оценки». Для price-фильтров добавлен `listing_id IN (SELECT …)` подзапрос
  (0.25–0.46 с).

### total и параллельный count

- `count=true` (или `?count=1`): отдельный `uniqExact(listing_id)` запускается
  **параллельно** с отбором кандидатов; латентность = max(поиск, count).
- Если ключевой запрос исчерпывающий (`KeysExhaustive`) — `total = KeyListings`
  (точно), результат count не используется; отдельный запрос не нужен.
- Если `truncated=false` (всё поместилось) — `total = candidates`.
- Если count не запрошен и набор усечён — `total = candidates`,
  `total_is_lower_bound=true`.
- При `min_score` total = число прошедших пост-фильтр кандидатов
  (`total_is_lower_bound = truncated`), т.к. по неоценённым кандидатам
  неизвестно, прошли бы они порог.
- `truncated=true`: ключевой запрос упёрся в `keyLimit` (20000 строк) или
  объявлений больше `candidateLimit` (2000). `next_cursor` исчезает после
  исчерпания scored-набора (≤ `candidates` позиций на запрос — прежнее
  ограничение архитектуры; `total` может быть больше `candidates`).

## 2. Фильтры (`SearchFilters`)

Все поля опциональны. Строковые значения нормализуются; числа передаются
параметрами ClickHouse (никакой конкатенации). Условия `BuildFilter`
используются поиском, аналитикой и картой одновременно.

| Поле | Тип | Семантика / источник в данных |
|---|---|---|
| `property_type` | string | `apartment\|house\|land\|commercial\|garage\|room\|parking\|other\|unknown`; русские синонимы (квартира, дом, участок/земля…) нормализуются; неизвестный тип → 400 |
| `deal_type` | string | `sale\|rent` (нормализуется); `offer\|transaction` — совместимость с core (→ `price_kind`) |
| `region_code` | string | `upper(region_code)=upper(?)`; в БД ВЕРХНИЙ регистр: `ИРКУТСКАЯ ОБЛАСТЬ`, `МОСКВА` |
| `city` | string | `lowerUTF8(city)=lowerUTF8(?)` (регистронезависимо; в БД `Иркутск`) |
| `district` | string | подстрока `district` (без регистра); в Иркутске заполнено (`Октябрьский`, `р-н Октябрьский`) |
| `address` | string | подстрока `address` (без регистра), покрытие ~89% |
| `street` | string | алиас `address` (отдельной колонки улицы нет; оба поля должны совпадать) |
| `metro` | string | подстрока `attributes['metro']`. Москва/СПб — станция метро; **Иркутск — источник кладёт туда район города** |
| `source_code` | string | `ads:cian`, `ads:avito`, `ads:yandex_realty`, `ads:youla`, `ads:sob`, `ads:domclick` |
| `currency` | string | ISO 4217; цены в БД не конвертируются — для сравнения цен задавайте валюту |
| `observed_from` / `observed_to` | RFC3339 | окно `observed_at`; `observed_to` обрезается `as_of`, если не `allow_future_observations` |
| `as_of` | RFC3339 | дата оценки: наблюдения позже исключаются (если не `allow_future_observations`) |
| `published_from` / `published_to` | RFC3339 | окно `published_at` (покрытие ~60%); не обрезается `as_of` |
| `first_observed_from/to` | RFC3339 | `listing_lifecycle.first_observed_at` (не time-travel) |
| `last_observed_from/to` | RFC3339 | `listing_lifecycle.last_observed_at` (не time-travel) |
| `price_min` / `price_max` | decimal | `price >= / <=`; ≥0; min≤max |
| `price_per_m2_min/max` | decimal | `price_per_m2 >= / <=` (сохранённая колонка; для земли — ₽/м², не за сотку) |
| `price_deviation_pct` | number 0..100 | ±% от опорной цены: `subject.price`, иначе середина `price_min/price_max` (иначе 400). Пересекается с `price_min/max`; пустой диапазон → 400. Хранится в фильтре для прозрачности; в SQL идут итоговые `price_min/max` |
| `area_min` / `area_max` | decimal | `area_m2` (общая; для земли — м², уже сконвертировано) |
| `area_living_min/max` | decimal | `attributes['Жилая площадь']`, м²; 0 = «не задано» → не проходит; число извлекается regex + замена запятой (покрытие ~68% в 2026-12) |
| `area_kitchen_min/max` | decimal | `attributes['Площадь кухни']`, м²; аналогично (покрытие ~70%) |
| `rooms_min/max` | int 0..100 | `rooms` (0 = студия) |
| `floor_min/max` | int 0..500 | `floor` |
| `floors_total_min/max` | int 0..500 | `floors_total` |
| `wall_material` | string | точное значение без учёта регистра; в данных совпадает с `attributes['Тип дома']` (0 расхождений на 14.8M строк) |
| `house_type` | string | алиас `wall_material` (оба должны совпадать) |
| `market_segment` | enum | `new\|secondary\|unknown\|not_applicable` (+ «новостройка»/«вторичка»); выводится из `attributes['Вид объекта']`, `Срок сдачи`, `Название ЖК` — как analytics v2; для нежилых — `not_applicable` |
| `has_price_change` / `has_price_cut` | bool | tri-state: `true` — было изменение/снижение (`listing_lifecycle.price_changes/price_cuts > 0`), `false` — не было, не задано — без фильтра |
| `lat`, `lon`, `radius_m` | number/int | `lat+lon` вместе; `radius_m` 0..100000. При `radius_m>0` — H3-диск res 9 (≤256 ячеек) + bbox; **без `radius_m`** — точное совпадение H3-ячейки res 9. `radius_m` без координат → 400. Точное расстояние haversine в SQL не проверяется (bbox+H3 — приближённый радиус; `distance_m`/`distance_asc` считаются точно в Go) |
| `lat_min`, `lat_max`, `lon_min`, `lon_max` | number | bbox, все 4 вместе; lat∈[-90,90], lon∈[-180,180], min≤max; комбинируется с радиусом по AND |
| `only_active` | bool | принимается для совместимости; в текущем срезе no-op (см. §1) |
| `has_coords` | bool | `lat/lon IS NOT NULL` (true) / `IS NULL` (false) |
| `area_valid` | bool | площадь >0 и без флагов `area_anomaly`, `invalid_area`, `area_out_of_range` |
| `quality_min` | int 0..100 | `quality_score >= N` (базовая полнота: цена 30, площадь 25, координаты 15, регион 10, город 10, тип 10) |
| `has_anomalies` | bool | флаги `price_anomaly`, `price_per_m2_anomaly`, `area_anomaly`, `area_out_of_range`, `invalid_area`, `invalid_rooms`, `rooms_anomaly`; false — только без них |
| `min_score` | number 0..1 | пост-фильтр по итоговому score (в Go, после ScoreObservation) |

Bool-фильтры `has_price_change`, `has_price_cut`, `has_coords`, `area_valid`,
`has_anomalies` — **tri-state**: не передавать = без фильтра, `true` = только с
признаком, `false` = только без признака.

### Сознательно НЕ поддержано (нет данных в CH)

| Поле ТЗ | Почему нет |
|---|---|
| `year_built` | колонка `year_built` пуста во всех 14.8M строк (0 значений) |
| `condition`, `repair` | колонка `condition` пуста; атрибута `Ремонт` нет (0 строк); «Ремонт» встречается лишь внутри свободного текста `О квартире`/`О доме` (~1% строк) — ненадёжно |
| `purpose` (назначение), `communications` | ключей `Назначение`, `Коммуникации` в `attributes` нет (0 строк) |
| `has_photos` | в CH нет фото; только PG `ads_versions` (тяжёлый join, нет в истории) |
| `person_type` | только PG `ads_versions.raw->person_type`; в CH отсутствует |
| `has_duplicates` | нет надёжного признака/витрины дублей в market |
| статус рассмотрения (проектные статусы) | принадлежит core/project, не market |
| `year_built_*`, `condition_*` и т.п. | см. выше — поля в DTO отсутствуют, а не «всегда пустой результат» |

`year` и `condition` в score присутствуют всегда, но сейчас имеют
`available:false` («нет данных: …») и value=0 — отсутствие данных не повышает
score. `wall_material`/`house_type` работают (6.7% строк, в основном cian/avito).

### Данные: известные особенности

- `attributes['metro']` в Иркутске содержит район города (`Октябрьский`,
  `Ленинский`, …): для Иркутска фильтр `metro` фактически работает как район;
  `district` — по колонке. В Москве `metro` — станции (`Павелецкая`…).
- `wall_material` == `attributes['Тип дома']`; отдельного «типа дома» (панелька/
  монолит) в данных нет — это и есть материал стен.
- Покрытие по всей истории: `floor` 14%, `floors_total` 18%, `rooms` 13%,
  `wall_material` 6.7%, `district` 8%, `published_at` 60%, `address` 89%,
  `area_m2`/`price_per_m2` 99.5%, координаты 100%. В свежем срезе 2026-12:
  `floor` 78%, `floors_total` 84%, `district` 49%, `metro` 56%.
- Цены не конвертируются: `price`/`price_per_m2` в валюте объявления. Для
  корректных сравнений задавайте `currency` (в данных подавляюще RUB).
- `quality_flags` содержит и «безобидные» флаги (`land_area_unit_converted` —
  11.9M строк, `missing_rooms` и т.п.); `has_anomalies` смотрит только
  аномальные значения, а не полноту.

## 3. Сортировки и курсор

`sort` — массив; берётся первый не-`relevance` элемент (совместимость с
прежним `["relevance","<mode>"]`). `score_desc` — алиас `relevance`.
По умолчанию — `relevance` (score desc).

| Режим | Порядок | nil-значения |
|---|---|---|
| `relevance` / `score_desc` | score desc; tie: observed_at desc, observation_id asc | — |
| `observed_at_asc` / `observed_at_desc` | observed_at; tie: observation_id asc | — |
| `price_asc` / `price_desc` | price; tie: observation_id asc | в конце |
| `price_per_m2_asc` / `price_per_m2_desc` | PricePerM2Value() (сохранённая или price/area); tie: id | в конце |
| `area_asc` / `area_desc` | area_m2; tie: id | в конце |
| `distance_asc` | DistanceM (haversine до subject, м); tie: id. Требует координат subject или filters.lat/lon, иначе 400 | в конце |

Курсор (`Cursor`, версия 2): base64url(JSON) c `FilterHash`, `SnapshotMS`,
`Sort`, ключом последнего элемента (`Score`/`ObservedMS`/`Price`/`Area`/
`PricePerM2`/`DistanceM`) и `ObsID` (tie-break). В `FilterHash` входят
scope, домен, все фильтры, sort, allow_future, subject и веса — чужой набор
фильтров/другой subject → 400 «cursor does not belong to this filter set».
`SnapshotMS` фиксирует `ingested_at <= snapshot` на первой странице: новые
импорты не «плывут» по страницам. Старый курсор (версия 1) отклоняется.

## 4. Score `workflow-v1`

`AlgorithmVersion = "workflow-v1"` (было `baseline-v2`).

```
score = Σ_i weight_i × value_i        (веса профиля категории, Σ weight_i = 1)
value_i ∈ [0,1];  отсутствующий критерий: value=0, available=false
coverage = Σ_{i: available} weight_i
```

- Профиль весов выбирается по `subject.property_type` (пусто/unknown → `other`;
  `garage`/`parking` → `garage`).
- **Отсутствие данных не перераспределяет вес**: критерий с `weight>0`, но без
  данных, получает `value=0` и остаётся в знаменателе. Иначе аналог без данных
  ранжировался бы выше аналога с известным несовпадением (проверяется тестом
  `TestMissingDataNeverBeatsKnownMismatch`). «Перераспределение» веса
  происходит только для критериев, не применимых к категории (weight=0):
  напр., `rooms`/`floor`/`building` для земли.
- `coverage` — доля веса критериев, по которым есть данные (0..1);
  `explanation.missing` — имена критериев без данных; `score ≤ coverage`.
- `weights` можно переопределить в запросе (`"weights": {…}`, 0..100, только
  известные критерии); после переопределения веса нормализуются к 1. Сумма
  должна быть >0. Веса входят в хеш курсора.
- `explanation.components` содержит **все 10 критериев** в фиксированном
  порядке: `geo, area, rooms, type, floor, year, building, condition,
  recency, completeness`; у каждого `{name, weight, value, contribution,
  available, detail, distance_m?}`. Отсутствие данных: `detail` начинается с
  «нет данных: …»; неприменимый критерий: `weight=0`, «не применяется для
  категории «…»». `detail` — на русском, готов к показу в UI.
- `score` — мера близости к объекту оценки для ранжирования, **не
  доказательство пригодности** аналога и не юридически значимая оценка.

### Таблица весов (Σ=1; проверяется `TestWeightProfilesAreCompleteAndSumToOne`)

| Критерий | apartment | house | land | commercial | room | garage/parking | other |
|---|---:|---:|---:|---:|---:|---:|---:|
| geo | 0.22 | 0.20 | 0.30 | 0.24 | 0.24 | 0.30 | 0.24 |
| area | 0.16 | 0.24 | 0.32 | 0.28 | 0.14 | 0.30 | 0.20 |
| rooms | 0.12 | 0.06 | 0.00 | 0.04 | 0.16 | 0.00 | 0.08 |
| type | 0.08 | 0.06 | 0.08 | 0.08 | 0.08 | 0.12 | 0.10 |
| floor | 0.08 | 0.04 | 0.00 | 0.08 | 0.08 | 0.04 | 0.08 |
| year | 0.08 | 0.10 | 0.04 | 0.06 | 0.04 | 0.06 | 0.08 |
| building | 0.06 | 0.10 | 0.00 | 0.06 | 0.06 | 0.04 | 0.06 |
| condition | 0.06 | 0.06 | 0.02 | 0.04 | 0.06 | 0.04 | 0.04 |
| recency | 0.08 | 0.06 | 0.10 | 0.06 | 0.08 | 0.06 | 0.06 |
| completeness | 0.06 | 0.08 | 0.14 | 0.06 | 0.06 | 0.04 | 0.06 |
| Σ | 1.00 | 1.00 | 1.00 | 1.00 | 1.00 | 1.00 | 1.00 |

Обоснование: квартира — комнаты/этаж/год; дом — площадь, год, стены; земля —
площадь и география; коммерция — площадь и география; комната — комнатность и
площадь; гараж/парковка — площадь и география.

### Значения критериев

| Критерий | value | Доступность | Примечание |
|---|---|---|---|
| `geo` | `1/(1+(d/R)²)`, d — haversine, R = subject.radius_m (мин. 250 м) | нужны координаты subject и кандидата | `distance_m` дублируется на компоненте и в hit; `geo_mode=exact/unavailable` |
| `area` | `1/(1+|Δarea|/subject_area)` | subject.area_m2>0 и area кандидата>0 | |
| `rooms` | `1/(1+|Δrooms|)` | subject.rooms и candidate.rooms | 0 — студия |
| `type` | 1.0 тот же тип; 0.6 та же группа; 0 иначе | subject.property_type задан и не unknown | группы: residential (apartment/house/room), land, commercial, parking (garage/parking), other |
| `floor` | среднее доступных: `exp(-|Δэтаж|/3)` (вес 1.0), `exp(-|Δэтажность|/5)` | если есть subject.floor или subject.floors_total и соответствующее поле кандидата | `floor` (этажность) |
| `year` | `exp(-ln2·|Δлет|/15)` (half-life 15 лет; |Δ|=15 → 0.5) | subject.year_built и candidate.year_built | в данных сейчас всегда unavailable |
| `building` | 1.0 — один материал стен (с канонизацией: Кирпич≈Кирпичный, Ж/б панели≈Панельный); 0.0 — другой | subject.wall_material и candidate.wall_material | = «Тип дома» |
| `condition` | 1.0 — совпадает (без учёта регистра); 0.0 — другое | subject.condition и candidate.condition | в данных сейчас всегда unavailable |
| `recency` | `exp(-ln2·age_days/180)` (полупериод 180 дней) | всегда (observed_at есть) | `age` от `ref` (as_of или snapshot) до `published_at`, иначе до `observed_at`; future → 0; date указана в detail |
| `completeness` | доля заполненных характеристик из набора категории (поля ниже) | всегда | доля known/(known+missing); detail перечисляет known/missing |

`completeness` набор: apartment/house/room/other — цена, площадь, координаты,
комнаты, этаж, этажность, год постройки, материал стен, состояние, дата
публикации (10); commercial — без комнат (9); garage — без комнат и
floors_total (8); land — цена, площадь, координаты, дата публикации (4).
В текущих данных `year_built`/`condition` пусты, поэтому у квартиры максимум
8/10 = 0.8 (это честно отражает полноту данных, а не занижает известное
совпадение).

### Пример `Explanation`

```json
{
  "algorithm_version": "workflow-v1",
  "score": 0.7874,
  "profile": "apartment",
  "coverage": 0.76,
  "weights": {"geo":0.22,"area":0.16,"rooms":0.12,"type":0.08,"floor":0.08,"year":0.08,"building":0.06,"condition":0.06,"recency":0.08,"completeness":0.06},
  "components": [
    {"name":"geo","weight":0.22,"value":0.91,"contribution":0.2002,"available":true,"detail":"расстояние 540 м (радиус 3000 м)","distance_m":540.1},
    {"name":"area","weight":0.16,"value":0.95,"contribution":0.152,"available":true,"detail":"площадь 63.00 м²; объект 60.00 м²; |Δ|=3.00 м² (5.0%)"},
    {"name":"rooms","weight":0.12,"value":1,"contribution":0.12,"available":true,"detail":"комнат: 2 (объект 2, |Δ|=0)"},
    {"name":"type","weight":0.08,"value":1,"contribution":0.08,"available":true,"detail":"тип объекта совпадает: apartment"},
    {"name":"floor","weight":0.08,"value":0.72,"contribution":0.0576,"available":true,"detail":"этаж 5 (объект 5, |Δ|=0); этажность 9 (объект 9, |Δ|=0)"},
    {"name":"year","weight":0.08,"value":0,"contribution":0,"available":false,"detail":"нет данных: у аналога не указан год постройки"},
    {"name":"building","weight":0.06,"value":1,"contribution":0.06,"available":true,"detail":"материал стен совпадает: Панельный"},
    {"name":"condition","weight":0.06,"value":0,"contribution":0,"available":false,"detail":"нет данных: не задано состояние объекта оценки"},
    {"name":"recency","weight":0.08,"value":0.97,"contribution":0.0776,"available":true,"detail":"публикация 8.0 дн. назад (полупериод 180 дн.)"},
    {"name":"completeness","weight":0.06,"value":0.8,"contribution":0.048,"available":true,"detail":"заполнено 8 из 10 характеристик (цена, площадь, координаты, комнаты, этаж, этажность, материал стен, дата публикации); нет: год постройки, состояние"}
  ],
  "geo_mode": "exact",
  "area_mode": "exact",
  "rooms_mode": "exact",
  "missing": ["year", "condition"]
}
```

## 5. Карта: `POST /internal/v1/search/map`

Тело: `{domain, scope?, filters: SearchFilters, zoom?, bbox?: {min_lat, max_lat, min_lon, max_lon}, limit?}`.
`subject`/`sort`/`cursor`/`count`/`weights` не принимаются (строгий decode).
`bbox` можно задать либо в `filters.lat_min/...`, либо на верхнем уровне (не
одновременно). `limit` — число H3-ячеек: default 500, max 2000.

- **Обязателен гео-скоуп**: `region_code`, `city`, `district`, `bbox` или
  `lat+lon` — иначе 400 (чтобы не сканировать всю историю без ограничений).
- **H3 на сервере**: `geoToH3(lon, lat, resolution)` + `h3ToGeo(cell)` (центр
  ячейки); `resolution` по zoom (та же таблица, что analytics v2):
  `<=5→4, 6–7→5, 8→6, 9→7, 10–11→8, >=12→9`; zoom клампится в 4..13.
- **Дедупликация по listing_id**: самая свежая версия, прошедшая фильтры;
  `count` — число уникальных объявлений в ячейке; медианы считаются по этой
  версии.
- **Ответ**: `{resolution, cells:[{key, lat, lon, count, median_price,
  median_unit_price, p25_unit_price, p75_unit_price}], total, total_cells,
  truncated, limit, bounds:{min_lat,max_lat,min_lon,max_lon}|null, path,
  slow, algorithm_version, snapshot_at, watermark_at}`.
  - `key` — H3 index в десятичной записи (строка); `lat`/`lon` — центр ячейки.
  - `total` — число уникальных объявлений с валидными координатами (равно
    сумме `count` по всем ячейкам); `total_cells` — число различных ячеек по
    всей выборке; `truncated` — ячеек больше `limit` (возвращаются крупнейшие;
    сортировка `count desc, key asc`).
  - медианы — JSON-числа или `null`; описательные, по «сырым» `price` /
    `price_per_m2` (NULL игнорируются, без IQR-фильтра analytics v2).
  - `bounds` — по центрам возвращённых ячеек (при `truncated` — только
    возвращённых).
- SQL: внутренний подзапрос `… ORDER BY listing_id, observed_at DESC,
  ingested_at DESC LIMIT 1 BY listing_id`, внешний `GROUP BY cell` с
  `quantileExactIf`; отдельный запрос `uniqExact(listing_id),
  uniqExact(geoToH3(...))` для `total`/`total_cells`. Оба — без FINAL.
- `approved`-аналоги UI накладывает сам из core (endpoint их не раскрашивает).

## 6. Замеры

### 6.1. Read-only ClickHouse (18.12.2026, до/во время backfill)

| Запрос | Время |
|---|---:|
| key query (Москва apt sale, 14.7M, FINAL) | 5.66 с |
| key query без FINAL | 0.45 с |
| detail 2000 id (FINAL) | 4.59 с |
| detail 2000 id (без FINAL, LIMIT 1 BY, с attributes) | 0.89 с |
| detail 2000 id (без FINAL, без attributes) | 0.57 с |
| count FINAL (Москва) | 1.33 с |
| count без FINAL `uniqExact` (Москва / Иркутск / 24м) | 0.40 / 0.63 / 0.35–0.39 с |
| key query extended (Иркутск, district+жилая+…) | 1.31 с |
| count extended (uniq) | 1.41 с |
| map H3 res 8: Москва apt sale / Иркутск apt sale / Иркутск land sale | 0.48 / 1.16 / 0.93 с |
| map total+total_cells: Москва / Иркутск apt | 0.40 / 0.64 с |

### 6.2. Live через core (`/api/v1/market/search`, `/map`)

Методика: `.cache/wf-market-search/bench_search_v2.mjs` (Playwright login
appraiser, 1 прогрев + N замеров, p50/p95 — ближайший ранг; все запросы
read-only). `observed_from` для «24 мес» = `2024-12-18T00:00:00Z` на дату
замеров. **Итоговые замеры после оптимизаций** (сборка `8694c6a`, 18.12.2026
16:0x UTC, N=7; сырые результаты — `.cache/wf-market-search/bench_after_v2.json`):

| Профиль | p50, мс | p95, мс | total | candidates | truncated |
|---|---:|---:|---:|---:|---|
| Msk apt sale 24м, count=true | **656** | 698 | 7926 (exact) | 2000 | true |
| Msk apt sale 24м, count=false | 603 | 679 | 7926 (exact, KeysExhaustive) | 2000 | true |
| Irk apt sale 24м, count=true | **688** | 763 | 140997 (exact) | 2000 | true |
| Irk apt sale 24м, count=false | 693 | 758 | 2000 (lower bound) | 2000 | true |
| Irk land sale (всё время), count=true | **1115** | 1134 | 70655 (exact) | 2000 | true |
| Msk price 8–15M + area 40–80, 24м, count=true | 488 | 722 | 147 (exact) | 147 | false |
| Msk radius 3км + subject, count=true | 631 | 702 | 231 (exact) | 231 | false |
| Msk radius 3км + subject (без subject), 24м | 514 | 539 | 218 (exact) | 218 | false |
| Msk sort price_asc, 24м, count=true | 694 | 1067 | 7926 | 2000 | true |
| Msk sort distance_asc (radius 3км), count=true | 550 | 564 | 218 (exact) | 218 | false |
| **Irk extended** (district+rooms+floor+living+wall+published+quality+anomalies), count=true | **2449** | 2627 | 2560 (exact, KeysExhaustive) | 1999 | true |
| map Msk apt sale 24м, zoom 10 (res 8), limit 500 | **246** | 274 | 7926; cells 500/1072; trunc | — | true |
| map Irk apt sale 24м, zoom 10, limit 500 | **613** | 637 | 140995; cells 500/1195; trunc | — | true |
| map Irk land sale (всё время), zoom 10, limit 500 | **1208** | 1246 | 70651; cells 500/4939; trunc | — | true |
| map Msk radius 3км, zoom 11, limit 500 | **413** | 461 | 231; cells 36/36; sum=total | — | false |
| map Irk land bbox (52.2–52.4, 104.1–104.4), zoom 11 | **1122** | 1512 | 15676; cells 500/509; trunc | — | true |

Пагинация (relevance, price_asc, distance_asc): page1=20, page2=20, overlap=0,
порядок цен/расстояний монотонный (проверено в том же прогоне).
Расхождение `total` карты и поиска на 2–4 объявления — объявления без
валидных координат (карта их не показывает; поиск — показывает).
`slow=true` в живых замерах был только у `irk_extended_filters` (2449–2627 мс);
у остальных `slow=false`.

**Тяжёлые расширенные фильтры** (одиночные запросы, не p50; без периода
сканируют все 14.7M строк + attributes):

| Запрос | без периода | с `observed_from` 24м |
|---|---:|---:|
| `metro` (Москва) | 2099 мс | 1264 мс |
| `area_living_*` + `area_kitchen_*` (Иркутск) | 2877 мс | 1935 мс |
| `market_segment` (Иркутск) | 2631–2978 мс | 2234 мс |
| `first_observed_from` + `last_observed_to` (Иркутск) | 2565 мс | 2453 мс |
| `has_price_cut=true` / `has_price_change=true` | 1116 / 1397 мс | — |
| map `market_segment` (Иркутск, zoom 10, limit 20) | 5980 мс | 2161 мс |
| district+city (Иркутск), count=true | 873 мс | — |
| address (Иркутск) / bbox / rooms+floor / wall_material / quality_min / anomalies | 672–971 мс | — |
| `min_score=0.5` + subject, count=true | 702 мс (total=1288 прошедших, lower bound) | — |

Вывод: типичные профили (регион/город + тип/сделка + период/цена/площадь/
радиус) — **0.5–1.2 с** (цель <2 с выполнена). Атрибутные фильтры
(`metro`, `area_living`, `area_kitchen`, `market_segment`) и lifecycle-фильтры
дороже: 1.3–3.0 с без периода; с `observed_from` (24 мес) — 1.3–2.2 с.
Карта — 0.25–1.5 с на типичных, до 2.2 с с `market_segment` (24м) и до 6 с
без периода; для тяжёлых фильтров рекомендуется период/bbox.

> Замеры **до** оптимизаций (та же сборка до `b495e8b`): msk apt sale 24м
> 1426/1831 мс, irk apt sale 24м 1551/1820 мс, irk land 2078/2440 мс,
> msk radius 1255/1565 мс, irk extended 3829/4142 мс (503 при 4.1 с из-за
> шторма control/core), map msk 657 мс, map irk land 1598 мс.

### 6.3. До (baseline-v2, аудит 18.12.2026)

| Профиль | Время |
|---|---:|
| Msk apt sale (всё время) | 7.40 с |
| Irk apt sale (всё время) | 7.35 с |
| Msk radius 3км | 8.11 с |
| Msk price+area | 7.89 с |
| Page 2 | 9.38 с |

## 7. Воспроизведение

```powershell
# Go env (без dot-source, если ExecutionPolicy запрещает):
$root=(Get-Location).Path
$env:GOCACHE="$root\.cache\go-build"; $env:GOMODCACHE="$root\.cache\gomod"
$env:GOPATH="$root\.cache\gopath"; $env:GOTMPDIR="$root\.cache\tmp"; $env:GOFLAGS=''
go build ./services/market/...
go test ./services/market/internal/search/ ./services/market/internal/api/ ./services/market/internal/chstore/ ./services/market/internal/queue/

# Live-бенчмарк (пароль dev-пользователя с сервера, не из локального .env):
$env:OCENKA_PW='<OIDC_DEV_USER_PASSWORD с сервера>'; $env:BENCH_N='5'
node .cache/wf-market-search/bench_search_v2.mjs after .cache/wf-market-search/bench_after.json
```

## 8. Ограничения и что дальше

- Глубина выдачи ≤ `candidateLimit` (2000) scored-позиций на запрос;
  `MARKET_SEARCH_CANDIDATES` (100..20000) увеличивает и время. Для
  сортировок не по score ранжируются те же 2000 кандидатов (свежих), поэтому
  `price_asc` — «самые дешёвые среди 2000 свежих кандидатов», а не по всему
  рынку; при `truncated=true` это надо показывать пользователю.
- Приближённый радиус: H3-диск+bounding box (точное расстояние — только в
  `distance_m`/`distance_asc`).
- `total` — по raw-строкам (см. §1); `first/last_observed` и
  `price_changes/cuts` — по текущей витрине `listing_lifecycle` (не
  time-travel).
- `published_at`, `floor`, `floors_total`, `area_living`/`area_kitchen` —
  неполное покрытие; фильтры по ним сужают выборку до строк с данными.
- Атрибутные фильтры (`metro`, `area_living_*`, `area_kitchen_*`,
  `market_segment`) и lifecycle-фильтры читают `attributes`/`listing_lifecycle`
  по всей истории: без `observed_from` это 1.3–3.0 с (карта с
  `market_segment` — до 6 с), с периодом 24 мес — 1.3–2.2 с. Для них
  выставляется `slow=true` по факту >2 с; UI/клиенту рекомендуется передавать
  период (и bbox для карты). Это осознанный компромисс: фильтры работают на
  существующих данных без миграций/тяжёлых join.
- Медианы карты не проходят IQR-фильтр (в отличие от analytics v2);
  для «чистых» цен используйте `has_anomalies=false`/`area_valid=true`.
- `year_built`/`condition` появятся в score автоматически, когда данные
  начнут заполняться (код уже готов); фильтры по ним — только после
  появления данных (миграция/нормализация) и согласования.
- `has_photos`, `person_type`, `has_duplicates`, статусы рассмотрения — вне
  market (PG/core), не реализованы.
- `total` при `count=true` и `KeysExhaustive` — точный; при усечённом
  key-scan и count — `uniqExact`, расхождение с FINAL ≤0.03%.
- Legacy `POST /internal/v1/analytics` считается по `FINAL` и принимает
  column-фильтры (включая новые `floor_*`, `wall_material`, `quality_min`,
  `has_anomalies`, `has_price_cut`, `published_*`, bbox и т.д. — проверено,
  0.9–1.2 с), но **не** attribute-фильтры (`metro`, `area_living_*`,
  `area_kitchen_*`, `market_segment`) и не `min_score`: под FINAL чтение
  `attributes` по всей истории давало 3.7–4.3 с и 500 без периода. Для них
  `BuildAnalyticsRequest` возвращает 400 «unsupported for analytics filter(s)…»
  (используйте `/search` или `/search/map`). Analytics v2 не затронута.
