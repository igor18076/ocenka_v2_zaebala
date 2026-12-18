# Аудит процесса оценки недвижимости и подбора аналогов

**Дата аудита:** 18.12.2026, 23:12–23:45 UTC (19.12.2026 07:12–07:45 Irkutsk)  
**Стенд:** `http://192.168.0.28:8080` (dev), проект `1a0f793e-9c44-4eff-8581-a6f9149511c8`
(PRJ-58E68093, земельный участок 300 м², Иркутск; `COMPARABLE_REVIEW`, r13).  
**Срез кода:** baseline `d763350` (до P0-изменений) + проверка in-flight изменений
`aa98372` (readiness/finish/bulk/method) после деплоя 23:32 UTC.  
**Метод:** чтение кода, read-only SQL (PostgreSQL/ClickHouse), Playwright-наблюдение
реального UI (без мутаций; 409/422/stale моделировались перехватом ответов),
замеры существующего поиска и точечных запросов. Рабочие файлы при аудите не
менялись.  
**Ограничения:** полный текст ТЗ передан в сжатом виде; 210M-объём не загружен
(14,7M версий, backfill 7%); фактическая актуальность `is_active` в CH —
фикция; 3D/фото-файлы не скачивались.

**Полные отчёты (приложения):**

- [backend-audit.md](workflow/backend-audit.md) — 499 строк: состояния,
  требования методик, вход расчёта, воспроизводимость, контракты, инварианты;
- [frontend-audit.md](workflow/frontend-audit.md) — 102 КБ: карта экранов,
  дефекты UI, 409/422, stale, объём работ, 38 скриншотов;
- [search-data-audit.md](workflow/search-data-audit.md) — данные/поиск/карточка/
  дубли/PostGIS/аналитика/производительность (замеры 14,9M);
- скриншоты: [docs/screenshots/workflow-audit/](../screenshots/workflow-audit/).

---

## 1. Резюме

1. **Главный блокер:** расчёт был запрещён, пока не рассмотрены **все**
   кандидаты (`approved > 0 && proposed == 0` в `DecideComparable` и
   `requireApprovedComparables`). Живой пример: 5 утверждённых и 45
   предложенных аналогов → расчёт невозможен. Пользователь вынужден вручную
   рассматривать 45 кандидатов (≈90 кликов + 45 обоснований).
2. **Единые требования для всех методик:** `requireApprovedEvidence` и
   `requireApprovedComparables` блокировали расчёт даже для `cost` и `income`,
   которые valuation не читает аналоги; `evidence` вообще не входит во вход
   расчёта. При этом UI не собирал параметры `income.*`, `cost.*`,
   `weights.*/applied.*` — cost/income/combined из интерфейса запустить было
   нельзя (все 3 живых расчёта — comparative v1, `parameters={}`).
3. **Некорректные сообщения/ошибки:** любой 409 до `d763350` показывался как
   «Конфликт версий… (rN)»; отсутствие методики/параметров превращалось в
   `pending`-расчёт и вечный job (дефолт `comparative_market` отсутствует в
   каталоге). После фикса 409 `d763350` остались: `finalize` не отправлял
   `acknowledged_findings` → 422 при warnings; любой 409/412 финализации
   ошибочно считался конфликтом версий; `vundefined` в версии методики.
4. **UI рабочего места:** фактически 9 вкладок другого состава (Документы,
   Факты, Аналоги, Черновик, Проверка, Отчёты, Задания), нет целевых «Объект
   оценки / Поиск аналогов / Выбранные аналоги / Сравнение / Методики /
   История». Таблица аналогов — 50 строк × 258 px (12 874 px), без фильтров,
   сортировки, пагинации, чекбоксов, массовых действий и «Завершить подбор»;
   «Оценка близости» выводила сырой JSON `components/weights`.
