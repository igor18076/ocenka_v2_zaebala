# Итоговый отчёт по 22 пунктам ТЗ: переработка процесса оценки и подбора аналогов (18–19.12.2026)

**Стенд:** `http://192.168.0.28:8080`, сервер `home`. **Срез сервера:** 18.12.2026 16:12 UTC
(19.12.2026, Иркутск). **Задеплоенный коммит:** `e29e951` (`6b2a5f4` + `a3781d7` + `e29e951`);
документация и этот отчёт — следующим docs-коммитом (SHA — в `PROGRESS.md`/истории `main`).
**Пользовательский проект** `1a0f793e-9c44-4eff-8581-a6f9149511c8` (PRJ-58E68093, участок 300 м²,
Иркутск) **не изменён**: `COMPARABLE_REVIEW`, r13, 5 `approved` / 45 `proposed` / 0 расчётов.
**Режим:** API smoke — на временных проектах; UI-проверки и замеры read-only; UI-мутации
поиска/сравнения/карточки — только route-mock (0 реальных). `.cache/` не коммитится и указан как
локальный журнал воспроизведения.

**Связанные документы:** [аудит](VALUATION_WORKFLOW_AUDIT.md) и приложения
[backend](workflow/backend-audit.md), [frontend](workflow/frontend-audit.md),
[search/data](workflow/search-data-audit.md); [руководство пользователя](../guides/VALUATION_WORKFLOW_USER_GUIDE.md);
[ANALOG_SEARCH.md](../architecture/ANALOG_SEARCH.md); [VALUATION_METHODS.md](../architecture/VALUATION_METHODS.md);
[MARKET_DATA_PLATFORM.md](../architecture/MARKET_DATA_PLATFORM.md); [CORE_SERVICE.md](../architecture/CORE_SERVICE.md) §18;
13 скриншотов — [`workflow-rework/`](../screenshots/workflow-rework/), 38 baseline — [`workflow-audit/`](../screenshots/workflow-audit/).

## 1. Резюме

Итерация снимает главный блокер аудита: расчёт больше не требует вручную рассмотреть все 45
предложенных аналогов и не требует аналогов/фактов для методик, которые их не используют.
Добавлены серверная готовность, независимые требования 4 методик, «Завершить подбор», массовые
операции, формы cost/income/combined, объяснимый поиск и карта, полная карточка объекта,
сравнение, 9 вкладок и постоянная шапка.

**Вердикты:** 16 — **Выполнено**, 6 — **Частично** (пп. 8, 10, 13, 17, 20, 21), 0 — **Не проверено**
целиком. Внутри выполненных пунктов отдельно отмечены непроверенные под-аспекты (живой UI-ввод
cost/income/combined, Firefox/Safari, 210M, photo CDN).

| № | Пункт | Вердикт | Ключевое доказательство |
|---:|---|---|---|
| 1 | Аудит процесса/статусов | Выполнено | `VALUATION_WORKFLOW_AUDIT.md` + 3 приложения; 38 baseline-скриншотов |
| 2 | Независимые требования методик | Выполнено | `requirements-v1`: comparative ≥1; combined — `applied.comp`; cost/income — 0; evidence не блокирует |
| 3 | Серверная готовность | Выполнено | `POST readiness` + valuation `/validate`; 8 условий; preflight в `RequestCalculation` |
| 4 | «Завершить подбор» | Выполнено | `comparables/finish`: proposed 1→`not_used`, `moved_to=CALCULATING`, ready=true |
| 5 | Массовые операции | Выполнено | 7 действий, ≤500 id, одна ревизия, tenant/ownership, audit |
| 6 | 409/422/ошибки | Выполнено | русский detail; ConflictPanel по revision; `acknowledged_findings`; 422 `field_errors` |
| 7 | Запуск cost/income/combined из UI | Выполнено | формы/overrides/NCS/readiness; cost/income — live API; live UI — ограничение |
| 8 | Воспроизводимость | Частично | снимки/steps/stale/immutable есть; `request_input` скрыт, hash не единый, verify не проксирован |
| 9 | Полная карточка объекта | Выполнено | галерея/lightbox/zoom, история/актуальность/дубли/действия; 224/224; 204 мс |
| 10 | Расширенный ручной поиск | Частично | 54 поля DTO; 8 групп не поддержаны (нет данных в CH) |
| 11 | Серверные фильтры/сортировка/пагинация/total/cursor | Выполнено | `history` без FINAL, cursor v2, exact total; глубина ≤2000 |
| 12 | Наборы фильтров, hash, reload, CSV, столбцы, авто-поиск | Выполнено | 109/109; 211 аналогов; CSV 21 строка; reload со стр. 2; localStorage |
| 13 | Массовые действия из поиска/добавление | Частично | from-object, bulk approve, overlay карты; batch-add нет, UI-мутации mock |
| 14 | Ранжирование `workflow-v1` | Выполнено | 10 критериев, веса, missing→0/coverage, min_score; старые снимки — baseline-v2 |
| 15 | Сравнение аналогов | Выполнено | 19 строк, отклонения, поправки/формула, «Почему предложен»; 154/154 |
| 16 | Карточный/табличный/картный режимы | Выполнено | `ProjectSearch`: cards/table/map; 109/109 |
| 17 | Карта H3/bbox/zoom | Частично | H3-агрегация, 79 ячеек, zoom/pan/bbox, approved overlay; реальных PostGIS-справочников нет |
| 18 | Дубли, история, актуальность | Выполнено | эвристика PG 150 мс, история/цены/проверки; CH `is_active` — фикция, sale — все `offer` |
| 19 | 9 вкладок + шапка | Выполнено | 9 вкладок, шапка, обёртки, legacy-маршруты; UI smoke 0 5xx; legacy 63/63 |
| 20 | Интеграция аналитики | Частично | v2 API работает; в карточку/сравнение не встроена (P4); замеры 2–7 с |
| 21 | Производительность/нагрузка | Частично | search 0,5–1,2 с типично; card p95 138 мс; 210M и устойчивая нагрузка не тестировались |
| 22 | Документация/контракты/деплой/данные | Выполнено | отчёты/OpenAPI/гайд; 0009; 12/12 healthy; 14 832 515 версий; 3 smoke ARCHIVED |

