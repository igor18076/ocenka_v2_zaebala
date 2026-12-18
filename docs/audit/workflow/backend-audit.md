# Backend-аудит процесса оценки Ocenka (workflow, вход расчёта, аналоги, воспроизводимость, контракты)

**Срез:** baseline `d763350` («fix(calculation): показывать реальную причину 409 и версию методики из каталога», 2026-12-18 22:55 +08:00). Во время аудита, в 23:28:14, появился коммит `3933bf5` «feat(valuation-workflow): readiness, method requirements, finish selection, bulk ops (P0)» — он закоммитил параллельно разрабатывавшиеся изменения (см. Приложение B). Этот отчёт описывает **baseline `d763350`**; ссылки на строки в файлах, изменённых `3933bf5`, даны по `d763350`. Состояние после `3933bf5` — в Приложении B и в колонке «In-flight» списка задач.
**Время аудита:** 2026-12-18 23:19–23:32 +08 (Irkutsk).
**Метод:** только чтение кода и read-only SELECT на сервере `home` (лёгкие запросы, без backfill); рабочие файлы не изменялись. Тесты/сборка не запускались (read-only аудит).
**Важно о срезе:** после коммита `3933bf5` рабочее дерево чистое (кроме `TMP_OCENKA_SESSION_SUMMARY_20261218.md` и `docs/user-testing-20261218/`). На живом сервере на момент SQL-проверки (23:23–23:26) миграция `0009` ещё не была применена: CHECK по-прежнему допускает только 3 статуса аналогов. Коммит `3933bf5` и его тесты в этом аудите не запускались и детально не ревьюились — только точечные чтения для Приложения B.
**Ограничение:** полный текст нового ТЗ в моём контексте отсутствует — трактовка требований дана по перечню ключевых пунктов из задания (независимые требования методик, серверная готовность, завершение подбора без рассмотрения всех кандидатов, массовые операции, переоткрытие подбора, воспроизводимость, 409, P0). Всё, что не проверено кодом/БД, помечено «не проверено».

---

## 0. Краткое резюме

1. Процесс жёстко завязан на «рассмотреть **всех** кандидатов»: переход `COMPARABLE_REVIEW → CALCULATING` происходит только внутри `DecideComparable` при `approved > 0 && proposed == 0` (`comparables.go:198-213`), а `requireApprovedComparables` дополнительно требует `proposed == 0` (`projects.go:963-980`). На живом сервере это видно буквально: проект `PRJ-58E68093` стоит в `COMPARABLE_REVIEW` (r13, 5 approved / **45 proposed** / 0 rejected) и не может запустить расчёт.
2. Аналоги требуются **для всех** методик, включая `cost` и `income`, хотя valuation для них аналоги не читает; факты (`requireApprovedEvidence`) тоже блокируют расчёт, хотя `evidence` вообще не входит в снимок входа расчёта. Это главные избыточные ограничения.
3. Из UI сейчас нельзя запустить `income`, `cost`, `combined`: форма расчёта собирает только `method_code`/`method_version`/`expected_revision`, без `overrides`/`parameters` (`ProjectCalculation.jsx:423-444`), а эти методики требуют `income.*`, `cost.*`, `weights/applied`. В живых данных все 3 расчёта — `comparative.real_estate.v1` v1, `request_input.parameters = {}`.
4. `POST /projects/{id}/calculations` в baseline не проверяет `method_code`/`method_version` по каталогу, по умолчанию подставляет **несуществующий** код `comparative_market` (`artifacts.go:107-110`), а `overrides` не валидирует. Ошибка методики не даёт 4xx: worker уходит в retry/DLQ, расчёт навсегда `pending`, job — `queued` (`worker.go:138-144`).
5. Входа расчёта недостаточно для полноценного сравнительного подхода: `valuationInput` всегда ставит аналогам `weight: "1"` и не пропускает веса/`comparable_rows` из `overrides`; поправки берутся только из `snapshot.adjustments` в форме **map** (`torg_pct`…), тогда как в контракте пример — **массив** `{code, percent}`; UI поправки не собирает (`artifacts.go:813-881`; `core.v1.yaml:2488-2490`).
6. Результат расчёта в core не содержит `steps` и `approaches`: `ApplyValuationCompleted` мержит только `detailed["result"]`, а шаги valuation лежат на верхнем уровне `calculationDTO.steps` (`results.go:491-506`; `valuation/.../dto.go:32-48`). UI и контракт ждут `result.steps`/`result.approaches`; в живых `calculations.result` их нет — UI показывает «Сервер не вернул шаги расчёта», а `buildReportSnapshot` теряет шаги/подходы для отчёта.
7. В `calculations` есть два разных `input_hash`: `calculations.input_hash` (хеш полного core-снимка, включая `project.revision`) и `result.input_hash` (хеш входа valuation). Они не равны (live: `580f5137775b…` vs `fe689c75c410…`); событие `valuation.completed` с его `input_hash` не сверяется с ожидаемым. Явных `stale`/`is_actual` в API baseline нет; есть только `revision` и проверка `calc.Revision != project.Revision` при утверждении.
8. `ApproveCalculation` требует `expected_revision` в DTO (`ReviewDecisionInput.Validate`), но **не проверяет его** и не принимает `If-Match` (handlers_pipeline.go:196-207; artifacts.go:371-464). Защита только через `calc.Revision != project.Revision`.
9. Утверждение/отклонение аналога (`DecideComparable`) не проверяет исходный статус: отклонённый можно снова утвердить, утверждённый — отклонить (UI при этом разрешает «Утвердить» у rejected), `approved_by/at` при отклонении не очищаются. Триггер `0004` защищает только `snapshot` и `approved_at→NULL`.
10. 409-обработка во frontend уже исправлена в `d763350`: панель «Конфликт версий» только для `revision_conflict`/`conflict`, прочие 409 показывают серверный detail. Но тексты-подсказки в модалке расчёта всё ещё кодируют старое правило «рассмотрите всех оставшихся кандидатов» (`ProjectCalculation.jsx:461-467`) — после нового workflow их надо заменить данными readiness.
11. Контракты отстают от реализации: `Calculation.status` перечисляет лишь `computed/approved/superseded` (а БД/API допускают ещё `pending/failed`); `Comparable.status` — только 3 статуса; `result` описан с `approaches/steps`; новых маршрутов readiness/finish/bulk/object-card/method в baseline нет. Contract-тест `router_test.go:107-153` требует синхронного обновления OpenAPI при добавлении маршрутов.
12. Воспроизводимость частично обеспечена (полный `request_input`, `input_hash`, `method_code/version`, `result`, `result_hash` в valuation, снимок входа и шаги в valuation, verify-endpoint внутри valuation), но: шаги/подходы не доходят до core/UI/отчёта; verify не проброшен в core; таблицы НЦС не входят в checksum методики и не сохраняются в снимке расчёта; `request_input` скрыт из API (`json:"-"`).

---

## 1. Модель статусов, переходы и где блокируется расчёт

### 1.1 Статусы и разрешённые переходы

Источник: `services/core/internal/domain/workflow.go:11-46`, `76-101` (`Stage`).

| Статус | `Stage` | Разрешённые следующие (`workflow.go:34-46`) | Терминальный |
|---|---|---|---|
| `DRAFT` | draft | `EVIDENCE_REVIEW`, `ARCHIVED` | нет |
| `EVIDENCE_REVIEW` | evidence | `COMPARABLE_REVIEW`, `DRAFT`, `ARCHIVED` | нет |
| `COMPARABLE_REVIEW` | comparables | `CALCULATING`, `EVIDENCE_REVIEW`, `ARCHIVED` | нет |
| `CALCULATING` | calculation | `CALCULATION_REVIEW`, `COMPARABLE_REVIEW`, `ARCHIVED` | нет |
| `CALCULATION_REVIEW` | calculation | `DRAFTING`, `CALCULATING`, `ARCHIVED` | нет |
| `DRAFTING` | drafting | `VALIDATING`, `CALCULATION_REVIEW`, `ARCHIVED` | нет |
| `VALIDATING` | validation | `REPORT_REVIEW`, `DRAFTING`, `ARCHIVED` | нет |
| `REPORT_REVIEW` | report_review | `FINALIZING`, `DRAFTING`, `ARCHIVED` | нет |
| `FINALIZING` | finalizing | `FINALIZED`, `REPORT_REVIEW`, `ARCHIVED` | нет |
| `FINALIZED` | finalized | `ARCHIVED` | да |
| `ARCHIVED` | archived | — | да |

- Проверка перехода — `domain.CanTransition`/`CheckTransition` (`workflow.go:49-59, 114-125`); неизвестный статус → ошибка.
- `RequiresApprovedInputs` (`workflow.go:130-137`) **нигде не используется** (grep по `services/core` — только определение); это мёртвый код, который может ввести в заблуждение при чтении.
- `AllowedNext` отдаётся в `Project.allowed_next` (`projects.go` `scanProject`; см. также `domain.AllowedNext`).

### 1.2 Кто и когда переводит проект

| Действие | Переход | Где |
|---|---|---|
| Загрузка/извлечение документа, создание факта | `DRAFT → EVIDENCE_REVIEW` | `documents.go:113-114`, `evidence.go:151-152`, `results.go:237-240` |
| Решение по факту, когда `proposed+conflict == 0` | `EVIDENCE_REVIEW → COMPARABLE_REVIEW` | `evidence.go:359-374` |
| **Утверждение аналога**, если проект уже в `COMPARABLE_REVIEW` и `approved > 0 && proposed == 0` | `COMPARABLE_REVIEW → CALCULATING` | `comparables.go:198-213` |
| Запрос расчёта из `CALCULATING` | без смены | `artifacts.go:70-71` |
| Запрос расчёта из `CALCULATION_REVIEW` | `→ CALCULATING` (повтор) | `artifacts.go:72-76` |
| Запрос расчёта из `DRAFTING` | `→ CALCULATION_REVIEW → CALCULATING` | `artifacts.go:77-85` |
| `valuation.completed.v1` (успех) | `CALCULATING → CALCULATION_REVIEW` | `results.go:535-540` |
| Утверждение расчёта | `CALCULATION_REVIEW/DRAFTING → DRAFTING` | `artifacts.go:419-422, 450-453` |
| Запрос проверки | `DRAFTING/VALIDATING → VALIDATING` | `review_flow.go:145-148` |
| `validation.completed.v1` failed / passed | `VALIDATING → DRAFTING` / `VALIDATING → REPORT_REVIEW` | `results.go:696-709` |
| Утверждение текста (`CreateReview` draft approved) | `→ REPORT_REVIEW` | `review_flow.go:263-271` |
| Финализация | `REPORT_REVIEW → FINALIZING`; отклонение → `DRAFTING` | `review_flow.go:466-485` |
| `report.finalized.v1` ready/failed | `FINALIZING → FINALIZED` / `→ REPORT_REVIEW` | `results.go:805-819` |