5. **Карточки объекта, фото, истории, поиска по локальной базе и карты не
   было.** В `ProjectComparables` приходит только снимок кандидата; полные
   данные (описание, `images[]`, `params/params2`, история версий/цен,
   актуальность) лежат в PG `ads_versions.raw`/`ads_actual_checks` и CH
   `listings_history`, но не отдавались. Поиск ограничен 12 base-фильтрами и
   `listings_history FINAL`: **7,35–9,38 с** на 14,9M (цель <2 с), карточка
   через CH — 1,77–2,07 с (цель <1 с), дубли-эвристика — 1,68 с при таймауте
   500 мс (всегда пусто). PostGIS содержит только 15 синтетических
   geo-reference строк; районы/улицы/метро/полигоны в нём не хранятся.
   Дополнительно (аудит данных): поиск ранжирует только **последние 2 000**
   объявлений (`candidateLimit=2000`), для Иркутска это 2 000 из 352 591
   (≈0,57 %); общего `total` нет. Явный `sort:["relevance"]` → 400;
   `subject.rooms` → 400 (хотя очередь аналогов его использует); `only_active`
   — no-op (в CH `is_active=1` у всех). `year_built`/`condition` пусты (0 %),
   rooms известны у 14,9 % current, walls — 8,2 %, metro — 55,9 % (в Иркутске
   это районы), district — 49,4 %. `sale` — все `offer` (подтверждённых
   продаж 0), `is_actual`: true 2,62 млн / false 0,39 млн / NULL 1,98 млн,
   проверок 8 638; `is_active` в CH — фикция.
6. **Воспроизводимость:** снимок входа и результат сохраняются
   (`calculations.request_input/result/input_hash`), но `steps`/`approaches`
   терялись при сохранении результата в core; `request_input` скрыт; два
   разных `input_hash` (core и valuation); `verify` не проброшен в core;
   результат `approved` неизменяем, но UI не помечал устаревшие расчёты
   (`is_stale` отсутствовал), хотя ревизия проекта растёт при каждом действии.
7. **Контракты/тесты:** OpenAPI `Comparable.status` знал только 3 статуса,
   `Calculation.status` — без `pending/failed`; интеграционный тест
   закреплял старую блокировку `DRAFT`; contract-тест требует синхронного
   обновления OpenAPI при каждом маршруте.
8. **Аудит рекомендаций:** независимые требования методик, завершение подбора
   без рассмотрения всех кандидатов, массовые операции, readiness,
   карточка/фото/история, расширенный поиск/объяснимость/сравнение, карта,
   аналитика, исправление ошибок и производительность — см. §9 (план) и
   итоговый отчёт итерации
   [`VALUATION_WORKFLOW_REWORK_REPORT_20261219.md`](VALUATION_WORKFLOW_REWORK_REPORT_20261219.md).

---

## 2. Модель состояний и где блокировался расчёт (baseline)

`DRAFT → EVIDENCE_REVIEW → COMPARABLE_REVIEW → CALCULATING →
CALCULATION_REVIEW → DRAFTING → VALIDATING → REPORT_REVIEW → FINALIZING →
FINALIZED → ARCHIVED` (домен `services/core/internal/domain/workflow.go`).

| Ситуация (baseline) | Что происходило | Оценка |
|---|---|---|
| `COMPARABLE_REVIEW`, 5 approved / 45 proposed | `DecideComparable` переводил в CALCULATING только при `proposed==0`; `requireApprovedComparables` тоже требовал `proposed==0` | Избыточное ограничение; блокирует работу |
| `cost`/`income` | `RequestCalculation` требовал approved evidence и approved comparables, хотя valuation их не использует | Избыточное ограничение; ломает методики |
| `combined`, `applied.comp=false` | требовались аналоги | Избыточное ограничение |
| `DRAFT`/`EVIDENCE_REVIEW` | расчёт запрещён (кроме comparative после ручного рассмотрения всех) | Не даёт запустить cost/income без аналогов |
| pending факты | `requireApprovedEvidence` блокировал любой расчёт, хотя evidence не входит в input | Избыточно для расчёта (важно для отчёта) |
| неизвестный `method_code` | default `comparative_market` (нет в каталоге), job уходил в retry/DLQ, расчёт навсегда pending | Дефект: нет валидации до job |
| `expected_revision` в ApproveCalculation | игнорировался (только If-Match) | Конкурентное утверждение устаревшего расчёта |
| `DecideComparable` | не проверял исходный статус; `rejected` не очищал `approved_at` | Непоследовательные статусы |
| `RequestCalculation` | не вызывал valuation validate, `overrides` не валидировал | Ошибки входа всплывали поздно |