## 2. 22 пункта ТЗ

### 1. Аудит процесса и статусов — **Выполнено**
Проведён аудит baseline (`d763350` + in-flight `3933bf5`): backend (state machine, требования, вход,
воспроизводимость, контракты), frontend (экраны, 409/422, stale, 38 скриншотов), search/data
(фильтры, score, карточка, дубли, PostGIS, аналитика, 14,9M). Зафиксированы 8 групп дефектов и план
P0–P4. **Где:** [VALUATION_WORKFLOW_AUDIT.md](VALUATION_WORKFLOW_AUDIT.md) (368 строк),
[backend-audit](workflow/backend-audit.md) (499 строк), [frontend-audit](workflow/frontend-audit.md),
[search-data-audit](workflow/search-data-audit.md), `docs/screenshots/workflow-audit/`.
**Подтверждение:** 18.12 23:12–23:45 UTC; чтение кода, read-only SQL PG/CH, Playwright без мутаций;
`.cache/audit-wf/`. **Ограничения:** аудит — срез baseline и план; итоговые факты — ниже и в
`ANALOG_SEARCH.md`; полный текст ТЗ передан в сжатом виде.

### 2. Независимые требования методик — **Выполнено**
`requirements-v1` отделён от формул: comparative — ≥1 approved + площадь; cost — `cost.n/m`, 0
аналогов; income — 5 параметров `income.*`, 0 аналогов; combined — `weights.*`/`applied.*`, ≥1
аналог только при `applied.comp=true`. Факты не входят во вход и не блокируют расчёт
(`facts_reviewed.blocking=false`); обязательны для отчёта/финализации. Нерассмотренные кандидаты не
блокируют и в расчёт не входят. Требования отдаются в `/api/v1/knowledge/methods`, применяются в
readiness/finish/bulk/RequestCalculation. **Где:** `store/valuation_methods.go`,
`valuation_readiness.go`, `handlers_workflow.go`, `handlers_pipeline.go`.
**Подтверждение:** Go `TestMethodRequirementsAreIndependent`, `TestMissingMethodParams`,
`TestValidateApproachesWithoutComparables`, `TestValidateCombinedStillRequiresComparablesWhenCompApplied`;
readiness пользовательского проекта comparative `ready=true` при 5 approved/45 proposed; P0 — 1
approved/1 proposed → расчёт; cost/income — без аналогов. **Ограничения:** comparative min=1 —
отражение валидатора valuation, не новая методика; v1 — `requires_expert_review`, формулы не менялись.

### 3. Серверная проверка готовности — **Выполнено**
`POST /api/v1/projects/{id}/readiness` (опц. method/version/parameters) → `ready`, `summary`,
`conditions[]`, `missing_characteristics[]`, `data_errors[]`, `warnings[]`, `next_actions[]`,
`counts`, `requirements`, `validation_performed/error`. 8 групп: `project_status`, `method`,
`object`, `subject_area` (comparative/combined), `facts_reviewed` (не блокирует),
`method_parameters`, `comparables_required`, `comparables_quality`. Core вызывает
`POST /internal/v1/validate` valuation (`Compute` без сохранения; 200+warnings/422 `field_errors`);
недоступность → `ready=false`, warning. **Preflight** в `RequestCalculation` до создания job:
409 `calculation_not_ready`/422 `calculation_invalid_input`; обойти UI нельзя. UI: `ProjectMethods`
(debounce 400 мс), шапка, окно расчёта — disabled с причиной. **Где:**
`handlers_workflow.go`, `handlers_pipeline.go`, `store/valuation_readiness.go`,
`valuation/internal/api/validate_test.go`, `ProjectMethods.jsx`, `ProjectCalculation.jsx`.
**Подтверждение:** `readiness-live.log` — comparative ready, cost missing `cost.n`, income missing
`income.*`; P0 readiness 21 мс/ready; methods 33/33 (B1–B4, C1–C2, D1–D3, F1–F4, F5b); valuation
validate — 7 API-тестов + engine. **Ограничения:** снимок на момент запроса, не резерв (защита —
`expected_revision`); при недоступности valuation — отказ.

### 4. «Завершить подбор» без ручного отклонения всех — **Выполнено**
`POST /projects/{id}/comparables/finish`: `proposed`/`selected` → `not_used` (история сохраняется),
`approved` остаются, `rejected`/`excluded` не трогаются; сначала min-check (409
`insufficient_comparables` без изменений); `selection_closed_at`; опц. сохранение методики/
параметров; один bump ревизии; аудит; переход в `CALCULATING` цепочкой разрешённых переходов, если
нет pending-фактов и статус pre-calculation; иначе остаётся и объясняет. Повторный finish
идемпотентен по смыслу (без изменений — без bump). **Повторное открытие:** отдельной кнопки нет;
`restore` (`excluded|rejected|not_used→proposed`), новое добавление из поиска/`from-object`
возвращают нерассмотренных, кнопка «Завершить подбор» снова активна; `selection_closed_at` — не
запрет. **Где:** `store/valuation_selection.go`, `handlers_workflow.go`, `ProjectComparables.jsx`.
**Подтверждение:** `.cache/e2e/p0-flow2.log` — 2 from-object, bulk approve 1, finish: proposed
1→not_used, approved 1, total 2, `moved_to=CALCULATING`, r7, ready=true; calc 202 → 2 100 000,
steps 7 → approve 200 → archive 200. Compare 154/154: 409 insufficient, 409 revision, успех 44
not_used/5 approved/1 excluded; reject→restore. **Ограничения:** при pending-фактах проект не
переходит; UI-сценарии finish — mock, live — P0 API.