`transitionLocked` (`projects.go:541-614`): проверяет диаграмму, делает условный `UPDATE ... WHERE status = from` (гонка → 409 `project_state_changed`), пишет audit, уведомление, outbox-событие `project.status_changed.v1`. **Ревизию проекта он не увеличивает** (возвращает текущую `revision`). `bumpRevision` (`projects.go:341-369`) увеличивает revision, пишет снимок в `project_revisions` и помечает `pending/computed` расчёты старых ревизий как `superseded` (`projects.go:360-367`); утверждённые расчёты не трогает.

### 1.3 Где именно `DRAFT` / `EVIDENCE_REVIEW` / `COMPARABLE_REVIEW` блокируют расчёт

| Проверка | Что требует | Код 409 | Где |
|---|---|---|---|
| Статус при запросе расчёта | только `CALCULATING`, `CALCULATION_REVIEW`, `DRAFTING`; из `DRAFT`/`EVIDENCE_REVIEW`/`COMPARABLE_REVIEW` — отказ | `invalid_project_status` | `artifacts.go:70-100` |
| `requireApprovedEvidence` | `evidence.review_status NOT IN ('proposed','conflict')`; наличие approved-фактов **не** требуется, но любой нерассмотренный факт блокирует | `evidence_not_approved` | `projects.go:946-959`; вызов `artifacts.go:101-103` |
| `requireApprovedComparables` | `count(approved) > 0` и `count(proposed) == 0` (rejected/approved не считаются pending) | `comparables_not_approved`, `comparables_not_reviewed` | `projects.go:963-980`; вызов `artifacts.go:104-106` |
| Автопереход из `COMPARABLE_REVIEW` | только при утверждении аналога и одновременно `approved>0 && proposed==0` | иначе статус не меняется | `comparables.go:198-213` |
| `ApproveCalculation` | повторно те же `requireApprovedEvidence` + `requireApprovedComparables`; статус только `CALCULATION_REVIEW`/`DRAFTING` | `evidence_not_approved`, `comparables_not_approved`, `comparables_not_reviewed`, `invalid_project_status` | `artifacts.go:413-422` |
| `checklist.go` (готовность к отчёту) | `approved>0 && proposed==0` для аналогов и `evidenceApproved>0 && evidencePending==0` — **для всех методик** | не 409, а `Done=false`/`ready_for_finalize=false` | `checklist.go:52-55, 78-84` |

### 1.4 Избыточные ограничения и дефекты state machine (baseline)

1. **«Все кандидаты рассмотрены».** `requireApprovedComparables` (`projects.go:975-978`) + автопереход (`comparables.go:207-212`) делают то, что просит убрать новый ТЗ. Живой пример: `PRJ-58E68093`, 45 proposed.
2. **Аналоги обязательны для cost/income/combined даже без сравнительного подхода.** `RequestCalculation` (`artifacts.go:104-106`), `ApproveCalculation` (`artifacts.go:416-418`), `checklist.go:81-83`. При этом `valuation` для `cost`/`income` `comparable_rows` не проверяет и не использует (`validate.go:139-224`), а `combined` требует их только при `applied.comp=true` (`compute_combined.go:30-47`).
3. **Факты блокируют расчёт, но не входят в него.** `requireApprovedEvidence` (`projects.go:946-959`); при этом `buildCalculationInput` (`artifacts.go:236-323`) вообще не читает `evidence`. Требование — чисто процессное; по новому ТЗ должно быть либо независимым, либо явно оговорённым.
4. **Карточка объекта обязательна для всех методик.** `buildCalculationInput` требует `primaryAsset` (`artifacts.go:239-245`) → 409 `asset_required`; valuation для `income`/`cost` asset не читает. Плюс `combined` требует `subject_area_m2 > 0` даже при `applied.comp=false` (`compute_combined.go:30-34, 167-174`), а берётся площадь только из `asset.area_m2`.
5. **Утверждение расчёта повторно проверяет входные гейты.** Если после расчёта пришёл новый `proposed`-кандидат или факт, уже готовый расчёт нельзя утвердить (`artifacts.go:413-418`), хотя снимок входа уже зафиксирован. Это прямо конфликтует с «завершить подбор без рассмотрения всех кандидатов», если после завершения подбора ещё прилетят результаты поиска.
6. **Автопереход «повисшего» проекта.** Если кандидаты были утверждены ещё в `EVIDENCE_REVIEW`/`DRAFT` (UI это не запрещает; `DecideComparable` не проверяет статус), то при переходе `EVIDENCE_REVIEW → COMPARABLE_REVIEW` автопереход уже некому сделать: следующее утверждение не нужно (все approved), а запустить расчёт из `COMPARABLE_REVIEW` нельзя (`artifacts.go:86-100`). Проект застревает до нового кандидата/отката статуса.
7. **`DecideComparable` без проверки исходного статуса.** `UPDATE ... WHERE id/tenant/project` без `status = 'proposed'` (`comparables.go:154-168`); approved→rejected и rejected→approved разрешены; `approved_by/at` при reject не очищаются; UI разрешает «Утвердить» у rejected (`ProjectComparables.jsx:166-196`). Триггер `0004` (`0004_invariants.sql:5-23`) защищает только `snapshot` и обнуление `approved_at`.
8. **Глобальная ревизия как единственный признак актуальности.** Любое решение по факту/аналогу вызывает `bumpRevision` (`evidence.go:345`, `comparables.go:100,184`, `results.go:391`), даже если расчётный вход не изменился. После этого утверждённый расчёт текущей ревизии перестаёт находиться `approvedCalculation` (`artifacts.go:741-745`), ломается цепочка draft→validation→finalize, а `ApproveCalculation` даёт `stale_calculation`. Для cost/income это особенно неоправданно.
9. **Утверждение расчёта не проверяет `expected_revision`.** DTO требует поле (`domain/validation.go:391-413`), handler его не передаёт в store (`handlers_pipeline.go:196-207`), а store сверяет только `calc.Revision != project.Revision` (`artifacts.go:401-405`). Если проект изменился без бампа ревизии (переходы статусов ревизию не бампают), проверка не сработает; `If-Match` для approve не читается вовсе.
10. **Нет запрета на несколько approved-расчётов одной ревизии.** `ApproveCalculation` не помечает старые approved как superseded и не проверяет `calc.Status == "approved"` (`artifacts.go:371-464`); `approvedCalculation` выбирает последний по `approved_at` (`artifacts.go:741-745`). Может быть полезно для истории, но нужно явное правило «какой approved актуален».

---

## 2. Вход расчёта и реальные требования методик

### 2.1 `CalculationRequest` DTO и handler (baseline)

`services/core/internal/store/artifacts.go:17-23`:

```go
type CalculationRequest struct {
    MethodCode       string         `json:"method_code,omitempty"`
    MethodVersion    int            `json:"method_version,omitempty"`
    ExpectedRevision *int           `json:"expected_revision,omitempty"`
    Overrides        map[string]any `json:"overrides,omitempty"`
}
```

- **`parameters` в DTO нет.** Есть только `overrides` (open object). Неизвестные поля отклоняются строгим декодером (`libs/go/httpx/httpx.go:137-159`, 400 `invalid_json`). `overrides` не валидируется ни по схеме, ни по диапазонам.
- `handleRequestCalculation` (`handlers_pipeline.go:150-183`) проверяет только `method_version < 0` (422 `invalid_field`), читает `If-Match` → `expected_revision`, вызывает `store.RequestCalculation`. Каталог методик не проверяется; `method_version` 0/отрицательное превращается в 1 в store (`artifacts.go:111-113`).
- **Баг:** пустой/пробельный `method_code` превращается в `"comparative_market"` (`artifacts.go:107-110`) — такого кода в каталоге valuation нет (`catalog.go:10-15`: `comparative.real_estate.v1`, `income.real_estate.v1`, `cost.real_estate.ncs.v1`, `combined.real_estate.v1`). `valuation` worker не найдёт методику и вернёт ошибку из `handle` (`worker.go:138-144`); сообщение уйдёт в retry/DLQ, расчёт останется `pending`, job — `queued`, никакого 4xx пользователь не получит. Этот же код стоит в примере контракта (`core.v1.yaml:2537`) и в интеграционном тесте (`tests/integration/core_test.go:544-550`, там он ожидает 409 по статусу DRAFT, поэтому дефект замаскирован).
- `expected_revision` из тела проверяется в store (`artifacts.go:63-66`); при `If-Match` конфликт ревизии конвертируется в 412 (`middleware.go:332-348`). UI шлёт `expected_revision` в теле и не шлёт `If-Match`, поэтому получает 409 `revision_conflict`.
- Ошибки валидации входа valuation обнаруживаются только асинхронно: `valuation.completed` со `status=failed` → `calculations.status='failed'` (`results.go:458-482`); проект **остаётся в `CALCULATING`** (перехода нет), но `RequestCalculation` из `CALCULATING` разрешён, так что retry возможен. Для cost/income это значит, что неверные диапазоны (`cap_rate > 100`, `opacity` и т.п.) можно узнать только после появления failed-расчёта.
- Синхронный `POST /internal/v1/calculations` в valuation (`valuation/api/handlers.go:94-165`) в основном потоке не используется: core создаёт job и публикует `valuation.requested.v1` (`artifacts.go:132-159`).

### 2.2 Как core собирает снимок и что реально уходит в valuation

`buildCalculationInput` (`artifacts.go:236-323`) → `domain.InputHash` → `calculations.request_input`; затем `valuationInput` (`artifacts.go:813-881`) делает плоский вход для valuation.

| Что | Источник в core | В `request_input` core | Уходит в valuation (`valuationInput`) |
|---|---|---|---|
| project `{id, code, title, revision}` | `projects` | да (`artifacts.go:250-255`) | нет (в хеш core входит, в valuation — нет) |
| asset (`kind, address, region, city, cadastral_no, floors, year_built, walls, condition, attributes, area_m2, lat, lon`) | `primaryAsset` | да (`artifacts.go:255,325-343`) | только `area_m2` → `subject_area_m2` (`815-819`) |
| valuation_date | `assignments.valuation_date` | да (`246-262`) | да (`820-824`) |
| assignment (`purpose, value_type, customer, restrictions, basis, valuation_date`) | `assignments` | да (`263-275`) | нет |
| method `{code, version}` | запрос/дефолт | да (`257`) | не в `Input`, а отдельными полями события (`worker.go:39-44`) |
| `parameters` (= `overrides`) | тело запроса | да (`258`), как есть | только ключи `weights`, `applied`, `income`, `cost`, `ncs` (`827-834`); остальное молча отбрасывается |
| comparables (`status='approved'`, `ORDER BY coalesce(rank,1e6), created_at`) | `comparable_snapshots` | да: `id, observation_id, source, source_url, observed_at, selection_reason, snapshot`, `adjustments`, `rank` (`277-321`) | строки: `id`, `source`, `price`/`area_m2`/`name` из `snapshot`, `weight:"1"` всегда, `adj_*` из `m["adjustments"]`-map (`835-879`) |
| evidence (факты) | `evidence` | **нет** | нет |
| NCS строки | — | только ссылки `ncs` в parameters | резолвятся в рантайме из встроенных таблиц (`compute_cost.go:56-157`) |