**Рекомендованная минимальная адаптация (реализована в P0):** сохранить
диаграмму и переходы; разрешить расчёт из любого pre-calculation статуса,
проходя только разрешённые переходы цепочкой
`DRAFT→EVIDENCE_REVIEW→COMPARABLE_REVIEW→CALCULATING` **после** успешного
readiness; требования к фактам/аналогам сделать независимыми по методике;
добавить `selected/not_used/excluded`, «Завершить подбор» и массовые действия;
`evidence` — предупреждение, не блокер расчёта.

---

## 3. Требования методик и вход расчёта

### 3.1 Что реально требует valuation (v1, без изменений формул)

| Методика | Обязательные входы | Аналоги | Субъект-площадь |
|---|---|---|---|
| `comparative.real_estate.v1` | `subject_area_m2`; `comparable_rows[].price/area_m2` (≥1 строка) | **да**, ≥1 | да |
| `cost.real_estate.ncs.v1` | `cost.n`, `cost.m` (+ опц. `k_per/k_reg/k_zon/k_seis/k_f/zd/k_ind/vat_pct/rate_code`, `ncs.*`) | **нет** | нет |
| `income.real_estate.v1` | `income.area_m2`, `rent_per_m2_month`, `vacancy_pct`, `opex_pct`, `cap_rate_pct` | **нет** (rent_analogs — справочно) | нет |
| `combined.real_estate.v1` | `subject_area_m2`; `weights.comp/income/cost`; `applied.comp/income/cost`; при applied.* — соответствующие `comparable_rows`/`income`/`cost` | только при `applied.comp=true` (≥1) | да |

Методики версии 1 имеют `review_status=requires_expert_review`; формулы и
checksum’ы не менялись. Минимальное количество аналогов в методике явно не
задано (валидатор требует ≥1 строку для comparative) — поэтому workflow-минимум
`comparative: 1`, `combined: 1 при applied.comp`, `cost/income: 0`; это не
новое методологическое ограничение, а отражение существующего валидатора.

### 3.2 Дефекты входа/интерфейса (baseline)

- UI `RunCalculationModal` собирал только `method_code/method_version/
  expected_revision`; `overrides` не отправлялись. Полей `income.*`, `cost.*`,
  `weights.*`, `applied.*` не было. Дефолт — `combined` (первый в каталоге), для
  которого readiness=false; comparative при этом был готов.
- `valuationInput` всегда ставил `weight:"1"`; поправки брал только из
  `snapshot.adjustments` в форме map (`torg_pct`…), тогда как контракт
  предусматривает массив `[{code:"torg",percent:"-4.0"}]`; UI поправки не
  собирал.
- `buildCalculationInput` не включает evidence; `requireApprovedEvidence`
  проверял только отсутствие pending (наличие фактов не требовал).
- `comparables` в снимке входа — только `status='approved'`; proposed/selected
  корректно не участвуют, если не утверждены.
- В `valuationInput` не пробрасывались `comparable_rows` из overrides/веса
  строк; для воспроизводимости веса/поправки должны попадать в снимок
  (исправлено частично: weight из snapshot, adjustments map/array).

### 3.3 Готовность (readiness)

Единого серверного механизма не было. Реализовано: `POST
/api/v1/projects/{id}/readiness` — условия по статусу, методике, карточке
объекта, площади, фактам (не блокирует), параметрам методики, достаточности и
качеству аналогов; `missing_characteristics`, `data_errors`, `warnings`,
`next_actions`, `counts`; внешняя проверка входа через новый
`POST /internal/v1/validate` valuation (engine.Compute без сохранения, 422
`field_errors`); readiness используется перед окном расчёта и в
`RequestCalculation` (preflight, нельзя обойти прямым API-вызовом).

---

## 4. Аналоги: статусы, завершение подбора, массовые операции

- Baseline: `proposed/approved/rejected`; `DecideComparable` — только
  approved/rejected; отдельного завершения подбора и массовых действий нет;
  `PATCH` не проверял исходный статус; `rejected` не очищал `approved_at`;
  `approved` snapshot неизменяем (триггер `0004_invariants.sql`).
- Требуется: `proposed` (предложен системой), `selected` (выбран
  пользователем), `approved`, `rejected`, `not_used` (не использован при
  завершении), `excluded` (исключён из актуальной выборки); «Завершить
  подбор»; массовые approve/reject/select/unapprove/exclude/restore/not_used;
  выбор всех на странице/очистка (UI); повторное открытие подбора.