### 5. Массовые операции — **Выполнено**
`POST /projects/{id}/comparables/bulk` (`expected_revision` обязателен): 7 действий — `approve`,
`reject`, `select`, `unapprove`, `exclude`, `restore`, `not_used`; 1–500 id; дедупликация; все id
принадлежат проекту/тенанту (иначе 422, без частичных изменений); одна транзакция, один bump,
аудит `comparables.bulk_<action>`; `skipped` для недопустимых/совпадающих; `counts` с
`required/min`. `unapprove`: approved→selected; `reject` очищает `approved_by/at`; снимок
когда-либо утверждённого неизменяем. UI: 7 вкладок статусов, поиск, чекбоксы, «Выбрать все на
странице»/«Очистить выбор», 7 кнопок, подтверждение с причиной, 409→перечитать. **Где:**
`valuation_selection.go` (`BulkDecideComparables`), `ProjectComparables.jsx`, `compare-utils.js`.
**Подтверждение:** Go `TestBulkTargetStatusTransitions`; compare 154/154 (7 кнопок; select-all 45;
reject 409→повтор→restore; select→5+1; approve→6; exclude→5+1 excluded); P0 bulk approve 1 → 200.
**Ограничения:** UI-массовые — route-mock; live API — approve (P0); `Idempotency-Key` не требуется.

### 6. Исправление 409/422/ошибок — **Выполнено**
`API.humanMessage/errorText` сохраняют русский `detail`; `ConflictPanel` — для `revision_conflict`
(и legacy `conflict`/`precondition_failed` с `revision_conflict` в `field_errors`); бизнес-409
(`insufficient_comparables`, `calculation_not_ready`, `project_archived` и др.) — обычный
`ProblemBanner` с текстом сервера. 422: `field_errors` → поля; показываются HTTP-код, `code`,
`trace_id`. `ProjectValidation` шлёт `acknowledged_findings` (уникальные warning-коды) и
комментарий; сервер требует все коды, иначе 422 `warnings_require_decision`
(`warning_not_acknowledged`). Revision-конфликты перечитывают проект и сохраняют ввод; stale —
баннер, approve disabled; «vundefined» устранён. **Где:** `api.js`, `forms.jsx`,
`ProjectValidation.jsx`, `ProjectMethods.jsx`, `ProjectCalculation.jsx`, `ProjectComparables.jsx`,
`ProjectSearch.jsx`, `object-card.jsx`, `review_flow.go`. **Подтверждение:** methods E1–E3, F5,
F5b, G3; compare bulk/finish 409; card 409/422/500 и повтор; `ProjectValidation.jsx` содержит
ack-логику. **Ограничения:** legacy-алиасы `conflict`/`precondition_failed` сохранены; отдельного
Playwright-прогона финализации с `acknowledged_findings` нет (код + серверная проверка).

### 7. Запуск cost/income/combined из UI — **Выполнено**
`ProjectMethods`: 4 карточки, требования, применимость, ограничения, `PUT /method` (сохраняет
`selected_method_code/version`, `method_parameters`, bump). Поля: **cost** — `n`, `m` (prefill из
площади), `k_per/k_reg/k_zon/k_seis/k_f`, `zd`, `k_ind`, `vat_pct=20`, `rate_code`; НЦС-таблицы
(`/knowledge/ncs/tables`; строк 52, 5 подборщиков коэффициентов; выбор строки → N/M/rate_code);
**income** — `area_m2` (prefill), ставка, vacancy, opex, cap_rate; **combined** — `applied.*`,
`weights.*` (0–100), условные поля. Окно расчёта: методика/версия, `overrides`, readiness-панель,
disabled с причиной; 422/409 не закрывают окно. Сервер мержит overrides, проверяет
readiness+validate, сохраняет снимок. **Где:** `valuation_methods.go`, `handlers_pipeline.go`,
`ProjectMethods.jsx`, `methods-common.js`, `ProjectCalculation.jsx`. **Подтверждение:** methods
33/33 (B1–B4: cost N=56 820, M=1 050, 52 строки; C1–C2 prefill 300; D1–D3 combined/applied; F1–F6
gate/422/409/202 с overrides); API smoke cost **34 200 000** (6 шагов), income **7 776 000** (3
шага); readiness-live без аналогов. **Ограничения:** живой запуск **из формы** — только
comparative (mock 202); cost/income — живой API smoke; combined — форма/readiness/mock, live
расчёт не запускался.

### 8. Воспроизводимость — **Частично**
`calculations.request_input` хранит полный снимок (project/revision, asset, approved-аналоги,
snapshot/adjustments/веса, методика/версия/параметры/`valuation_date`); `input_hash`; результат —
`value/currency/warnings/method`, `input_hash`, `result_hash`, **`steps`** (7/6/3) и
`intermediates`; `components` combined → `result.approaches`. `selected_method_*`/parameters
сохраняются; новые запуски создают новую запись; approved неизменяем. `GET calculations`:
`is_stale` (`revision != project.revision`), `project_revision`; UI «Устарел: r3→r4», approve
disabled. **Где:** `store/artifacts.go`, `results.go`, valuation methodology; UI
`ProjectCalculation.jsx`, `ProjectHistory.jsx`; `VALUATION_METHODS.md` §7–8.
**Подтверждение:** `p0-flow2.log` — steps 7, `inputHash 6a23c8…`, `resultHash 10c014…`; cost r3
→ r4 `is_stale=true`, income r4 actual; income утверждён 200; methods G1–G3, H1 (7 776 000,
intermediates без выдуманных шагов). **Ограничения:** (1) `request_input` скрыт (`json:"-"`), нет
detail-endpoint; (2) единый `input_hash` не введён — core-хеш снимка и valuation-хеш входа
различаются; (3) `verify` valuation в core не проксирован; (4) stale — по ревизии проекта, а не по
fingerprint входа; (5) `approaches` заполняются только при наличии `components` (combined); в
P0/API smoke `approaches=null` при сохранённых steps/intermediates.