Существенные следствия:

- **Веса аналогов и поправки через API не задаются.** `valuationInput` жёстко пишет `"weight": "1"` (`artifacts.go:842`); `parameters.comparable_rows`/`comparable_weights` не пробрасываются (whitelist `827-834`). Поправки применяются только если в `snapshot` лежит объект `adjustments` с ключами `torg_pct/loc_pct/rep_pct/flr_pct` (`860-873`). В контракте пример — массив (`core.v1.yaml:2488-2490`), такой массив будет проигнорирован; ручная форма UI поправки не собирает (`ProjectComparables.jsx:527-543`), рыночные кандидаты их не содержат (`market/.../queue/comparables.go:63-89`). Итог: сравнительный расчёт в UI всегда равновесный и без поправок.
- **`income.rent_analogs` недостижимы из core**: их нет в whitelist `valuationInput`; справочная ставка по арендным аналогам в расчёт не попадёт (и в формулу не входит — `compute_income.go:72-89`).
- **`currency` всегда `"RUB"`** (`artifacts.go:814`), переопределить нельзя; valuation и так принимает только RUB (`validate.go:12-15`).
- **`subject_area_m2` только из `asset.area_m2`**; в `overrides` его передать нельзя (не в whitelist). Для combined он обязателен всегда (`compute_combined.go:30-34`).
- **Порядок аналогов** — по `rank`, nulls last, затем `created_at` (`artifacts.go:282`); `rank` не уникален (каждый поиск начинает с 1 — `results.go:346-349, 373-374`), но порядок детерминирован `created_at,id` в List (`comparables.go:45`); в `buildCalculationInput` третьего ключа `id` нет — при равенстве rank и created_at порядок теоретически нестабилен (низкий риск).
- **`selection_reason` и `rank` в valuation не уходят** (кроме `id/source`), для формулы они не нужны, но для отчёта используются из `request_input`.

### 2.3 Точная таблица требований методик (valuation, v1)

Источники: `services/valuation/internal/methodology/catalog.go`, `validate.go`, `compute_*.go`, `types.go`.

| Методика (code) | Обязательные поля (пути `methodology.Input`) | Условия/диапазоны | Мин. аналогов | Факты/аналоги нужны методике? | Overrides из core, реально работающие |
|---|---|---|---|---|---|
| **comparative** `comparative.real_estate.v1` | `subject_area_m2`; `comparable_rows` непустой; у каждой строки `price` и `area_m2` присутствуют | `subject_area_m2 > 0`; `price >= 0`, `area_m2 >= 0` (ноль проходит валидацию, затем строка исключается с warning; значение может стать 0); `weight >= 0` если задан; `currency=RUB`; `valuation_date` ISO если задано | **≥ 1 строка** в валидаторе (`validate.go:104-136`); «валидной» (>0) строки не гарантируется | аналоги — да (строки); факты — нет | `weights`/`applied` игнорируются методикой; веса строк задаются только `comparable_rows[].weight`, но core всегда шлёт `"1"`; поправки — только из `snapshot.adjustments` map; `subject_area_m2` — только из asset |
| **income** `income.real_estate.v1` | объект `income`: `income.area_m2`, `income.rent_per_m2_month`, `income.vacancy_pct`, `income.opex_pct`, `income.cap_rate_pct` | `area_m2 > 0`; `rent_per_m2_month >= 0`; `vacancy_pct 0..100`; `opex_pct 0..100`; `cap_rate_pct >= 0` (0 допустим → стоимость 0 + warning); каждый `rent_analogs[]`: `rent_per_m2_month >= 0`, `weight` обязателен | 0 | нет | `income` (все поля); `rent_analogs` из core не пробрасываются; `subject_area` не нужен |
| **cost** `cost.real_estate.ncs.v1` | объект `cost`: `cost.n`, `cost.m` | `n >= 0` (0 допустим); `m > 0`; `k_per,k_reg,k_zon,k_seis,k_f,k_ind` если заданы > 0; `zd >= 0`; `vat_pct 0..100` | 0 | нет | `cost` + `ncs` (ссылки на строки таблиц: `base_rate {code}`, `k_per/k_zon/k_reg/k_seis/k_f {region}`); `subject_area` не нужен |
| **combined** `combined.real_estate.v1` | `subject_area_m2`; `weights.comp`, `weights.income`, `weights.cost`; `applied.comp`, `applied.income`, `applied.cost` | `subject_area_m2 > 0` **всегда**, даже если `applied.comp=false`; веса 0..100; `applied.*` — явные bool (nil → ошибка); при `applied.comp` → валидация comparative; при `applied.income` → income; при `applied.cost` → cost; `ncs` учитывается только при cost; Σ весов не обязана быть 100 (нормируется); все `applied=false` или Σw=0 → 0 + warning | при `applied.comp=true` — ≥1 строка; иначе 0 | аналоги — только если `applied.comp`; факты — нет | `weights`, `applied`, `income`, `cost`, `ncs`; `applied` — bool или truthy-строка/число в core-requirements (в valuation строго bool/null — строка `"true"` даст ошибку unmarshal) |

Дополнительно:
- `valuation.ResolveVersion` (`engine.go:41-67`): `version==0` → активная v1; иначе требуется точное совпадение (`version != def.Version` → 422 `unsupported_method_version`). В каталоге только version 1 (`catalog.go:10-15`).
- Диапазоны/`required` проверяются в `validate*.go`, а не в `catalog.go`; `catalog.go` — документация+inputs для UI. `engine.Compute` при ошибке валидации возвращает `*Fault` (422/404); worker превращает в `valuation.completed status=failed` + `job.failed.v1` (`worker.go:167-188, 312-338`).
- Для comparative **нет требования ≥2/3 аналогов**; достаточно одной строки. При `price=0`/`area=0` валидатор пропускает, `computeComparative` исключает строку и может вернуть 0 с warning (`compute_comparative.go:36-54`). Требование «цена >0 и площадь >0» надо проверять в readiness/до расчёта, если оно есть в новом ТЗ.
- Тесты `validation_test.go` подтверждают эту семантику; `compute_combined.go:26-47` — условие валидации подходов.

### 2.4 Что собирает UI (контекст, baseline)

- `RunCalculationModal` (`ProjectCalculation.jsx:423-544`): поля только «Методика», «Версия методики», read-only «Ожидаемая ревизия». Payload: `{ method_code, expected_revision, method_version? }` (`435-436`). **`overrides` отсутствует; полей `income.*`, `cost.*`, `weights`, `applied`, `ncs` нет.**
- Каталог: `GET /knowledge/methods` → прокси в valuation `/internal/v1/methods` (`handlers_bff.go:201-205`); UI читает `active_version`/`versions[]` (`methodActiveVersion`, `ProjectCalculation.jsx:408-421`). Баг «vundefined» исправлен в `d763350` (раньше брало `method.version`).
- Следствие: из UI реально запускается только comparative (и то если сервер пропустит гейты), а cost/income/combined — нет. Живые данные: все 3 расчёта comparative v1; `parameters={}`.
- Ручное добавление аналога собирает `address, price, currency, area_m2, source, source_url, observed_at` (`ProjectComparables.jsx:527-543`); поправок/веса нет.

---

## 3. Проверки готовности и 409-коды

### 3.1 Что проверяется сейчас

- `requireApprovedEvidence` (`projects.go:946-959`): считает `evidence` со статусами `proposed/conflict`; `approved` не обязан существовать. Возвращает 409 `evidence_not_approved`.
- `requireApprovedComparables` (`projects.go:963-980`): `count(approved)` и `count(proposed)` по `comparable_snapshots`; требует `approved > 0` и `proposed == 0`. Возвращает 409 `comparables_not_approved` / `comparables_not_reviewed`.
- `invalid_project_status`: `RequestCalculation` (`artifacts.go:98-100`), `ApproveCalculation` (`artifacts.go:420-422`), `RequestValidation` (`review_flow.go:68-70`), `Finalize` (`review_flow.go:400-402`), `RequestDraft` (`artifacts.go:515-517`) и др.
- Отдельного **readiness**-эндпоинта в baseline нет. Есть только `GET /projects/{id}/checklist` (`handlers_checklist.go:10-24`, `checklist.go`), который считает «готовность к отчёту» и использует старые глобальные требования (аналоги>0 && proposed=0 для всех методик) — он не заменяет readiness расчёта и после нового workflow станет противоречить ему.
- Валидация «числовых» требований до создания job отсутствует (см. 2.1); статус 422 от core бывает только по `method_version < 0` и полям запроса.

### 3.2 409-коды на путях расчёта/утверждения (baseline)

| Код | Где возникает | Комментарий |
|---|---|---|
| `project_not_found` (404) | `artifacts.go:56-59, 379-382` | не 409, для полноты |
| `revision_conflict` (409; 412 при `If-Match`) | `artifacts.go:63-66`; `projects.go:326-333` | единственный «настоящий» конфликт версий |
| `invalid_project_status` | `artifacts.go:98-100`, `420-422` | workflow-отказ |
| `project_archived` | `artifacts.go:67-69` | |
| `evidence_not_approved` | `projects.go:954-957`; `artifacts.go:101-103, 413-415` | |
| `comparables_not_approved` | `projects.go:972-974`; `artifacts.go:104-106, 416-418` | |
| `comparables_not_reviewed` | `projects.go:975-978` | ключевой блокер нового ТЗ |
| `asset_required` | `artifacts.go:241-243` | из `buildCalculationInput` |
| `project_state_changed` | `projects.go:569-571` | гонка статуса внутри перехода |
| `invalid_transition` | `projects.go:548-551` | если путь перехода не разрешён диаграммой |
| `stale_calculation` | `artifacts.go:401-405` | `calc.Revision != project.Revision` при утверждении |
| `calculation_not_approvable` | `artifacts.go:406-409` | status `superseded`/`failed` |
| `calculation_not_ready` | `artifacts.go:410-412` | status `pending` |
| `calculation_immutable` | `artifacts.go:427-431` | триггер `0004_invariants.sql:46-66` |
| `calculation_not_found` (404) | `artifacts.go:389-397` | |
| `idempotency_key_reuse` / `idempotency_in_progress` | `store.go:394-399` | общий middleware, не специфично расчёту |

Асинхронные ошибки (не 409): неизвестная методика/версия → job уходит в retry/DLQ, `calculations` остаётся `pending` (см. 2.1); ошибка входа методики → `valuation.completed status=failed` → `calculations.status='failed'`, `error_code`, job failed (`results.go:458-482`), проект остаётся `CALCULATING`.

### 3.3 Как frontend трактует 409 (актуально на HEAD d763350)