- Реализовано (P0): миграция `0009` (6 статусов, `selection_closed_at`,
  `selected_method_*`, `method_parameters`; снятие утверждения разрешено,
  снимок когда-либо утверждённого аналога неизменяем); `finish` переводит
  proposed/selected→not_used, проверяет min по методике, переводит проект в
  CALCULATING при отсутствии pending-фактов; `bulk` — до 500 id, одна ревизия,
  audit, проверка принадлежности tenant/project; `restore` возвращает
  excluded/rejected/not_used→proposed; повторный поиск/добавление/исключение
  работают в любом неархивном статусе; ревизия растёт → прежние расчёты
  помечаются `is_stale`.
- Остаётся: массовое «добавить в аналоги» из поиска (UI; последовательные
  from-object или новый batch-эндпоинт — см. отчёт итерации); ручные
  корректировки с историей (см. §9).

---

## 5. Воспроизводимость и результаты расчёта

- Уже было: `calculations`: `revision`, `method_code/version`,
  `input_hash`, `request_input` (jsonb, скрыт из API `json:"-"`), `result`,
  `warnings`, `job_id`, `status`, `approved_by/at`; approved неизменяем
  триггером; valuation хранит свой расчёт, шаги (`calculation_steps`) и
  `result_hash`; `verify` пересчитывает с тем же input_hash.
- Дефекты: `ApplyValuationCompleted` мержил только `detailed["result"]`, а
  `steps` лежат на верхнем уровне DTO → UI показывал «шаги отсутствуют»;
  `result.approaches` не сохранялся; два разных `input_hash`; `request_input`
  не отдавался; `ListCalculations` не помечал stale; ApproveCalculation
  игнорировал body `expected_revision`.
- Исправлено: `steps` и `components→approaches` сохраняются в `result`;
  `ListCalculations` отдаёт `is_stale`/`project_revision`; `RequestCalculation`
  сохраняет выбранную методику/параметры, фиксирует полный снимок
  (`request_input`) и method-aware требования; ApproveCalculation проверяет
  ревизию (как и раньше), требования по методике, неизменяемость; повторный
  расчёт создаёт новую запись, старые не перезаписываются.
- Остаётся: единый input_hash core/valuation; проксирование `verify`;
  экспонирование `request_input` для аудита (отдельный detail-endpoint);
  ручные корректировки с историей; полный отчёт по использованным аналогам в
  результате (часть данных уже в steps/components/request_input).

---

## 6. Frontend: карта и дефекты (baseline)

- Вкладки: Обзор, Документы, Факты, Аналоги, Расчёт, Черновик отчёта,
  Проверка, Отчёты, Задания + 10-шаговый степпер. Целевых вкладок нет;
  «Отчёт» раздроблен на три. (Адаптация: новые вкладки Объект оценки, Поиск
  аналогов, Выбранные аналоги, Сравнение, Методики, Расчёты, Отчёт (внутри —
  черновик/проверка/файлы), История (задания/расчёты/решения) + Обзор.)
- Аналоги: 50 тяжёлых строк, нет фильтров/сортировки/пагинации/выделения/
  массовых действий/«Завершить подбор»; близость печатается сырым JSON;
  мобильная таблица 16 048 px высотой; подтверждение по одному с причиной.
- Расчёт: нет параметров методик/overrides; readiness не вызывался; дефолт
  combined; stale не отображался; `superseded` можно «утвердить»; в
  результатах не хватало шагов.
- 409/422: после `d763350` 409 non-revision показывает русский detail +
  trace_id, revision_conflict — ConflictPanel; НО: finalize не слал
  `acknowledged_findings` → всегда 422 при warnings; любой 409/412 финализации
  показывался как ConflictPanel; ошибки `/checklist`/`/calculations` молча
  скрывались; бейдж `proposed`, `description` вместо `text`, стадия
  `comparables` — raw-значения; retry JobProgress не перезапускал опрос.
- Карточки/фото/истории/карты/сравнения/ручного поиска не было; в снимке
  аналога уже есть `listing_id`, `score`, `explanation`, `source_url`,
  `address`, `lat/lon?` (обычно нет координат у аналогов), `description` нет.