### 9. Полная карточка объекта — **Выполнено**
Карточка по локальным данным (ADS API не вызывается; фото не скачиваются/не проксируются):
галерея (`raw.images[].imgurl`, N/M, стрелки, клавиатура, lazy, placeholder), **lightbox**
(zoom 1–3×, колесо, focus trap, Esc, возврат фокуса, мобильный fullscreen), описание с
«Показать полностью», характеристики по категории (земля: площадь/категория/разрешение/назначение/
коммуникации; прочие/доп. параметры; пустые — «нет данных»), история версий + SVG-график цены +
изменения, актуальность (confirmed/api_flag/unknown, проверки), дубли с переходом/назад,
действия (from-object → approve → unapprove → reject → restore → approve → exclude → restore),
«Добавить к сравнению» (localStorage), «Открыть источник» (`noopener noreferrer`), маскировка
контактов, текстовая безопасность, CSP `img-src https: http:`, fallback снимка и ошибки
404/409/422/500. **Где:** `services/market/internal/api/object_card.go`, `objectcard/**`,
`pgstore/**`; `GET /internal/v1/objects/{id}`, `POST /objects/batch` (≤50); core
`GET /projects/{id}/objects/{object_id}`, `POST /objects/batch`; UI `object-card.jsx`,
`object-card.css`. **Подтверждение:** Card **224/224** — реальный объект: 6 версий, 2 точки цены,
1 изменение, 5 фото, 1 проверка, 0 дублей; UI ready **204 мс**, GET **56 мс**; CSP-ошибок нет,
Youla-фото загрузилось; 8 действий и 3 дубля — mock; ошибки, мобильный 390, reduced-motion,
focus trap. `backend-live-check`: холодный GET 786 мс + warning дублей, далее 4–13 мс.
**Ограничения:** доступность CDN не гарантируется (placeholder); `year_built`/`condition` часто
пусты; дубли — эвристика; CH-обогащение только `include_ch=1` (150 мс); галереи фото объекта
оценки (asset) нет.

### 10. Расширенный ручной поиск — **Частично**
`POST /api/v1/market/search`; `SearchFilters` — **54 поля DTO** (2 алиаса: `street=address`,
`house_type=wall_material`): тип/сделка/регион/город/район/адрес/улица/метро/источник/валюта;
9 дат (`observed_*`, `as_of`, `published_*`, `first/last_observed_*`); цена, цена/м², отклонение
цены, общая/жилая/кухня, комнаты, этаж/этажность; стены, сегмент, изменения/снижение цены;
гео (`lat/lon/radius_m`, bbox); качество (`only_active`, `has_coords`, `area_valid`, `quality_min`,
`has_anomalies`, `min_score`). Tri-state bool, проверка диапазонов. UI: автофильтры из объекта,
«Расширенные фильтры» со скрытием неприменимых к категории полей, валидация, пустой результат,
сброс. **Не поддержано (нет данных CH):** `year_built` (0), `condition/repair` (0; «Ремонт» лишь
в тексте ~1 %), `purpose`, `communications`, `has_photos` (PG), `person_type` (PG),
`has_duplicates`, проектные статусы; `only_active` — no-op (`is_active=1` у всех). **Где:**
`services/market/internal/search/**`, `api/search.go`, `chstore/search.go`; полная таблица —
[ANALOG_SEARCH.md](../architecture/ANALOG_SEARCH.md) §2; UI `ProjectSearch.jsx`, `search-utils.js`.
**Подтверждение:** search 109/109 (land/apartment, source_code, min_score, пустой результат,
сброс); Go search tests; 211 аналогов; замеры расширенного 2 449/2 627 мс. **Ограничения:** часть
фильтров ТЗ не поддерживается; `metro` в Иркутске = район; валюта не конвертируется; покрытие
полей неполное; атрибутные/lifecycle-фильтры 1,3–3,0 с; глубина 2000.

### 11. Серверные фильтрация/сортировка/пагинация/total/cursor — **Выполнено**
Путь `history` без FINAL: key-скан (`observed_at/ingested_at/observation_id`, `candidateLimit×10`
= 20000), дедупликация, detail последней версии (`LIMIT 1 BY`) + внешний WHERE; атрибуты — только
для attribute-фильтров. `count=true` — параллельный `uniqExact`; при исчерпанном key-скане
`total=KeyListings` точно; при усечении без count — `total_is_lower_bound=true`; `truncated` при
>2000/20000. Сортировки: relevance/score_desc, observed_at, price, price_per_m2, area (asc/desc),
distance_asc. Cursor **v2**: base64url(JSON) с FilterHash (фильтры/sort/subject/веса), SnapshotMS,
last values, ObsID; чужой фильтр → 400; v1 отклоняется; OFFSET нет. **Где:** `ANALOG_SEARCH.md`
§1, §3; `search/**`, `chstore/search.go`, `api/search.go`, `ProjectSearch.jsx`.
**Подтверждение:** search 109/109: 211 exact total, 20/стр., 21–40 по курсору, «Назад» те же 20,
limit=50 → 50, сортировки и `aria-sort`, reload со стр. 2, сброс при смене сортировки;
`ANALOG_SEARCH.md` §6 (таблица). **Ограничения:** глубина ≤2000; сортировка не по score — среди
2000 свежих; `total` — raw-`uniqExact` (расхождение с FINAL ≤0,03 %); lifecycle — не time-travel;
радиус приближённый.

### 12. Наборы фильтров, URL/hash, reload, CSV, столбцы, авто-поиск — **Выполнено**
Авто-поиск от объекта (subject + тип/сделка/регион/город/площадь ±20 %); состояние в hash
(фильтры, сортировка, режим, страница, курсор, bbox, limit); `sessionStorage` — выбор/столбцы/
курсоры; `localStorage` `ocenka.search.sets.v1:<projectId>` — сохранённые наборы (сохранить/
применить/удалить, переживают reload); выбор столбцов; CSV текущей страницы (BOM, `;`, 1
заголовок + 20 строк, `observation_id/price/score/source_url`, без undefined/NaN); reload со
стр. 2 восстанавливает сортировку/страницу/курсор; «Сбросить»/«Вернуть параметры объекта».
**Где:** `ProjectSearch.jsx`, `search-utils.js`. **Подтверждение:** search 109/109: auto-фильтры
land/sale/Иркутск/240–360, 211 аналогов; CSV 21 строка/BOM; наборы после reload; reload стр. 2;
столбцы; select-all 20/сброс; 24 скриншота. **Ограничения:** наборы — только браузер
(localStorage), без сервера/шаринга; CSV — только текущая страница; hash через `replaceState` —
пошаговый browser Back не создаётся (внешний `hashchange` обрабатывается, отдельного теста
`history.back()` нет); выбор/столбцы — sessionStorage.