- `Forms.applyServerError` (`components/forms.jsx:155-178`): панель «Конфликт версий» (`conflict: true`) только если `code` ∈ `revision_conflict|conflict` или есть field error с `revision_conflict`; иначе — обычный `ProblemBanner` с серверным текстом. Тексты-подсказки для `DRAFT`/`EVIDENCE_REVIEW`/`COMPARABLE_REVIEW` по-прежнему жёстко зашиты в `ProjectCalculation.jsx:461-467` («рассмотрите всех оставшихся кандидатов») — это надо убрать/заменить readiness.
- `API.humanMessage` (`api.js:504-531`): сначала `CODE_MESSAGES` по `error.code`; русский `detail` для не-revision 409/412 не подменяется общим «Конфликт версий»; `errorText` добавляет `detail`. Проверка «409 → conflict» из старого дефекта закрыта коммитом `d763350` (diff: `forms.jsx`, `api.js`, `ProjectCalculation.jsx`, `artifacts.go`).
- Остаточные риски на frontend: `ProjectComparables` использует `P.StatusPill kind='evidence'` и словарь `REVIEW_STATUS` только с `proposed/approved/rejected` (`util.js:51-63`); новые `selected/not_used/excluded` будут показаны без человекочитаемой метки. `CALC_STATUS` не содержит `pending` и `failed` (`util.js:88-89`) — статусы реальных расчётов отобразятся сырым кодом/без тона. Это вне backend-скоупа, но важно для приёмки.
- `handleRequestCalculation` возвращает 202 `{job_id,status,calculation_id}` (`handlers_pipeline.go:180-182`); успешный job → `onSuccess` перезагружает список расчётов и показывает шаги (`ProjectCalculation.jsx:249-260`); при failed job UI вызывает reload; причина доступна в job.error_code/error_detail через `/jobs/{id}` (не проверено в UI-прогоне).

---

## 4. `comparable_snapshots`: схема, запись, выбор, tenant/revision/audit

### 4.1 Схема и ограничения (baseline, применено на живом сервере)

`services/core/migrations/0001_init.sql:233-264`; триггеры `0004_invariants.sql:5-23, 25-43`.

| Поле | Тип/ограничение | Назначение |
|---|---|---|
| `id` | uuid PK; UNIQUE `(tenant_id, id)` | |
| `tenant_id`, `project_id` | NOT NULL; FK `(tenant_id, project_id) → projects` ON DELETE RESTRICT | tenant isolation + RLS (`0002_rls.sql`) |
| `status` | text NOT NULL DEFAULT `proposed`; **CHECK IN (`proposed`,`approved`,`rejected`)** | новых статусов нет |
| `rank` | int, CHECK NULL или ≥0 | порядок; не уникален |
| `score` | numeric(6,4), CHECK 0..1 | близость |
| `score_explanation` | jsonb | объяснение |
| `observation_id` | text | UNIQUE partial `(project_id, observation_id) WHERE NOT NULL` |
| `source`, `source_url`, `observed_at` | | метаданные |
| `snapshot` | jsonb NOT NULL | снимок цены/площади/адреса/…; неизменяем после `approved` (триггер) |
| `selection_reason` | text NOT NULL DEFAULT '' | пишется при approve/reject |
| `search_id` | uuid | заполняется при `ApplyComparablesFound` |
| `approved_by`, `approved_at` | uuid, timestamptz | заполняются только при approve; при reject не очищаются |
| `created_by`, `created_at`, `updated_at` | | `updated_at` — триггер `touch_updated_at` |

Индексы: `comparable_tenant_project_idx (tenant_id, project_id, status, rank, created_at)`; partial unique `comparable_project_observation_key (project_id, observation_id)`; `(tenant_id,id)`. Живой `psql` подтвердил CHECK (`proposed/approved/rejected`) и триггеры `comparable_snapshot_immutable`, `comparable_snapshots_touch_updated_at`; **0009 на момент проверки не применена**.

Триггер `core_comparable_snapshot_immutable()` (`0004_invariants.sql:5-23`): запрещает менять `snapshot` при `OLD.status='approved'` и обнулять `approved_at` при `OLD.approved_at IS NOT NULL`. Это НЕ делает approved-строку полностью неизменяемой: `status`, `selection_reason`, `rank`, `score` и т.п. менять можно; approved→rejected с сохранением `approved_at` проходит (в этом случае `approved_at` остаётся, что вводит в заблуждение).

### 4.2 Как создаются и меняются кандидаты

| Действие | Кто/где | Что делает | Revision/audit |
|---|---|---|---|
| Поиск | `Store.SearchComparables` (`comparables.go:227-319`) | требует права `comparable.write`, блокирует только `ARCHIVED`; требует asset и `asset.area_m2`; дефолт `filters.deal_type='sale'`; создаёт job `comparables.search` с `input_revision=project.Revision`, payload `comparables.search.requested.v1`; НЕ бампает revision | job, audit `comparable.search.requested` (`301-308`) |
| Получение результатов | `ApplyComparablesFound` (`results.go:331-413`) | `applyResult`: если `job.InputRevision < project.Revision` → job failed `stale_revision`, кандидаты **не сохраняются** (`results.go:88-106`); иначе вставляет `status='proposed'`, `rank` с 1, `score/explanation`, `snapshot = весь candidate`, `search_id=job.ID`, `created_by=job.CreatedBy`; `ON CONFLICT (project_id,observation_id) DO NOTHING` (`375-382`) | `bumpRevisionEvent` один раз, если `created>0` (`390-394`); audit `comparables.found` (`399-406`) |
| Ручное добавление | `CreateComparable` (`comparables.go:62-118`) | `WithProject` (lock project), проверка только `ARCHIVED`; `status='proposed'`; `rank=max+1`; `source` из snapshot или `manual`; уникальность `observation_id` → 409 `comparable_duplicate` | `bumpRevision` (`100`); audit `comparable.created` (`103-110`) |
| Решение | `DecideComparable` (`comparables.go:120-224`) | `InTenant` + `lockProject`; `expected_revision` (body/If-Match) → `revision_conflict`; только `ARCHIVED` запрещён; `approved` → `status='approved', approved_by, approved_at=now(), selection_reason=COALESCE(...)`; иначе → `status='rejected', selection_reason=COALESCE(...)`; **нет проверки исходного статуса и допустимости перехода**; `bumpRevision`; audit `comparable.approved/rejected`; **автопереход** в `CALCULATING` при `approved>0 && proposed==0` и статусе `COMPARABLE_REVIEW` | `184-197`, `198-213` |

- Finish/selection metadata в baseline **отсутствует**: нет `selection_closed_at/by`, нет `decided_by/at` для всех решений, нет причины исключения, нет bulk-id. Есть только `approved_by/at` и общий `selection_reason`. В in-flight миграция добавляет `projects.selection_closed_at` (и `selected_method_code/version`, `method_parameters`), но отдельных `decided_by/at` нет.
- **Гонки и revision:** `DecideComparable`/`CreateComparable`/`SearchComparables` берут `lockProject` (`FOR UPDATE`) внутри tenant-транзакции; `expected_revision` проверяется под этим локом; `bumpRevision` инкрементит ревизию. Для bulk/finish нужно то же: один лок проекта, одна проверка `expected_revision`, один `bumpRevision` на операцию, tenant-фильтр в каждом UPDATE, audit одной записью (список id/статусов/счётчики). RLS + явные `WHERE tenant_id=$1 AND project_id=$2` обязательны (у core настроено `pgdb.Tenant` в `InTenant`, `store.go:67-70`).
- **Потеря результатов поиска:** любой `bumpRevision` (включая approve/reject аналогов и решения по фактам) делает `job.InputRevision < project.Revision` → `ApplyComparablesFound` отклоняет результат как stale (`results.go:88-106`). Т.е. запустили поиск → утвердили один аналог → пришедшие результаты поиска пропали. Для нового workflow с массовыми операциями/переоткрытием это надо чинить (не привязывать применённый поиск к общей ревизии либо применять результат с обновлением `search_id`, а не отбрасывать).
- `approved`-аналоги, уже существующие в БД (20 шт. на живом сервере), должны продолжать учитываться при вводе `selected`; иначе после 0009 расчёты «потеряют» аналоги.

### 4.3 Что нужно для `selected` / `not_used` / `excluded` и «Завершить подбор»

Минимальная семантика (с сохранением обратной совместимости):

- `proposed` — кандидат ещё не рассмотрен;
- `selected` — выбран для расчёта (новый канонический статус; `approved` — legacy-эквивалент);
- `not_used` — рассмотрен, но не выбран (в расчёт не входит, завершению не мешает);
- `excluded` — исключён (не прошёл критерии/нецелесообразен); legacy `rejected` — эквивалент;
- расчёт использует `status IN ('selected','approved')`; `proposed` больше **не** блокирует; `not_used/excluded/rejected` не входят;
- при завершении подбора оставшиеся `proposed` можно атомарно перевести в `not_used` (в одном UPDATE) — тогда состояние чистое и `proposed=0` после finish; это не «рассмотрение», а фиксация «не использован»;
- миграция forward-only: расширить CHECK; существующие `approved` можно оставить (и считать selected) или перевести в `selected` с audit; `rejected` → `excluded`/оставить. Триггер неизменяемости снимка расширить на «когда-либо approved/selected» (`approved_at IS NOT NULL OR OLD.status IN ('approved','selected')`), не запрещая снятие выбора;
- добавить метаданные решения: `decided_by`, `decided_at`, `decision_reason` (или использовать `approved_by/at` только для selected, а для остальных — новые поля); `approved_at` не должен оставаться у not_used/excluded;
- `FinishSelection`: одна транзакция: `lockProject`; `expected_revision`; проверить метод-зависимую готовность (для comparative/combined c applied.comp — ≥1 selected с валидными price/area; для cost/income — не требуется); перевести `proposed → not_used`; выставить `selection_closed_at=now()` (+ by); `bumpRevision`; audit `comparables.selection_finished`; перейти в `CALCULATING` (или разрешить расчёт из `COMPARABLE_REVIEW` при закрытом подборе); идемпотентность: повторный finish при уже закрытом подборе — вернуть текущее состояние 200 (или 409, зафиксировать в контракте); `Idem` header для защиты от дублей;
- `ReopenSelection`: разрешить из `CALCULATING`/`CALCULATION_REVIEW` (и, возможно, `DRAFTING` до финализации); очистить `selection_closed_at`; `bumpRevision`; `CALCULATING → COMPARABLE_REVIEW` (диаграмма это разрешает; из `CALCULATION_REVIEW` — через `CALCULATING`); audit `comparables.selection_reopened`; старые расчёты становятся неактуальными; после `FINALIZED`/`ARCHIVED` запретить; выбор `selected` при этом сохраняется, пользователь меняет его и снова завершает подбор;
- `DecideComparable`/bulk в закрытом подборе — 409 `selection_closed` (кроме явного reopen); после finish нельзя менять выбор «на лету»;
- readiness должен учитывать `selection_closed_at` и новые статусы.

### 4.4 Требуемые инварианты для новых операций