---

## 7. Данные, карточка, поиск, ранжирование, дубли, PostGIS, аналитика

### 7.1 Источники для карточки

- `ads_versions.raw` (PG): `title`, `description`, `images[{imgurl}]`,
  `params`, `params2`, `gk_params`, `coords`, `url`, `time`,
  `time_source_created/updated`, `person_type`; полные атрибуты категорий.
- PG `ads_listings`, `ads_actual_checks`, `ads_price_history`,
  `ads_version_extras`; CH `listings_history` (`description`, `attributes`,
  `source_url`, `published_at`, `is_active`), `listing_lifecycle`
  (`first/last_observed_at`, `price_changes`, `price_cuts`, `max_cut_pct`).
- Индексы PG: `ads_versions_listing_idx`, `ads_versions_provider_idx`,
  `ads_listings_city_idx` и др.; точечные запросы 0,07–0,21 мс. CH-запрос
  истории по listing/observation — 1,77–2,07 с (FINAL, 27 колонок), поэтому
  карточка должна быть **PG-only** для p95 <1 с (CH-атрибуты — опционально с
  коротким таймаутом).
- Фото: только URL из `raw.images[].imgurl`; не скачивать/не проксировать;
  при недоступности — placeholder; `photo_policy` в ответе. Персональные
  данные (`phone_*`) не отдавать.

### 7.2 Поиск и ранжирование

- Существующий `search`: 12 фильтров, `ScoreObservation` (geo .35, area .25,
  type .20, recency .20, rooms .12; нормализация на доступные веса), объяснение
  компонентов, keyset-курсор, candidates=2000 (×10 ключей).
- Замеры 14,9M: поиск **7,35–9,38 с**; ключевой CH-запрос 4,68 с (FINAL,
  408/408 parts). Цель p95<2 с не выполнялась. Рекомендация: быстрый путь по
  `listings_latest` (4,85M) для базовых фильтров/score/карты; extended-
  фильтры — fallback на history с честной пометкой; total — count по latest
  или lower_bound.
- Чего не хватало по §7: район, улица/адрес, метро, bbox/область, цена/м²,
  отклонение цены, история/снижение цены, жилая/кухня/участок, этаж/этажность,
  тип дома, стены, год, состояние/ремонт, новостройка/вторичка, назначение,
  коммуникации, даты публикации/обновления/первого/последнего наблюдения,
  источник, актуальность, тип автора, фото, координаты, полнота, дубли,
  min similarity, аномалии. Часть полей есть в CH-колонках/attributes; часть
  (фото, person_type, история цены) — только в PG/вычисляемо.
- Score: добавить категорийно-зависимые веса, компоненты floors/year/building/
  condition/completeness, «нет данных» не должно повышать score; объяснение
  всех критериев §9.4; score — не доказательство пригодности.
  Baseline-v2: без subject score = 0,9996 (type+recency); комнаты не входили в
  контрактный enum explanation; отсутствие данных перераспределяло веса.

### 7.3 Дубли

- Внутри источника версии одного listing_id — это история; межплощадочные
  дубли: эвристика по `address_hash`/координатам/площади/комнатам/цене;
  существующий индексный запрос по `ads_listings_city_idx` для Усть-Илимска
  занял 1,68 с при таймауте 500 мс → эвристика всегда пуста. Нужен быстрый
  индексный/координатный предфильтр либо честный warning; исходные записи не
  удаляются; выбирать один объект из группы — решение оценщика.

### 7.4 PostGIS / карта

- В PostGIS только 15 синтетических строк `geo_reference` (районы/улицы/
  метро/полигоны отсутствуют); наблюдения в PostGIS не хранятся. Реальные
  geo-id и справочники требуют отдельного импорта; на текущих данных карта —
  схематичная H3/координатная визуализация, радиус/bbox считаются по lat/lon
  (PostGIS `ST_DWithin` возможен только для справочника).
  `analytics/v2/geo` (H3+bbox) — 2,09 с; радиуса/полигона/точек там нет.
- Карта: серверная H3-агрегация по фильтрам, лимит точек, bbox/zoom, субъект
  и утверждённые аналоги отдельным цветом — реализовано/в работе (см. отчёт).

### 7.5 Аналитика