### 13. Массовые действия из поиска / добавление в аналоги — **Частично**
Карточка/таблица: «Добавить в аналоги» (одиночно) и «Добавить в аналоги (N)» — вызов
`POST /comparables/from-object`; сервер сам строит снимок из карточки market; статус `proposed`;
дубль → «уже в аналогах». Массовое добавление — **последовательный цикл** from-object, не
batch; при 404/405/501 — fallback на `POST /comparables` (проверен mock) с уведомлением.
«Утвердить» — PATCH/bulk на 1; массово — bulk; `/objects/batch` (≤50) — обогащение фото/статусом
`analog_status`, не добавление. Карта: клиент накладывает approved (5 маркеров) и selected;
subject — только с координатами; approved без координат — отдельно. **Где:**
`ProjectSearch.jsx` (`addComparableForEntry`, `bulkAdd`), `handlers_objects.go`, `object-card.jsx`.
**Подтверждение:** search run8 F (from-object, PATCH approve, 2 from-object, bulk approve, fallback
404→POST comparables) — все route-mock, 0 реальных мутаций; map approved=5; P0 live from-object
201 ×2, bulk approve 200; card mock 8 действий; `backend-live-check` batch 3 id 200/1071 мс.
**Ограничения:** серверного batch-add нет (N запросов, возможен частичный результат); UI-мутации
— mock (живые — API smoke); overlay клиентский; 45 proposed требуют выбора/пагинации.

### 14. Объяснимое ранжирование `workflow-v1` — **Выполнено**
`score = Σ weight_i·value_i`; 10 критериев: geo, area, rooms, type, floor, year, building,
condition, recency, completeness; 7 профилей весов по типу (Σ=1; таблица —
[ANALOG_SEARCH.md](../architecture/ANALOG_SEARCH.md) §4). Нет данных → `value=0`,
`available=false`, вес остаётся (`score ≤ coverage`; тест
`TestMissingDataNeverBeatsKnownMismatch`); неприменимые — `weight=0`. `coverage/missing`,
`weights` override в API (0–100, нормализация, входят в хеш), `min_score` (UI «Минимальное
сходство 0–1»). UI: «Из чего складывается сходство», «Почему предложен» (критерий/вес/вклад/
значение/детали), «Сходство — не пригодность». `year/condition` всегда `available=false` сейчас.
**Где:** `services/market/internal/search/**`, `ANALOG_SEARCH.md` §4, market OpenAPI,
`ProjectSearch.jsx`, `ProjectCompare.jsx`. **Подтверждение:** таблица и тесты весов/missing;
search run8 — `workflow-v1`, explanation; compare C3 — компоненты/детали/предупреждение;
`TestWeightProfilesAreCompleteAndSumToOne`. **Ограничения:** старые approved-снимки пользователя
хранят `baseline-v2` (UI показывает как есть); редактора `weights` в UI нет (только API);
`year/condition` без данных снижают максимум; глубина 2000; score — не пригодность.

### 15. Сравнение аналогов — **Выполнено**
`ProjectCompare`: объект + approved (+selected по переключателю), **19 строк**: площадь, комнаты,
этаж, этажность, тип, стены, год, состояние, цена, цена/м², расстояние, сходство 0–100, статус,
4 поправки, сумма, скорр. цена/м². Отклонения абс./отн., подсветка; «нет данных» вместо 0;
поправки «не задана» → 0 % с пояснением; формула `(Цена/Площадь)×(1+Σ/100)` — предварительно,
без весов/округления valuation. «Почему предложен» (компоненты/веса/вклад/детали/missing,
предупреждение). Сортировка, чипы колонок, «Выбрать все», пустое состояние; действия
«Утвердить»/«Исключить» из таблицы; fallback-карточка; `cmp_ids`/localStorage. **Где:**
`ProjectCompare.jsx`, `compare-utils.js` (`buildComparisonRows`), `ProjectComparables.jsx`.
**Подтверждение:** compare **154/154** read-only (5 approved/45 proposed): 19 строк
(`missing=[]`), отклонения, «нет данных», 5 колонок, сортировки, чипы, 5 «Почему предложен»,
`cmp_ids`/localStorage/pinned, fallback, approve/exclude (mock), мобильный 390; живой
`compare-live.log` — 2 186 мс. **Ограничения:** действия — mock (живой approve — P0 API);
скорр. цена — предварительная; старые снимки — `baseline-v2`; аналитика не встроена.

### 16. Карточный/табличный/картный режимы — **Выполнено**
`ProjectSearch`: «Карточки» (по умолчанию, 20/стр.: цена, цена/м², площадь, сходство, why,
источник/дата, фото batch, статус/действия), «Таблица» (20 строк, caption, `th scope`,
`aria-sort`, сортировка, столбцы, чекбоксы, select-all, CSV), «Карта» (H3+маркеры, п. 17). Режим
в hash; мобильный 390 — карточки в колонку, таблица/карта скроллятся внутри. **Подтверждение:**
search 109/109 (карточки 20; table/sort/pagination; map; mobile без overflow); скриншоты
`search.png`, `search-table.png`, `search-map.png`; 24 — `.cache/wf-search/shots/`.
**Ограничения:** 20/страница, глубина 2000; карта схематичная; фото — при наличии.