1. **Tenant isolation:** `InTenant` + `WHERE tenant_id=$1 AND project_id=$2`; для bulk — `id = ANY($3::uuid[])` и сверка числа затронутых строк с числом валидных id; RLS остаётся вторым слоем.
2. **Revision:** одна проверка `expected_revision`/`If-Match` под `lockProject`, один `bumpRevision` на успешную логическую операцию; никаких бампов при ошибке/частичном применении (транзакция откатывается).
3. **Audit:** одна запись на операцию (`actor`, `project`, `action`, `target`, `result`, `request_id`, `ip`, metadata: ids, from/to статусы, counts, revision, reason); отдельно фиксировать отказы (`result=denied`) как это уже делают `WithProject`/`DecideComparable`.
4. **События:** `transitionLocked` уже шлёт `project.status_changed.v1`; для bulk/finish/reopen — при изменении статуса он покроет; если статус не меняется (bulk selection без finish), имеет смысл отдельное событие/уведомление (или хотя бы audit). Контракт `messages.v1.schema.json` для новых payload обновить.
5. **Проверка допустимых переходов:** `proposed → selected/not_used/excluded`; `selected ↔ not_used/excluded` только при открытом подборе; `excluded ↔ selected` — по решению (в in-flight bulk есть `restore`); никогда не менять `snapshot` после первого утверждения/выбора.

---

## 5. Воспроизводимость расчётов

### 5.1 Что уже сохраняется (baseline)

| Данные | Где | Примечание |
|---|---|---|
| `revision`, `method_code`, `method_version`, `input_hash`, `request_input`, `result`, `warnings`, `status`, `error_code`, `job_id`, `created_by`, `approved_by/at`, `calculation_id` (id расчёта в valuation), `created_at` | `calculations` (`0001_init.sql:267-295`; `models.go:155-174`) | `request_input` и `warnings` в JSON-модели помечены `json:"-"` (`models.go:165,167`) → **не отдаются** в `GET /calculations` (API возвращает `result.warnings`, но не снимок входа). `calculation_id` отдаётся (внешний id для verify). |
| Полный снимок входа | `calculations.request_input`: `project, asset, valuation_date, assignment, method, parameters, comparables[{...snapshot, adjustments}]` | В живой БД 3 расчёта: `request_input` keys = `asset, assignment, comparables, method, parameters, project, valuation_date`; `parameters={}`; `comparables` = 3 элемента. |
| Хеш входа | `calculations.input_hash` = sha256 канонического **core-снимка** (`domain/hash.go:27-36`, `artifacts.go:118-121`), включая `project.revision` и весь assignment/asset | Не равен хешу входа valuation (см. 5.3). |
| Результат | `calculations.result`: value, currency, warnings, method_code/version, input_hash (valuation), approach, intermediates, display_legacy, rounding, rows_used/excluded, weighted_price_per_m2, value_per_m2, result_hash | **Нет `steps`, `approaches`**; для combined были бы `components`, но не `approaches`. Живые ключи подтверждены SQL. |
| Снимок входа и расчёт valuation | `ocenka_valuation.input_snapshots` (payload канонического `Input`, `input_hash`), `calculations` (`result`, `input_hash`, `status`, `method_code/version`, `error_code`, `duration_ms`, `created_at`), `calculation_steps` (code/formula/inputs/output/unit) | `migrations/0002_input_snapshots.sql`, `0003_calculations.sql`; idempotency `(tenant, method_code, method_version, input_hash)` (`pg.go:188-209`). |
| Версия/контрольная сумма методики | `method_versions.spec`, `checksum = sha256(Spec)` (`catalog.go:93-99`; `store/catalog.go`) | В `calculations` не копируется; NCS-таблицы в checksum **не входят** (см. 5.4). |
| Проверка воспроизводимости | `POST /internal/v1/calculations/verify {calculation_id}` (`valuation/api/handlers.go:183-271`; `valuation.v1.yaml:127-156` baseline) | Пересчитывает из сохранённого `Input`, сверяет `result_hash`, `value`, `value_per_m2`, `weight_sum`, `components`, `steps`; возвращает `match` и `differences`. **В core не проброшен и в UI недоступен**; результат сверки не сохраняется. |

### 5.2 Состояние и актуальность (stale/actual)

- Явных полей `stale`, `is_actual`, `actual_revision`, `stale_reason` в baseline **нет** (`models.go:155-174`; `core.v1.yaml:2511-2548`).
- `calculations.revision` — ревизия, для которой считали; `projects.revision` — текущая. При утверждении: `calc.Revision != project.Revision` → 409 `stale_calculation` (`artifacts.go:401-405`).
- `bumpRevision` помечает `pending/computed` старых ревизий как `superseded` (`projects.go:360-367`), но **approved старой ревизии остаётся approved**; `approvedCalculation` ищет только `revision = project.Revision AND status='approved'` (`artifacts.go:741-745`), поэтому после любого бампа draft/validation/finalize скажут `calculation_not_approved`.
- UI показывает `selected.revision` и `project.revision` рядом (`ProjectCalculation.jsx:227-229, 289-296`), но не сравнивает и не помечает устаревший расчёт; статус `superseded` показывается как «Устарел» (`util.js:88-89`), но approved-старый-ревизии остаётся «Утверждён» без пометки.
- `calculation.revision` vs `project.revision` — единственный существующий критерий; он **слишком грубый** (любое изменение evidence/comparable/asset/assignment повышает ревизию, даже если вход расчёта не изменился) и **не покрывает** изменения, не бампающие ревизию (переходы статусов, смена selection_closed_at в in-flight пока не ясно). Для нового ТЗ нужен:
  - вычисляемый `is_actual`: `status='approved' && revision==project.revision` **плюс** совпадение актуального ожидаемого входа (хеш `valuationInput`/выбранных аналогов/методики/параметров) с сохранённым;
  - `stale_reason` (revision_changed / method_changed / params_changed / comparables_changed / selection_reopened);
  - явная кнопка «Пересчитать» → `RequestCalculation` (сейчас повторный расчёт возможен только из `CALCULATING`/`CALCULATION_REVIEW`/`DRAFTING`; после `FINALIZED` нужен новый статус/ревизия — не проверено, как задумано в новом ТЗ);
  - список расчётов с `is_actual` и `is_latest`, чтобы UI не путал история/актуальный.

### 5.3 Два разных `input_hash` — live-подтверждённый дефект

- Core: `domain.InputHash(input)` по полному `request_input` (`artifacts.go:118-121`, `domain/hash.go:27-36`), включая `project.revision`, assignment, snapshot-ы, параметры, method. В `calculations.input_hash` попадает он.
- Valuation: `methodology.InputHash(req.Input)` по типизированному `Input` (`worker.go:146-149`, `methodology/hash.go:16-30`); method/version в хеш не входят. Он приходит в `valuation.completed.input_hash`, кладётся в `result["input_hash"]` (`results.go:484-488`) и остаётся там после мержа деталей (result keys live: `input_hash`).
- Живой SQL: расчёт `68fdf57d…`: `calculations.input_hash = 580f5137775b…`, а `result.input_hash = fe689c75c410…` (и это совпадает с `ocenka_valuation.calculations.input_hash = fe689c75c410…`). Для двух других — та же картина (`5ea591…`/`88d53b…`, `a8b43a…`/`dfda11…`).
- `ApplyValuationCompleted` не проверяет, что `payload.InputHash` соответствует снимку valuation/core; доверяет событию (UUID расчёта проверяется по `calculation_request_id`). Риск подмены/рассинхрона при доставке события.
- Рекомендация: развести имена (`snapshot_hash` vs `valuation_input_hash`), сохранять оба, проверять `payload.input_hash` при применении (или фетчить valuation и сверять), а `verify` использовать как источник истины. Иначе пользователь/аудит не может понять, какой «input_hash» в карточке и по чему его сверять.

### 5.4 Риски воспроизводимости, которые остаются

1. **Шаги и подходы не сохраняются в core.** `ApplyValuationCompleted` берёт только `detailed["result"]` (`results.go:491-506`), а `steps` — top-level в `calculationDTO` (`valuation/.../dto.go:32-48`); фактические ключи `result` в БД подтверждают отсутствие `steps`/`approaches`. Следствия: UI не показывает шаги (`ProjectCalculation.jsx:138-141, 301-333`), `buildReportSnapshot` ищет `approaches/steps` в `result` и не находит (`review_flow.go:666-683`), отчёт/аудит теряют прозрачность. Нужно либо мержить `detailed["steps"]` и маппить `components`→`approaches`, либо менять контракт/UI на реальную схему valuation.
2. **НЦС-таблицы.** `catalog.go` checksum покрывает только `Spec`; таблицы встроены (`ncs/ncs.go:25-30`, `EmbeddedSHA256Known`), проверяются тестом на дрейф с seed-файлом, но не входят ни в `method_versions.checksum`, ни в `calculations`/`input_snapshots`. Изменение таблиц (или кода парсинга) без повышения версии методики изменит результат при `verify`/повторе, при том что `method_code/version` и checksum останутся прежними. Нужно: версионировать/хешировать НЦС в методике (или сохранять `ncs_sha256` в снимке/расчёте), повышать версию при изменении таблиц.
3. **`input_hash` не включает method/version** (valuation hash.go:16-22) — уникальность расчёта держится на `(tenant, method, version, hash)` (`0003_calculations.sql:32`), но сам хеш как «идентификатор входа» неоднозначен; core-хеш включает revision, из-за чего одинаковые данные после несвязанного бампа дают другой хеш. Для воспроизводимости нужен канонический «content hash» без revision + отдельно revision.
4. **`request_input` скрыт из API** (`models.go:165`). Воспроизвести расчёт по API можно только косвенно (по `input_hash` и valuation id). Стоит отдавать `request_input` (или хотя бы `input_hash` + `valuation_input_hash` + `request_input` в detail-эндпоинте) и шаги.
5. **Verify не проброшен.** Нет core-маршрута `/calculations/{id}/verify`; нет фоновой сверки; `verify` требует внешний `calculation_id` (он есть в `Calculation.calculation_id`, но не в UI). Нужно: core-эндпоинт (permission `calculation.run`/`read`), вызов valuation verify, сохранение результата в audit/таблицу, отображение «сверено/расхождение».
6. **Повторный расчёт:** `POST /calculations` всегда создаёт новую строку core и новый job; valuation по `(tenant, method, version, input_hash)` вернёт существующий внешний расчёт (`pg.go:188-209`), так что математика детерминирована, но в истории core появятся дубли одного и того же `calculation_id`. `bumpRevision` не вызывается при запросе расчёта, поэтому старые `computed` той же ревизии остаются `computed` (не superseded); `approvedCalculation` берёт последний approved. Это надо явно описать/ограничить (например, при новом расчёте помечать прежние computed как superseded).
7. **Ошибка valuation и проект:** failed-расчёт не возвращает проект из `CALCULATING`; `calculation_not_approved` сработает на draft. Пользователь может повторить расчёт (разрешено из CALCULATING), но UI статуса проекта остаётся «Расчёт»; это не поломка, но новый readiness должен показывать причину и предлагать повтор.

---

## 6. Существующие API/контракты и что добавить

### 6.1 Существующие маршруты (baseline)