- v2-аналитика уже даёт медианы/квартили/наблюдения/динамику/районную
  статистику (только RUB; смешение типов/сделок/единиц запрещено; цены —
  предложения). Интеграция в карточку/аналоги: запрос overview по сегменту
  объекта (property_type+deal+region/city/district) и положение цены объекта
  в распределении P10–P90; осторожно с неполным backfill (предупреждения).
  Полная интеграция в UI — P4 (частично через `/market/analytics/v2/*`).
  Замеры v2: meta 2,37 с; overview 2,16 с; liquidity 1,90 с; geo 2,09 с;
  overview+area-band 7,67 с; quality 6,32 с; витрины отстают от live ~2 ч,
  point-in-time `as_of` нет.

---

## 8. Безопасность и контракты

- Tenant isolation: все comparable/calculation операции должны проверять
  tenant/project (реализовано в новых bulk/finish/from-object/object
  endpoints); объект карточки — общие ADS scope; персональные поля не
  отдаются; внешние description выводятся как текст (React escaping, без
  dangerouslySetInnerHTML).
- Идемпотентность: bulk/finish/from-object стоит дополнить `Idempotency-Key`
  (сейчас защита — expected_revision; повторный finish идемпотентен по
  смыслу); PATCH approve/reject не проверял исходный статус — исправлено
  очищением approved_at у rejected; snapshot immutable для когда-либо
  утверждённых.
- Контракты: обновлены core OpenAPI (readiness/method/finish/bulk/from-object/
  objects/search-map; статусы аналогов; is_stale/project_revision;
  calculation statuses), market internal (object card/search/map), valuation
  internal (validate). Contract-тесты зелёные.
- Ограничения: объект карточки отдаёт URL фото (доступность на источнике не
  гарантируется); `is_active` CH — фикция, актуальность только по PG
  `ads_actual_checks`/`ads_listings`; 210M не проверялись.

---

## 9. Приоритеты, план и что реализовано

| Приоритет | Задачи | Статус в итерации 18–19.12.2026 |
|---|---|---|
| **P0** | Аудит; независимые требования методик; readiness; finish selection; массовые операции; method params/overrides; 409/422; расчёт без аналогов для cost/income; state machine | **Реализовано** (backend `aa98372`+; UI Methods/Calculation/Comparables) |
| **P1** | Полная карточка (фото/история/характеристики/дубли); расширенный поиск; ручной поиск; пагинация/сортировка; массовые действия; stale | **Реализовано** (карточка, поиск, фильтры, карта — см. отчёт) |
| **P2** | Объяснимое ранжирование (категорийные веса, §9.4), сравнение, режимы карточек/таблицы | **Реализовано** (score v3, explanation, ProjectCompare, режимы) |
| **P3** | Карта/H3, пространственный поиск/bbox/радиус, дубли | **Частично**: H3 map endpoint + UI, bbox/радиус; PostGIS-справочники отсутствуют; дубли — быстрая эвристика/ограничения |
| **P4** | Интеграция аналитики в карточку/сравнение, нагрузочные тесты, 210M | **Частично**: API v2 доступен; в карточку/сравнение не встроен полностью; 210M не загружены; замеры на 14,9M |

**Что осталось / ограничения:** см. §12 итогового отчёта
[`VALUATION_WORKFLOW_REWORK_REPORT_20261219.md`](VALUATION_WORKFLOW_REWORK_REPORT_20261219.md)
(актуальность, 210M, PostGIS-справочники, ручные корректировки с историей,
единый input_hash, verify-прокси, полная интеграция аналитики, нагрузочные
тесты на 210M, внешние фото).

---

## 10. Артефакты и воспроизведение

- `docs/audit/workflow/{backend,frontend,search-data}-audit.md`;
- `docs/screenshots/workflow-audit/` — 38 скриншотов baseline-UI;
- `.cache/audit-wf/` — SQL-скрипты, JSON-дампы, benchmark-скрипты, замеры;
- сервер: `ssh home`, read-only скрипты `sql-readonly*.sh`, замеры
  `bench_*.json` (в `.cache/audit-wf/`).

*Аудит выполнен независимыми субагентами (backend, frontend, search/data) под
руководством lead; расхождения и in-flight изменения отмечены в приложениях.*