### 17. Интерактивная карта H3/bbox/zoom — **Частично**
`POST /internal/v1/search/map` → core `/api/v1/market/search/map`: filters/zoom/bbox/limit
(default 500, max 2000); обязателен гео-скоуп; H3 resolution по zoom (<=5→4, 6–7→5, 8→6, 9→7,
10–11→8, >=12→9; clamp 4..13); дедуп по listing_id, count, median/p25/p75, `total`, `total_cells`,
`truncated`, `bounds`, snapshot; без FINAL. UI: SVG-схема (подпись «не карта улиц»), zoom/pan,
клик по ячейке, drag-bbox → «Искать в этой области», сброс bbox, статистика, fallback 404 на
точки search, маркеры approved/selected/subject; approved overlay клиентский; UI limit 600.
**Подтверждение:** search run8 E (109/109, deployed assets as-is): 79 ячеек r8 (zoom 10), zoom 12 → r9,
pan/bbox, клик, drag-bbox с кластером → map 79/211 → «Искать в этой области» → непустая таблица,
404→fallback→восстановление; approved=5; subject без координат не рисуется; `perf.json` (00:28 UTC)
map median **1 248 мс** (n=6), click→cells 1 393 мс, zoom 1 327 мс; `backend-live-check` map 1601 мс/84
ячейки/19031; `ANALOG_SEARCH.md` §6 (0,25–1,5 с типично; до 2,2 с с `market_segment` 24м; до ~6 с
без периода). **Ограничения:** PostGIS `geo_reference` — только **15 синтетических строк**; реальных
справочников районов/улиц/метро/полигонов нет; наблюдения в PostGIS не хранятся; карта — H3/bbox,
не геоподложка; радиус приближённый (H3-диск+bbox; точное расстояние — Go); медианы без IQR;
limit — ячейки, `truncated` — крупнейшие; тяжёлые фильтры медленнее.

### 18. Дубли, история, актуальность — **Выполнено**
Эвристика дублей: тот же город/тип/сделка; пул 8 exact-area (скан ≤40) + по 4 ближайших площади
ниже/выше (±max(3 м², 10 %)); цена-близость; сильный признак — нормализованный/похожий адрес
(Jaccard/containment ≥0,75 с тем же номером) или координаты ≤100 м; без адреса/гео — не дубль;
≤10, self исключён; **150 мс**; таймаут → `[]` + warning; записи не удаляются. История: PG
`ads_versions`, `ads_price_history`, `changes`, `ads_actual_checks`; lifecycle — first/last,
price_changes/cuts. Актуальность: `confirmed_active|confirmed_inactive` (проверки) vs
`api_flag_active|api_flag_inactive|unknown`; отсутствие проверки ≠ снятие; CH `is_active=1` у всех
не используется как подтверждение; `only_active` no-op. Дисклеймеры: «Не подтверждённая продажа»,
«Исчезновение ≠ продажа», `photo_policy`, `meta.disclaimer`. **Где:** `object_card.go`,
`objectcard/**`, `pgstore/**`; market OpenAPI; `object-card.jsx`. **Подтверждение:** card 224/224
— реальный объект 6 версий/2 точки цены/1 изменение/1 проверка/0 дублей (без warning); mock — 3
дубля, переход/назад, таймаут-warning; `6a4623e` — LIMIT 40, 8+4, p95 warm дублей <10 мс;
`backend-live-check` — 0 дублей + warning 150 мс. **Факты (срез аудита 18.12, ~14,9M):**
lifecycle 4,79M; 2 357 813 с ≥2 наблюдениями; 1 106 112 с изменениями; **763 784 со снижением**;
`is_actual` true 2,62M/false 0,39M/NULL 1,98M; проверок 8 638; все **398 637** sale/rent за
12.2026 — `offer`, подтверждённых продаж 0. **Ограничения:** дубли — эвристика, 150 мс может
не хватить (пусто+warning); нет `has_duplicates`; актуальность неполная; история не time-travel;
`year_built/condition` пусты; цифры снижений/оферт не пересчитывались на 14,83M.

### 19. 9 целевых вкладок + постоянная шапка — **Выполнено**
`ProjectTabs`: Обзор, Объект оценки, Поиск аналогов, Выбранные аналоги, Сравнение, Методики,
Расчёты, Отчёт, История. `ProjectWorkspaceStatus` над вкладками: этап, подготовка (чек-лист
done/total/%), аналоги (утверждено/всего/не рассмотрено), методика+v, готовность,
предупреждения, расчёт (итог/статус/устар.). Только серверные данные; при сбое запроса «—».
Обёртки: «Объект оценки» — Характеристики/Документы/Факты; «Отчёт» — Черновик отчёта/Проверка/
Файлы отчёта; «История» — Фоновые задания/Расчёты/Решения и согласования. Legacy-маршруты:
`documents`, `evidence`, `draft`, `validation`, `jobs` (и `/reports` → обёртка); подвкладки
обёрток — локальные. `a3781d7`: этаж/этажность и комнатность в карточках кандидатов; мобильные
чипы 44 px; legacy UX **63/63**. **Где:** `layout.jsx`, `workspace-status.jsx`,
`ProjectScreen.jsx`, `ProjectObject.jsx`, `ProjectReport.jsx`, `ProjectHistory.jsx`;
`workflow-rework/` — 13 скриншотов. **Подтверждение:** `ui-smoke3.log` — 9 вкладок, 0 5xx, 2×403
`/members` (pre-existing, appraiser); compare/methods проверяют вкладки; `wf-ux-final2.log` —
63/63. **Ограничения:** legacy-вкладки не в панели (только URL); `/members` 403; подвкладки
обёрток без отдельных URL.