| Область | Маршруты | Файл |
|---|---|---|
| Аналоги | `POST /projects/{id}/comparables/search` (Idem required); `GET/POST /projects/{id}/comparables`; `PATCH /projects/{id}/comparables/{comparable_id}` | `router.go:228-231`; `handlers_pipeline.go:20-132` |
| Расчёты | `GET/POST /projects/{id}/calculations` (Idem required); `POST .../{calculation_id}/approve` (Idem optional) | `router.go:234-236`; `handlers_pipeline.go:136-211` |
| Методики | `GET /knowledge/methods` (proxy valuation) | `router.go:275`; `handlers_bff.go:201-205` |
| Готовность | `GET /projects/{id}/checklist` (только «готовность к отчёту») | `router.go:244`; `handlers_checklist.go` |
| Объект/задание | `GET/POST /projects/{id}/assets`, `PATCH /projects/{id}/assets/{asset_id}`, `GET/PUT /projects/{id}/assignment` | `router.go:182-186` |
| Valuation internal | `GET /methods`, `GET /methods/{code}`, `POST /calculations`, `GET /calculations/{id}`, `POST /calculations/verify`, `GET /ncs/tables…` | `valuation.v1.yaml:32-169` (baseline); `api/server.go:98-104` |

### 6.2 Чего нет в baseline (и что нужно новому ТЗ)

| Возможность | Нужно | Оценка | In-flight на 23:27 |
|---|---|---|---|
| **Readiness по методике** (серверная проверка готовности, блокеры/предупреждения, next actions) | `GET/POST /projects/{id}/readiness` (запрос методики/версии/параметров; ответ: ready, conditions[], counts, missing, warnings, revision, requirements_version) | M | `POST /readiness` + `valuation_readiness.go`, `valuation /internal/v1/validate` — есть в рабочем дереве; **в `RequestCalculation` вызов valuation validate не виден** (только в handler readiness), т.е. диапазоны всё ещё проверяются асинхронно |
| **Выбор методики/параметров** | `PUT /projects/{id}/method` с `method_code`, `method_version`, `parameters` (overrides), `expected_revision`; хранение в проекте; переиспользование в readiness/расчёте | M | `PUT /method` + `valuation_methods.go` — есть в рабочем дереве |
| **Завершение подбора** | `POST /projects/{id}/comparables/finish` (или `finish-selection`), expected_revision, идемпотентность; перевод proposed→not_used, `selection_closed_at`, переход в CALCULATING | M | `POST /comparables/finish` + `valuation_selection.go` — есть; тесты/UI не проверены |
| **Массовые операции** | `POST /projects/{id}/comparables/bulk` (ids + action/status, expected_revision, лимит, all-or-nothing, audit, revision bump) | M | `POST /comparables/bulk` — есть (actions approve/reject/select/unapprove/exclude/restore/not_used); `Idem` у маршрута не задан; `expected_revision` обязателен в handler — проверить |
| **Переоткрытие подбора** | `POST /projects/{id}/comparables/reopen` (или `finish` с action), снятие selection_closed_at, возврат в COMPARABLE_REVIEW, инвалидация расчётов | S/M | **не найдено** в рабочем дереве на 23:27 |
| **Карточка объекта** | агрегированный `GET /projects/{id}/object-card` (asset, assignment, valuation_date, method, parameters, counts, blockers) или расширение project | M | вне моего контура (wf-market-card/wf-audit-searchdata); не проверено |
| **Поиск/фильтр аналогов** | существующий `POST /comparables/search`; возможно серверный поиск/фильтрация по проекту/статусу, пагинация; сейчас `GET /comparables` без пагинации/фильтров | S/M | не проверено (другие агенты) |
| **Детали расчёта (шаги/подходы)** | отдать steps/components в core API; сейчас теряются | M | не видно в in-flight |
| **Verify/воспроизводимость** | core-маршрут verify + отображение actual/stale | M | не видно в in-flight |
| **Контракты** | обновить `core.v1.yaml`: новые маршруты, статусы `Comparable` (6), `Calculation.status` (+ pending/failed), `Project` (selected_method_code/version, method_parameters, selection_closed_at), readiness/bulk/finish/reopen/object-card схемы; `valuation.v1.yaml` — `/validate`; события — при изменении payload | M | `core.v1.yaml` (+107 строк) и `valuation.v1.yaml` (+56) уже правятся; contract-тест `router_test.go:107-153` покажет расхождения |
| **Проверка/обновление тестов** | `tests/integration/core_test.go:544-550` ожидает блокировку расчёта в DRAFT и `comparative_market`; e2e сценарий — старые статусы/гейты; нужны новые сценарии readiness/finish/reopen/bulk/409 | M | не проверено |

### 6.3 Оценка объёма

- Только backend-часть P0 (readiness + method params + method-aware gates + finish/bulk/reopen + миграция + контракты + тесты) — **L** (несколько связанных изменений в core, valuation validate, contract/e2e; in-flight уже закрывает большую часть к 23:27, но без reopen и без синхронной валидации в `RequestCalculation`).
- P0-минимум без reopen: **M–L**.
- P1 (актуальность/verify, отображение шагов, NCS-хеш, поиск при ревизиях) — **M/L**.
- Изменения frontend (поля cost/income/combined, новые статусы, readiness-подсказки, bulk/finish/reopen) — вне моего контура; ориентировочно **L** суммарно.

---

## 7. Конкретные баги и несоответствия (сводно)

| # | Приоритет | Проблема | Доказательство | Статус на HEAD/в worktree |
|---|---|---|---|---|
| 1 | P0 | Дефолтный `method_code="comparative_market"` отсутствует в каталоге; неизвестная методика не валидируется до job → job в DLQ, расчёт `pending` навсегда | `artifacts.go:107-113`; `worker.go:138-144`; `catalog.go:10-15`; контрактный пример `core.v1.yaml:2537` | В in-flight `CanonicalMethodCode` маппит legacy-алиас и валидирует каталог — проверить тестом |
| 2 | P0 | cost/income/combined нельзя запустить из UI: не собираются `overrides` (income.*, cost.*, weights, applied, ncs) | `ProjectCalculation.jsx:423-444`; `validate.go:139-259`; live `parameters={}` | Core in-flight добавляет `PUT /method` + `parameters`; UI-поля — не проверено/другой агент |
| 3 | P0 | Все методики требуют утверждённых аналогов и отсутствия proposed; cost/income не используют аналоги | `artifacts.go:104-106, 416-418`; `projects.go:963-980`; `checklist.go:81-83`; valuation `validate.go:139-224` | In-flight: `comparablesRequirement` по методике; **evidence pending всё ещё блокирует все методики** (`artifacts.go` diff) — решение по ТЗ |
| 4 | P0 | «Все кандидаты рассмотрены» блокирует расчёт; живой проект 5 approved / 45 proposed | `comparables.go:198-213`; `projects.go:975-978`; live SQL | In-flight finish/bulk + readiness «proposed не блокируют»; нужен тест на живом сценарии |
| 5 | P0 | `DecideComparable`/finish отсутствуют как формальное действие; автопереход только по approve; застревание при заранее утверждённых кандидатах | `comparables.go:198-213`; `artifacts.go:86-100` | In-flight `FinishComparableSelection`; reopen нет |
| 6 | P0 | UI/контракт ждут `result.steps`/`result.approaches`; core их не сохраняет; отчёт теряет шаги | `results.go:491-506`; `valuation/.../dto.go:32-48`; `review_flow.go:666-683`; live result keys; `ProjectCalculation.jsx:138-141` | Не видно в in-flight |
| 7 | P0/P1 | Веса аналогов и поправки не управляются: `weight:"1"` всегда, adjustments только map, UI/контракт — массив | `artifacts.go:842, 860-873`; `core.v1.yaml:2488-2490`; `ProjectComparables.jsx:527-543` | Не видно в in-flight |
| 8 | P0/P1 | Контракты отстают: статусы `Calculation`/`Comparable`, новые маршруты, `result`; contract-тест | `core.v1.yaml:2462, 2521-2530, 2549-2556`; `router_test.go:107-153` | Частично правится in-flight (core/valuation yaml) |
| 9 | P1 | `ApproveCalculation` игнорирует `expected_revision`/`If-Match`; ревизионная защита только по `calc.revision` | `handlers_pipeline.go:196-207`; `artifacts.go:371-464`; `validation.go:391-413` | Не видно в in-flight |
| 10 | P1 | Два разных `input_hash` (core snapshot vs valuation Input); событие не сверяется с ожидаемым; «input_hash» в UI неоднозначен | Live: `580f…` vs `fe68…`; `domain/hash.go`; `methodology/hash.go`; `results.go:484-506` | Не видно в in-flight |
| 11 | P1 | Нет `is_actual`/stale; глобальная ревизия инвалидирует расчёт при любом изменении фактов/аналогов; UI не помечает stale | `projects.go:341-369`; `artifacts.go:401-405, 741-745`; `models.go:155-174`; `ProjectCalculation.jsx:289-296` | In-flight добавляет `IsStale`/`ProjectRevision` в List — проверить контракт/UI |
| 12 | P1 | Результаты поиска теряются, если за время поиска любое действие подняло ревизию | `results.go:88-106`; bump на каждом решении | Не видно в in-flight |
| 13 | P1 | `DecideComparable` разрешает любые переходы; rejected→approved; approved→rejected; `approved_by/at` не очищаются | `comparables.go:154-168`; UI `ProjectComparables.jsx:166-196`; trigger `0004:5-23` | In-flight bulk имеет action-таблицу; PATCH, вероятно, ещё нет — проверить |
| 14 | P1 | Воспроизводимость: НЦС-таблицы вне checksum методики; `request_input` скрыт; verify не проброшен | `catalog.go:93-99`; `ncs/ncs.go:25-30`; `models.go:165`; `handlers.go:183-271`; `router.go` (нет verify) | Не видно в in-flight |
| 15 | P1 | Readiness/checklist: старая логика checklist; readiness пока не вызывает valuation validate при создании job (валидация диапазонов только в readiness/позже) | `checklist.go:73-93`; in-flight `artifacts.go` (только локальные проверки); `handlers_workflow.go:68-103` | In-flight частично |
| 16 | P2 | UI-словари статусов: нет `pending/failed` у CALC_STATUS, нет `selected/not_used/excluded` у REVIEW_STATUS; `StatusPill kind='evidence'` | `util.js:51-63, 88-89`; `ProjectComparables.jsx:155` | Другой агент/frontend |
| 17 | P2 | Несколько approved-расчётов одной ревизии возможны; повторный запуск создаёт дубль `calculation_id` в истории core | `artifacts.go:371-464`; `valuation/store/pg.go:188-209` | Не видно в in-flight |
| 18 | P2 | `validate`/search: `SearchComparables` не ограничен этапом, новые `proposed` приходят и в CALCULATING/после finish; `ApplyComparablesFound` вставит их как proposed даже при закрытом подборе | `comparables.go:252-262`; `results.go:376-382` | In-flight finish/selection должен это блокировать; проверить `ApplyComparablesFound` |

**Что уже исправлено в `d763350` (не выдавать за открытое):** «любой 409 → Конфликт версий» и «method.version undefined» на экране расчёта; серверный detail для workflow-409 отображается; версия методики берётся из `active_version`/`versions[]`; для status DRAFT/EVIDENCE_REVIEW/COMPARABLE_REVIEW выводится серверная подсказка (хотя её текст пока старый по смыслу). Отдельно: UI не передаёт `overrides`, `steps/approaches` не отображаются — это остаётся.

---

## 8. Минимальная адаптация state machine без поломки существующих проектов

Цель: добавить независимые требования методик, завершение/переоткрытие подбора и массовые операции, **не меняя** 11 статусов проекта и не ломая данные/переходы существующих проектов.

### 8.1 Рекомендуемая модель (минимальная)

1. **Статусы проекта не менять.** Оставить 11 статусов и диаграмму; новые сущности — флаги/поля проекта (`selection_closed_at`, `selected_method_code`, `selected_method_version`, `method_parameters`) и статусы аналогов.
2. **Статусы аналогов:** `proposed`, `selected`, `not_used`, `excluded` + legacy `approved` (=selected), `rejected` (=excluded/not used). Все чтения — через эквивалентность (`selected/approved`; `not_used/excluded/rejected`). Миграция forward-only: расширить CHECK, триггер неизменяемости снимка — на `approved`/`selected`/`approved_at IS NOT NULL`; существующие approved/rejected не переписывать (или переименовать с audit). В in-flight 0009 уже делает расширение CHECK и оставляет approved.
3. **Готовность — по методике и на сервере.** Один источник workflow-требований (справочник `MethodRequirements` по коду: required inputs, requires comparables, conditional combined, min, applicability) + авторитетная проверка входа в valuation (`/internal/v1/validate`, тот же `Compute` без сохранения). `GET/POST /readiness` возвращает `ready`, `blockers[]` (code, field, label, hint, action), `warnings[]`, `counts`, `revision`, `requirements_version`. Readiness — не только UI-подсказка: те же проверки вызывает `RequestCalculation`/finish.
4. **Убрать глобальные гейты из расчёта:** `RequestCalculation` и `ApproveCalculation` проверяют только требования **конкретной** методики (cost: cost.n/m; income: income.*; comparative: chosen аналоги; combined: weights/applied и только включённые подходы). `requireApprovedEvidence` и `requireApprovedComparables` из путей расчёта/утверждения убираются или становятся method-aware. `checklist.go` переводится на ту же логику (или исключает аналоги из обязательных для cost/income).
5. **`RequestCalculation`:**
   - разрешить запуск из `DRAFT`/`EVIDENCE_REVIEW`/`COMPARABLE_REVIEW` при выполнении readiness (пройти цепочку переходов диаграммы в одной транзакции, как in-flight `advanceToCalculatingLocked`), **или** требовать предварительный `finish-selection` для comparative/combined с `applied.comp`; cost/income могут стартовать без подбора аналогов;
   - `method_code`/`method_version` брать из запроса → сохранённой методики проекта → `comparative.real_estate.v1` (не `comparative_market`);
   - до создания job вызывать ту же проверку, что readiness (включая valuation validate для диапазонов), чтобы не плодить `failed`-расчёты и зависшие `pending`;
   - `overrides` валидировать по схеме и объединять с `project.method_parameters`; сохранять итоговые параметры в `request_input.parameters`.
6. **`FinishSelection`:** отдельное действие (POST), а не побочный эффект approve. Условия: `comparative`/`combined(applied.comp)` — ≥1 selected с `price>0 && area>0`; `cost`/`income` — не требуется; остальные условия — readiness. Действие: `proposed → not_used` (или оставить proposed, но они не блокируют); `selection_closed_at`; `bumpRevision`; переход в `CALCULATING`; audit; idempotent при повторном вызове. Заодно решает «застревание» при заранее утверждённых аналогах: кнопка finish доступна всегда, независимо от того, было ли последнее действие approve.
7. **`ReopenSelection`:** из `CALCULATING`/`CALCULATION_REVIEW` (до утверждения расчёта; `DRAFTING` — по решению ТЗ), `selection_closed_at=NULL`, `bumpRevision`, переход в `COMPARABLE_REVIEW`, audit; старые расчёты становятся неактуальными; после `FINALIZED`/`ARCHIVED` запрещено. При reopen `selected` остаётся, пользователь может менять выбор; после нового finish — новый расчёт.
8. **`DecideComparable` / bulk:** разрешать только валидные переходы; при `selection_closed_at IS NOT NULL` — 409 `selection_closed` (кроме reopen); снимать `approved_by/at` при уходе из selected (или ввести `decided_by/at`); при approve устанавливать `approved_at`; не менять `snapshot` никогда после первого утверждения; bulk — all-or-nothing, `expected_revision`, ≤200 id, один bump/audit; не допускать смены `snapshot`.
9. **Revision/актуальность:** сохранить `bumpRevision` для мутаций, но добавить вычисляемый `is_actual`/`stale_reason`. Чтобы не инвалидировать cost/income из-за фактов/аналогов, ввести отдельный «input fingerprint» (канонический JSON того, что реально уходит в valuation: method, version, params, subject area, выбранные аналоги, valuation_date) и сравнивать его; `revision` оставить для оптимистичной блокировки. `bumpRevision` при finish/reopen/bulk — обязательно (меняется выборка), но доказательство актуальности — fingerprint.
10. **Совместимость:** старые проекты с approved-аналогами и approved-расчётами: считать `approved` = `selected`; не требовать finish для уже утверждённых расчётов; `selection_closed_at` NULL трактовать как «подбор не закрыт» только для новых comparative-запусков (или автоматически выставлять при миграции для проектов с approved-расчётом/существующим завершённым подбором — отдельно решить, чтобы не сломать старые проекты). Legacy `comparative_market` маппить на `comparative.real_estate.v1` (как in-flight).

### 8.2 Что ещё обязательно обновить при адаптации

- `checklist.go` (аналоги/факты, `approved`+`selected`, новые статусы, `selection_closed_at`).
- `tests/integration/core_test.go:544-550` (ожидает старую блокировку в DRAFT и `comparative_market`), e2e-сценарий и contract-тесты; добавить тесты: readiness всех 4 методик (включая cost/income без аналогов), finish с 45 proposed, bulk, reopen, повторный finish, 409 `selection_closed`, tenant mismatch, `expected_revision`, verify.
- `contracts/openapi/core.v1.yaml` (все новые маршруты + enum-ы + Project/Calculation/Comparable), `contracts/openapi/internal/valuation.v1.yaml` (`/validate`), `contracts/events/messages.v1.schema.json` (если payload меняется).
- `apps/web`: поля параметров для income/cost/combined/combined (weights/applied), новые статусы (подписи/тоны), finish/bulk/reopen UI, readiness вместо жёстких подсказок, `CALC_STATUS` pending/failed. (Не мой скоуп, но без этого backend-изменения не приёмка.)
- Аудит-события: `comparables.bulk_decided`, `comparables.selection_finished`, `comparables.selection_reopened`, `project.method_selected`; в metadata — ids/counts/revision/причина. Для reject/exclude — причина обязательна/опциональна по ТЗ (сейчас `selection_reason` не обязателен — `validation.go:433-436`).

### 8.3 Риски адаптации

- **Двойная семантика approved/selected** — риск двойного счёта или пропуска в SQL readiness/выборки входа/checklist; нужно единое выражение и тесты на смешанных данных (в БД уже 20 approved).
- **Триггер неизменяемости:** при расширении на selected нельзя случайно заблокировать снятие выбора; при этом `snapshot` должен оставаться неизменяемым навсегда после первого выбора. Текущий in-flight триггер проверяет `(OLD.status='approved' OR OLD.approved_at IS NOT NULL)` — для `selected` без approved_at надо добавить.
- **Автопереходы через несколько этапов** (`advanceToCalculatingLocked` DRAFT→…→CALCULATING) меняют аудит/уведомления и могут нарушить ожидания потребителей `project.status_changed` (сейчас переходы DRAFT→EVIDENCE_REVIEW и т.д. обычно вызваны фактами/документами). Нужно явно задокументировать и покрыть тестами; альтернатива — не автопереход из DRAFT, а требование finish/явного действия.
- **Evidence-pending** в in-flight всё ещё блокирует все методики (например, cost при 1 proposed факте). Если ТЗ требует независимости — это остаётся дефектом; если «спорные факты не должны попадать в расчёт» — надо явно указать в readiness как блокер и в ТЗ.
- **`ApproveCalculation` и старые approved-расчёты после reopen/finish:** reopening бампает ревизию; approved-расчёт прошлой ревизии остаётся в истории, но не актуален; нужно правило для draft/validate/finalize (пересчитать или явно подтвердить). Иначе проекты после reopen могут застрять на `calculation_not_approved`.
- **Потеря результатов поиска** при любом bump (п.4.2) усугубится массовыми операциями; нужно решить до внедрения bulk.
- **Контракты и тесты** могут сломаться массово; вносить синхронно с кодом, иначе `go test`/contract-тест/CI красные (это ожидаемо на in-flight этапе — не проверял сборку).
- **Оценки S/M/L** даны по объёму кода/контрактов/тестов, без учёта UI-переделки и без фактического прогона.

---

## P0/P1 задачи с оценкой сложности

> Статус «in-flight» = закоммичено в `3933bf5` (23:28:14) во время аудита; тесты/сборка не запускались, детально не ревьюилось.