### 20. Интеграция аналитики — **Частично**
Аналитика v2 доступна отдельным разделом/API: `/api/v1/market/analytics/v2/{meta,overview,trends,
compare,geo,liquidity,quality,export}`, витрины `listings_latest`, `analytics_monthly_v2`,
`analytics_monthly_counts_v2`, `analytics_current_v2`, `listing_lifecycle` (см.
[MARKET_DATA_PLATFORM.md](../architecture/MARKET_DATA_PLATFORM.md) §«Аналитика рынка v2» и
[ANALYTICS_REWORK_REPORT_20261218.md](ANALYTICS_REWORK_REPORT_20261218.md)). В итерации legacy
`/analytics` получил guard: атрибутные фильтры → 400 с указанием `/search` или `/search/map`
(раньше 3,7–4,3 с/500); v2 не затронута. **Не сделано:** встройка аналитики в карточку/сравнение
(положение цены в P10–P90, медианы сегмента) — P4. Карта/search используют свои H3-медианы, не
v2. **Замеры v2 (аудит 18.12):** meta 2,37 с; overview 2,16; liquidity 1,90; geo 2,09;
overview+area-band 7,67; quality 6,32; витрины отстают ~2 ч, `as_of` нет. **Где:**
`analytics_v2.go`, витрины 0017–0021, core-прокси, отдельный UI аналитики; в `ProjectSearch/
ProjectCompare/object-card.jsx` вызовов `/analytics/v2` нет. **Подтверждение:** audit §7.5,
`ANALOG_SEARCH.md` §8, `analytics_probe*.log`, поиск по коду. **Ограничения:** почему
«Частично» — интеграция отсутствует; 2–7 с; 210M не загружены.

### 21. Производительность и нагрузочные тесты — **Частично**
**Search** (N=7, live; полная таблица — `ANALOG_SEARCH.md` §6): Msk apt sale 24м count=true —
**656/698 мс** (p50/p95); count=false — 603/679; Irk apt sale — 688/763; Irk land — 1 115/1 134;
Msk price+area — 488/722; radius 3км — 631/702; sort price_asc — 694/1 067; Irk extended —
**2 449/2 627**; map Msk — 246/274; map Irk land — 1 208/1 246. **До/после:** baseline
7,35–9,38 с; до `b495e8b` — 1,43–4,14 с; финально типично **0,5–1,2 с** (p95 0,7–1,5),
расширенный 2,45/2,63 (`slow=true`); карта 0,25–1,5 с, с `market_segment` 24м до 2,2 с, без
периода до ~6 с. **Контрольный повтор 00:28 UTC** (`wf-search/perf.json`): auto-search median
**1 205 мс** (n=6, 1 167–1 619; 211 total, 20 items); map median **1 248 мс** (n=6, 1 127–1 306;
79 ячеек, 211 total, `truncated=false`); UI boot→счётчик median 3 933 мс (3 552–4 238, n=3);
карта→ячейки 1 393 мс; zoom 1 327 мс. Предыдущий повтор 16:16 UTC: 1 205 / 1 214 / 3 030 /
1 402 мс соответственно.
**Карточка:** in-container 20 свежих — **p50 39 мс / p95 138 мс / max 143 мс** (тёплые,
`6a4623e`/`391d204`); UI ready 204 мс, GET 56 мс; холодный live GET 786 мс, далее 4–13 мс; батч 50
холодный 3,4 с, прогретый 4–13 мс; p95 warm дублей <10 мс. Отдельной многоточечной p95-серии по
HTTP карточки нет. **Сравнение:** 2 186 мс. **Нагрузка/210M:** не проводились; 210M не загружены
(14 832 515 версий, 7,06 %); backfill **не останавливался**; замеры на ~14,7–14,8M; устойчивого
multi-user load-теста новых эндпоинтов нет. **Где:** `ANALOG_SEARCH.md` §6,
`bench_after_v2.json`, `wf-search/perf.json`, `.cache/objcard/measure_live2.sh`.
**Ограничения:** почему «Частично» — 210M/нагрузка не тестировались, расширенный 2,4–2,6 с,
глубина 2000, аналитика 2–7 с, нет Firefox/Safari.

### 22. Документация, контракты, деплой, данные — **Выполнено**
**Документы:** аудит + приложения; этот отчёт; `ANALOG_SEARCH.md`; `VALUATION_METHODS.md`
(validate §8/§10); `CORE_SERVICE.md` §18; руководство; `PROGRESS.md`, `TODO.md`,
`IMPLEMENTATION_STATUS.md`, `readme.md`; 13 скриншотов. **Контракты:** core — readiness,
method, finish, bulk, from-object, objects, objects/batch, search/map, `is_stale`/
`project_revision`, 6 статусов, `pending/failed`; market internal — search/map, objects/batch;
valuation — `/validate`; contract-тесты зелёные, `go test` 27 ok/0 FAIL. **Миграция 0009:**
`selected_method_*`, `method_parameters`, `selection_closed_at`, 6 статусов, неизменяемость
когда-либо утверждённого снимка; данные не удалялись. **Деплой/данные (16:12 UTC):**
`e29e951` = `6b2a5f4`+`a3781d7`+`e29e951`; 12/12 healthy; PG `ads_versions` **14 832 515**
(≈7,06 % от 210M); paused=false; heartbeat 16:12:11Z; scans 8/1/7, failed=0; диск 112G/466G (25 %).
Пользовательский проект не изменён (r13, 5/45/0). **3 smoke-проекта ARCHIVED** (не удалены):
`51baa626-…` (PRJ-EA0ADFF3, частичный P0, r7), `cd861bfd-…` (PRJ-EDB88395, полный P0,
2 100 000, r7), `f6255e9f-…` (PRJ-BE6BDA8C, cost/income, r4). UI smoke — 9 вкладок, 0 5xx, 2×403
`/members` (pre-existing); search 109/109, compare 154/154, methods 33/33, card 224/224, legacy
63/63 на финальном коде. Live-прогоны read-only/mock; `.cache` не коммитился. **Ограничения:**
docs-коммит ещё не создан (SHA — после него); backfill продолжается, цифры — срез 16:12 UTC;
210M не загружены; «сервер синхронизирован с финальным коммитом» — про код `e29e951`.

## 3. Сквозные проверки и факты

**P0 smoke** (`.cache/e2e/p0-flow2.log`, проект `cd861bfd-…`, в конце ARCHIVED r7): create
project 201 DRAFT r1 → asset 201 → method 200 r3 → 2 `from-object` 201 proposed → bulk approve 1
200 → finish 200 (`marked_not_used=1`, approved=1, total=2, `moved_to=CALCULATING`, r7,
ready=true) → readiness 200 (21 мс) → POST calc 202 → computed **2 100 000**, steps **7** →
approve 200 → archive 200. `inputHash 6a23c8…`, `resultHash 10c014…`.

**Cost/income smoke** (`.cache/e2e/cost-income-flow.log`, проект `f6255e9f-…`): cost
(`n=95000`, `m=300`, r3) → ready=true → 202 → computed **34 200 000**, steps **6**, approve 200;
income (`area=300`, rent=300, vacancy=10, opex=20, cap=10, r4) → ready=true → 202 → computed
**7 776 000**, steps **3**, approve 200; после r4: cost r3 `is_stale=true`, income r4
`is_stale=false`; archive 200.

**Пользовательский проект:** `1a0f793e-…`, `COMPARABLE_REVIEW`, r13, 5 approved/45 proposed/0
calculations; readiness comparative ready=true (required=1/min=1); compare read-only 154/154
подтверждает 50 аналогов и неизменность счётчиков.

**Тесты:** search **109/109** (run8, deployed assets as-is, 24 скриншота;
`.cache/wf-search/test-run8-deployed.log`); compare
**154/154** (31 скриншот); methods **33/33** (24); card **224/224** (14); legacy UX **63/63**;
UI smoke 9 вкладок, 0 5xx (2×403 `/members` pre-existing); check-syntax **46/46**; check-render
**ALL PASSED**; check-wiring **ALL PASSED**; `go build ./libs/... ./services/...` rc=0;
`go test` core/valuation/market/control — **27 ok, 0 FAIL** (`.cache/wf-final-gotests.log`);
contract-тесты зелёные. Playwright-прогоны — Chromium; 390 px.

**Сервер:** 12/12 healthy; backfill на 16:12 UTC — 14 832 515 версий (≈7,06 %), paused=false,
heartbeat 16:12:11Z, scans 8/1/7, failed=0, диск 25 %. Деплой `e29e951`; документация — следующим
коммитом.

## 4. Ограничения и что осталось

1. **210M** не загружены/не тестировались (14 832 515, 7,06 %); backfill не останавливался;
   нужны повторные замеры и нагрузочные тесты после 16/16.
2. **PostGIS:** 15 синтетических строк, реальных справочников нет; карта схематичная, радиус
   приближённый.
3. **Ручные корректировки с историей** не реализованы (поправки — из снимка).
4. **Единый `input_hash`, экспонирование `request_input`, прокси `verify`** — не сделаны.
5. **Аналитика v2** не встроена в карточку/сравнение; 2–7 с.
6. **Живые UI-мутации через форму** (cost/income/combined, approve/reject/exclude/finish в UI)
   не прогонялись Playwright-кликами по реальному backend: формы/readiness — Playwright,
   cost/income — live API smoke, comparative — mock; поиск/сравнение/карточка — route-mock.
7. **Firefox/Safari** не проверялись (Chromium + 390 px).
8. **Фото:** CDN-доступность не гарантируется; без прокси/скачивания; placeholder; контент/права
   не проверяются.
9. **CH `is_active` — фикция**, `only_active` no-op; актуальность — только PG, неполная.
10. **Глубина 2000**; сортировки не по score — среди 2000 свежих; расширенный 2,4–2,6 с
    (`slow=true`); тяжёлая карта до ~6 с без периода.
11. **Данные:** sale — все `offer` (398 637 на срез аудита), продаж 0; 763 784 снижений — по
    lifecycle на срез аудита, не пересчитывались на 14,83M.
12. **Старые снимки** — `baseline-v2`; пересчёт объяснений не выполнялся.
13. **Браузер:** saved sets — localStorage, CSV — текущая страница, пошаговый Back не создаётся
    (`replaceState`).
14. **Legacy-алиасы** `conflict`/`precondition_failed` и `comparative_market` сохранены.
15. **Docs-коммит** ещё не создан; SHA — после него. Backfill-цифры — срез 16:12 UTC.

## 5. Артефакты

**Коммиты:** `3933bf5`, `fd5876b`, `c6657b7`, `ab374fc`, `b495e8b`, `6a4623e`, `77a848f`,
`48af2cc`, `6b2a5f4`/`d5cffaa`, `a3781d7`, `e29e951` (подробности — `git log`; локальная ветка
`refactor/six-service-platform`, `origin/main` — зеркало задеплоенного кода).

**Коммитятся:** этот отчёт; [аудит](VALUATION_WORKFLOW_AUDIT.md) + `workflow/*`; [ANALOG_SEARCH.md](../architecture/ANALOG_SEARCH.md);
[VALUATION_METHODS.md](../architecture/VALUATION_METHODS.md); [MARKET_DATA_PLATFORM.md](../architecture/MARKET_DATA_PLATFORM.md);
[CORE_SERVICE.md](../architecture/CORE_SERVICE.md); [гайд](../guides/VALUATION_WORKFLOW_USER_GUIDE.md);
`PROGRESS.md`, `TODO.md`, `docs/IMPLEMENTATION_STATUS.md`, `readme.md`; `docs/screenshots/workflow-rework/`
(13 PNG) и `workflow-audit/` (38 PNG); OpenAPI core/market/valuation; миграция `0009`.

**Локально (`.cache`, не коммитится):** `.cache/e2e/{p0-flow2,cost-income-flow,card-live,compare-live,
backend-live-check,readiness-live,ui-smoke3}.log` + `pw-*.mjs`; `.cache/wf-search/{test-run8-deployed.log,
playwright-report.json,perf.json,shots/,export-sample.csv}`; `.cache/wf-compare/{run-local-final2.log,
playwright-report.json}`; `.cache/wf-methods/{run-local-final.log,playwright-methods-report.json}`;
`.cache/wf-card/{playwright-card-run.log,playwright-card-report.json}`; `.cache/wf-ux-final2.log`;
`.cache/wf-final-{gobuild,gotests}.log`, `wf-syntax2.log`, `wf-final-{render,wiring}.log`;
`.cache/wf-market-search/bench_after_v2.json`; `.cache/audit-wf/`; `.cache/objcard/measure_live2.sh`;
`.cache/server-final-state.sh`.

*Код, тесты и контракты в рамках задачи не изменялись; изменены только markdown-документы.
Финальный docs-коммит и SHA — за lead.*