| ID | Приоритет | Задача | Сложность | Где/статус |
|---|---|---|---|---|
| P0-1 | P0 | Method-aware readiness + независимые гейты: убрать `requireApprovedComparables`/`requireApprovedEvidence` из общих путей; проверять требования конкретной методики; cost/income без аналогов; combined условно | **M** | `artifacts.go:101-106,413-418`; `projects.go:946-980`; `checklist.go` — **in-flight частично** (valuation_methods/readiness + artifacts; evidence-гейт остался) |
| P0-2 | P0 | Завершение подбора: `selected/not_used/excluded` (+legacy), миграция CHECK/триггера, `POST .../comparables/finish`, `selection_closed_at`, proposed→not_used; без требования reviewed-all | **L** | `0001:233-264`, `0004:5-23`, `comparables.go:198-213` — **in-flight** 0009 + selection.go/finish |
| P0-3 | P0 | Массовые операции над аналогами: bulk all-or-nothing, expected_revision, один bump/audit, лимит, tenant filter, идемпотентность | **M** | `valuation_selection.go` — **in-flight** (`POST /comparables/bulk`); Idem не задан — проверить |
| P0-4 | P0 | Повторное открытие подбора: reopen endpoint, снятие selection_closed_at, обратный переход, инвалидация, запрет после FINALIZED | **S/M** | **не найдено** на 23:27 |
| P0-5 | P0 | Методика/параметры: `PUT /projects/{id}/method`, хранение parameters, `overrides`→`parameters`, сбор полей cost/income/combined в UI, валидация до job | **L** (backend M + UI) | in-flight backend; UI — другой агент/не проверено |
| P0-6 | P0 | Убрать дефолт `comparative_market`/проверять каталог до job; синхронная проверка диапазонов (valuation validate) в `RequestCalculation`; не оставлять pending/DLQ | **S/M** | `artifacts.go:107-113`; `worker.go:138-144` — in-flight alias/каталог; **validate в RequestCalculation не виден** |
| P0-7 | P0 | Вход/результат: проброс весов/поправок (или явная фиксация равновесного расчёта в ТЗ), steps/approaches в core/result/report; развести input_hash | **M/L** | `artifacts.go:813-881`; `results.go:491-506`; `methodology/steps.go`; `review_flow.go:666-683` — **не видно в in-flight** |
| P0-8 | P0 | Контракты + тесты: core/valuation/events; enum-ы; contract-тест; обновить интеграционные/e2e ожидания; новые тесты readiness/finish/bulk/reopen | **M** | `core.v1.yaml`, `valuation.v1.yaml`, `messages.v1.schema.json`, `router_test.go:107-153`, `tests/integration/core_test.go:544-550` — **in-flight частично** |
| P1-1 | P1 | `ApproveCalculation`: проверять `expected_revision`/`If-Match`; правило «один актуальный approved»; не перепроверять устаревший вход | **S** | `handlers_pipeline.go:196-207`; `artifacts.go:371-464` |
| P1-2 | P1 | `is_actual`/`stale_reason` + «Пересчитать»: fingerprint входа, отображение в API/UI; не инвалидировать cost/income из-за несвязанных фактов/аналогов | **M** | `projects.go:341-369`; `artifacts.go:741-745`; in-flight `IsStale` — проверить/расширить |
| P1-3 | P1 | Verify в core/UI и сохранение сверки; `method_checksum`/`ncs_sha256` в расчёте/снимке; версионирование НЦС | **M** | `valuation/api/handlers.go:183-271`; `catalog.go:93-99`; `ncs/ncs.go:25-30`; `storage` |
| P1-4 | P1 | Сохранять результаты поиска, пришедшие после bump (не терять из-за общей ревизии); не плодить proposed после finish | **M** | `results.go:88-106, 331-413`; `comparables.go:252-262` |
| P1-5 | P1 | Строгие переходы `DecideComparable`: guarded UPDATE, снятие approved_by/at, `decided_by/at/reason`, 409 `selection_closed`, reason для exclude | **S/M** | `comparables.go:120-224`; `validation.go:415-437`; in-flight bulk/0009 |
| P1-6 | P1 | Синхронизировать `checklist.go` с method-aware требованиями/новыми статусами; не обещать «готово к отчёту» по старой логике | **S** | `checklist.go:73-93` |
| P1-7 | P1 | `request_input`/warnings/шаги отдавать в API (detail); `verify` и `result_hash` показывать; убрать «сервер не вернул шаги» | **M** | `models.go:155-174`; `ProjectCalculation.jsx:138-141` |
| P1-8 | P1 | UI: новые статусы/тоны, CALC_STATUS pending/failed, readiness вместо hardcoded hints, bulk/finish/reopen, поля методик | **M/L** | `util.js:51-63,88-89`; `ProjectCalculation.jsx:461-467`; `ProjectComparables.jsx:94-319` — другой агент |
| P1-9 | P1 | Аудит/события новых действий; idempotency для bulk/finish; `expected_revision` для finish (в in-flight опционален — проверить) | **S** | `router.go`, `handlers_workflow.go:106-166`, contracts |
| P1-10 | P1 | Решение по evidence-gate: либо не блокировать cost/income, либо явно включить в readiness и ТЗ; тест на 1 proposed факт | **S** | in-flight `artifacts.go` (evidence pending → 409 для всех) |

---

## Приложение A. Живые read-only данные (сервер `home`, ~23:23–23:26 +08)

Команды — только `SELECT` через `docker compose exec -T postgres psql ...` (скрипты в `.cache/audit-wf/sql-readonly*.sh`, не меняют БД). Полные выводы:

- `projects`: `ARCHIVED=3`, `COMPARABLE_REVIEW=1`, `FINALIZED=2`.
- `comparable_snapshots`: `proposed=45`, `approved=20`, `rejected=85`. По проектам: застрявший `1a0f793e-9c44-4eff-8581-a6f9149511c8` (`PRJ-58E68093`, `COMPARABLE_REVIEW`, r13) — **5 approved, 45 proposed, 0 rejected**; у 5 остальных проектов — по 3 approved и 17 rejected.
- `calculations`: `approved=2`, `computed=1`; все 3 — `comparative.real_estate.v1` v1; pending/failed = 0. `jobs` type=valuation: `succeeded=3`.
- Все 3 расчёта: `request_input` keys = `asset, assignment, comparables, method, parameters, project, valuation_date`; `parameters={}`; `comparables` = 3; метод = `{code: comparative.real_estate.v1, version: 1}`; revision calc=30, project=30 (проекты FINALIZED/ARCHIVED).
- `result` keys (все 3): `approach, currency, display_legacy, input_hash, intermediates, method_code, method_version, result_hash, rounding, rows_excluded, rows_used, value, value_per_m2, warnings, weighted_price_per_m2`. **`steps` и `approaches` отсутствуют**; `result_hash` присутствует; `result.input_hash` ≠ `calculations.input_hash`:
  - `68fdf57d…` computed: `result.input_hash=fe689c75c410…`, `calculations.input_hash=580f5137775b…`;
  - `a14a2f68…` approved: `88d53b25adfc…` vs `5ea59192d701…`;
  - `2bc09b54…` approved: `dfda11aa2319…` vs `a8b43a31d7e7…`.
- `ocenka_valuation.calculations`: 3 `computed`, `comparative.real_estate.v1` v1; их `input_hash` совпадает с `result.input_hash` core.
- `method_versions` (valuation): 4 кода v1 (`comparative…`, `income…`, `cost…`, `combined…`); использован только comparative.
- CHECK на живом сервере: `comparable_status_chk = proposed|approved|rejected`; `calculations_status_chk = pending|computed|approved|superseded|failed`. Миграция 0009 на момент запроса не применена. Индексы/триггеры совпадают с `0001`/`0004`: `comparable_project_observation_key` partial unique, `comparable_tenant_project_idx`, `comparable_tenant_id_key`, триггеры `comparable_snapshot_immutable`, `comparable_snapshots_touch_updated_at`.

## Приложение B. Изменения, закоммиченные во время аудита (`3933bf5`, 23:28:14; не проверялись сборкой/тестами)

Коммит `3933bf5` добавил 2853 строки в 23 файла: `0009_valuation_workflow.sql` (поля проекта `selected_method_code/version`, `method_parameters`, `selection_closed_at`; CHECK `proposed|selected|approved|rejected|not_used|excluded`; новый триггер неизменяемости); `valuation_methods.go` (requirements-каталог 4 методик, `CanonicalMethodCode` с legacy-алиасом, `SetProjectMethod`, merge/sanitize параметров, `advanceToCalculatingLocked`); `valuation_readiness.go` (counts, conditions, `PreviewCalculation`, `ApplyValuationValidation`, `requireApprovedEvidenceAndComparablesForMethod`); `valuation_selection.go` (`BulkDecideComparables`, `FinishComparableSelection`); `valuation_workflow_test.go` (243 строки); `handlers_workflow.go` + `router.go` (`PUT /method`, `POST /readiness` — read-only по смыслу, но POST; `POST /comparables/bulk`, `POST /comparables/finish`; `GET /knowledge/methods/{code}`, NCS-таблицы); `handlers_bff.go` (`handleKnowledgeMethods` — обогащение методов требованиями); `handlers_pipeline.go`; `clients/control.go` (validate); valuation: `POST /internal/v1/validate`, `engine.Validate`, `dto.validate*`, `validate_test.go`/`validate_test.go` (310+73 строк); правки `artifacts.go` (method-aware readiness в `RequestCalculation`, `IsStale/ProjectRevision` в списке, method-aware recheck в `ApproveCalculation`), `projects.go`/`models.go` (новые поля), контракты core/valuation, docs.

Наблюдения по `3933bf5` (точечное чтение после коммита, требуют проверки ответственным):
- `RequestCalculation` делает только локальные проверки (`missingMethodParams` — наличие, без диапазонов; `ev.Pending > 0 → 409 evidence_not_approved` для всех методик) и **не вызывает** valuation `/validate`; readiness-эндпоинт вызывает. Значит, запрос расчёта с `cap_rate_pct=150` или строкой `rent_analogs` неверного типа всё ещё создаст job и упадёт асинхронно. Нужно либо вызывать validate перед job, либо явно принять асинхронную ошибку.
- `evidence` pending по-прежнему блокирует **все** методики в `RequestCalculation` (`artifacts.go` в `3933bf5`: `if ev.Pending > 0`). Если новое ТЗ требует независимости — это не закрыто.
- `ReopenSelection` в `3933bf5` не найден (grep по `reopen|Reopen|переоткр` по `services`, `apps`, `contracts` пуст, кроме тур-меню UI).
- `POST /comparables/bulk` без `Idem` в маршруте; `expected_revision` обязателен в handler. `POST /comparables/finish` — `expected_revision` опционален и в handler, и в store (если не передан — проверка не выполняется). `POST /readiness` — POST без Idem и с CSRF-проверкой для mutating метода (read-only endpoint логичнее GET; либо явно описать в контракте).
- `contracts/openapi/core.v1.yaml` дополнен (+107 строк: bulk/finish/readiness/method/knowledge); `valuation.v1.yaml` (+56) — `/validate`; contract-тесты не запускались.
- `docs/architecture/VALUATION_METHODS.md` дополнен; checksum методики по-прежнему покрывает только spec — вопрос НЦС-таблиц остаётся (см. 5.4).
- В `ListCalculations` добавлены `IsStale`/`ProjectRevision`; в baseline-контракте `Calculation` этих полей нет — проверить обновление схемы и UI-использование.
- `rerun`/повторное открытие и `verify`-маршрут в `3933bf5` не появились.
- Ни одна из правок `3933bf5` не проверена мной на компиляцию/тесты; это зона ответственного за реализацию. Тесты в коммите есть (`valuation_workflow_test.go`, `validate_test.go`), но их прогон не выполнялся.

## Приложение C. Что не проверено

- Полный текст нового ТЗ (в моём контексте только перечень ключевых пунктов задания).
- Сборка/unit/integration/e2e/contract-тесты и фактическая работа UI в браузере — не запускались (read-only аудит); in-flight код может не компилироваться.
- Точные значения/поведение новых in-flight эндпоинтов после завершения правок; их соответствие контрактам и покрытие тестами.
- Как UI отображает `pending`/`failed` расчёты и новые статусы аналогов (код прочитан, живой прогон не делался).
- Содержимое таблицы `calculation_steps` в valuation (не запрашивал; известно из кода, что шаги пишутся в `insertSteps`).
- Нагрузочные/производительные свойства новых запросов (readiness с вызовом valuation validate, bulk на сотнях id) — не измерялись.
- Поведение verify на исторических расчётах после возможного изменения НЦС-таблиц — теоретический риск, не воспроизводился.
